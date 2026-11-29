package review

import (
	"encoding/json"
	"strings"
	"testing"

	"docifier/internal/app"
	"docifier/internal/smb"
	"docifier/internal/store"
)

func newSMBEnv(t *testing.T) *env {
	t.Helper()
	return newEnv(t, func(db *store.DB, o *app.Options) {
		svc, err := smb.New(smb.Options{Root: t.TempDir(), DB: db, Box: o.Box})
		if err != nil {
			t.Fatal(err)
		}
		o.SMB = svc
	})
}

func TestSMBFoldersThroughTheAPI(t *testing.T) {
	e := newSMBEnv(t)
	a := e.as(alice)

	var got settingsDTO
	json.Unmarshal(a.get("/api/settings").Body.Bytes(), &got)
	if !got.SMBEnabled {
		t.Fatal("smbEnabled is false")
	}

	rec := a.do("PUT", "/api/settings", settingsDTO{
		Uploads:  []folderDTO{{Kind: "local", Path: e.uploadDir, Name: "Desk"}, {Kind: "smb", Name: "Hall"}},
		Archives: []folderDTO{{Kind: "local", Path: e.archiveDir}},
	})
	if rec.Code != 200 {
		t.Fatalf("PUT: %d %s", rec.Code, rec.Body.String())
	}
	got = settingsDTO{}
	json.Unmarshal(rec.Body.Bytes(), &got)
	if len(got.NewSMBLogins) != 1 {
		t.Fatalf("new logins %+v", got.NewSMBLogins)
	}
	l := got.NewSMBLogins[0]
	if l.Share != "alice-hall" || l.Username != "alice-hall" || l.Password == "" || l.Path != `\\example.com\alice-hall` || l.Folder != "Hall" {
		t.Fatalf("login %+v", l)
	}
	if f := got.Uploads[1]; f.Kind != "smb" || f.SMB == nil || f.SMB.Path != `\\example.com\alice-hall` {
		t.Fatalf("folder %+v", f)
	}

	// The password is shown once: never in GET.
	rec = a.get("/api/settings")
	if strings.Contains(rec.Body.String(), l.Password) || strings.Contains(rec.Body.String(), "newSmbLogins") {
		t.Fatalf("the password is in GET: %s", rec.Body.String())
	}

	// A new password, for alice only.
	if rec := e.as(bob).do("POST", "/api/smb/alice-hall/password", nil); rec.Code != 400 {
		t.Fatalf("bob reset alice's password: %d %s", rec.Code, rec.Body.String())
	}
	rec = a.do("POST", "/api/smb/alice-hall/password", nil)
	var reset smbLoginDTO
	json.Unmarshal(rec.Body.Bytes(), &reset)
	if rec.Code != 200 || reset.Password == "" || reset.Password == l.Password || reset.Folder != "Hall" {
		t.Fatalf("reset: %d %+v", rec.Code, reset)
	}

	// Bob can't take alice's SMB folder into his settings.
	rec = e.as(bob).do("PUT", "/api/settings", settingsDTO{
		Uploads:  []folderDTO{{Kind: "smb", Path: "alice-hall", Name: "Mine"}},
		Archives: []folderDTO{{Kind: "local", Path: t.TempDir()}},
	})
	if rec.Code != 400 {
		t.Fatalf("bob claimed alice's folder: %d %s", rec.Code, rec.Body.String())
	}
}

func TestTheConfiguredSMBAddressIsShown(t *testing.T) {
	e := newSMBEnv(t)
	e.srv.SMBAddress = "192.168.1.10"
	rec := e.as(alice).do("PUT", "/api/settings", settingsDTO{
		Uploads:  []folderDTO{{Kind: "smb", Name: "Hall"}},
		Archives: []folderDTO{{Kind: "local", Path: e.archiveDir}},
	})
	var got settingsDTO
	json.Unmarshal(rec.Body.Bytes(), &got)
	if len(got.NewSMBLogins) != 1 || got.NewSMBLogins[0].Path != `\\192.168.1.10\alice-hall` {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
}
