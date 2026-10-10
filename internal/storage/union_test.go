package storage

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// twoFolders is a union of a folder on this machine ("Family") and a folder in
// an ownCloud ("Cloud"), each with a file in a subfolder.
func twoFolders(t *testing.T) (u *Union, localDir, davDir string) {
	t.Helper()
	localDir = t.TempDir()
	local, err := NewLocal(localDir)
	if err != nil {
		t.Fatal(err)
	}
	base, davDir := davServer(t)
	cloud := davFS(t, base, "")

	local.MkdirAll(ctx, "Finance")
	local.Write(ctx, "Finance/a.pdf", strings.NewReader("local A"))
	cloud.MkdirAll(ctx, "Post")
	cloud.Write(ctx, "Post/b.pdf", strings.NewReader("cloud B"))

	u, err = NewUnion([]Mount{{"Family", local}, {"Cloud", cloud}})
	if err != nil {
		t.Fatal(err)
	}
	return u, localDir, davDir
}

func TestUnionShowsEachFolderUnderItsName(t *testing.T) {
	u, _, _ := twoFolders(t)

	top, err := u.List(ctx, "")
	if err != nil || len(top) != 2 || top[0].Name != "Family" || !top[0].IsDir || top[1].Name != "Cloud" || !top[1].IsDir {
		t.Fatalf("top level = %+v, %v", top, err)
	}
	inFamily, err := u.List(ctx, "Family")
	if err != nil || len(inFamily) != 1 || inFamily[0].Name != "Finance" {
		t.Errorf("Family = %+v, %v", inFamily, err)
	}
	inCloud, err := u.List(ctx, "Cloud/Post")
	if err != nil || len(inCloud) != 1 || inCloud[0].Name != "b.pdf" {
		t.Errorf("Cloud/Post = %+v, %v", inCloud, err)
	}

	for rel, want := range map[string]string{"Family/Finance/a.pdf": "local A", "Cloud/Post/b.pdf": "cloud B"} {
		r, err := u.Open(ctx, rel)
		if err != nil {
			t.Fatalf("open %s: %v", rel, err)
		}
		if b, _ := io.ReadAll(r); string(b) != want {
			t.Errorf("%s = %q, want %q", rel, b, want)
		}
		r.Close()
	}

	if e, err := u.Stat(ctx, ""); err != nil || !e.IsDir {
		t.Errorf("stat of the top level: %+v, %v", e, err)
	}
	if e, err := u.Stat(ctx, "Cloud"); err != nil || !e.IsDir || e.Name != "Cloud" {
		t.Errorf("stat of a folder: %+v, %v", e, err)
	}
	if e, err := u.Stat(ctx, "Family/Finance/a.pdf"); err != nil || e.Size != 7 {
		t.Errorf("stat of a file: %+v, %v", e, err)
	}
	if _, err := u.Stat(ctx, "Elsewhere/x.pdf"); !errors.Is(err, ErrNotExist) {
		t.Errorf("a path in no folder doesn't exist: %v", err)
	}
	if _, err := u.List(ctx, "Elsewhere"); !errors.Is(err, ErrNotExist) {
		t.Errorf("listing a path in no folder: %v", err)
	}
}

func TestUnionWalkCoversAllFoldersWithPrefixedPaths(t *testing.T) {
	u, _, _ := twoFolders(t)
	var got []string
	if err := Walk(ctx, u, "", func(rel string, e Entry) error { got = append(got, rel); return nil }); err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != "Cloud/Post/b.pdf,Family/Finance/a.pdf" {
		t.Errorf("walk = %v", got)
	}
}

func TestUnionWritesNeedAFolder(t *testing.T) {
	u, localDir, davDir := twoFolders(t)

	if err := u.MkdirAll(ctx, "Family/New/Sub"); err != nil {
		t.Fatal(err)
	}
	if err := u.Write(ctx, "Family/New/Sub/x.pdf", strings.NewReader("x")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(localDir, "New/Sub/x.pdf")); err != nil {
		t.Errorf("written into the local folder: %v", err)
	}
	if err := u.MkdirAll(ctx, "Cloud/Docs"); err != nil {
		t.Fatal(err)
	}
	if err := u.Write(ctx, "Cloud/Docs/y.pdf", strings.NewReader("y")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(davDir, "Docs/y.pdf")); err != nil {
		t.Errorf("written into the ownCloud folder: %v", err)
	}
	if err := u.MkdirAll(ctx, ""); err != nil {
		t.Errorf("the top level exists already: %v", err)
	}

	var noMount *NoMountError
	for name, err := range map[string]error{
		"write at the top":    u.Write(ctx, "x.pdf", strings.NewReader("x")),
		"write in no folder":  u.Write(ctx, "Nope/x.pdf", strings.NewReader("x")),
		"mkdir in no folder":  u.MkdirAll(ctx, "Nope/sub"),
		"remove at the top":   u.Remove(ctx, "x.pdf"),
		"rename in no folder": u.Rename(ctx, "Nope/a", "Nope/b"),
	} {
		if !errors.As(err, &noMount) {
			t.Errorf("%s: got %v, want a NoMountError", name, err)
		}
	}
	if !strings.Contains(noMount.Error(), "Family") || !strings.Contains(noMount.Error(), "Cloud") {
		t.Errorf("the error should name the folders: %v", noMount)
	}
	if err := u.Write(ctx, "Family", strings.NewReader("x")); err == nil {
		t.Error("a folder itself cannot be written as a file")
	}
	if err := u.Remove(ctx, "Family"); err == nil {
		t.Error("a folder itself cannot be removed")
	}
}

func TestUnionCannotBeEscapedThroughDotDot(t *testing.T) {
	u, _, _ := twoFolders(t)
	for _, bad := range []string{"../x", "Family/../../x", "Family/../Cloud/Post/b.pdf/../../../.."} {
		if _, err := u.Stat(ctx, bad); err == nil || errors.Is(err, ErrNotExist) && strings.Contains(bad, "../../") && false {
			t.Errorf("Stat(%q) = %v, want an error", bad, err)
		}
	}
	// Staying inside is fine, and means what it says.
	if e, err := u.Stat(ctx, "Family/Finance/../Finance/a.pdf"); err != nil || e.Size != 7 {
		t.Errorf("a harmless .. : %+v, %v", e, err)
	}
}

func TestUnionRenameStaysInsideOneFolder(t *testing.T) {
	u, localDir, _ := twoFolders(t)
	u.MkdirAll(ctx, "Family/Moved")
	if err := u.Rename(ctx, "Family/Finance/a.pdf", "Family/Moved/a.pdf"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(localDir, "Moved/a.pdf")); err != nil {
		t.Error(err)
	}
	if err := u.Rename(ctx, "Family/Moved/a.pdf", "Cloud/a.pdf"); err == nil {
		t.Error("a rename across folders must be refused (Transfer copies instead)")
	}
}

func TestResolveFindsTheFolderThatHoldsAPath(t *testing.T) {
	u, localDir, _ := twoFolders(t)
	leaf, rest := Resolve(u, "Family/Finance/a.pdf")
	if leaf.Kind() != KindLocal || rest != "Finance/a.pdf" {
		t.Errorf("got %s %q", leaf.Kind(), rest)
	}
	leaf, rest = Resolve(u, "Cloud/Post")
	if leaf.Kind() != KindOwnCloud || rest != "Post" {
		t.Errorf("got %s %q", leaf.Kind(), rest)
	}
	if leaf, rest := Resolve(u, ""); leaf != FS(u) || rest != "" {
		t.Errorf("the top level resolves to itself: %v %q", leaf, rest)
	}
	if leaf, rest := Resolve(u, "Nope/x"); leaf != FS(u) || rest != "Nope/x" {
		t.Errorf("a path in no folder resolves to itself: %v %q", leaf, rest)
	}
	plain, _ := NewLocal(localDir)
	if leaf, rest := Resolve(plain, "a/b"); leaf != FS(plain) || rest != "a/b" {
		t.Errorf("an ordinary tree resolves to itself: %v %q", leaf, rest)
	}
}

func TestFetchAndServeWorkThroughAUnion(t *testing.T) {
	u, localDir, _ := twoFolders(t)

	p, cleanup, err := Fetch(ctx, u, "Family/Finance/a.pdf")
	if err != nil || p != filepath.Join(evalLinks(t, localDir), "Finance/a.pdf") {
		t.Errorf("a local folder is read in place: %q, %v", p, err)
	}
	cleanup()
	p, cleanup, err = Fetch(ctx, u, "Cloud/Post/b.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); string(b) != "cloud B" {
		t.Errorf("a download of the ownCloud file: %q", b)
	}
	cleanup()

	for rel, want := range map[string]string{"Family/Finance/a.pdf": "local A", "Cloud/Post/b.pdf": "cloud B"} {
		rec := httptest.NewRecorder()
		ServeFile(rec, httptest.NewRequest("GET", "/x", nil), u, rel, false)
		if rec.Code != http.StatusOK || rec.Body.String() != want || !strings.HasPrefix(rec.Header().Get("Content-Disposition"), "inline") {
			t.Errorf("%s: %d %q", rel, rec.Code, rec.Body.String())
		}
	}
}

func evalLinks(t *testing.T, p string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// A scan is moved from one union (the upload folders) into another (the
// archives): the copy goes folder to folder, and within one ownCloud it is a
// server-side move.
func TestTransferBetweenUnions(t *testing.T) {
	uploads, uploadDir, _ := twoFolders(t)
	archives, archiveDir, davDir := twoFolders(t)
	archives.MkdirAll(ctx, "Family/Inbox")
	archives.MkdirAll(ctx, "Cloud/Inbox")

	// local upload -> local archive
	if err := Transfer(ctx, uploads, "Family/Finance/a.pdf", archives, "Family/Inbox/a.pdf"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(archiveDir, "Inbox/a.pdf")); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(filepath.Join(uploadDir, "Finance/a.pdf")); !os.IsNotExist(err) {
		t.Error("the source should be gone")
	}
	// ownCloud upload -> ownCloud archive (a different account here, so a copy)
	if err := Transfer(ctx, uploads, "Cloud/Post/b.pdf", archives, "Cloud/Inbox/b.pdf"); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(davDir, "Inbox/b.pdf")); err != nil || string(b) != "cloud B" {
		t.Errorf("%q, %v", b, err)
	}
	// into the top level: refused, the source stays
	uploads.MkdirAll(ctx, "Family/Finance")
	uploads.Write(ctx, "Family/Finance/c.pdf", strings.NewReader("c"))
	var noMount *NoMountError
	if err := Transfer(ctx, uploads, "Family/Finance/c.pdf", archives, "c.pdf"); !errors.As(err, &noMount) {
		t.Errorf("got %v, want a NoMountError", err)
	}
	if ok, _ := Exists(ctx, uploads, "Family/Finance/c.pdf"); !ok {
		t.Error("the source must stay when the destination is refused")
	}
}

// Two folders of the same ownCloud account moved between: server-side.
func TestTransferWithinOneOwnCloudThroughAUnion(t *testing.T) {
	base, dir := davServer(t)
	root := davFS(t, base, "")
	root.MkdirAll(ctx, "Scans")
	root.MkdirAll(ctx, "Archive/Inbox")
	scans := davFS(t, base, "Scans")
	archive := davFS(t, base, "Archive")
	uploads, _ := NewUnion([]Mount{{"Scans", scans}})
	archives, _ := NewUnion([]Mount{{"Archive", archive}})
	scans.Write(ctx, "s.pdf", strings.NewReader("S"))

	if err := Transfer(ctx, uploads, "Scans/s.pdf", archives, "Archive/Inbox/s.pdf"); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "Archive/Inbox/s.pdf")); err != nil || string(b) != "S" {
		t.Errorf("%q, %v", b, err)
	}
}

func TestUnionIdentityIgnoresOrder(t *testing.T) {
	a, _ := NewLocal(t.TempDir())
	b, _ := NewLocal(t.TempDir())
	u1, _ := NewUnion([]Mount{{"A", a}, {"B", b}})
	u2, _ := NewUnion([]Mount{{"B", b}, {"A", a}})
	u3, _ := NewUnion([]Mount{{"A", a}, {"Other", b}})
	if u1.Identity() != u2.Identity() {
		t.Error("the same folders under the same names are the same union, whatever the order")
	}
	if u1.Identity() == u3.Identity() {
		t.Error("renaming a folder changes the union")
	}
}

func TestNewUnionValidatesNames(t *testing.T) {
	f, _ := NewLocal(t.TempDir())
	for name, mounts := range map[string][]Mount{
		"empty":      {{"", f}},
		"slash":      {{"a/b", f}},
		"dot":        {{".hidden", f}},
		"dotdot":     {{"..", f}},
		"space only": {{" ", f}},
		"too long":   {{strings.Repeat("x", 65), f}},
		"duplicate":  {{"A", f}, {"A", f}},
		"no storage": {{"A", nil}},
	} {
		if _, err := NewUnion(mounts); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
	if _, err := NewUnion([]Mount{{"Family archive", f}, {"Büro", f}}); err != nil {
		t.Errorf("spaces and umlauts are fine: %v", err)
	}
}

func TestMountNames(t *testing.T) {
	got, err := MountNames([]NamedFolder{
		{Path: "/data/alice/archive"},
		{Path: "/mnt/other/archive"}, // same base name: made distinct
		{Path: "Documents/Familie/"}, // ownCloud style, trailing slash
		{Name: "Work", Path: "/x/y"}, // chosen by the user
		{Path: ""},                   // the root of an ownCloud
		{Path: "/data/.secret"},      // a leading dot is dropped
		{Path: "/a/Archive"},         // clashes with 'archive' ignoring case
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"archive", "archive-2", "Familie", "Work", "folder", "secret", "Archive-3"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("got %v, want %v", got, want)
	}

	if _, err := MountNames([]NamedFolder{{Name: "A", Path: "/a"}, {Name: "a", Path: "/b"}}); err == nil {
		t.Error("two folders given the same name must be refused, ignoring case")
	}
	if _, err := MountNames([]NamedFolder{{Name: "a/b", Path: "/a"}}); err == nil {
		t.Error("a name with a slash must be refused")
	}
	// A chosen name wins over a derived one that would have been the same.
	got, _ = MountNames([]NamedFolder{{Path: "/x/Scans"}, {Name: "Scans", Path: "/y/other"}})
	if got[1] != "Scans" || got[0] != "Scans-2" {
		t.Errorf("a name the user chose is kept: %v", got)
	}
}

func TestRemapKeepsPathsValidWhenFoldersChange(t *testing.T) {
	a := MountRef{"Family", "local:/a"}
	b := MountRef{"Cloud", "dav:x@https://h/dav/Archive"}
	c := MountRef{"Work", "local:/c"}

	type tc struct {
		name           string
		oldSet, newSet []MountRef
		path, want     string
		ok             bool
	}
	for _, x := range []tc{
		// One folder becomes two: its paths gain its name.
		{"1 to 2: file", []MountRef{a}, []MountRef{a, b}, "Finance/a.pdf", "Family/Finance/a.pdf", true},
		{"1 to 2: the top", []MountRef{a}, []MountRef{a, b}, "", "Family", true},
		{"1 to 2: the top as dot", []MountRef{a}, []MountRef{a, b}, ".", "Family", true},
		{"1 to 2: a loose file", []MountRef{a}, []MountRef{a, b}, "x.pdf", "Family/x.pdf", true},
		{"1 to 2, the folder is the second", []MountRef{b}, []MountRef{a, b}, "Post/b.pdf", "Cloud/Post/b.pdf", true},
		// Two become one: the name goes away.
		{"2 to 1: kept folder", []MountRef{a, b}, []MountRef{a}, "Family/Finance/a.pdf", "Finance/a.pdf", true},
		{"2 to 1: the top of the kept folder", []MountRef{a, b}, []MountRef{a}, "Family", "", true},
		{"2 to 1: removed folder", []MountRef{a, b}, []MountRef{a}, "Cloud/Post/b.pdf", "", false},
		// Adding or removing among several.
		{"2 to 3: unchanged", []MountRef{a, b}, []MountRef{a, b, c}, "Cloud/Post/b.pdf", "Cloud/Post/b.pdf", true},
		{"3 to 2: removed", []MountRef{a, b, c}, []MountRef{a, c}, "Cloud/x", "", false},
		{"3 to 2: kept", []MountRef{a, b, c}, []MountRef{a, c}, "Work/x", "Work/x", true},
		// A rename keeps the folder (same identity), whatever it is called.
		{"renamed", []MountRef{a, b}, []MountRef{{"Home", a.Identity}, b}, "Family/Finance/a.pdf", "Home/Finance/a.pdf", true},
		{"swapped names", []MountRef{a, b}, []MountRef{{"Cloud", a.Identity}, {"Family", b.Identity}}, "Family/x", "Cloud/x", true},
		// A path that only looks like a mount name.
		{"similar prefix", []MountRef{a, b}, []MountRef{a, b}, "FamilyOther/x", "", false},
		// A folder in the old single tree that happens to share a new mount's name.
		{"1 to 2: same-named subfolder", []MountRef{a}, []MountRef{{"Finance", a.Identity}, b}, "Finance/a.pdf", "Finance/Finance/a.pdf", true},
		// Nothing configured before.
		{"from nothing", nil, []MountRef{a}, "x", "", false},
	} {
		got, ok := NewRemap(x.oldSet, x.newSet)(x.path)
		if got != x.want || ok != x.ok {
			t.Errorf("%s: %q -> (%q, %v), want (%q, %v)", x.name, x.path, got, ok, x.want, x.ok)
		}
	}
}

func TestRemapPrefersTheLongestMountName(t *testing.T) {
	a := MountRef{"Work", "local:/a"}
	b := MountRef{"Work/Old", "local:/b"} // (names have no slashes in practice; the rule must still be deterministic)
	got, ok := NewRemap([]MountRef{a, b}, []MountRef{{"X", a.Identity}, {"Y", b.Identity}})("Work/Old/f")
	if !ok || got != "Y/f" {
		t.Errorf("got %q %v", got, ok)
	}
}
