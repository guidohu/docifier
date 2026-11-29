// Package smb lets scanners deliver scans over SMB: each SMB upload folder
// is a share with a login of its own, served by a Samba sidecar. The share
// is only a drop-off point. As soon as a file has been written completely
// (closed, then unchanged for a quiet period, so a scanner that adds pages
// is not cut off), it is moved into a private inbox that only docifier can
// see, and the share is empty again. The inbox is what docifier watches as
// the upload folder; rejected files stay there, never on the share.
//
// Layout below Root:
//
//	drop/<account>/   the share (also mounted into the Samba container)
//	inbox/<account>/  the upload folder docifier processes (docifier only)
//	etc/accounts      the logins, read by the Samba container
//
// docifier and Samba never talk to each other: docifier writes etc/accounts
// ("account:NT-hash" per line), and the sidecar turns it into Samba users and
// one share per account whenever it changes.
package smb

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"docifier/internal/secret"
	"docifier/internal/store"
)

// Options configure the service.
type Options struct {
	// Root is the folder holding drop/, inbox/ and etc/.
	Root string
	// Quiet is how long a closed file must stay unchanged before it is taken
	// off the share. Default 10s.
	Quiet time.Duration

	DB  *store.DB
	Box *secret.Box
}

// DefaultQuiet is the default quiet period.
const DefaultQuiet = 10 * time.Second

// Login is a newly created or reset scanner login. The password is only
// known at this moment; only its hash is kept.
type Login struct {
	Account  string
	Password string
}

// Status is what the mover last did for an account.
type Status struct {
	LastFile  string    // name of the last scan received
	LastAt    time.Time // when it was taken off the share
	Problem   string    // the last file that could not be used, and why
	ProblemAt time.Time
}

// Service manages the SMB accounts and empties their shares.
type Service struct {
	root  string
	quiet time.Duration
	db    *store.DB
	box   *secret.Box

	// mu serializes account changes and writes of the accounts file.
	mu sync.Mutex

	statusMu sync.Mutex
	status   map[string]Status
}

// New prepares the folders below Root and writes the accounts file from
// the database, so the Samba container is in step after a restart.
func New(o Options) (*Service, error) {
	if o.Root == "" {
		return nil, errors.New("smb: no root folder")
	}
	if o.DB == nil || o.Box == nil {
		return nil, errors.New("smb: needs the database and the secret box")
	}
	root, err := filepath.Abs(o.Root)
	if err != nil {
		return nil, err
	}
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}
	if o.Quiet <= 0 {
		o.Quiet = DefaultQuiet
	}
	s := &Service{root: root, quiet: o.Quiet, db: o.DB, box: o.Box, status: map[string]Status{}}
	for _, d := range []string{s.dropRoot(), s.inboxRoot(), s.etcDir()} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, fmt.Errorf("smb: create %s: %w", d, err)
		}
	}
	// Every account's folders exist (a restored database, a wiped volume).
	accounts, err := s.db.SMBAccounts()
	if err != nil {
		return nil, err
	}
	for _, a := range accounts {
		if err := s.makeDirs(a.Account); err != nil {
			return nil, err
		}
	}
	if err := s.writeAccounts(); err != nil {
		return nil, err
	}
	return s, nil
}

// Root is the folder holding everything; no user folder may be inside it.
func (s *Service) Root() string { return s.root }

func (s *Service) dropRoot() string  { return filepath.Join(s.root, "drop") }
func (s *Service) inboxRoot() string { return filepath.Join(s.root, "inbox") }
func (s *Service) etcDir() string    { return filepath.Join(s.root, "etc") }

// DropDir is the folder shared over SMB for an account.
func (s *Service) DropDir(account string) string { return filepath.Join(s.dropRoot(), account) }

// InboxDir is the private folder an account's scans are moved to: the upload
// folder docifier watches.
func (s *Service) InboxDir(account string) string { return filepath.Join(s.inboxRoot(), account) }

func (s *Service) makeDirs(account string) error {
	for _, d := range []string{s.DropDir(account), s.InboxDir(account)} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return fmt.Errorf("smb: create %s: %w", d, err)
		}
	}
	return nil
}

// Owner returns the user an account belongs to; ok is false if there is no
// such account.
func (s *Service) Owner(account string) (user string, ok bool, err error) {
	a, ok, err := s.db.SMBAccount(account)
	return a.Username, ok, err
}

// Create adds a login for a new SMB folder of user, named after the user and
// the folder ("alice-hall"), with a fresh password.
func (s *Service) Create(user, folderName string) (Login, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	account, err := accountName(user, folderName, func(name string) (bool, error) {
		_, ok, err := s.db.SMBAccount(name)
		return ok, err
	})
	if err != nil {
		return Login{}, err
	}
	pw, enc, err := s.newSecret()
	if err != nil {
		return Login{}, err
	}
	// The row first: the mover clears out any folder below drop/ that has no
	// account.
	if err := s.db.InsertSMBAccount(store.SMBAccount{Account: account, Username: user, NTHashEnc: enc}); err != nil {
		return Login{}, err
	}
	if err := s.makeDirs(account); err != nil {
		s.db.DeleteSMBAccount(account)
		return Login{}, err
	}
	if err := s.writeAccounts(); err != nil {
		s.db.DeleteSMBAccount(account)
		return Login{}, err
	}
	return Login{Account: account, Password: pw}, nil
}

// ResetPassword gives user's account a new password; the old one stops
// working as soon as the Samba container has picked up the change.
func (s *Service) ResetPassword(user, account string) (Login, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok, err := s.db.SMBAccount(account)
	if err != nil {
		return Login{}, err
	}
	if !ok || a.Username != user {
		return Login{}, fmt.Errorf("no SMB folder %q", account)
	}
	pw, enc, err := s.newSecret()
	if err != nil {
		return Login{}, err
	}
	if err := s.db.SetSMBHash(account, enc); err != nil {
		return Login{}, err
	}
	if err := s.writeAccounts(); err != nil {
		return Login{}, err
	}
	return Login{Account: account, Password: pw}, nil
}

// Remove deletes an account, its share and its inbox with whatever is still
// in them. The caller makes sure nothing in the inbox is still wanted.
func (s *Service) Remove(account string) error {
	if !ValidAccount(account) {
		return fmt.Errorf("invalid SMB account %q", account)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.db.DeleteSMBAccount(account); err != nil {
		return err
	}
	if err := s.writeAccounts(); err != nil {
		return err
	}
	s.statusMu.Lock()
	delete(s.status, account)
	s.statusMu.Unlock()
	var errs []error
	for _, d := range []string{s.DropDir(account), s.InboxDir(account)} {
		if err := os.RemoveAll(d); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Status returns what the mover last did for an account.
func (s *Service) Status(account string) Status {
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	return s.status[account]
}

func (s *Service) received(account, name string) {
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	st := s.status[account]
	st.LastFile, st.LastAt = name, time.Now()
	s.status[account] = st
}

func (s *Service) problem(account, msg string) {
	log.Printf("smb %s: %s", account, msg)
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	st := s.status[account]
	st.Problem, st.ProblemAt = msg, time.Now()
	s.status[account] = st
}

func (s *Service) newSecret() (password, enc string, err error) {
	password, err = newPassword()
	if err != nil {
		return "", "", err
	}
	enc, err = s.box.Seal(NTHash(password))
	return password, enc, err
}

// accountsFile is what the Samba container reads.
func (s *Service) accountsFile() string { return filepath.Join(s.etcDir(), "accounts") }

// writeAccounts replaces the accounts file with the accounts in the
// database, atomically (the sidecar never reads half a file). Callers hold
// s.mu, or are New.
func (s *Service) writeAccounts() error {
	accounts, err := s.db.SMBAccounts()
	if err != nil {
		return err
	}
	var b strings.Builder
	b.WriteString("# Written by docifier; read by the Samba container. One login per line: account:NT-hash\n")
	for _, a := range accounts {
		if !ValidAccount(a.Account) {
			continue
		}
		hash, err := s.box.Open(a.NTHashEnc)
		if err != nil {
			return fmt.Errorf("smb account %s: %w", a.Account, err)
		}
		b.WriteString(a.Account + ":" + hash + "\n")
	}
	tmp, err := os.CreateTemp(s.etcDir(), ".accounts-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.WriteString(b.String()); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), s.accountsFile())
}
