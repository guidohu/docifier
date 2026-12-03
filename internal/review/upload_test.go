package review

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"docifier/internal/store"
)

type uploadFile struct {
	name string
	data string
}

// upload sends files to the upload endpoint as a browser does.
func (c *client) upload(query string, files ...uploadFile) *httptest.ResponseRecorder {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for _, f := range files {
		w, err := mw.CreateFormFile("file", f.name)
		if err != nil {
			c.e.t.Fatal(err)
		}
		w.Write([]byte(f.data))
	}
	mw.Close()
	req := httptest.NewRequest("POST", uploadPath+query, &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if c.cookie != nil {
		req.AddCookie(c.cookie)
	}
	rec := httptest.NewRecorder()
	c.e.h.ServeHTTP(rec, req)
	return rec
}

func uploadResults(t *testing.T, rec *httptest.ResponseRecorder) []uploadResult {
	t.Helper()
	var got uploadResponse
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &got) != nil {
		t.Fatalf("upload: status %d, body %s", rec.Code, rec.Body.String())
	}
	return got.Files
}

// filesIn lists the names in dir, hidden ones included.
func filesIn(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	return names
}

func TestUploadWritesPDFsIntoTheInboxFolder(t *testing.T) {
	e := newEnv(t)
	got := uploadResults(t, e.as(alice).upload("",
		uploadFile{"letter.pdf", "%PDF-1.7 letter"},
		uploadFile{"notes.txt", "just text"},
		uploadFile{"Bill.PDF", "%PDF-1.4 bill"},
	))
	if len(got) != 3 || got[0].Path != "letter.pdf" || got[1].Error == "" || got[1].Path != "" || got[2].Path != "Bill.pdf" {
		t.Fatalf("results = %+v", got)
	}
	// Both are in the queue already, being read: no waiting for the watcher.
	list := e.as(alice).list()
	if len(list.Processing) != 2 || got[0].ID == 0 || got[2].ID == 0 {
		t.Fatalf("queue = %+v, results = %+v", list, got)
	}
	for _, it := range list.Processing {
		if it.ID != got[0].ID && it.ID != got[2].ID {
			t.Errorf("unexpected queue item %+v", it)
		}
	}
	if b, err := os.ReadFile(filepath.Join(e.uploadDir, "letter.pdf")); err != nil || string(b) != "%PDF-1.7 letter" {
		t.Errorf("letter.pdf = %q, %v", b, err)
	}
	// Nothing else is left behind: no text file, no temporary files.
	if names := filesIn(t, e.uploadDir); strings.Join(names, ",") != "Bill.pdf,letter.pdf" {
		t.Errorf("inbox folder holds %v", names)
	}
}

// A name that is taken — by a file in the folder, or by a document the queue
// knows (a filed one keeps the name it arrived under) — gets a number.
func TestUploadNeverReplacesAFileOrReusesAQueuedName(t *testing.T) {
	e := newEnv(t)
	e.scan("scan.pdf", store.PendingItem{})
	filed := e.scan("filed.pdf", store.PendingItem{})
	if err := e.srv.App.DB.ResolvePending(alice, filed, "accepted"); err != nil {
		t.Fatal(err)
	}
	os.Remove(filepath.Join(e.uploadDir, "filed.pdf"))

	got := uploadResults(t, e.as(alice).upload("",
		uploadFile{"scan.pdf", "%PDF-1.4 new"},
		uploadFile{"scan.pdf", "%PDF-1.4 newer"},
		uploadFile{"filed.pdf", "%PDF-1.4 again"},
	))
	if len(got) != 3 || got[0].Path != "scan (2).pdf" || got[1].Path != "scan (3).pdf" || got[2].Path != "filed (2).pdf" {
		t.Fatalf("results = %+v", got)
	}
	if b, _ := os.ReadFile(filepath.Join(e.uploadDir, "scan.pdf")); string(b) != "%PDF-1.4 scan.pdf" {
		t.Errorf("the queued scan was changed: %q", b)
	}
}

func TestUploadGoesIntoTheChosenOfSeveralInboxFolders(t *testing.T) {
	e := newEnv(t)
	c := e.as(alice)
	hall, desk := t.TempDir(), t.TempDir()
	if rec := putFolders(t, c, []folderDTO{local(hall, "Hall"), local(desk, "Desk")}, []folderDTO{local(e.archiveDir, "")}); rec.Code != 200 {
		t.Fatalf("PUT: %d %s", rec.Code, rec.Body.String())
	}

	if got := uploadResults(t, c.upload("", uploadFile{"a.pdf", "%PDF-1.4 a"})); got[0].Path != "Hall/a.pdf" {
		t.Errorf("default folder: %+v", got)
	}
	if got := uploadResults(t, c.upload("?folder=Desk", uploadFile{"b.pdf", "%PDF-1.4 b"})); got[0].Path != "Desk/b.pdf" {
		t.Errorf("chosen folder: %+v", got)
	}
	if _, err := os.Stat(filepath.Join(desk, "b.pdf")); err != nil {
		t.Error(err)
	}
	if rec := c.upload("?folder=Attic", uploadFile{"c.pdf", "%PDF-1.4 c"}); rec.Code != http.StatusBadRequest {
		t.Errorf("unknown folder: %d %s", rec.Code, rec.Body.String())
	}
}

func TestUploadNeedsAnInboxFolderAndAFile(t *testing.T) {
	e := newEnv(t)
	if rec := e.as(bob).upload("", uploadFile{"a.pdf", "%PDF-1.4 a"}); rec.Code != http.StatusConflict {
		t.Errorf("without folders: %d %s", rec.Code, rec.Body.String())
	}
	if rec := e.as(alice).upload(""); rec.Code != http.StatusBadRequest {
		t.Errorf("no files: %d %s", rec.Code, rec.Body.String())
	}
	if rec := e.as(alice).do("POST", uploadPath, map[string]string{"a": "b"}); rec.Code != http.StatusBadRequest {
		t.Errorf("JSON body: %d %s", rec.Code, rec.Body.String())
	}
}

// Uploads are larger than any other API request may be.
func TestUploadIsNotBoundByTheAPIBodyLimit(t *testing.T) {
	e := newEnv(t)
	big := "%PDF-1.4 " + strings.Repeat("x", 2*maxAPIBody)
	got := uploadResults(t, e.as(alice).upload("", uploadFile{"big.pdf", big}))
	if got[0].Error != "" {
		t.Fatalf("results = %+v", got)
	}
	if info, err := os.Stat(filepath.Join(e.uploadDir, "big.pdf")); err != nil || info.Size() != int64(len(big)) {
		t.Errorf("big.pdf: %v, %v", info, err)
	}
}

func TestUploadName(t *testing.T) {
	for in, want := range map[string]string{
		"scan.pdf":                        "scan.pdf",
		"Scan.PDF":                        "Scan.pdf",
		`C:\Users\x\letter.pdf`:           "letter.pdf",
		"../../etc/passwd":                "passwd.pdf",
		".hidden.pdf":                     "hidden.pdf",
		"  spaced  .pdf":                  "spaced.pdf",
		"no-extension":                    "no-extension.pdf",
		"tab\there.pdf":                   "tabhere.pdf",
		".pdf":                            "",
		"...":                             "",
		strings.Repeat("ä", 150) + ".pdf": strings.Repeat("ä", 100) + ".pdf",
	} {
		if got := uploadName(in); got != want {
			t.Errorf("uploadName(%q) = %q, want %q", in, got, want)
		}
	}
}
