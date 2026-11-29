package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"docifier/internal/smb"
	"docifier/internal/store"
)

// newSMBApp is an app that offers SMB folders.
func newSMBApp(t *testing.T) (*App, *smb.Service) {
	t.Helper()
	a := newApp(t)
	svc, err := smb.New(smb.Options{Root: t.TempDir(), DB: a.DB, Box: a.opts.Box})
	if err != nil {
		t.Fatal(err)
	}
	a.opts.SMB = svc
	return a, svc
}

func smbRow(name, account string) FolderInput {
	return FolderInput{Kind: "smb", Path: account, Name: name}
}

func TestAnSMBFolderGetsItsOwnLoginAndIsWatchedThroughItsInbox(t *testing.T) {
	a, svc := newSMBApp(t)
	calls := make(chan event, 10)
	a.SetHandler(func(ctx context.Context, user, rel string) { calls <- event{user, rel} })

	local, archive := t.TempDir(), t.TempDir()
	st, logins, err := a.UpdateSettingsWithLogins(ctx, alice, SettingsInput{
		Uploads:  []FolderInput{{Kind: "local", Path: local, Name: "Desk"}, smbRow("Hall", "")},
		Archives: folders("local", archive),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(logins) != 1 || logins[0].Account != "alice-hall" || logins[0].Password == "" || logins[0].Folder != "Hall" {
		t.Fatalf("logins %+v", logins)
	}
	if got := st.Uploads[1]; got.Kind != "smb" || got.Path != "alice-hall" || got.Name != "Hall" {
		t.Fatalf("saved folder %+v", got)
	}

	// A scan delivered over SMB arrives in the inbox (the mover's job, done by
	// hand here) and is processed under the folder's name.
	time.Sleep(200 * time.Millisecond)
	os.WriteFile(filepath.Join(svc.InboxDir("alice-hall"), "20261127-101010_scan.pdf"), []byte("%PDF-1.4"), 0o600)
	select {
	case ev := <-calls:
		if ev != (event{alice, "Hall/20261127-101010_scan.pdf"}) {
			t.Fatalf("got %+v", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the scan in the SMB inbox was not picked up")
	}

	// Saving again (renamed) keeps the account and creates no new login.
	st, logins, err = a.UpdateSettingsWithLogins(ctx, alice, SettingsInput{
		Uploads:  []FolderInput{{Kind: "local", Path: local, Name: "Desk"}, smbRow("Printer", "alice-hall")},
		Archives: folders("local", archive),
	})
	if err != nil || len(logins) != 0 || st.Uploads[1].Path != "alice-hall" || st.Uploads[1].Name != "Printer" {
		t.Fatalf("rename: %+v %+v %v", st.Uploads, logins, err)
	}

	// After a restart the inbox is opened again.
	a2, _ := New(a.DB, a.opts)
	if p := a2.User(alice).Problem(); p != "" {
		t.Fatalf("problem after restart: %s", p)
	}
}

func TestAllThreeKindsOfUploadFolderAtOnce(t *testing.T) {
	url, _ := ownCloud(t)
	a, _ := newSMBApp(t)
	st, logins, err := a.UpdateSettingsWithLogins(ctx, alice, SettingsInput{
		Uploads: []FolderInput{
			{Kind: "local", Path: t.TempDir(), Name: "Desk"},
			{Kind: "owncloud", Path: "Scans", Name: "Cloud"},
			smbRow("Hall", ""),
			smbRow("Office", ""),
		},
		Archives:    folders("local", t.TempDir()),
		OwnCloudURL: url, OwnCloudUser: "alice", OwnCloudPassword: "app-pw",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Uploads) != 4 || len(logins) != 2 || logins[0].Account == logins[1].Account {
		t.Fatalf("uploads %+v logins %+v", st.Uploads, logins)
	}
	if !a.User(alice).Configured() {
		t.Fatal("not configured")
	}
}

func TestAnSMBFolderOfAnotherUserCannotBeClaimed(t *testing.T) {
	a, _ := newSMBApp(t)
	archive := t.TempDir()
	if _, err := a.UpdateSettings(ctx, alice, SettingsInput{Uploads: []FolderInput{smbRow("Hall", "")}, Archives: folders("local", archive)}); err != nil {
		t.Fatal(err)
	}
	_, err := a.UpdateSettings(ctx, bob, SettingsInput{Uploads: []FolderInput{smbRow("Mine", "alice-hall")}, Archives: folders("local", t.TempDir())})
	if err == nil || !strings.Contains(err.Error(), "unknown SMB folder") {
		t.Fatalf("bob claimed alice's SMB folder: %v", err)
	}
	if _, err := a.ResetSMBPassword(bob, "alice-hall"); err == nil {
		t.Fatal("bob reset alice's password")
	}
	if _, ok := a.SMBStatus(bob, "alice-hall"); ok {
		t.Fatal("bob sees alice's status")
	}
	if _, err := a.ResetSMBPassword(alice, "alice-hall"); err != nil {
		t.Fatal(err)
	}
}

func TestSMBFoldersAreOnlyForUploadsAndOnlyWhenEnabled(t *testing.T) {
	a, _ := newSMBApp(t)
	if _, err := a.UpdateSettings(ctx, alice, SettingsInput{Uploads: folders("local", t.TempDir()), Archives: []FolderInput{smbRow("Hall", "")}}); err == nil {
		t.Error("an SMB archive was accepted")
	}
	plain := newApp(t)
	_, err := plain.UpdateSettings(ctx, alice, SettingsInput{Uploads: []FolderInput{smbRow("Hall", "")}, Archives: folders("local", t.TempDir())})
	if err == nil || !strings.Contains(err.Error(), "not enabled") {
		t.Errorf("SMB without the service: %v", err)
	}
}

func TestAFailedSaveLeavesNoSMBLoginBehind(t *testing.T) {
	a, svc := newSMBApp(t)
	_, _, err := a.UpdateSettingsWithLogins(ctx, alice, SettingsInput{
		Uploads:  []FolderInput{smbRow("Hall", "")},
		Archives: folders("local", filepath.Join(t.TempDir(), "missing")),
	})
	if err == nil {
		t.Fatal("a missing archive was accepted")
	}
	if _, ok, _ := svc.Owner("alice-hall"); ok {
		t.Fatal("the login of the failed save is still there")
	}
}

func TestNoFolderOnTheServerMayBeInsideTheSMBRoot(t *testing.T) {
	a, svc := newSMBApp(t)
	_, err := a.UpdateSettings(ctx, alice, SettingsInput{
		Uploads:  folders("local", filepath.Join(svc.Root(), "inbox", "bob-hall")),
		Archives: folders("local", t.TempDir()),
	})
	if err == nil || !strings.Contains(err.Error(), "SMB") {
		t.Fatalf("a folder inside the SMB root was accepted: %v", err)
	}
}

func TestAnSMBFolderWithScansWaitingCannotBeRemoved(t *testing.T) {
	a, svc := newSMBApp(t)
	local, archive := t.TempDir(), t.TempDir()
	withSMB := SettingsInput{Uploads: []FolderInput{{Kind: "local", Path: local, Name: "Desk"}, smbRow("Hall", "alice-hall")}, Archives: folders("local", archive)}
	without := SettingsInput{Uploads: []FolderInput{{Kind: "local", Path: local, Name: "Desk"}}, Archives: folders("local", archive)}

	first := withSMB
	first.Uploads = []FolderInput{withSMB.Uploads[0], smbRow("Hall", "")}
	if _, err := a.UpdateSettings(ctx, alice, first); err != nil {
		t.Fatal(err)
	}
	inbox := svc.InboxDir("alice-hall")
	os.WriteFile(filepath.Join(inbox, "a.pdf"), []byte("%PDF"), 0o600)
	os.WriteFile(filepath.Join(inbox, "b.pdf"), []byte("%PDF"), 0o600)
	id, _ := a.DB.InsertPending(alice, store.PendingItem{SourcePath: "Hall/a.pdf"})

	// Two are waiting: a.pdf for review, b.pdf not read yet.
	_, err := a.UpdateSettings(ctx, alice, without)
	if err == nil || !strings.Contains(err.Error(), "2 scans") {
		t.Fatalf("removed with scans waiting: %v", err)
	}
	if _, ok, _ := svc.Owner("alice-hall"); !ok {
		t.Fatal("the account went although the save was refused")
	}

	// Rejected scans don't hold the folder back; they go with it.
	a.DB.ResolvePending(alice, id, "rejected")
	os.Remove(filepath.Join(inbox, "b.pdf"))
	if _, err := a.UpdateSettings(ctx, alice, without); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := svc.Owner("alice-hall"); ok {
		t.Fatal("the account is still there")
	}
	if _, err := os.Stat(inbox); !os.IsNotExist(err) {
		t.Fatal("the inbox is still there")
	}
}
