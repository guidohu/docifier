package storage

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/net/webdav"
)

var ctx = context.Background()

// davServer is a real WebDAV server (golang.org/x/net/webdav) over a temp
// folder, behind basic auth, serving under /remote.php/dav/files/alice like
// ownCloud does. Returns the base URL and the folder on disk.
func davServer(t *testing.T) (baseURL, dir string) {
	t.Helper()
	dir = t.TempDir()
	h := &webdav.Handler{
		Prefix:     "/remote.php/dav/files/alice",
		FileSystem: webdav.Dir(dir),
		LockSystem: webdav.NewMemLS(),
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, ok := r.BasicAuth(); !ok || u != "alice" || p != "app-password" {
			w.Header().Set("WWW-Authenticate", `Basic realm="x"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/remote.php/dav/files/alice/", dir
}

func davFS(t *testing.T, base, folder string) *DAV {
	t.Helper()
	d, err := NewDAV(Conn{URL: base, Username: "alice", Password: "app-password"}, folder)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// Everything the app relies on, run against both implementations.
func testFS(t *testing.T, newFS func(t *testing.T) (FS, string)) {
	t.Run("write, stat, list, open", func(t *testing.T) {
		f, _ := newFS(t)
		if err := f.MkdirAll(ctx, "Cloud/post"); err != nil {
			t.Fatal(err)
		}
		if err := f.MkdirAll(ctx, "Cloud/post"); err != nil {
			t.Fatalf("MkdirAll on an existing folder must succeed: %v", err)
		}
		// Spaces and umlauts must survive the trip.
		name := "Cloud/post/20250325_Umzug Büro.pdf"
		if err := f.Write(ctx, name, strings.NewReader("%PDF-1.4 hello")); err != nil {
			t.Fatal(err)
		}

		e, err := f.Stat(ctx, name)
		if err != nil || e.IsDir || e.Size != int64(len("%PDF-1.4 hello")) || e.Name != "20250325_Umzug Büro.pdf" {
			t.Errorf("stat = %+v, %v", e, err)
		}
		if e, err := f.Stat(ctx, "Cloud/post"); err != nil || !e.IsDir {
			t.Errorf("stat of a folder = %+v, %v", e, err)
		}

		list, err := f.List(ctx, "Cloud/post")
		if err != nil || len(list) != 1 || list[0].Name != "20250325_Umzug Büro.pdf" || list[0].IsDir {
			t.Errorf("list = %+v, %v", list, err)
		}
		root, err := f.List(ctx, "")
		if err != nil || len(root) != 1 || root[0].Name != "Cloud" || !root[0].IsDir {
			t.Errorf("root list = %+v, %v", root, err)
		}

		r, err := f.Open(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		if b, _ := io.ReadAll(r); string(b) != "%PDF-1.4 hello" {
			t.Errorf("content = %q", b)
		}
	})

	t.Run("missing files report ErrNotExist", func(t *testing.T) {
		f, _ := newFS(t)
		if _, err := f.Stat(ctx, "nope.pdf"); !errors.Is(err, ErrNotExist) {
			t.Errorf("stat: %v", err)
		}
		if _, err := f.Open(ctx, "nope.pdf"); !errors.Is(err, ErrNotExist) {
			t.Errorf("open: %v", err)
		}
		if _, err := f.List(ctx, "nope"); !errors.Is(err, ErrNotExist) {
			t.Errorf("list: %v", err)
		}
		if ok, err := Exists(ctx, f, "nope.pdf"); ok || err != nil {
			t.Errorf("Exists = %v, %v", ok, err)
		}
	})

	t.Run("write never overwrites", func(t *testing.T) {
		f, _ := newFS(t)
		if err := f.Write(ctx, "a.pdf", strings.NewReader("one")); err != nil {
			t.Fatal(err)
		}
		if err := f.Write(ctx, "a.pdf", strings.NewReader("two")); !errors.Is(err, ErrExist) {
			t.Errorf("second write: %v, want ErrExist", err)
		}
		r, _ := f.Open(ctx, "a.pdf")
		defer r.Close()
		if b, _ := io.ReadAll(r); string(b) != "one" {
			t.Errorf("content was overwritten: %q", b)
		}
	})

	t.Run("rename moves and never overwrites", func(t *testing.T) {
		f, _ := newFS(t)
		f.MkdirAll(ctx, "in")
		f.MkdirAll(ctx, "out/deep")
		f.Write(ctx, "in/a.pdf", strings.NewReader("A"))
		f.Write(ctx, "out/deep/taken.pdf", strings.NewReader("T"))

		if err := f.Rename(ctx, "in/a.pdf", "out/deep/new name.pdf"); err != nil {
			t.Fatal(err)
		}
		if ok, _ := Exists(ctx, f, "in/a.pdf"); ok {
			t.Error("source should be gone")
		}
		if ok, _ := Exists(ctx, f, "out/deep/new name.pdf"); !ok {
			t.Error("target should exist")
		}
		f.Write(ctx, "in/b.pdf", strings.NewReader("B"))
		if err := f.Rename(ctx, "in/b.pdf", "out/deep/taken.pdf"); !errors.Is(err, ErrExist) {
			t.Errorf("rename onto an existing file: %v, want ErrExist", err)
		}
		if ok, _ := Exists(ctx, f, "in/b.pdf"); !ok {
			t.Error("a refused rename must leave the source alone")
		}
	})

	t.Run("remove", func(t *testing.T) {
		f, _ := newFS(t)
		f.Write(ctx, "a.pdf", strings.NewReader("A"))
		if err := f.Remove(ctx, "a.pdf"); err != nil {
			t.Fatal(err)
		}
		if ok, _ := Exists(ctx, f, "a.pdf"); ok {
			t.Error("file should be gone")
		}
		if err := f.Remove(ctx, "a.pdf"); !errors.Is(err, ErrNotExist) {
			t.Errorf("removing a missing file: %v, want ErrNotExist", err)
		}
	})

	t.Run("paths cannot leave the folder", func(t *testing.T) {
		f, _ := newFS(t)
		for _, bad := range []string{"../x", "a/../../x", "..", "a/../.."} {
			if _, err := f.Stat(ctx, bad); err == nil || errors.Is(err, ErrNotExist) {
				t.Errorf("Stat(%q) = %v, want a path error", bad, err)
			}
			if err := f.Write(ctx, bad, strings.NewReader("x")); err == nil {
				t.Errorf("Write(%q) must fail", bad)
			}
		}
	})

	t.Run("walk lists files recursively and skips dotfiles", func(t *testing.T) {
		f, _ := newFS(t)
		f.MkdirAll(ctx, "a/b")
		f.MkdirAll(ctx, ".hidden")
		f.Write(ctx, "top.pdf", strings.NewReader("1"))
		f.Write(ctx, "a/b/deep.pdf", strings.NewReader("2"))
		f.Write(ctx, "a/.dot.pdf", strings.NewReader("3"))
		f.Write(ctx, ".hidden/x.pdf", strings.NewReader("4"))

		var got []string
		if err := Walk(ctx, f, "", func(rel string, e Entry) error { got = append(got, rel); return nil }); err != nil {
			t.Fatal(err)
		}
		if strings.Join(got, ",") != "a/b/deep.pdf,top.pdf" {
			t.Errorf("walk = %v", got)
		}
	})

	t.Run("fetch gives a readable local path", func(t *testing.T) {
		f, _ := newFS(t)
		f.Write(ctx, "a.pdf", strings.NewReader("fetched"))
		p, cleanup, err := Fetch(ctx, f, "a.pdf")
		if err != nil {
			t.Fatal(err)
		}
		if b, err := os.ReadFile(p); err != nil || string(b) != "fetched" {
			t.Errorf("read %s: %q, %v", p, b, err)
		}
		cleanup()
		if f.Kind() == KindOwnCloud {
			if _, err := os.Stat(p); !os.IsNotExist(err) {
				t.Error("the temporary copy should be removed by cleanup")
			}
		}
	})

	t.Run("replace swaps the contents and leaves no temporary file", func(t *testing.T) {
		f, dir := newFS(t)
		f.MkdirAll(ctx, "in")
		f.Write(ctx, "in/scan.pdf", strings.NewReader("old"))
		if err := f.Replace(ctx, "in/scan.pdf", strings.NewReader("new and longer")); err != nil {
			t.Fatal(err)
		}
		if b, err := os.ReadFile(filepath.Join(dir, "in", "scan.pdf")); err != nil || string(b) != "new and longer" {
			t.Errorf("after replace: %q, %v", b, err)
		}
		if list, _ := f.List(ctx, "in"); len(list) != 1 {
			t.Errorf("only the file should be left, got %+v", list)
		}
		if err := f.Replace(ctx, "in/missing.pdf", strings.NewReader("x")); !errors.Is(err, ErrNotExist) {
			t.Errorf("replacing a missing file: %v, want ErrNotExist", err)
		}
		if _, err := f.Stat(ctx, "in/missing.pdf"); !errors.Is(err, ErrNotExist) {
			t.Errorf("replacing a missing file must not create it: %v", err)
		}
	})

	t.Run("replace if unchanged", func(t *testing.T) {
		f, dir := newFS(t)
		f.Write(ctx, "scan.pdf", strings.NewReader("scan"))
		was, err := f.Stat(ctx, "scan.pdf")
		if err != nil {
			t.Fatal(err)
		}
		if err := ReplaceIfUnchanged(ctx, f, "scan.pdf", was, []byte("searchable")); err != nil {
			t.Fatal(err)
		}
		// was no longer matches: the file is now another size.
		if err := ReplaceIfUnchanged(ctx, f, "scan.pdf", was, []byte("again")); !errors.Is(err, ErrChanged) {
			t.Errorf("changed file: %v, want ErrChanged", err)
		}
		if b, _ := os.ReadFile(filepath.Join(dir, "scan.pdf")); string(b) != "searchable" {
			t.Errorf("a changed file must be left alone, got %q", b)
		}
	})

	t.Run("serve supports ranges and downloads", func(t *testing.T) {
		f, _ := newFS(t)
		f.Write(ctx, "Büro 1.pdf", strings.NewReader("0123456789"))

		rec := httptest.NewRecorder()
		ServeFile(rec, httptest.NewRequest("GET", "/x", nil), f, "Büro 1.pdf", false)
		if rec.Code != 200 || rec.Body.String() != "0123456789" {
			t.Errorf("status %d body %q", rec.Code, rec.Body.String())
		}
		if cd := rec.Header().Get("Content-Disposition"); !strings.HasPrefix(cd, "inline;") || !strings.Contains(cd, "B%C3%BCro%201.pdf") {
			t.Errorf("content-disposition = %q", cd)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/pdf") {
			t.Errorf("content-type = %q", ct)
		}

		req := httptest.NewRequest("GET", "/x", nil)
		req.Header.Set("Range", "bytes=2-4")
		rec = httptest.NewRecorder()
		ServeFile(rec, req, f, "Büro 1.pdf", true)
		if rec.Code != http.StatusPartialContent || rec.Body.String() != "234" {
			t.Errorf("range: status %d body %q", rec.Code, rec.Body.String())
		}
		if !strings.HasPrefix(rec.Header().Get("Content-Disposition"), "attachment;") {
			t.Errorf("download should be an attachment: %q", rec.Header().Get("Content-Disposition"))
		}

		rec = httptest.NewRecorder()
		ServeFile(rec, httptest.NewRequest("GET", "/x", nil), f, "missing.pdf", false)
		if rec.Code != http.StatusNotFound {
			t.Errorf("missing file: status %d, want 404", rec.Code)
		}
	})
}

func TestOnlySafeTypesAreDisplayedInline(t *testing.T) {
	f, _ := NewLocal(t.TempDir())
	f.Write(ctx, "page.html", strings.NewReader("<script>alert(1)</script>"))
	f.Write(ctx, "image.svg", strings.NewReader("<svg onload=alert(1)/>"))
	f.Write(ctx, "ok.PDF", strings.NewReader("%PDF"))
	for name, want := range map[string]string{"page.html": "attachment", "image.svg": "attachment", "ok.PDF": "inline"} {
		rec := httptest.NewRecorder()
		ServeFile(rec, httptest.NewRequest("GET", "/x", nil), f, name, false)
		if cd := rec.Header().Get("Content-Disposition"); !strings.HasPrefix(cd, want+";") {
			t.Errorf("%s: content-disposition %q, want %s", name, cd, want)
		}
		if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: missing nosniff", name)
		}
	}
}

func TestLocalFS(t *testing.T) {
	testFS(t, func(t *testing.T) (FS, string) {
		dir := t.TempDir()
		f, err := NewLocal(dir)
		if err != nil {
			t.Fatal(err)
		}
		return f, dir
	})
}

func TestDAVFS(t *testing.T) {
	testFS(t, func(t *testing.T) (FS, string) {
		base, dir := davServer(t)
		return davFS(t, base, ""), dir
	})
}

func TestDAVFSInASubfolder(t *testing.T) {
	base, dir := davServer(t)
	root := davFS(t, base, "")
	if err := root.MkdirAll(ctx, "Documents/Scans"); err != nil {
		t.Fatal(err)
	}
	scans := davFS(t, base, "Documents/Scans")
	if err := scans.Write(ctx, "a.pdf", strings.NewReader("A")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "Documents", "Scans", "a.pdf")); err != nil {
		t.Errorf("file should be in the subfolder on the server: %v", err)
	}
	list, err := scans.List(ctx, "")
	if err != nil || len(list) != 1 || list[0].Name != "a.pdf" {
		t.Errorf("list = %+v, %v", list, err)
	}
	if err := scans.Ping(ctx); err != nil {
		t.Errorf("ping: %v", err)
	}
	if err := davFS(t, base, "Documents/Missing").Ping(ctx); !errors.Is(err, ErrNotExist) {
		t.Errorf("ping of a missing folder: %v, want ErrNotExist", err)
	}
}

func TestDAVWrongPasswordIsExplained(t *testing.T) {
	base, _ := davServer(t)
	d, err := NewDAV(Conn{URL: base, Username: "alice", Password: "wrong"}, "")
	if err != nil {
		t.Fatal(err)
	}
	err = d.Ping(ctx)
	if err == nil || !strings.Contains(err.Error(), "username and app password") {
		t.Errorf("got %v", err)
	}
}

func TestNewDAVRejectsBadURLs(t *testing.T) {
	for _, u := range []string{"", "ftp://x/y", "not a url", "https://alice:pw@host/dav/", "/relative/path"} {
		if _, err := NewDAV(Conn{URL: u}, ""); err == nil {
			t.Errorf("%q should be rejected", u)
		}
	}
	if _, err := NewDAV(Conn{URL: "https://host/dav/"}, "../x"); err == nil {
		t.Error("a folder escaping the URL should be rejected")
	}
}

func TestLocalCannotFollowSymlinksOutOfTheFolder(t *testing.T) {
	outside := t.TempDir()
	os.WriteFile(filepath.Join(outside, "secret.pdf"), []byte("secret"), 0o644)
	dir := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, "link")); err != nil {
		t.Skip("symlinks unavailable")
	}
	f, err := NewLocal(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Open(ctx, "link/secret.pdf"); err == nil {
		t.Error("a symlink out of the folder must not be readable")
	}
	if err := f.Write(ctx, "link/new.pdf", strings.NewReader("x")); err == nil {
		t.Error("a symlink out of the folder must not be writable")
	}
}

func TestLocalRootedAtTheFilesystemRoot(t *testing.T) {
	f, err := NewLocal("/")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if _, err := f.Stat(ctx, strings.TrimPrefix(dir, "/")); err != nil {
		t.Errorf("a path under / must be reachable: %v", err)
	}
	if _, err := f.Stat(ctx, "../etc"); err == nil {
		t.Error(".. must still be refused")
	}
}

func TestNewLocalNeedsAnExistingFolder(t *testing.T) {
	if _, err := NewLocal(filepath.Join(t.TempDir(), "nope")); err == nil {
		t.Error("expected an error for a missing folder")
	}
	file := filepath.Join(t.TempDir(), "f")
	os.WriteFile(file, nil, 0o644)
	if _, err := NewLocal(file); err == nil {
		t.Error("expected an error for a file")
	}
}

func TestClean(t *testing.T) {
	good := map[string]string{"": "", ".": "", "a/b": "a/b", "/a/b/": "a/b", "a//b": "a/b", "a/./b": "a/b", `a\b`: "a/b", "a/b/../c": "a/c"}
	for in, want := range good {
		if got, err := Clean(in); err != nil || got != want {
			t.Errorf("Clean(%q) = %q, %v, want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"..", "../a", "a/../..", "a\x00b"} {
		if _, err := Clean(in); err == nil {
			t.Errorf("Clean(%q) should fail", in)
		}
	}
}

// Moving a scan from the upload folder into the archive — whichever kinds of
// storage those are.
func TestTransferAcrossAllCombinations(t *testing.T) {
	type maker func(t *testing.T) FS
	local := func(t *testing.T) FS {
		f, err := NewLocal(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	dav := func(t *testing.T) FS {
		base, _ := davServer(t)
		return davFS(t, base, "")
	}
	// Two folders on the same WebDAV server must be one tree (server-side MOVE).
	sameDAV := func(t *testing.T) (FS, FS) {
		base, _ := davServer(t)
		root := davFS(t, base, "")
		root.MkdirAll(ctx, "up")
		root.MkdirAll(ctx, "arch")
		return davFS(t, base, "up"), davFS(t, base, "arch")
	}

	combos := map[string][2]maker{
		"local to local": {local, local},
		"local to dav":   {local, dav},
		"dav to local":   {dav, local},
		"dav to dav":     {dav, dav},
	}
	for name, c := range combos {
		t.Run(name, func(t *testing.T) {
			src, dst := c[0](t), c[1](t)
			src.Write(ctx, "scan.pdf", strings.NewReader("PDF-DATA"))
			dst.MkdirAll(ctx, "Cloud/post")
			if err := Transfer(ctx, src, "scan.pdf", dst, "Cloud/post/20250325_Umzug.pdf"); err != nil {
				t.Fatal(err)
			}
			if ok, _ := Exists(ctx, src, "scan.pdf"); ok {
				t.Error("the source should be gone after the move")
			}
			r, err := dst.Open(ctx, "Cloud/post/20250325_Umzug.pdf")
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			if b, _ := io.ReadAll(r); string(b) != "PDF-DATA" {
				t.Errorf("content = %q", b)
			}
		})
	}

	t.Run("same dav server renames in place", func(t *testing.T) {
		src, dst := sameDAV(t)
		if src.Identity() == dst.Identity() {
			t.Fatal("different folders are different trees")
		}
		src.Write(ctx, "scan.pdf", strings.NewReader("X"))
		if err := Transfer(ctx, src, "scan.pdf", dst, "x.pdf"); err != nil {
			t.Fatal(err)
		}
		if ok, _ := Exists(ctx, dst, "x.pdf"); !ok {
			t.Error("target missing")
		}
	})

	t.Run("an existing target is not replaced and the source survives", func(t *testing.T) {
		src, dst := local(t), dav(t)
		src.Write(ctx, "scan.pdf", strings.NewReader("NEW"))
		dst.Write(ctx, "taken.pdf", strings.NewReader("OLD"))
		if err := Transfer(ctx, src, "scan.pdf", dst, "taken.pdf"); !errors.Is(err, ErrExist) {
			t.Errorf("got %v, want ErrExist", err)
		}
		if ok, _ := Exists(ctx, src, "scan.pdf"); !ok {
			t.Error("the source must survive a failed transfer")
		}
	})
}

func TestLocalRenameAcrossFoldersOfOneTree(t *testing.T) {
	f, _ := NewLocal(t.TempDir())
	f.MkdirAll(ctx, "a")
	f.MkdirAll(ctx, "b")
	f.Write(ctx, "a/x.pdf", strings.NewReader("X"))
	if err := Transfer(ctx, f, "a/x.pdf", f, "b/x.pdf"); err != nil {
		t.Fatal(err)
	}
	if ok, _ := Exists(ctx, f, "b/x.pdf"); !ok {
		t.Error("moved file missing")
	}
}

func TestOpenFactory(t *testing.T) {
	dir := t.TempDir()
	if f, err := Open(KindLocal, dir, Conn{}); err != nil || f.Kind() != KindLocal {
		t.Errorf("local: %v, %v", f, err)
	}
	base, _ := davServer(t)
	if f, err := Open(KindOwnCloud, "", Conn{URL: base, Username: "alice", Password: "app-password"}); err != nil || f.Kind() != KindOwnCloud {
		t.Errorf("owncloud: %v, %v", f, err)
	}
	if _, err := Open("ftp", "", Conn{}); err == nil {
		t.Error("an unknown kind should fail")
	}
}

func TestDAVRefusesMetadataAndLinkLocalAddresses(t *testing.T) {
	for _, addr := range []string{"169.254.169.254:80", "[fe80::1]:80", "0.0.0.0:80", "[::ffff:169.254.169.254]:80", "224.0.0.1:80"} {
		if err := checkDAVAddress("tcp", addr, nil); err == nil {
			t.Errorf("%s: allowed", addr)
		}
	}
	for _, addr := range []string{"192.168.1.10:443", "10.0.0.5:80", "127.0.0.1:8080", "[2001:db8::1]:443", "203.0.113.7:443"} {
		if err := checkDAVAddress("tcp", addr, nil); err != nil {
			t.Errorf("%s: refused: %v", addr, err)
		}
	}
	d := davFS(t, "http://169.254.169.254/latest/", "")
	if err := d.Ping(ctx); err == nil || !strings.Contains(err.Error(), "not allowed") {
		t.Errorf("ping of the metadata service: %v", err)
	}
}

func TestDAVContentTypeComesFromTheExtensionNotTheServer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte("<script>alert(1)</script>"))
	}))
	t.Cleanup(srv.Close)
	d := davFS(t, srv.URL+"/dav/", "")
	rec := httptest.NewRecorder()
	ServeFile(rec, httptest.NewRequest("GET", "/x", nil), d, "evil.pdf", false)
	if ct := rec.Header().Get("Content-Type"); ct != "application/pdf" {
		t.Errorf("content type %q, want application/pdf", ct)
	}
}

func TestIsPDF(t *testing.T) {
	cases := map[string]bool{
		"scan.pdf":     true,
		"scan.PDF":     true,
		"scan.PdF":     true,
		"scan.txt":     false,
		".scan.pdf":    false, // hidden/incomplete-transfer marker files
		"noext":        false,
		"a/b/c.pdf":    true,
		"a/.b/c.pdf":   true, // only the file's own name counts
		"a/b/.c.pdf":   false,
		"clip.mp4":     false,
		"sheet.xlsx":   false,
		"scan.pdf.mp4": false,
	}
	for name, want := range cases {
		if got := IsPDF(name); got != want {
			t.Errorf("IsPDF(%q) = %v, want %v", name, got, want)
		}
	}
}
