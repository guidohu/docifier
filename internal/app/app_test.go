package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/webdav"

	"docifier/internal/secret"
	"docifier/internal/storage"
	"docifier/internal/store"
)

const alice, bob = "alice", "bob"

var ctx = context.Background()

func openTestDB(t *testing.T) *store.DB {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func newApp(t *testing.T, mutate ...func(*Options)) *App {
	t.Helper()
	box, err := secret.FromPassphrase("test")
	if err != nil {
		t.Fatal(err)
	}
	opts := Options{
		Models: Models{OllamaHost: "http://127.0.0.1:1", OCRHost: "http://127.0.0.1:1", VisionModel: "v", EmbedModel: "e"},
		Box:    box,
	}
	for _, m := range mutate {
		m(&opts)
	}
	a, err := New(openTestDB(t), opts)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func localSettings(upload, archive string) SettingsInput {
	return SettingsInput{
		Uploads:  []FolderInput{{Kind: "local", Path: upload}},
		Archives: []FolderInput{{Kind: "local", Path: archive}},
	}
}

// ownCloud is a WebDAV server over a temp folder, like ownCloud's
// /remote.php/dav/files/alice/, accepting only alice's app password.
func ownCloud(t *testing.T) (url, dir string) {
	t.Helper()
	dir = t.TempDir()
	h := &webdav.Handler{Prefix: "/remote.php/dav/files/alice", FileSystem: webdav.Dir(dir), LockSystem: webdav.NewMemLS()}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, ok := r.BasicAuth(); !ok || u != "alice" || p != "app-pw" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/remote.php/dav/files/alice/", dir
}

func ownCloudSettings(url string) SettingsInput {
	return SettingsInput{
		Uploads:     []FolderInput{{Kind: "owncloud", Path: "Scans"}},
		Archives:    []FolderInput{{Kind: "owncloud", Path: "Archive"}},
		OwnCloudURL: url, OwnCloudUser: "alice", OwnCloudPassword: "app-pw",
	}
}

func TestNewNeedsASecretBox(t *testing.T) {
	if _, err := New(openTestDB(t), Options{}); err == nil {
		t.Error("expected an error without a secret box")
	}
}

func TestAUserStartsUnconfigured(t *testing.T) {
	a := newApp(t)
	u := a.User(alice)
	if u.Configured() || u.Upload() != nil || u.Archive() != nil {
		t.Error("a new user has no folders")
	}
	if a.User(alice) != u {
		t.Error("the same user must get the same state")
	}
}

func TestUpdateSettingsSavesAndAppliesLocalFolders(t *testing.T) {
	a := newApp(t)
	archive := t.TempDir()
	upload := filepath.Join(t.TempDir(), "new-upload") // created on demand

	if _, err := a.UpdateSettings(ctx, alice, localSettings(upload, archive)); err != nil {
		t.Fatalf("UpdateSettings: %v", err)
	}
	if info, err := os.Stat(upload); err != nil || !info.IsDir() {
		t.Errorf("the upload folder should have been created: %v", err)
	}
	u := a.User(alice)
	if !u.Configured() || u.Upload().Kind() != "local" || u.Archive().Kind() != "local" {
		t.Error("the folders should be in use right away")
	}

	saved, _ := a.DB.GetUserSettings(alice)
	if len(saved.Uploads) != 1 || saved.Uploads[0].Path != upload || saved.Uploads[0].Kind != "local" ||
		len(saved.Archives) != 1 || saved.Archives[0].Path != archive {
		t.Errorf("not persisted: %+v", saved)
	}

	// A new App on the same database comes up configured (restart).
	a2, err := New(a.DB, a.opts)
	if err != nil {
		t.Fatal(err)
	}
	if !a2.User(alice).Configured() {
		t.Error("settings must survive a restart")
	}
}

func TestUpdateSettingsRejectsBadInputAndSavesNothing(t *testing.T) {
	a := newApp(t)
	good := t.TempDir()
	for name, in := range map[string]SettingsInput{
		"missing archive": localSettings(good, filepath.Join(t.TempDir(), "does-not-exist")),
		"archive is file": localSettings(good, writeFile(t, "x")),
		"no kind":         {Uploads: []FolderInput{{Path: good}}, Archives: []FolderInput{{Path: good}}},
		"unknown kind":    {Uploads: []FolderInput{{Kind: "ftp", Path: good}}, Archives: []FolderInput{{Kind: "local", Path: good}}},
		"owncloud without credentials": {
			Uploads: []FolderInput{{Kind: "owncloud", Path: "Scans"}}, Archives: []FolderInput{{Kind: "local", Path: good}}, OwnCloudURL: "https://x/dav/",
		},
	} {
		if _, err := a.UpdateSettings(ctx, alice, in); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
	if saved, _ := a.DB.GetUserSettings(alice); saved.Configured() {
		t.Errorf("rejected updates must not be saved: %+v", saved)
	}
	if a.User(alice).Configured() {
		t.Error("rejected updates must not be applied")
	}
}

func writeFile(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestUsersHaveSeparateSettings(t *testing.T) {
	a := newApp(t)
	aliceArchive, bobArchive := t.TempDir(), t.TempDir()
	if _, err := a.UpdateSettings(ctx, alice, localSettings(t.TempDir(), aliceArchive)); err != nil {
		t.Fatal(err)
	}
	if a.User(bob).Configured() {
		t.Fatal("bob must not be configured by alice's settings")
	}
	if _, err := a.UpdateSettings(ctx, bob, localSettings(t.TempDir(), bobArchive)); err != nil {
		t.Fatal(err)
	}
	if a.User(alice).Settings().Archives[0].Path != aliceArchive || a.User(bob).Settings().Archives[0].Path != bobArchive {
		t.Error("each user keeps their own archive")
	}
}

// --- LocalRoot ---

// tempRoot is a temp folder with symlinks resolved (on macOS /var is a link
// to /private/var), which is how the app reports paths under a local root.
func tempRoot(t *testing.T) string {
	t.Helper()
	real, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return real
}

func TestLocalRootConfinesFolders(t *testing.T) {
	root := tempRoot(t)
	outside := t.TempDir()
	a := newApp(t, func(o *Options) { o.LocalRoot = root })

	inside := filepath.Join(root, "alice", "archive")
	os.MkdirAll(inside, 0o755)

	if _, err := a.UpdateSettings(ctx, alice, localSettings(filepath.Join(root, "alice", "upload"), inside)); err != nil {
		t.Fatalf("folders inside the root must be accepted: %v", err)
	}
	for name, in := range map[string]SettingsInput{
		"archive outside":     localSettings(filepath.Join(root, "up"), outside),
		"upload outside":      localSettings(filepath.Join(outside, "up"), inside),
		"dotdot out of root":  localSettings(filepath.Join(root, "up"), filepath.Join(root, "..", filepath.Base(outside))),
		"root's sibling name": localSettings(filepath.Join(root, "up"), root+"-evil"),
	} {
		if _, err := a.UpdateSettings(ctx, bob, in); err == nil || !strings.Contains(err.Error(), "inside") {
			t.Errorf("%s: got %v, want a confinement error", name, err)
		}
	}
}

func TestLocalRootCannotBeEscapedThroughASymlink(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Skip("symlinks unavailable")
	}
	a := newApp(t, func(o *Options) { o.LocalRoot = root })
	if _, err := a.UpdateSettings(ctx, alice, localSettings(filepath.Join(root, "up"), filepath.Join(root, "link"))); err == nil {
		t.Error("a symlink inside the root pointing outside must be refused")
	}
}

func TestBrowseLocalIsConfinedAndShowsOnlyFolders(t *testing.T) {
	root := tempRoot(t)
	os.MkdirAll(filepath.Join(root, "Zeta"), 0o755)
	os.MkdirAll(filepath.Join(root, "alpha", "inner"), 0o755)
	os.MkdirAll(filepath.Join(root, ".hidden"), 0o755)
	os.WriteFile(filepath.Join(root, "file.pdf"), []byte("x"), 0o644)
	a := newApp(t, func(o *Options) { o.LocalRoot = root })

	res, err := a.Browse(ctx, alice, BrowseInput{Kind: "local"})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range res.Entries {
		names = append(names, e.Name)
	}
	if strings.Join(names, ",") != "alpha,Zeta" {
		t.Errorf("entries = %v, want folders only, sorted, no hidden", names)
	}
	if res.Path != root || res.Parent != "" {
		t.Errorf("at the root: path %q parent %q", res.Path, res.Parent)
	}

	sub, err := a.Browse(ctx, alice, BrowseInput{Kind: "local", Path: filepath.Join(root, "alpha")})
	if err != nil {
		t.Fatal(err)
	}
	if sub.Parent != root || len(sub.Entries) != 1 || sub.Entries[0].Path != filepath.Join(root, "alpha", "inner") {
		t.Errorf("sub = %+v", sub)
	}

	for _, bad := range []string{filepath.Dir(root), "/", filepath.Join(root, "..", "x"), root + "-evil"} {
		if _, err := a.Browse(ctx, alice, BrowseInput{Kind: "local", Path: bad}); err == nil {
			t.Errorf("browsing %q outside the root must fail", bad)
		}
	}
	if _, err := a.Browse(ctx, alice, BrowseInput{Kind: "local", Path: filepath.Join(root, "file.pdf")}); err == nil {
		t.Error("browsing a file must fail")
	}
}

func TestMakeFolderCreatesAFolderInsideTheRoot(t *testing.T) {
	root := tempRoot(t)
	os.MkdirAll(filepath.Join(root, "Existing"), 0o755)
	a := newApp(t, func(o *Options) { o.LocalRoot = root })

	got, err := a.MakeFolder(ctx, alice, BrowseInput{Kind: "local"}, " Scans ")
	if err != nil {
		t.Fatal(err)
	}
	if got != filepath.Join(root, "Scans") {
		t.Errorf("path = %q", got)
	}
	if fi, err := os.Stat(got); err != nil || !fi.IsDir() {
		t.Errorf("not created: %v", err)
	}
	if got, err := a.MakeFolder(ctx, alice, BrowseInput{Kind: "local", Path: got}, "Hall"); err != nil || got != filepath.Join(root, "Scans", "Hall") {
		t.Errorf("nested = %q, %v", got, err)
	}

	for _, bad := range []string{"", "  ", ".", "..", ".hidden", "a/b", `a\b`, "existing"} {
		if _, err := a.MakeFolder(ctx, alice, BrowseInput{Kind: "local"}, bad); err == nil {
			t.Errorf("name %q must be refused", bad)
		}
	}
	if _, err := a.MakeFolder(ctx, alice, BrowseInput{Kind: "local", Path: filepath.Dir(root)}, "evil"); err == nil {
		t.Error("creating outside the root must fail")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(root), "evil")); err == nil {
		t.Error("a folder was created outside the root")
	}
}

// --- ownCloud ---

func TestUpdateSettingsWithOwnCloudFolders(t *testing.T) {
	url, dir := ownCloud(t)
	os.MkdirAll(filepath.Join(dir, "Archive", "Finance"), 0o755) // the archive must already exist
	a := newApp(t)

	if _, err := a.UpdateSettings(ctx, alice, ownCloudSettings(url)); err != nil {
		t.Fatalf("UpdateSettings: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "Scans")); err != nil {
		t.Errorf("the upload folder should be created in ownCloud: %v", err)
	}
	u := a.User(alice)
	if !u.Configured() || u.Upload().Kind() != "owncloud" || u.Archive().Kind() != "owncloud" {
		t.Fatal("the ownCloud folders should be in use")
	}
	entries, err := u.Archive().List(ctx, "")
	if err != nil || len(entries) != 1 || entries[0].Name != "Finance" {
		t.Errorf("archive listing = %+v, %v", entries, err)
	}

	// The app password is stored encrypted, never in plain text.
	saved, _ := a.DB.GetUserSettings(alice)
	if saved.OwnCloudPasswordEnc == "" || strings.Contains(saved.OwnCloudPasswordEnc, "app-pw") {
		t.Errorf("password at rest: %q", saved.OwnCloudPasswordEnc)
	}
	if saved.OwnCloudURL != url || saved.OwnCloudUser != "alice" {
		t.Errorf("connection not saved: %+v", saved)
	}

	// After a restart the stored credentials still work.
	a2, _ := New(a.DB, a.opts)
	if _, err := a2.User(alice).Upload().List(ctx, ""); err != nil {
		t.Errorf("stored credentials do not work after a restart: %v", err)
	}
}

func TestOwnCloudRejectsWrongPasswordAndMissingArchive(t *testing.T) {
	url, dir := ownCloud(t)
	os.MkdirAll(filepath.Join(dir, "Archive"), 0o755)
	a := newApp(t)

	wrong := ownCloudSettings(url)
	wrong.OwnCloudPassword = "nope"
	if _, err := a.UpdateSettings(ctx, alice, wrong); err == nil || !strings.Contains(err.Error(), "app password") {
		t.Errorf("wrong password: %v", err)
	}
	missing := ownCloudSettings(url)
	missing.Archives = []FolderInput{{Kind: "owncloud", Path: "No/Such/Folder"}}
	if _, err := a.UpdateSettings(ctx, alice, missing); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Errorf("missing archive: %v", err)
	}
	if a.User(alice).Configured() {
		t.Error("nothing should have been applied")
	}
	if saved, _ := a.DB.GetUserSettings(alice); saved.Configured() {
		t.Error("nothing should have been saved")
	}
}

func TestBlankPasswordKeepsTheStoredOneOnlyForTheSameServerAndUser(t *testing.T) {
	url, dir := ownCloud(t)
	os.MkdirAll(filepath.Join(dir, "Archive", "More"), 0o755)
	a := newApp(t)
	if _, err := a.UpdateSettings(ctx, alice, ownCloudSettings(url)); err != nil {
		t.Fatal(err)
	}

	// Editing something else, leaving the password field empty: fine.
	again := ownCloudSettings(url)
	again.OwnCloudPassword = ""
	again.Archives = []FolderInput{{Kind: "owncloud", Path: "Archive/More"}}
	if _, err := a.UpdateSettings(ctx, alice, again); err != nil {
		t.Fatalf("a blank password should keep the stored one: %v", err)
	}

	// Pointing the saved password at another server must not work: it would
	// send the stored credential somewhere the user just typed in.
	other := again
	other.OwnCloudURL = "https://attacker.example/remote.php/dav/files/alice/"
	if _, err := a.UpdateSettings(ctx, alice, other); err == nil {
		t.Error("a new URL with a blank password must be refused")
	}
	renamed := again
	renamed.OwnCloudUser = "mallory"
	if _, err := a.UpdateSettings(ctx, alice, renamed); err == nil {
		t.Error("a new username with a blank password must be refused")
	}
	if st := a.User(alice).Settings(); st.OwnCloudURL != url || st.OwnCloudUser != "alice" {
		t.Errorf("the refused changes were applied: %+v", st)
	}
}

func TestMixedLocalAndOwnCloudFolders(t *testing.T) {
	url, dir := ownCloud(t)
	os.MkdirAll(filepath.Join(dir, "Archive"), 0o755)
	a := newApp(t)
	in := ownCloudSettings(url)
	in.Uploads = []FolderInput{{Kind: "local", Path: t.TempDir()}}
	if _, err := a.UpdateSettings(ctx, alice, in); err != nil {
		t.Fatal(err)
	}
	u := a.User(alice)
	if u.Upload().Kind() != "local" || u.Archive().Kind() != "owncloud" {
		t.Errorf("kinds: %s, %s", u.Upload().Kind(), u.Archive().Kind())
	}
}

func TestBrowseOwnCloudUsesTheConnectionFromTheForm(t *testing.T) {
	url, dir := ownCloud(t)
	os.MkdirAll(filepath.Join(dir, "Documents", "Scans"), 0o755)
	os.MkdirAll(filepath.Join(dir, "Photos"), 0o755)
	os.WriteFile(filepath.Join(dir, "readme.txt"), []byte("x"), 0o644)
	a := newApp(t)

	in := BrowseInput{Kind: "owncloud", OwnCloudURL: url, OwnCloudUser: "alice", OwnCloudPassword: "app-pw"}
	root, err := a.Browse(ctx, alice, in)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range root.Entries {
		names = append(names, e.Name)
	}
	if strings.Join(names, ",") != "Documents,Photos" || root.Path != "" || root.Parent != "" {
		t.Errorf("root = %+v", root)
	}

	in.Path = "Documents"
	sub, err := a.Browse(ctx, alice, in)
	if err != nil {
		t.Fatal(err)
	}
	if sub.Path != "Documents" || len(sub.Entries) != 1 || sub.Entries[0].Path != "Documents/Scans" {
		t.Errorf("sub = %+v", sub)
	}
	in.Path = "Documents/Scans"
	deep, _ := a.Browse(ctx, alice, in)
	if deep.Parent != "Documents" {
		t.Errorf("parent = %q", deep.Parent)
	}

	in.OwnCloudPassword = "wrong"
	if _, err := a.Browse(ctx, alice, in); err == nil {
		t.Error("a wrong password must fail")
	}
	in.OwnCloudPassword = ""
	if _, err := a.Browse(ctx, alice, in); err == nil {
		t.Error("browsing without ever entering a password must fail")
	}
}

func TestMakeFolderInOwnCloud(t *testing.T) {
	url, dir := ownCloud(t)
	os.MkdirAll(filepath.Join(dir, "Documents"), 0o755)
	a := newApp(t)
	in := BrowseInput{Kind: "owncloud", Path: "Documents", OwnCloudURL: url, OwnCloudUser: "alice", OwnCloudPassword: "app-pw"}
	got, err := a.MakeFolder(ctx, alice, in, "Scans")
	if err != nil {
		t.Fatal(err)
	}
	if got != "Documents/Scans" {
		t.Errorf("path = %q", got)
	}
	if fi, err := os.Stat(filepath.Join(dir, "Documents", "Scans")); err != nil || !fi.IsDir() {
		t.Errorf("not created: %v", err)
	}
	if _, err := a.MakeFolder(ctx, alice, in, "Scans"); err == nil {
		t.Error("an existing name must be refused")
	}
}

func TestBrowseOwnCloudCanUseTheStoredPassword(t *testing.T) {
	url, dir := ownCloud(t)
	os.MkdirAll(filepath.Join(dir, "Archive"), 0o755)
	a := newApp(t)
	if _, err := a.UpdateSettings(ctx, alice, ownCloudSettings(url)); err != nil {
		t.Fatal(err)
	}
	// The form comes back from the server without the password; browsing
	// with the same URL and user still works.
	res, err := a.Browse(ctx, alice, BrowseInput{Kind: "owncloud", OwnCloudURL: url, OwnCloudUser: "alice"})
	if err != nil || len(res.Entries) == 0 {
		t.Errorf("got %+v, %v", res, err)
	}
	// Another user cannot borrow alice's stored password.
	if _, err := a.Browse(ctx, bob, BrowseInput{Kind: "owncloud", OwnCloudURL: url, OwnCloudUser: "alice"}); err == nil {
		t.Error("bob must not be able to use alice's stored ownCloud password")
	}
}

// --- changing folders ---

func TestChangingTheArchiveClearsTheOldCatalogAndKeepsOtherUsers(t *testing.T) {
	a := newApp(t)
	archive1, archive2 := t.TempDir(), t.TempDir()
	upload := t.TempDir()
	a.UpdateSettings(ctx, alice, localSettings(upload, archive1))
	a.UpdateSettings(ctx, bob, localSettings(t.TempDir(), t.TempDir()))
	a.DB.InsertCatalogEntry(alice, store.CatalogEntry{Path: "x.pdf", Dir: ".", Filename: "x.pdf", EmbeddingSource: "path"})
	a.DB.InsertCatalogEntry(bob, store.CatalogEntry{Path: "x.pdf", Dir: ".", Filename: "x.pdf", EmbeddingSource: "path"})

	// Saving the same folders again changes nothing.
	a.UpdateSettings(ctx, alice, localSettings(upload, archive1))
	if n, _ := a.DB.CatalogCount(alice); n != 1 {
		t.Errorf("an unchanged archive must keep its catalog, count = %d", n)
	}

	if _, err := a.UpdateSettings(ctx, alice, localSettings(upload, archive2)); err != nil {
		t.Fatal(err)
	}
	// (An empty new archive re-indexes to nothing.)
	if n, _ := a.DB.CatalogCount(alice); n != 0 {
		t.Errorf("the old archive's catalog must be cleared, count = %d", n)
	}
	if n, _ := a.DB.CatalogCount(bob); n != 1 {
		t.Errorf("bob's catalog must be untouched, count = %d", n)
	}
}

func TestReplacingTheUploadFolderDropsTheItemsOfTheOldOne(t *testing.T) {
	a := newApp(t)
	archive := t.TempDir()
	a.UpdateSettings(ctx, alice, localSettings(t.TempDir(), archive))
	waiting, _ := a.DB.InsertPending(alice, store.PendingItem{SourcePath: "waiting.pdf"})
	rejected, _ := a.DB.InsertPending(alice, store.PendingItem{SourcePath: "rejected.pdf"})
	a.DB.ResolvePending(alice, rejected, "rejected")
	bobItem, _ := a.DB.InsertPending(bob, store.PendingItem{SourcePath: "waiting.pdf"})

	if _, err := a.UpdateSettings(ctx, alice, localSettings(t.TempDir(), archive)); err != nil {
		t.Fatal(err)
	}
	for name, id := range map[string]int64{"waiting": waiting, "rejected": rejected} {
		if _, err := a.DB.PendingByID(alice, id); err == nil {
			t.Errorf("the %s item lived in the folder that is gone and its file can't be reached any more", name)
		}
	}
	if _, err := a.DB.PendingByID(bob, bobItem); err != nil {
		t.Error("bob's items must be untouched")
	}
}

func TestSavingTheSameFoldersChangesNothing(t *testing.T) {
	a := newApp(t)
	upload, archive := t.TempDir(), t.TempDir()
	a.UpdateSettings(ctx, alice, localSettings(upload, archive))
	id, _ := a.DB.InsertPending(alice, store.PendingItem{SourcePath: "waiting.pdf", SuggestedDir: "Finance"})
	a.DB.InsertCatalogEntry(alice, store.CatalogEntry{Path: "x.pdf", Dir: ".", Filename: "x.pdf", EmbeddingSource: "content"})

	if _, err := a.UpdateSettings(ctx, alice, localSettings(upload, archive)); err != nil {
		t.Fatal(err)
	}
	if it, err := a.DB.PendingByID(alice, id); err != nil || it.SourcePath != "waiting.pdf" || it.SuggestedDir != "Finance" {
		t.Errorf("the queue must be untouched: %+v, %v", it, err)
	}
	if n, _ := a.DB.CatalogCount(alice); n != 1 {
		t.Error("the catalog must be untouched")
	}
}

// --- watching ---

type event struct{ user, rel string }

func TestWatcherRestartsOnUploadFolderChange(t *testing.T) {
	a := newApp(t)
	calls := make(chan event, 10)
	a.SetHandler(func(ctx context.Context, user, rel string) { calls <- event{user, rel} })

	dirA, dirB := t.TempDir(), t.TempDir()
	if _, err := a.UpdateSettings(ctx, alice, localSettings(dirA, t.TempDir())); err != nil {
		t.Fatal(err)
	}
	a.Start([]string{alice})

	time.Sleep(200 * time.Millisecond) // let the watcher register with fsnotify
	os.WriteFile(filepath.Join(dirA, "a.pdf"), []byte("%PDF-1.4"), 0o644)

	select {
	case ev := <-calls:
		if ev != (event{alice, "a.pdf"}) {
			t.Errorf("got %+v", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the watcher to pick up a file in dirA")
	}

	// Switching the upload folder stops watching dirA and starts on dirB.
	if _, err := a.UpdateSettings(ctx, alice, localSettings(dirB, a.User(alice).Settings().Archives[0].Path)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	os.WriteFile(filepath.Join(dirA, "ignored.pdf"), []byte("%PDF-1.4"), 0o644)
	os.WriteFile(filepath.Join(dirB, "b.pdf"), []byte("%PDF-1.4"), 0o644)

	select {
	case ev := <-calls:
		if ev != (event{alice, "b.pdf"}) {
			t.Fatalf("expected the new folder's file, got %+v", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the watcher to pick up a file in dirB")
	}
	select {
	case ev := <-calls:
		t.Fatalf("unexpected extra event: %+v", ev)
	case <-time.After(time.Second):
	}
}

func TestEachUsersUploadFolderIsWatchedForThemOnly(t *testing.T) {
	a := newApp(t)
	calls := make(chan event, 10)
	a.SetHandler(func(ctx context.Context, user, rel string) { calls <- event{user, rel} })

	upA, upB := t.TempDir(), t.TempDir()
	a.UpdateSettings(ctx, alice, localSettings(upA, t.TempDir()))
	a.UpdateSettings(ctx, bob, localSettings(upB, t.TempDir()))
	a.Start([]string{alice, bob, "carol"}) // carol has no folders: nothing to start

	time.Sleep(200 * time.Millisecond)
	os.WriteFile(filepath.Join(upA, "for-alice.pdf"), []byte("%PDF-1.4"), 0o644)
	os.WriteFile(filepath.Join(upB, "for-bob.pdf"), []byte("%PDF-1.4"), 0o644)

	got := map[event]bool{}
	for i := 0; i < 2; i++ {
		select {
		case ev := <-calls:
			got[ev] = true
		case <-time.After(5 * time.Second):
			t.Fatalf("only got %v", got)
		}
	}
	if !got[event{alice, "for-alice.pdf"}] || !got[event{bob, "for-bob.pdf"}] {
		t.Errorf("events = %v", got)
	}
}

func TestWatcherSkipsRejectedFilesOnStartup(t *testing.T) {
	a := newApp(t)
	calls := make(chan event, 10)
	a.SetHandler(func(ctx context.Context, user, rel string) { calls <- event{user, rel} })

	upload := t.TempDir()
	os.WriteFile(filepath.Join(upload, "rejected.pdf"), []byte("%PDF-1.4"), 0o644)
	os.WriteFile(filepath.Join(upload, "new.pdf"), []byte("%PDF-1.4"), 0o644)
	a.UpdateSettings(ctx, alice, localSettings(upload, t.TempDir()))
	id, _ := a.DB.InsertPending(alice, store.PendingItem{SourcePath: "rejected.pdf"})
	a.DB.ResolvePending(alice, id, "rejected")
	// Bob rejected a file of the same name; that must not affect alice.
	bid, _ := a.DB.InsertPending(bob, store.PendingItem{SourcePath: "new.pdf"})
	a.DB.ResolvePending(bob, bid, "rejected")

	a.Start([]string{alice})
	select {
	case ev := <-calls:
		if ev.rel != "new.pdf" {
			t.Fatalf("got %+v, want only new.pdf", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("new.pdf was never picked up")
	}
	select {
	case ev := <-calls:
		t.Fatalf("the rejected file was brought back: %+v", ev)
	case <-time.After(time.Second):
	}
}

// A file docifier put there itself (added in the browser) is processed by
// whoever put it there; the watcher leaves it alone.
func TestWatcherLeavesClaimedFilesAlone(t *testing.T) {
	a := newApp(t)
	calls := make(chan event, 10)
	a.SetHandler(func(ctx context.Context, user, rel string) { calls <- event{user, rel} })
	upload := t.TempDir()
	a.UpdateSettings(ctx, alice, localSettings(upload, t.TempDir()))
	a.Start([]string{alice})
	time.Sleep(200 * time.Millisecond)

	a.User(alice).Claim("added.pdf")
	os.WriteFile(filepath.Join(upload, "added.pdf"), []byte("%PDF-1.4"), 0o644)
	os.WriteFile(filepath.Join(upload, "scanned.pdf"), []byte("%PDF-1.4"), 0o644)

	select {
	case ev := <-calls:
		if ev.rel != "scanned.pdf" {
			t.Fatalf("got %+v, want only scanned.pdf", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("scanned.pdf was never picked up")
	}
	select {
	case ev := <-calls:
		t.Fatalf("the claimed file was processed again: %+v", ev)
	case <-time.After(time.Second):
	}
}

func TestAClaimHoldsOnceAndNotForever(t *testing.T) {
	u := newApp(t).User(alice)
	u.Claim("a.pdf")
	if !u.takeClaim("a.pdf") || u.takeClaim("a.pdf") {
		t.Error("a claim holds exactly once")
	}
	u.Claim("b.pdf")
	u.Unclaim("b.pdf")
	if u.takeClaim("b.pdf") {
		t.Error("an undone claim must not hold")
	}
	u.Claim("c.pdf")
	u.claimed["c.pdf"] = time.Now().Add(-claimTTL - time.Second)
	if u.takeClaim("c.pdf") {
		t.Error("an old claim must not hold")
	}
}

func TestReprocessCallsTheHandlerWithTheUser(t *testing.T) {
	a := newApp(t)
	calls := make(chan event, 1)
	a.SetHandler(func(ctx context.Context, user, rel string) { calls <- event{user, rel} })
	a.Reprocess(ctx, bob, "scan.pdf")
	if ev := <-calls; ev != (event{bob, "scan.pdf"}) {
		t.Errorf("got %+v", ev)
	}
	// Without a handler it is a no-op rather than a crash.
	newApp(t).Reprocess(ctx, bob, "scan.pdf")
}

func TestAFolderThatCannotBeOpenedAtStartupIsReportedNotFatal(t *testing.T) {
	a := newApp(t)
	archive := t.TempDir()
	upload := filepath.Join(t.TempDir(), "upload")
	if _, err := a.UpdateSettings(ctx, alice, localSettings(upload, archive)); err != nil {
		t.Fatal(err)
	}
	os.RemoveAll(archive) // e.g. a drive that is not mounted at the moment

	a2, _ := New(a.DB, a.opts)
	u := a2.User(alice)
	if u.Configured() {
		t.Error("a missing folder means not usable")
	}
	if p := u.Problem(); !strings.Contains(p, "archive") {
		t.Errorf("problem = %q", p)
	}
	if u.Upload() == nil {
		t.Error("the upload folder is still fine")
	}
}

// A root given through a symlink (a mounted data folder, macOS's /var) must
// still accept folders under it, whichever way they are spelled.
func TestLocalRootReachedThroughASymlinkStillAcceptsItsFolders(t *testing.T) {
	real := tempRoot(t)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skip("symlinks unavailable")
	}
	a := newApp(t, func(o *Options) { o.LocalRoot = link })
	os.MkdirAll(filepath.Join(real, "archive"), 0o755)

	for name, in := range map[string]SettingsInput{
		"via the link": localSettings(filepath.Join(link, "up"), filepath.Join(link, "archive")),
		"via the real": localSettings(filepath.Join(real, "up2"), filepath.Join(real, "archive")),
	} {
		if _, err := a.UpdateSettings(ctx, alice, in); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// --- a root per user ---

func TestPerUserLocalRootKeepsUsersApart(t *testing.T) {
	base := tempRoot(t)
	a := newApp(t, func(o *Options) { o.LocalRoot = filepath.Join(base, "{user}") })

	// Each user's root appears when first needed.
	aliceRoot, err := a.LocalRootFor(alice)
	if err != nil || aliceRoot != filepath.Join(base, "alice") {
		t.Fatalf("alice's root = %q, %v", aliceRoot, err)
	}
	if _, err := os.Stat(aliceRoot); err != nil {
		t.Errorf("alice's root should have been created: %v", err)
	}

	os.MkdirAll(filepath.Join(aliceRoot, "archive"), 0o755)
	if _, err := a.UpdateSettings(ctx, alice, localSettings(filepath.Join(aliceRoot, "upload"), filepath.Join(aliceRoot, "archive"))); err != nil {
		t.Fatalf("alice's own folders: %v", err)
	}

	bobRoot, _ := a.LocalRootFor(bob)
	os.MkdirAll(filepath.Join(bobRoot, "archive"), 0o755)

	// Neither can use the other's folders...
	if _, err := a.UpdateSettings(ctx, bob, localSettings(filepath.Join(bobRoot, "upload"), filepath.Join(aliceRoot, "archive"))); err == nil || !strings.Contains(err.Error(), "inside") {
		t.Errorf("bob using alice's archive: %v", err)
	}
	if _, err := a.UpdateSettings(ctx, alice, localSettings(filepath.Join(aliceRoot, "upload"), filepath.Join(bobRoot, "archive"))); err == nil {
		t.Error("alice using bob's archive must be refused")
	}
	// ...nor see them.
	if _, err := a.Browse(ctx, bob, BrowseInput{Kind: "local", Path: aliceRoot}); err == nil {
		t.Error("bob must not be able to browse alice's root")
	}
	if _, err := a.Browse(ctx, bob, BrowseInput{Kind: "local", Path: base}); err == nil {
		t.Error("bob must not be able to browse above his own root")
	}
	res, err := a.Browse(ctx, bob, BrowseInput{Kind: "local"})
	if err != nil || res.Path != bobRoot {
		t.Errorf("bob starts in his own root: %+v, %v", res, err)
	}
	for _, e := range res.Entries {
		if e.Name == "alice" {
			t.Error("alice's folder is visible to bob")
		}
	}
}

func TestAFolderOutsideTheUsersRootIsReportedWhenTheRootIsAddedLater(t *testing.T) {
	a := newApp(t)
	archive, upload := t.TempDir(), t.TempDir()
	if _, err := a.UpdateSettings(ctx, alice, localSettings(upload, archive)); err != nil {
		t.Fatal(err)
	}

	// The administrator now restricts folders; alice's saved ones are outside.
	opts := a.opts
	opts.LocalRoot = tempRoot(t)
	restricted, err := New(a.DB, opts)
	if err != nil {
		t.Fatal(err)
	}
	u := restricted.User(alice)
	if u.Configured() || u.Upload() != nil || u.Archive() != nil {
		t.Error("folders outside the new root must not be used")
	}
	if p := u.Problem(); !strings.Contains(p, "inside") {
		t.Errorf("problem = %q", p)
	}
}

func TestUploadFolderMustNotBeTheArchiveOrInsideIt(t *testing.T) {
	a := newApp(t)
	archive := t.TempDir()
	os.MkdirAll(filepath.Join(archive, "inbox"), 0o755)

	for name, upload := range map[string]string{"same folder": archive, "inside the archive": filepath.Join(archive, "inbox"), "new folder inside": filepath.Join(archive, "new")} {
		if _, err := a.UpdateSettings(ctx, alice, localSettings(upload, archive)); err == nil || !strings.Contains(err.Error(), "must not be the archive") {
			t.Errorf("%s: got %v", name, err)
		}
	}
	// The archive inside the upload folder, or two siblings, is fine; so is a
	// folder whose name merely starts like the other's.
	upload := t.TempDir()
	os.MkdirAll(filepath.Join(upload, "archive"), 0o755)
	for name, in := range map[string]SettingsInput{
		"archive inside upload": localSettings(upload, filepath.Join(upload, "archive")),
		"siblings":              localSettings(t.TempDir(), t.TempDir()),
		"similar prefix":        localSettings(archive+"-scans", archive),
	} {
		if _, err := a.UpdateSettings(ctx, alice, in); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestOwnCloudUploadFolderMustNotBeInsideTheArchive(t *testing.T) {
	url, dir := ownCloud(t)
	os.MkdirAll(filepath.Join(dir, "Archive", "Scans"), 0o755)
	os.MkdirAll(filepath.Join(dir, "Archive2"), 0o755)
	a := newApp(t)
	in := ownCloudSettings(url)
	in.Uploads, in.Archives = []FolderInput{{Kind: "owncloud", Path: "Archive/Scans"}}, []FolderInput{{Kind: "owncloud", Path: "Archive"}}
	if _, err := a.UpdateSettings(ctx, alice, in); err == nil || !strings.Contains(err.Error(), "must not be the archive") {
		t.Errorf("got %v", err)
	}
	in.Uploads, in.Archives = []FolderInput{{Kind: "owncloud", Path: "Archive2/Scans"}}, []FolderInput{{Kind: "owncloud", Path: "Archive"}}
	if _, err := a.UpdateSettings(ctx, alice, in); err != nil {
		t.Errorf("a folder with a similar name is fine: %v", err)
	}
}

// --- several folders ---

func folders(kind string, paths ...string) []FolderInput {
	out := make([]FolderInput, len(paths))
	for i, p := range paths {
		out[i] = FolderInput{Kind: kind, Path: p}
	}
	return out
}

func named(f []FolderInput, names ...string) []FolderInput {
	for i, n := range names {
		f[i].Name = n
	}
	return f
}

func TestSeveralFoldersAreShownUnderTheirNames(t *testing.T) {
	a := newApp(t)
	base := t.TempDir()
	mk := func(parts ...string) string {
		p := filepath.Join(append([]string{base}, parts...)...)
		os.MkdirAll(p, 0o755)
		return p
	}
	famArchive, workArchive := mk("family", "archive"), mk("work", "archive")
	in := SettingsInput{
		Uploads:  folders("local", mk("scanner1"), mk("scanner2")),
		Archives: named(folders("local", famArchive, workArchive), "Family"),
	}
	st, err := a.UpdateSettings(ctx, alice, in)
	if err != nil {
		t.Fatal(err)
	}
	// Names are filled in: given ones kept, the others made up from the path
	// and kept distinct.
	if got := []string{st.Uploads[0].Name, st.Uploads[1].Name, st.Archives[0].Name, st.Archives[1].Name}; strings.Join(got, ",") != "scanner1,scanner2,Family,archive" {
		t.Errorf("names = %v", got)
	}

	u := a.User(alice)
	arch, ok := u.Archive().(*storage.Union)
	if !ok {
		t.Fatalf("two archive folders should be one union, got %T", u.Archive())
	}
	var names []string
	for _, m := range arch.Mounts() {
		names = append(names, m.Name)
	}
	if strings.Join(names, ",") != "Family,archive" {
		t.Errorf("archive mounts = %v", names)
	}
	if _, ok := u.Upload().(*storage.Union); !ok {
		t.Errorf("two upload folders should be one union, got %T", u.Upload())
	}

	// Saved in order, and survive a restart.
	a2, _ := New(a.DB, a.opts)
	if got := a2.User(alice).Settings(); len(got.Archives) != 2 || got.Archives[1].Name != "archive" || !a2.User(alice).Configured() {
		t.Errorf("after a restart: %+v", got)
	}
}

func TestOneFolderIsNotPrefixed(t *testing.T) {
	a := newApp(t)
	if _, err := a.UpdateSettings(ctx, alice, localSettings(t.TempDir(), t.TempDir())); err != nil {
		t.Fatal(err)
	}
	u := a.User(alice)
	if _, isUnion := u.Archive().(*storage.Union); isUnion {
		t.Error("a single archive is used as it is, without a prefix")
	}
	if _, isUnion := u.Upload().(*storage.Union); isUnion {
		t.Error("a single upload folder is used as it is, without a prefix")
	}
}

func TestFolderListsAreChecked(t *testing.T) {
	a := newApp(t)
	good := t.TempDir()
	parent := t.TempDir()
	nested := filepath.Join(parent, "inner")
	os.MkdirAll(nested, 0o755)
	other := t.TempDir()

	tooMany := make([]string, maxFolders+1)
	for i := range tooMany {
		tooMany[i] = t.TempDir()
	}
	for name, tc := range map[string]struct {
		in   SettingsInput
		want string
	}{
		"same upload folder twice":   {SettingsInput{Uploads: folders("local", good, good), Archives: folders("local", other)}, "same folder"},
		"same archive twice":         {SettingsInput{Uploads: folders("local", good), Archives: folders("local", other, other)}, "contain each other"},
		"archive inside archive":     {SettingsInput{Uploads: folders("local", good), Archives: folders("local", parent, nested)}, "contain each other"},
		"archive containing archive": {SettingsInput{Uploads: folders("local", good), Archives: folders("local", nested, parent)}, "contain each other"},
		"upload inside an archive":   {SettingsInput{Uploads: folders("local", good, nested), Archives: folders("local", other, parent)}, "must not be the archive"},
		"upload is an archive":       {SettingsInput{Uploads: folders("local", good, other), Archives: folders("local", other)}, "must not be the archive"},
		"two names the same":         {SettingsInput{Uploads: folders("local", good), Archives: named(folders("local", other, parent), "A", "a")}, "called"},
		"a name with a slash":        {SettingsInput{Uploads: folders("local", good), Archives: named(folders("local", other), "a/b")}, "usable folder name"},
		"too many":                   {SettingsInput{Uploads: folders("local", good), Archives: folders("local", tooMany...)}, "at most"},
		"one is missing":             {SettingsInput{Uploads: folders("local", good), Archives: folders("local", other, filepath.Join(other, "nope"))}, "does not exist"},
	} {
		if _, err := a.UpdateSettings(ctx, alice, tc.in); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want an error containing %q", name, err, tc.want)
		}
	}
	if a.User(alice).Configured() {
		t.Error("nothing of that should have been applied")
	}
	// Archives next to each other, and an archive inside an upload folder, are fine.
	if _, err := a.UpdateSettings(ctx, alice, SettingsInput{Uploads: folders("local", parent), Archives: folders("local", nested, other)}); err != nil {
		t.Errorf("an archive inside an upload folder is fine: %v", err)
	}
}

func TestAddingASecondArchiveKeepsTheIndexAndMovesPathsUnderTheName(t *testing.T) {
	a := newApp(t)
	upload, first, second := t.TempDir(), t.TempDir(), t.TempDir()
	a.UpdateSettings(ctx, alice, SettingsInput{Uploads: folders("local", upload), Archives: named(folders("local", first), "Family")})

	// What exists after some use with the one archive.
	a.DB.InsertCatalogEntry(alice, store.CatalogEntry{Path: "Finance/a.pdf", Dir: "Finance", Filename: "a.pdf", Embedding: []byte{1, 2, 3}, EmbeddingSource: "content", ContentText: "kept text"})
	a.DB.InsertCorrection(alice, "t", "invoice", "", "", "Finance", "a.pdf", []byte{1})
	waiting, _ := a.DB.InsertPending(alice, store.PendingItem{SourcePath: "scan.pdf", SuggestedDir: "Finance"})
	done, _ := a.DB.InsertPending(alice, store.PendingItem{SourcePath: "done.pdf"})
	a.DB.MarkAccepted(alice, done, "Finance/a.pdf", 0)

	if _, err := a.UpdateSettings(ctx, alice, SettingsInput{Uploads: folders("local", upload), Archives: named(folders("local", first, second), "Family", "Work")}); err != nil {
		t.Fatal(err)
	}

	// The index was not thrown away: the same entry, with its embedding, under the folder's name.
	cat, _ := a.DB.AllCatalogEntries(alice)
	if len(cat) != 1 || cat[0].Path != "Family/Finance/a.pdf" || cat[0].Dir != "Family/Finance" || string(cat[0].Embedding) != "\x01\x02\x03" || cat[0].ContentText != "kept text" {
		t.Errorf("catalog = %+v", cat)
	}
	if c, _ := a.DB.AllCorrections(alice); len(c) != 1 || c[0].FinalDir != "Family/Finance" {
		t.Errorf("corrections = %+v", c)
	}
	if it, _ := a.DB.PendingByID(alice, waiting); it.SuggestedDir != "Family/Finance" || it.SourcePath != "scan.pdf" {
		t.Errorf("the waiting item = %+v", it)
	}
	if it, _ := a.DB.PendingByID(alice, done); it.AcceptedPath != "Family/Finance/a.pdf" {
		t.Errorf("an accepted file can still be undone: %+v", it)
	}

	// And back to one folder: the name goes again.
	if _, err := a.UpdateSettings(ctx, alice, SettingsInput{Uploads: folders("local", upload), Archives: named(folders("local", first), "Family")}); err != nil {
		t.Fatal(err)
	}
	cat, _ = a.DB.AllCatalogEntries(alice)
	if len(cat) != 1 || cat[0].Path != "Finance/a.pdf" || cat[0].Dir != "Finance" {
		t.Errorf("catalog after removing the second archive = %+v", cat)
	}

	// Removing the first instead drops what lived there.
	a.UpdateSettings(ctx, alice, SettingsInput{Uploads: folders("local", upload), Archives: named(folders("local", first, second), "Family", "Work")})
	a.DB.InsertCatalogEntry(alice, store.CatalogEntry{Path: "Work/Post/b.pdf", Dir: "Work/Post", Filename: "b.pdf", EmbeddingSource: "path"})
	if _, err := a.UpdateSettings(ctx, alice, SettingsInput{Uploads: folders("local", upload), Archives: named(folders("local", second), "Work")}); err != nil {
		t.Fatal(err)
	}
	cat, _ = a.DB.AllCatalogEntries(alice)
	if len(cat) != 1 || cat[0].Path != "Post/b.pdf" {
		t.Errorf("catalog after removing the first archive = %+v", cat)
	}
	if it, _ := a.DB.PendingByID(alice, done); it.AcceptedPath != "" {
		t.Errorf("a file filed in the removed archive can no longer be undone: %+v", it)
	}
}

func TestRenamingAFolderKeepsEverythingUnderTheNewName(t *testing.T) {
	a := newApp(t)
	upload, first, second := t.TempDir(), t.TempDir(), t.TempDir()
	a.UpdateSettings(ctx, alice, SettingsInput{Uploads: folders("local", upload), Archives: named(folders("local", first, second), "Family", "Work")})
	a.DB.InsertCatalogEntry(alice, store.CatalogEntry{Path: "Family/Finance/a.pdf", Dir: "Family/Finance", Filename: "a.pdf", Embedding: []byte{9}, EmbeddingSource: "content"})

	if _, err := a.UpdateSettings(ctx, alice, SettingsInput{Uploads: folders("local", upload), Archives: named(folders("local", first, second), "Home", "Work")}); err != nil {
		t.Fatal(err)
	}
	cat, _ := a.DB.AllCatalogEntries(alice)
	if len(cat) != 1 || cat[0].Path != "Home/Finance/a.pdf" || cat[0].EmbeddingSource != "content" {
		t.Errorf("catalog = %+v", cat)
	}
}

func TestAddingASecondUploadFolderKeepsTheQueueAndWatchesBoth(t *testing.T) {
	a := newApp(t)
	calls := make(chan event, 10)
	a.SetHandler(func(ctx context.Context, user, rel string) { calls <- event{user, rel} })

	up1, up2, archive := t.TempDir(), t.TempDir(), t.TempDir()
	a.UpdateSettings(ctx, alice, SettingsInput{Uploads: named(folders("local", up1), "Desk"), Archives: folders("local", archive)})
	os.WriteFile(filepath.Join(up1, "waiting.pdf"), []byte("%PDF-1.4"), 0o644)
	id, _ := a.DB.InsertPending(alice, store.PendingItem{SourcePath: "waiting.pdf"})
	a.Start([]string{alice})
	select {
	case <-calls: // nothing was waiting in the database yet for this one? it has a row, so it must be skipped
		t.Fatal("a file that already has a suggestion must not be processed again at start")
	case <-time.After(700 * time.Millisecond):
	}

	if _, err := a.UpdateSettings(ctx, alice, SettingsInput{Uploads: named(folders("local", up1, up2), "Desk", "Hall"), Archives: folders("local", archive)}); err != nil {
		t.Fatal(err)
	}
	if it, err := a.DB.PendingByID(alice, id); err != nil || it.SourcePath != "Desk/waiting.pdf" || it.Status != "pending" {
		t.Errorf("the waiting item = %+v, %v", it, err)
	}

	time.Sleep(200 * time.Millisecond)
	os.WriteFile(filepath.Join(up2, "new.pdf"), []byte("%PDF-1.4"), 0o644)
	select {
	case ev := <-calls:
		if ev != (event{alice, "Hall/new.pdf"}) {
			t.Fatalf("got %+v, want the new file under its folder's name", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a file in the second upload folder was not picked up")
	}
	// Restarting the watcher didn't send the file that is waiting through the models again.
	select {
	case ev := <-calls:
		t.Fatalf("unexpected: %+v", ev)
	case <-time.After(700 * time.Millisecond):
	}
}

func TestAFolderThatCannotBeOpenedLeavesTheOthersUsable(t *testing.T) {
	a := newApp(t)
	upload, good, away := t.TempDir(), t.TempDir(), t.TempDir()
	if _, err := a.UpdateSettings(ctx, alice, SettingsInput{Uploads: folders("local", upload), Archives: named(folders("local", good, away), "Home", "Drive")}); err != nil {
		t.Fatal(err)
	}
	os.RemoveAll(away) // an external drive that is not there at the moment

	a2, _ := New(a.DB, a.opts)
	u := a2.User(alice)
	if !u.Configured() {
		t.Error("one archive being away must not stop the rest")
	}
	if p := u.Problem(); !strings.Contains(p, "archive \"Drive\"") {
		t.Errorf("problem = %q", p)
	}
	arch, ok := u.Archive().(*storage.Union)
	if !ok || len(arch.Mounts()) != 1 || arch.Mounts()[0].Name != "Home" {
		t.Errorf("the archive that is there is still prefixed by its name: %T", u.Archive())
	}
}

func TestOwnCloudAndServerFoldersCanBeMixedInOneList(t *testing.T) {
	url, dir := ownCloud(t)
	os.MkdirAll(filepath.Join(dir, "Archive"), 0o755)
	a := newApp(t)
	local := t.TempDir()
	st, err := a.UpdateSettings(ctx, alice, SettingsInput{
		Uploads:     []FolderInput{{Kind: "local", Path: t.TempDir()}, {Kind: "owncloud", Path: "Scans"}},
		Archives:    []FolderInput{{Kind: "local", Path: local, Name: "Home"}, {Kind: "owncloud", Path: "Archive", Name: "Cloud"}},
		OwnCloudURL: url, OwnCloudUser: "alice", OwnCloudPassword: "app-pw",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !st.UsesOwnCloud() {
		t.Error("UsesOwnCloud")
	}
	arch := a.User(alice).Archive()
	if err := arch.MkdirAll(ctx, "Cloud/Post"); err != nil {
		t.Fatal(err)
	}
	if err := arch.Write(ctx, "Cloud/Post/x.pdf", strings.NewReader("x")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "Archive/Post/x.pdf")); err != nil {
		t.Errorf("written into the ownCloud folder: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "Scans")); err != nil {
		t.Errorf("the ownCloud upload folder is created: %v", err)
	}
}

// --- folders are optional ---

func TestSavingWithoutAnyFoldersIsAllowedButNothingIsProcessed(t *testing.T) {
	a := newApp(t)
	st, err := a.UpdateSettings(ctx, alice, SettingsInput{})
	if err != nil {
		t.Fatalf("saving with no folders must work: %v", err)
	}
	if st.Configured() || a.User(alice).Configured() || a.User(alice).Upload() != nil || a.User(alice).Archive() != nil {
		t.Error("with no folders there is nothing to use")
	}
	if w := SetupWarning(st); !strings.Contains(w, "nothing will be processed") {
		t.Errorf("warning = %q", w)
	}
}

func TestSetupWarningSaysWhatIsMissing(t *testing.T) {
	f := []store.Folder{{Kind: "local", Path: "/x"}}
	for name, tc := range map[string]struct {
		s    store.UserSettings
		want string
	}{
		"nothing":      {store.UserSettings{}, "No archive and no inbox folder"},
		"only uploads": {store.UserSettings{Uploads: f}, "No archive is"},
		"only archive": {store.UserSettings{Archives: f}, "No inbox folder"},
		"both":         {store.UserSettings{Uploads: f, Archives: f}, ""},
	} {
		got := SetupWarning(tc.s)
		if tc.want == "" && got != "" || tc.want != "" && (!strings.Contains(got, tc.want) || !strings.Contains(got, "nothing will be processed")) {
			t.Errorf("%s: %q", name, got)
		}
	}
}

func TestTheOwnCloudConnectionCanBeSavedBeforeAnyFolder(t *testing.T) {
	url, dir := ownCloud(t)
	os.MkdirAll(filepath.Join(dir, "Archive"), 0o755)
	a := newApp(t)

	// A wrong password is caught right away, even without folders.
	wrong := SettingsInput{OwnCloudURL: url, OwnCloudUser: "alice", OwnCloudPassword: "nope"}
	if _, err := a.UpdateSettings(ctx, alice, wrong); err == nil || !strings.Contains(err.Error(), "app password") {
		t.Errorf("wrong password: %v", err)
	}
	if saved, _ := a.DB.GetUserSettings(alice); saved.OwnCloudURL != "" {
		t.Error("a connection that does not work must not be saved")
	}
	if _, err := a.UpdateSettings(ctx, alice, SettingsInput{OwnCloudURL: url, OwnCloudUser: "alice"}); err == nil {
		t.Error("a first save needs the password")
	}

	st, err := a.UpdateSettings(ctx, alice, SettingsInput{OwnCloudURL: url, OwnCloudUser: "alice", OwnCloudPassword: "app-pw"})
	if err != nil {
		t.Fatalf("the connection alone: %v", err)
	}
	if st.Configured() || len(st.Uploads) != 0 || len(st.Archives) != 0 {
		t.Errorf("no folders yet: %+v", st)
	}
	saved, _ := a.DB.GetUserSettings(alice)
	if saved.OwnCloudURL != url || saved.OwnCloudUser != "alice" || saved.OwnCloudPasswordEnc == "" || strings.Contains(saved.OwnCloudPasswordEnc, "app-pw") {
		t.Errorf("the connection is saved, encrypted: %+v", saved)
	}
	if _, err := os.Stat(filepath.Join(dir, "Scans")); !os.IsNotExist(err) {
		t.Error("no folder was asked for, so none is created")
	}

	// Folders can be added later without entering the password again.
	later := SettingsInput{
		Uploads:     []FolderInput{{Kind: "owncloud", Path: "Scans"}},
		Archives:    []FolderInput{{Kind: "owncloud", Path: "Archive"}},
		OwnCloudURL: url, OwnCloudUser: "alice",
	}
	st, err = a.UpdateSettings(ctx, alice, later)
	if err != nil || !st.Configured() || !a.User(alice).Configured() {
		t.Fatalf("adding the folders: %+v, %v", st, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "Scans")); err != nil {
		t.Errorf("the upload folder is created now: %v", err)
	}
}

func TestNothingIsWatchedUntilBothKindsOfFolderExist(t *testing.T) {
	a := newApp(t)
	calls := make(chan event, 10)
	a.SetHandler(func(ctx context.Context, user, rel string) { calls <- event{user, rel} })
	upload, archive := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(upload, "a.pdf"), []byte("%PDF-1.4"), 0o644)

	// Upload folder only.
	if _, err := a.UpdateSettings(ctx, alice, SettingsInput{Uploads: folders("local", upload)}); err != nil {
		t.Fatal(err)
	}
	a.Start([]string{alice})
	select {
	case ev := <-calls:
		t.Fatalf("a scan was processed without an archive: %+v", ev)
	case <-time.After(700 * time.Millisecond):
	}

	// The archive makes it complete: the scan waiting there is picked up.
	if _, err := a.UpdateSettings(ctx, alice, SettingsInput{Uploads: folders("local", upload), Archives: folders("local", archive)}); err != nil {
		t.Fatal(err)
	}
	select {
	case ev := <-calls:
		if ev != (event{alice, "a.pdf"}) {
			t.Errorf("got %+v", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the scan was not picked up once both kinds of folder existed")
	}

	// Taking the archive away stops it again.
	if _, err := a.UpdateSettings(ctx, alice, SettingsInput{Uploads: folders("local", upload)}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	os.WriteFile(filepath.Join(upload, "b.pdf"), []byte("%PDF-1.4"), 0o644)
	select {
	case ev := <-calls:
		t.Fatalf("processed %+v after the archive was removed", ev)
	case <-time.After(700 * time.Millisecond):
	}
}

func TestAnArchiveAloneIsStillIndexed(t *testing.T) {
	a := newApp(t)
	archive := t.TempDir()
	if _, err := a.UpdateSettings(ctx, alice, SettingsInput{Archives: folders("local", archive)}); err != nil {
		t.Fatal(err)
	}
	u := a.User(alice)
	for i := 0; i < 300 && !u.Tracker.Snapshot().HasRunOnce; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if !u.Tracker.Snapshot().HasRunOnce {
		t.Error("an archive is indexed even before there is an upload folder")
	}
	if u.Archive() == nil || u.Configured() {
		t.Error("the archive is there, but the user is not fully set up")
	}
}

func TestRemovingEveryFolderDropsTheirItemsAndCanBeUndoneByAddingThemBack(t *testing.T) {
	a := newApp(t)
	upload, archive := t.TempDir(), t.TempDir()
	a.UpdateSettings(ctx, alice, localSettings(upload, archive))
	id, _ := a.DB.InsertPending(alice, store.PendingItem{SourcePath: "waiting.pdf"})

	if _, err := a.UpdateSettings(ctx, alice, SettingsInput{}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.DB.PendingByID(alice, id); err == nil {
		t.Error("the item belonged to a folder that is gone")
	}
	// Starting over works as for a new user.
	if _, err := a.UpdateSettings(ctx, alice, localSettings(upload, archive)); err != nil || !a.User(alice).Configured() {
		t.Errorf("adding folders again: %v", err)
	}
}

// The top of an ownCloud account is written "/" (an empty folder row means "no folder yet").
func TestTheTopOfAnOwnCloudAccountCanBeAFolder(t *testing.T) {
	url, dir := ownCloud(t)
	os.MkdirAll(filepath.Join(dir, "Docs"), 0o755)
	a := newApp(t)
	st, err := a.UpdateSettings(ctx, alice, SettingsInput{
		Uploads:     []FolderInput{{Kind: "owncloud", Path: "Scans"}},
		Archives:    []FolderInput{{Kind: "owncloud", Path: "/"}},
		OwnCloudURL: url, OwnCloudUser: "alice", OwnCloudPassword: "app-pw",
	})
	if err == nil || !strings.Contains(err.Error(), "must not be the archive") {
		t.Fatalf("an upload folder inside the archive that is the whole account: %v (%+v)", err, st)
	}
	if _, err := a.UpdateSettings(ctx, alice, SettingsInput{
		Uploads:     []FolderInput{{Kind: "local", Path: t.TempDir()}},
		Archives:    []FolderInput{{Kind: "owncloud", Path: "/"}},
		OwnCloudURL: url, OwnCloudUser: "alice", OwnCloudPassword: "app-pw",
	}); err != nil {
		t.Fatalf("the whole account as the archive: %v", err)
	}
	if entries, err := a.User(alice).Archive().List(ctx, ""); err != nil || len(entries) == 0 {
		t.Errorf("listing the account: %v, %v", entries, err)
	}
}

// A blank row is "no folder yet" — for ownCloud as much as for the server.
func TestBlankFolderRowsAreSkippedNotTreatedAsFolders(t *testing.T) {
	url, dir := ownCloud(t)
	os.MkdirAll(filepath.Join(dir, "Archive"), 0o755)
	a := newApp(t)
	blank := []FolderInput{{Kind: "owncloud", Path: ""}, {Kind: "owncloud", Path: "  "}}

	// Both kinds blank in ownCloud mode: the connection is saved, no folder is.
	st, err := a.UpdateSettings(ctx, alice, SettingsInput{Uploads: blank, Archives: blank, OwnCloudURL: url, OwnCloudUser: "alice", OwnCloudPassword: "app-pw"})
	if err != nil {
		t.Fatalf("blank rows must not be an error (they used to look like the top of the account, twice): %v", err)
	}
	if len(st.Uploads) != 0 || len(st.Archives) != 0 || st.OwnCloudURL != url {
		t.Errorf("settings = %+v", st)
	}
	if _, err := os.Stat(filepath.Join(dir, "Scans")); !os.IsNotExist(err) {
		t.Error("nothing should be created")
	}

	// Blank rows next to real ones are ignored, and don't count towards the names.
	st, err = a.UpdateSettings(ctx, alice, SettingsInput{
		Uploads:     []FolderInput{{Kind: "owncloud", Path: ""}, {Kind: "owncloud", Path: "Scans"}},
		Archives:    []FolderInput{{Kind: "owncloud", Path: "Archive"}, {Kind: "owncloud", Path: ""}},
		OwnCloudURL: url, OwnCloudUser: "alice",
	})
	if err != nil || len(st.Uploads) != 1 || st.Uploads[0].Path != "Scans" || len(st.Archives) != 1 {
		t.Fatalf("got %+v, %v", st, err)
	}
	if _, isUnion := a.User(alice).Upload().(*storage.Union); isUnion {
		t.Error("one real folder is used as it is, without a prefix")
	}

	// The same for the server.
	st, err = a.UpdateSettings(ctx, alice, SettingsInput{Uploads: []FolderInput{{Kind: "local", Path: ""}}, Archives: []FolderInput{{Kind: "local", Path: ""}}})
	if err != nil || st.Configured() {
		t.Errorf("blank local rows: %+v, %v", st, err)
	}
}

func TestOverlapMessagesNameTheFoldersOnce(t *testing.T) {
	url, dir := ownCloud(t)
	os.MkdirAll(filepath.Join(dir, "Archive"), 0o755)
	a := newApp(t)
	_, err := a.UpdateSettings(ctx, alice, SettingsInput{
		Uploads:     []FolderInput{{Kind: "owncloud", Path: "Archive/Inbox"}},
		Archives:    []FolderInput{{Kind: "owncloud", Path: "Archive"}},
		OwnCloudURL: url, OwnCloudUser: "alice", OwnCloudPassword: "app-pw",
	})
	if err == nil {
		t.Fatal("expected an error")
	}
	if strings.Contains(err.Error(), "folder folder") {
		t.Errorf("the message repeats the word folder: %v", err)
	}
	if !strings.Contains(err.Error(), `"Inbox"`) || !strings.Contains(err.Error(), `"Archive"`) {
		t.Errorf("the message should name both folders: %v", err)
	}
}

func TestAStoppedIndexingStaysStoppedAcrossRestarts(t *testing.T) {
	var once sync.Once
	first, release := make(chan struct{}), make(chan struct{})
	embed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() { close(first) })
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		w.Write([]byte(`{"embedding":[0.1,0.2,0.3]}`))
	}))
	t.Cleanup(embed.Close)
	t.Cleanup(func() { close(release) })

	db := openTestDB(t)
	box, _ := secret.FromPassphrase("test")
	opts := Options{Models: Models{OllamaHost: embed.URL, OCRHost: "http://127.0.0.1:1", VisionModel: "v", EmbedModel: "e"}, Box: box}
	a, err := New(db, opts)
	if err != nil {
		t.Fatal(err)
	}
	archive := t.TempDir()
	for _, n := range []string{"a.pdf", "b.pdf"} {
		os.WriteFile(filepath.Join(archive, n), []byte(n), 0o644)
	}
	if _, err := a.UpdateSettings(ctx, alice, localSettings(t.TempDir(), archive)); err != nil {
		t.Fatal(err)
	}
	u := a.User(alice)
	select {
	case <-first: // saving the archive started indexing it
	case <-time.After(5 * time.Second):
		t.Fatal("indexing did not start")
	}
	if err := u.StopIndexing(); err != nil {
		t.Fatal(err)
	}
	if st, _ := db.IndexStopped(alice); !st.Stopped || st.Full {
		t.Fatalf("the stop was not remembered: %+v", st)
	}

	// After a restart, the archive is only listed, not indexed.
	a2, err := New(db, opts)
	if err != nil {
		t.Fatal(err)
	}
	a2.Start([]string{alice})
	u2 := a2.User(alice)
	waitUntil(t, "the archive to be listed", func() bool {
		s := u2.Tracker.Snapshot()
		return !s.Scanning && !s.ScannedAt.IsZero()
	})
	if s := u2.Tracker.Snapshot(); s.Running || s.HasRunOnce {
		t.Errorf("indexing restarted on its own: %+v", s)
	}

	// Starting it again is the user's call, and forgets the stop.
	if !u2.SyncArchive() {
		t.Error("starting indexing again failed")
	}
	if st, _ := db.IndexStopped(alice); st.Stopped {
		t.Error("the stop is still remembered after starting again")
	}
	u2.Tracker.Stop()
}

func TestAPausedIndexingStaysPausedAcrossRestarts(t *testing.T) {
	var once sync.Once
	var requests atomic.Int32
	first, release := make(chan struct{}), make(chan struct{})
	embed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		once.Do(func() { close(first) })
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		w.Write([]byte(`{"embedding":[0.1,0.2,0.3]}`))
	}))
	t.Cleanup(embed.Close)
	var closeRelease sync.Once
	releaseAll := func() { closeRelease.Do(func() { close(release) }) }
	t.Cleanup(releaseAll)

	db := openTestDB(t)
	box, _ := secret.FromPassphrase("test")
	opts := Options{Models: Models{OllamaHost: embed.URL, OCRHost: "http://127.0.0.1:1", VisionModel: "v", EmbedModel: "e"}, Box: box}
	a, err := New(db, opts)
	if err != nil {
		t.Fatal(err)
	}
	archive := t.TempDir()
	for _, n := range []string{"a.pdf", "b.pdf", "c.pdf"} {
		os.WriteFile(filepath.Join(archive, n), []byte(n), 0o644)
	}
	if _, err := a.UpdateSettings(ctx, alice, localSettings(t.TempDir(), archive)); err != nil {
		t.Fatal(err)
	}
	u := a.User(alice)
	select {
	case <-first:
	case <-time.After(5 * time.Second):
		t.Fatal("indexing did not start")
	}
	if err := u.PauseIndexing(); err != nil {
		t.Fatal(err)
	}
	if st, _ := db.IndexStopped(alice); !st.Paused || st.Stopped || st.Full {
		t.Fatalf("the pause was not remembered: %+v", st)
	}
	u.Tracker.Stop() // the container goes down

	// After a restart, the run is there again, but paused.
	a2, err := New(db, opts)
	if err != nil {
		t.Fatal(err)
	}
	a2.Start([]string{alice})
	u2 := a2.User(alice)
	waitUntil(t, "the paused run to hold", func() bool {
		s := u2.Tracker.Snapshot()
		return s.Running && s.Paused && !s.Pausing
	})
	before := requests.Load()
	time.Sleep(50 * time.Millisecond)
	if n := requests.Load(); n != before {
		t.Errorf("a paused run read documents after the restart (%d requests, was %d)", n, before)
	}

	// Resuming it forgets the pause, and the run goes through.
	releaseAll()
	if err := u2.ResumeIndexing(); err != nil {
		t.Fatal(err)
	}
	if st, _ := db.IndexStopped(alice); st.Paused || st.Stopped {
		t.Errorf("the pause is still remembered after resuming: %+v", st)
	}
	waitUntil(t, "the run to finish", func() bool { return !u2.Tracker.Snapshot().Running })
	if s := u2.Tracker.Snapshot(); s.LastStop || s.LastErr != "" {
		t.Errorf("after resume: %+v", s)
	}
}

func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for i := 0; i < 500; i++ {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestTheDatabaseFolderCannotBeChosen(t *testing.T) {
	base := t.TempDir()
	dataDir := filepath.Join(base, "db")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	a := newApp(t, func(o *Options) { o.DataDir = dataDir })
	upload := t.TempDir()
	for _, archive := range []string{dataDir, base, filepath.Join(dataDir, "sub")} {
		os.MkdirAll(archive, 0o755)
		_, err := a.UpdateSettings(context.Background(), "alice", localSettings(upload, archive))
		if err == nil || !strings.Contains(err.Error(), "database folder") {
			t.Errorf("archive %s: err = %v, want refusal", archive, err)
		}
	}
	if _, err := a.UpdateSettings(context.Background(), "alice", localSettings(upload, t.TempDir())); err != nil {
		t.Errorf("an unrelated folder: %v", err)
	}
}
