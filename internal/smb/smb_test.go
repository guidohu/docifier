package smb

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"docifier/internal/secret"
	"docifier/internal/store"
)

func newService(t *testing.T, quiet time.Duration) *Service {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	box, err := secret.FromPassphrase("test")
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(Options{Root: t.TempDir(), Quiet: quiet, DB: db, Box: box})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestNTHash(t *testing.T) {
	// Known values (e.g. from Samba's and Windows' documentation).
	for pw, want := range map[string]string{
		"password": "8846F7EAEE8FB117AD06BDD830B7586C",
		"":         "31D6CFE0D16AE931B73C59D7E0C089C0",
	} {
		if got := NTHash(pw); got != want {
			t.Errorf("NTHash(%q) = %s, want %s", pw, got, want)
		}
	}
}

func TestAccountNames(t *testing.T) {
	none := func(string) (bool, error) { return false, nil }
	for _, c := range []struct{ user, folder, want string }{
		{"alice", "Hall", "alice-hall"},
		{"Alice.Smith@example.com", "Büro 2", "alice-smith-example-com-buer"},
		{"alice", "", "alice-scan"},
		{"42", "Hall", "scan-42-hall"},
		{"www", "data", "www-data-2"},
		{"alice", "???", "alice-scan"},
	} {
		got, err := accountName(c.user, c.folder, none)
		if err != nil || got != c.want {
			t.Errorf("accountName(%q, %q) = %q, %v; want %q", c.user, c.folder, got, err, c.want)
		}
		if !ValidAccount(got) {
			t.Errorf("%q is not a valid account name", got)
		}
	}
	taken := func(n string) (bool, error) { return n == "alice-hall" || n == "alice-hall-2", nil }
	if got, _ := accountName("alice", "hall", taken); got != "alice-hall-3" {
		t.Errorf("with alice-hall and -2 taken got %q", got)
	}
}

func TestPasswordsAreRandomAndScannerFriendly(t *testing.T) {
	a, _ := newPassword()
	b, _ := newPassword()
	if a == b || len(a) != passwordLength {
		t.Fatalf("passwords %q %q", a, b)
	}
	for _, c := range a {
		if !strings.ContainsRune(passwordAlphabet, c) {
			t.Fatalf("unexpected character %q", c)
		}
	}
}

func readAccounts(t *testing.T, s *Service) string {
	t.Helper()
	b, err := os.ReadFile(s.accountsFile())
	if err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(s.accountsFile())
	if info.Mode().Perm() != 0o600 {
		t.Errorf("accounts file mode %v, want 0600", info.Mode().Perm())
	}
	return string(b)
}

func TestCreateResetAndRemoveAnAccount(t *testing.T) {
	s := newService(t, time.Second)
	login, err := s.Create("alice", "Hall")
	if err != nil {
		t.Fatal(err)
	}
	if login.Account != "alice-hall" || login.Password == "" {
		t.Fatalf("login %+v", login)
	}
	for _, d := range []string{s.DropDir("alice-hall"), s.InboxDir("alice-hall")} {
		if info, err := os.Stat(d); err != nil || !info.IsDir() {
			t.Fatalf("%s not created: %v", d, err)
		}
	}
	if got := readAccounts(t, s); !strings.Contains(got, "alice-hall:"+NTHash(login.Password)+"\n") {
		t.Fatalf("accounts file:\n%s", got)
	}
	if owner, ok, _ := s.Owner("alice-hall"); !ok || owner != "alice" {
		t.Fatalf("owner %q %v", owner, ok)
	}

	// A second folder of the same name gets its own account.
	second, err := s.Create("alice", "Hall")
	if err != nil || second.Account != "alice-hall-2" {
		t.Fatalf("second %+v %v", second, err)
	}

	// Only the owner can reset the password, and the old one stops working.
	if _, err := s.ResetPassword("bob", "alice-hall"); err == nil {
		t.Fatal("bob reset alice's password")
	}
	reset, err := s.ResetPassword("alice", "alice-hall")
	if err != nil || reset.Password == login.Password {
		t.Fatalf("reset %+v %v", reset, err)
	}
	got := readAccounts(t, s)
	if strings.Contains(got, NTHash(login.Password)) || !strings.Contains(got, NTHash(reset.Password)) {
		t.Fatalf("accounts file after reset:\n%s", got)
	}

	os.WriteFile(filepath.Join(s.InboxDir("alice-hall"), "x.pdf"), []byte("%PDF"), 0o600)
	if err := s.Remove("alice-hall"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.InboxDir("alice-hall")); !os.IsNotExist(err) {
		t.Fatal("inbox still there")
	}
	if got := readAccounts(t, s); strings.Contains(got, "alice-hall:") || !strings.Contains(got, "alice-hall-2:") {
		t.Fatalf("accounts file after remove:\n%s", got)
	}
}

func TestNewRewritesTheAccountsFileFromTheDatabase(t *testing.T) {
	s := newService(t, time.Second)
	login, _ := s.Create("alice", "Hall")
	os.Remove(s.accountsFile())
	os.RemoveAll(s.DropDir(login.Account))
	s2, err := New(Options{Root: s.root, DB: s.db, Box: s.box})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(readAccounts(t, s2), login.Account+":") {
		t.Fatal("account missing after restart")
	}
	if _, err := os.Stat(s2.DropDir(login.Account)); err != nil {
		t.Fatal("share folder not recreated")
	}
}

// runMover runs the mover with a fast poll until the test ends.
func runMover(t *testing.T, s *Service) {
	t.Helper()
	old := pollInterval
	pollInterval = 20 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done; pollInterval = old })
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func list(dir string) []string {
	var out []string
	filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			rel, _ := filepath.Rel(dir, p)
			out = append(out, rel)
		}
		return nil
	})
	return out
}

func TestAFinishedScanIsMovedToTheInboxUnderAUniqueName(t *testing.T) {
	s := newService(t, 200*time.Millisecond)
	login, _ := s.Create("alice", "Hall")
	drop, inbox := s.DropDir(login.Account), s.InboxDir(login.Account)
	runMover(t, s)

	// Scanners often use the same name every time.
	for i := 0; i < 2; i++ {
		if err := os.WriteFile(filepath.Join(drop, "SCAN.PDF"), []byte("%PDF-1.4 page"), 0o600); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "the share to be empty", func() bool { return len(list(drop)) == 0 })
	}
	got := list(inbox)
	if len(got) != 2 {
		t.Fatalf("inbox %v, want two files", got)
	}
	for _, n := range got {
		// The arrival time in front; "-2" added when both came in the same second.
		if !strings.Contains(n, "_SCAN") || !strings.HasSuffix(n, ".PDF") {
			t.Errorf("unexpected inbox name %q", n)
		}
	}
	if st := s.Status(login.Account); st.LastFile != "SCAN.PDF" || st.LastAt.IsZero() {
		t.Errorf("status %+v", st)
	}
}

func TestAFileStillBeingWrittenStaysUntilItIsQuiet(t *testing.T) {
	s := newService(t, 400*time.Millisecond)
	login, _ := s.Create("alice", "Hall")
	drop, inbox := s.DropDir(login.Account), s.InboxDir(login.Account)
	runMover(t, s)

	p := filepath.Join(drop, "scan.pdf")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	// Keep writing a page every 100ms, longer than the quiet period in total.
	for i := 0; i < 8; i++ {
		f.WriteString("page\n")
		f.Sync()
		time.Sleep(100 * time.Millisecond)
		if len(list(inbox)) != 0 {
			t.Fatal("moved while still being written")
		}
	}
	f.Close()
	waitFor(t, "the scan to arrive", func() bool { return len(list(inbox)) == 1 })
	b, _ := os.ReadFile(filepath.Join(inbox, list(inbox)[0]))
	if strings.Count(string(b), "page") != 8 {
		t.Fatalf("incomplete file: %q", b)
	}
}

func TestAnOpenFileIsNotMovedEvenWhenIdle(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("open files are only tracked on Linux")
	}
	s := newService(t, 100*time.Millisecond)
	login, _ := s.Create("alice", "Hall")
	drop, inbox := s.DropDir(login.Account), s.InboxDir(login.Account)
	runMover(t, s)
	time.Sleep(100 * time.Millisecond) // the share is being watched

	f, err := os.Create(filepath.Join(drop, "scan.pdf"))
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString("page 1\n")
	time.Sleep(600 * time.Millisecond) // the scanner waits for the next page
	if len(list(inbox)) != 0 {
		t.Fatal("moved while still open")
	}
	f.WriteString("page 2\n")
	f.Close()
	waitFor(t, "the scan to arrive", func() bool { return len(list(inbox)) == 1 })
}

func TestOtherFilesAreDeletedAndReported(t *testing.T) {
	s := newService(t, 100*time.Millisecond)
	login, _ := s.Create("alice", "Hall")
	drop, inbox := s.DropDir(login.Account), s.InboxDir(login.Account)
	runMover(t, s)

	os.MkdirAll(filepath.Join(drop, "2026-11-27"), 0o700)
	os.WriteFile(filepath.Join(drop, "photo.jpg"), []byte("jpeg"), 0o600)
	os.WriteFile(filepath.Join(drop, "._scan.pdf"), []byte("apple double"), 0o600)
	os.WriteFile(filepath.Join(drop, "2026-11-27", "doc.pdf"), []byte("%PDF"), 0o600)

	waitFor(t, "the share to be empty", func() bool {
		e, _ := os.ReadDir(drop)
		return len(e) == 0
	})
	if got := list(inbox); len(got) != 1 || !strings.HasSuffix(got[0], "_doc.pdf") {
		t.Fatalf("inbox %v", got)
	}
	if st := s.Status(login.Account); !strings.Contains(st.Problem, "photo.jpg") {
		t.Fatalf("problem %q", st.Problem)
	}
}

func TestAShareWithoutAccountIsCleared(t *testing.T) {
	s := newService(t, 100*time.Millisecond)
	stray := filepath.Join(s.dropRoot(), "gone-account")
	os.MkdirAll(stray, 0o700)
	os.WriteFile(filepath.Join(stray, "scan.pdf"), []byte("%PDF"), 0o600)
	runMover(t, s)
	waitFor(t, "the stray share to disappear", func() bool {
		_, err := os.Stat(stray)
		return os.IsNotExist(err)
	})
	if got := list(s.inboxRoot()); len(got) != 0 {
		t.Fatalf("a file from an unknown share reached an inbox: %v", got)
	}
}
