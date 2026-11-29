package app

import (
	"errors"
	"fmt"
	"os"

	"docifier/internal/smb"
	"docifier/internal/storage"
	"docifier/internal/store"
)

// errNoSMB is returned for SMB folders when the server doesn't offer them.
var errNoSMB = errors.New("SMB shares are not enabled on this server")

// openSMB opens the inbox of one of user's SMB folders, the folder docifier
// watches for it. Another user's account is refused like an unknown one.
func (a *App) openSMB(user, account string) (storage.FS, error) {
	if a.opts.SMB == nil {
		return nil, errNoSMB
	}
	owner, ok, err := a.opts.SMB.Owner(account)
	if err != nil {
		return nil, err
	}
	if !ok || owner != user {
		return nil, fmt.Errorf("unknown SMB folder %q", account)
	}
	dir := a.opts.SMB.InboxDir(account)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return storage.NewLocal(dir)
}

// checkSMBFolders checks the SMB folders of a submitted upload list: each
// saved one must belong to user and appear once. It returns the positions of
// new ones, which have no account yet.
func (a *App) checkSMBFolders(user string, uploads []store.Folder) ([]int, error) {
	var fresh []int
	seen := map[string]bool{}
	for i, f := range uploads {
		if f.Kind != storage.KindSMB {
			continue
		}
		if a.opts.SMB == nil {
			return nil, errNoSMB
		}
		if f.Path == "" {
			fresh = append(fresh, i)
			continue
		}
		if seen[f.Path] {
			return nil, fmt.Errorf("the SMB folder %q is listed twice", f.Name)
		}
		seen[f.Path] = true
		owner, ok, err := a.opts.SMB.Owner(f.Path)
		if err != nil {
			return nil, err
		}
		if !ok || owner != user {
			return nil, fmt.Errorf("unknown SMB folder %q", f.Path)
		}
	}
	return fresh, nil
}

// removedSMBAccounts are the SMB accounts in the old upload list that the
// new one no longer has.
func removedSMBAccounts(old, next []store.Folder) []string {
	keep := map[string]bool{}
	for _, f := range next {
		if f.Kind == storage.KindSMB && f.Path != "" {
			keep[f.Path] = true
		}
	}
	var out []string
	for _, f := range old {
		if f.Kind == storage.KindSMB && f.Path != "" && !keep[f.Path] {
			out = append(out, f.Path)
		}
	}
	return out
}

// checkSMBRemovable refuses to remove an SMB folder while its inbox still has
// scans that are not rejected (waiting for review, being read, or not read
// yet): the inbox can't be reached any other way, so they would be lost.
// Rejected scans are deleted with the folder.
func (a *App) checkSMBRemovable(user string, oldUploads []store.Folder, removed []string) error {
	if len(removed) == 0 || a.opts.SMB == nil {
		return nil
	}
	names := folderNames(oldUploads)
	for _, account := range removed {
		idx := -1
		for i, f := range oldUploads {
			if f.Kind == storage.KindSMB && f.Path == account {
				idx = i
			}
		}
		if idx < 0 {
			continue
		}
		entries, err := os.ReadDir(a.opts.SMB.InboxDir(account))
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return err
		}
		waiting := 0
		for _, e := range entries {
			if e.IsDir() || storage.IsHidden(e.Name()) {
				continue
			}
			// The path the queue knows the scan by: prefixed with the
			// folder's name when there are several upload folders.
			rel := e.Name()
			if len(oldUploads) > 1 {
				rel = storage.Join(names[idx], rel)
			}
			status, err := a.DB.PendingStatus(user, rel)
			if err != nil {
				return err
			}
			if status != "rejected" {
				waiting++
			}
		}
		if waiting > 0 {
			scans := "1 scan from it is"
			if waiting > 1 {
				scans = fmt.Sprintf("%d scans from it are", waiting)
			}
			return fmt.Errorf("the SMB folder %q can't be removed yet: %s still waiting for review — accept or reject them first", names[idx], scans)
		}
	}
	return nil
}

// createSMBFolders creates the account of each new SMB folder (at the given
// positions), fills in its path and opens its inbox. It returns the new
// logins and the accounts created, which the caller removes again if the
// save fails, also when this returns an error.
func (a *App) createSMBFolders(user string, uploads []store.Folder, fresh []int, upFS map[int]storage.FS) ([]SMBLogin, []string, error) {
	var logins []SMBLogin
	var created []string
	for _, i := range fresh {
		l, err := a.opts.SMB.Create(user, uploads[i].Name)
		if err != nil {
			return nil, created, fmt.Errorf("SMB folder %q: %w", uploads[i].Name, err)
		}
		created = append(created, l.Account)
		uploads[i].Path = l.Account
		fs, err := a.openSMB(user, l.Account)
		if err != nil {
			return nil, created, err
		}
		upFS[i] = fs
		logins = append(logins, SMBLogin{Folder: uploads[i].Name, Account: l.Account, Password: l.Password})
	}
	return logins, created, nil
}

// ResetSMBPassword gives one of user's SMB folders a new password and returns
// it (it is shown once).
func (a *App) ResetSMBPassword(user, account string) (SMBLogin, error) {
	if a.opts.SMB == nil {
		return SMBLogin{}, errNoSMB
	}
	name := account
	for _, f := range a.User(user).Settings().Uploads {
		if f.Kind == storage.KindSMB && f.Path == account {
			name = f.Name
		}
	}
	l, err := a.opts.SMB.ResetPassword(user, account)
	if err != nil {
		return SMBLogin{}, err
	}
	return SMBLogin{Folder: name, Account: l.Account, Password: l.Password}, nil
}

// SMBStatus is what the mover last did for one of user's SMB folders.
func (a *App) SMBStatus(user, account string) (smb.Status, bool) {
	if a.opts.SMB == nil {
		return smb.Status{}, false
	}
	owner, ok, err := a.opts.SMB.Owner(account)
	if err != nil || !ok || owner != user {
		return smb.Status{}, false
	}
	return a.opts.SMB.Status(account), true
}
