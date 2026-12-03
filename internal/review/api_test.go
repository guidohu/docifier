package review

import (
	"bytes"
	"context"
	"encoding/json"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/webdav"

	"docifier/internal/app"
	"docifier/internal/auth"
	"docifier/internal/secret"
	"docifier/internal/store"
	"docifier/internal/timing"
)

const alice, bob = "alice", "bob"

var (
	hashOnce sync.Once
	pwHash   string
)

// testHash is one argon2id hash shared by all test users (hashing is slow).
func testHash(t *testing.T) string {
	t.Helper()
	hashOnce.Do(func() {
		h, err := auth.HashPassword("pw")
		if err != nil {
			t.Fatal(err)
		}
		pwHash = h
	})
	return pwHash
}

// env is a server with real authentication and two users. Alice has her
// folders configured; Bob has not.
type env struct {
	t          *testing.T
	srv        *Server
	h          http.Handler
	uploadDir  string // alice's
	archiveDir string // alice's
}

func newEnv(t *testing.T, mutate ...func(db *store.DB, o *app.Options)) *env {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	box, _ := secret.FromPassphrase("test")
	opts := app.Options{
		Models: app.Models{OllamaHost: "http://127.0.0.1:1", OCRHost: "http://127.0.0.1:1", VisionModel: "vision-model", EmbedModel: "embed-model"},
		Box:    box,
	}
	for _, m := range mutate {
		m(db, &opts)
	}
	a, err := app.New(db, opts)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	users, err := auth.NewUsers([]auth.User{{Username: alice, PasswordHash: testHash(t)}, {Username: bob, PasswordHash: testHash(t)}})
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, srv: &Server{App: a, Auth: auth.New(users, auth.Options{})}, uploadDir: t.TempDir(), archiveDir: t.TempDir()}
	e.h = e.srv.Handler()

	if _, err := a.UpdateSettings(context.Background(), alice, app.SettingsInput{
		Uploads:  []app.FolderInput{{Kind: "local", Path: e.uploadDir}},
		Archives: []app.FolderInput{{Kind: "local", Path: e.archiveDir}},
	}); err != nil {
		t.Fatal(err)
	}
	return e
}

// client makes requests as one logged-in user.
type client struct {
	e      *env
	cookie *http.Cookie
}

func (e *env) as(user string) *client {
	tok, err := e.srv.Auth.Sessions.Create(user)
	if err != nil {
		e.t.Fatal(err)
	}
	return &client{e: e, cookie: &http.Cookie{Name: auth.CookieName, Value: tok}}
}

func (c *client) do(method, path string, body any) *httptest.ResponseRecorder {
	var rdr *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	} else {
		rdr = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, rdr)
	if c.cookie != nil {
		req.AddCookie(c.cookie)
	}
	rec := httptest.NewRecorder()
	c.e.h.ServeHTTP(rec, req)
	return rec
}

func (c *client) get(path string) *httptest.ResponseRecorder { return c.do("GET", path, nil) }

func (c *client) list() pendingListResponse {
	c.e.t.Helper()
	rec := c.get("/api/pending")
	if rec.Code != 200 {
		c.e.t.Fatalf("GET /api/pending: status %d, body %s", rec.Code, rec.Body.String())
	}
	var got pendingListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		c.e.t.Fatal(err)
	}
	return got
}

// scan puts a PDF into alice's upload folder and queues it for her.
func (e *env) scan(name string, item store.PendingItem) int64 {
	e.t.Helper()
	if err := os.WriteFile(filepath.Join(e.uploadDir, name), []byte("%PDF-1.4 "+name), 0o644); err != nil {
		e.t.Fatal(err)
	}
	item.SourcePath = name
	id, err := e.srv.App.DB.InsertPending(alice, item)
	if err != nil {
		e.t.Fatal(err)
	}
	return id
}

func itoa(id int64) string { return strconv.FormatInt(id, 10) }

// --- authentication ---

func TestTheAPIRequiresALogin(t *testing.T) {
	e := newEnv(t)
	anon := &client{e: e}
	for _, tc := range [][2]string{
		{"GET", "/api/pending"}, {"POST", "/api/pending/1/accept"}, {"POST", "/api/pending/1/reject"},
		{"POST", "/api/pending/reprocess-all"}, {"GET", "/api/pending/1/file"}, {"GET", "/api/pending/1/pages"}, {"GET", "/api/pending/1/pages/1"}, {"GET", "/thumbnail/1"},
		{"POST", "/api/pending/1/delete-pages"}, {"POST", "/api/pending/1/split"}, {"POST", "/api/pending/combine"},
		{"GET", "/api/archive/status"}, {"POST", "/api/archive/sync"}, {"POST", "/api/archive/purge"}, {"GET", "/api/archive/browse"},
		{"GET", "/api/archive/file?path=x.pdf"}, {"GET", "/api/settings"}, {"PUT", "/api/settings"},
		{"GET", "/api/ollama/tags"}, {"POST", "/api/browse"}, {"POST", "/api/browse/mkdir"}, {"GET", "/api/me"},
	} {
		if rec := anon.do(tc[0], tc[1], nil); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s without a login: status %d, want 401", tc[0], tc[1], rec.Code)
		}
	}
}

func TestTheUIItselfIsPublicSoTheLoginPageCanLoad(t *testing.T) {
	e := newEnv(t)
	for _, path := range []string{"/", "/login", "/archive", "/password"} {
		if rec := (&client{e: e}).get(path); rec.Code != 200 {
			t.Errorf("%s: status %d, want 200", path, rec.Code)
		}
	}
}

func TestLoginThroughTheRealHandlerWorksEndToEnd(t *testing.T) {
	e := newEnv(t)
	b, _ := json.Marshal(map[string]string{"username": alice, "password": "pw"})
	req := httptest.NewRequest("POST", "/api/login", bytes.NewReader(b))
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("login: %d %s", rec.Code, rec.Body.String())
	}
	c := &client{e: e, cookie: rec.Result().Cookies()[0]}
	if rec := c.get("/api/me"); rec.Code != 200 || !strings.Contains(rec.Body.String(), alice) {
		t.Errorf("/api/me: %d %s", rec.Code, rec.Body.String())
	}
}

// --- the review queue ---

func TestHandleAPIPendingListsByStatus(t *testing.T) {
	e := newEnv(t)
	e.scan("a.pdf", store.PendingItem{DocType: "invoice", Confidence: 0.9})
	e.scan("b.pdf", store.PendingItem{Error: "boom"})

	got := e.as(alice).list()
	if len(got.Pending) != 1 || got.Pending[0].DocType != "invoice" {
		t.Errorf("unexpected pending: %+v", got.Pending)
	}
	if len(got.Errored) != 1 || got.Errored[0].Error != "boom" {
		t.Errorf("unexpected errored: %+v", got.Errored)
	}
}

func TestUsersOnlySeeTheirOwnQueue(t *testing.T) {
	e := newEnv(t)
	e.scan("a.pdf", store.PendingItem{DocType: "invoice"})
	bobID, _ := e.srv.App.DB.InsertPending(bob, store.PendingItem{SourcePath: "b.pdf", DocType: "letter"})

	if got := e.as(bob).list(); len(got.Pending) != 1 || got.Pending[0].ID != bobID {
		t.Errorf("bob's queue: %+v", got.Pending)
	}
	if got := e.as(alice).list(); len(got.Pending) != 1 || got.Pending[0].DocType != "invoice" {
		t.Errorf("alice's queue: %+v", got.Pending)
	}
}

func TestUsersCannotTouchEachOthersItems(t *testing.T) {
	e := newEnv(t)
	id := e.scan("a.pdf", store.PendingItem{DocType: "invoice", ThumbnailPNG: []byte("png")})
	if err := os.WriteFile(filepath.Join(e.archiveDir, "x.pdf"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	b := e.as(bob)

	for _, tc := range []struct{ method, path string }{
		{"GET", "/api/pending/" + itoa(id) + "/file"},
		{"GET", "/api/pending/" + itoa(id) + "/pages"},
		{"GET", "/api/pending/" + itoa(id) + "/pages/1"},
		{"POST", "/api/pending/" + itoa(id) + "/delete-pages"},
		{"POST", "/api/pending/" + itoa(id) + "/rotate-pages"},
		{"POST", "/api/pending/" + itoa(id) + "/split"},
		{"GET", "/thumbnail/" + itoa(id)},
		{"POST", "/api/pending/" + itoa(id) + "/reject"},
		{"POST", "/api/pending/" + itoa(id) + "/retry"},
		{"DELETE", "/api/pending/" + itoa(id)},
	} {
		if rec := b.do(tc.method, tc.path, nil); rec.Code != http.StatusNotFound {
			t.Errorf("bob %s %s: status %d, want 404", tc.method, tc.path, rec.Code)
		}
	}
	rec := b.do("POST", "/api/pending/"+itoa(id)+"/accept", acceptRequest{Dir: "Stolen", Filename: "a.pdf"})
	if rec.Code != http.StatusNotFound {
		t.Errorf("bob accepting alice's item: status %d, want 404", rec.Code)
	}

	// Alice's item and file are exactly as she left them.
	if got := e.as(alice).list(); len(got.Pending) != 1 {
		t.Errorf("alice's item changed: %+v", got)
	}
	if _, err := os.Stat(filepath.Join(e.uploadDir, "a.pdf")); err != nil {
		t.Errorf("alice's file was touched: %v", err)
	}
}

func TestHandleAPIPendingIncludesProcessing(t *testing.T) {
	e := newEnv(t)
	if _, err := e.srv.App.DB.MarkProcessing(alice, "c.pdf"); err != nil {
		t.Fatal(err)
	}
	got := e.as(alice).list()
	if len(got.Processing) != 1 || got.Processing[0].SourcePath != "c.pdf" || len(got.Pending) != 0 {
		t.Errorf("unexpected response: %+v", got)
	}
}

func TestHandleAPIPendingSurfacesStageProgress(t *testing.T) {
	e := newEnv(t)
	e.srv.App.DB.MarkProcessing(alice, "c.pdf")
	if err := e.srv.App.DB.SetStage(alice, "c.pdf", "extract", "140 tokens generated (12s)", 0.34, `{"full_text": "Dear...`); err != nil {
		t.Fatal(err)
	}
	p := e.as(alice).list().Processing[0]
	if p.Stage != "extract" || p.StageDetail != "140 tokens generated (12s)" || p.StageProgress != 0.34 || p.StageOutput != `{"full_text": "Dear...` {
		t.Errorf("unexpected processing item: %+v", p)
	}
}

func TestHandleAPIPendingIncludesDateOptionsAndPrompts(t *testing.T) {
	e := newEnv(t)
	opts := `[{"date":"2025-03-25","label":"Briefdatum","probability":0.7,"filename":"20250325_A.pdf"},{"date":"","label":"No date","probability":0,"filename":"A.pdf"}]`
	prompts := `[{"name":"Dates and summary","model":"m1","text":"You are reading\nthe OCR text"},{"name":"Filename","model":"m1","text":"Propose a name"}]`
	e.scan("a.pdf", store.PendingItem{DateOptionsJSON: opts, PromptsJSON: prompts})

	rec := e.as(alice).get("/api/pending")
	var got pendingListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	p := got.Pending[0]
	if len(p.DateOptions) != 2 || p.DateOptions[0].Filename != "20250325_A.pdf" || p.DateOptions[0].Probability != 0.7 {
		t.Errorf("date options: %+v", p.DateOptions)
	}
	if len(p.Prompts) != 2 || p.Prompts[0].Name != "Dates and summary" || p.Prompts[0].Text != "You are reading\nthe OCR text" {
		t.Errorf("prompts: %+v", p.Prompts)
	}
	if !strings.Contains(rec.Body.String(), `"dateOptions"`) {
		t.Errorf("expected camelCase dateOptions: %s", rec.Body.String())
	}
}

func TestPendingDTOIncludesErrorStageAndCreatedAt(t *testing.T) {
	e := newEnv(t)
	e.scan("a.pdf", store.PendingItem{Error: "ollama returned an empty response", ErrorStage: "extract"})
	got := e.as(alice).list()
	if len(got.Errored) != 1 || got.Errored[0].ErrorStage != "extract" || got.Errored[0].CreatedAt == "" {
		t.Fatalf("got %+v", got.Errored)
	}
}

func TestHandleAPIPendingFileServesSourcePDF(t *testing.T) {
	e := newEnv(t)
	id := e.scan("scan.pdf", store.PendingItem{})

	rec := e.as(alice).get("/api/pending/" + itoa(id) + "/file")
	if rec.Code != 200 {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if rec.Body.String() != "%PDF-1.4 scan.pdf" {
		t.Errorf("unexpected body %q", rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/pdf") {
		t.Errorf("content-type = %q, want application/pdf", ct)
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.HasPrefix(cd, "inline") {
		t.Errorf("content-disposition = %q, want inline", cd)
	}
}

func TestHandleAPIPendingFileNotFound(t *testing.T) {
	e := newEnv(t)
	id, _ := e.srv.App.DB.InsertPending(alice, store.PendingItem{SourcePath: "gone.pdf"})
	for _, path := range []string{"/api/pending/999/file", "/api/pending/" + itoa(id) + "/file"} {
		if rec := e.as(alice).get(path); rec.Code != 404 {
			t.Errorf("%s: status = %d, want 404", path, rec.Code)
		}
	}
}

// onePagePDF is a tiny single-page PDF (200x200pt) that MuPDF can render.
const onePagePDF = `%PDF-1.4
1 0 obj
<< /Type /Catalog /Pages 2 0 R >>
endobj
2 0 obj
<< /Type /Pages /Kids [3 0 R] /Count 1 >>
endobj
3 0 obj
<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] >>
endobj
trailer
<< /Root 1 0 R >>
%%EOF
`

func TestPendingPagesAreServedAsImages(t *testing.T) {
	e := newEnv(t)
	id := e.scan("scan.pdf", store.PendingItem{})
	if err := os.WriteFile(filepath.Join(e.uploadDir, "scan.pdf"), []byte(onePagePDF), 0o644); err != nil {
		t.Fatal(err)
	}
	a := e.as(alice)

	rec := a.get("/api/pending/" + itoa(id) + "/pages")
	var pages pagesResponse
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &pages) != nil || pages.Count != 1 || pages.Version == "" {
		t.Fatalf("pages: status %d, body %s", rec.Code, rec.Body.String())
	}

	rec = a.get("/api/pending/" + itoa(id) + "/pages/1")
	if rec.Code != 200 {
		t.Fatalf("page 1: status %d, body %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/jpeg" {
		t.Errorf("content-type = %q, want image/jpeg", ct)
	}
	if _, err := jpeg.Decode(rec.Body); err != nil {
		t.Errorf("page 1 is not a JPEG: %v", err)
	}

	for path, want := range map[string]int{
		"/api/pending/" + itoa(id) + "/pages/2": 404,
		"/api/pending/" + itoa(id) + "/pages/0": 400,
		"/api/pending/" + itoa(id) + "/pages/x": 400,
		"/api/pending/999/pages":                404,
	} {
		if rec := a.get(path); rec.Code != want {
			t.Errorf("%s: status %d, want %d", path, rec.Code, want)
		}
	}
}

// --- accepting ---

func TestHandleAPIAcceptMovesFileAndRecordsCorrection(t *testing.T) {
	e := newEnv(t)
	id := e.scan("scan.pdf", store.PendingItem{
		DocType: "invoice", SuggestedDir: "Finance", SuggestedFilename: "guess.pdf", ExtractedText: "some invoice text",
	})

	rec := e.as(alice).do("POST", "/api/pending/"+itoa(id)+"/accept", acceptRequest{Dir: "Finance/Invoices", Filename: "2026-01-01_Acme.pdf"})
	if rec.Code != 204 {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}

	dest := filepath.Join(e.archiveDir, "Finance/Invoices", "2026-01-01_Acme.pdf")
	if b, err := os.ReadFile(dest); err != nil || string(b) != "%PDF-1.4 scan.pdf" {
		t.Fatalf("expected the file moved to %s: %q, %v", dest, b, err)
	}
	if _, err := os.Stat(filepath.Join(e.uploadDir, "scan.pdf")); !os.IsNotExist(err) {
		t.Errorf("expected source removed, stat err = %v", err)
	}

	db := e.srv.App.DB
	corrections, _ := db.AllCorrections(alice)
	if len(corrections) != 1 || corrections[0].FinalFilename != "2026-01-01_Acme.pdf" || corrections[0].FinalDir != "Finance/Invoices" {
		t.Errorf("expected a correction recorded, got %+v", corrections)
	}
	if other, _ := db.AllCorrections(bob); len(other) != 0 {
		t.Error("the correction must belong to alice only")
	}
	cat, _ := db.AllCatalogEntries(alice)
	if len(cat) != 1 || cat[0].Path != "Finance/Invoices/2026-01-01_Acme.pdf" || cat[0].Dir != "Finance/Invoices" {
		t.Errorf("catalog = %+v", cat)
	}
	item, _ := db.PendingByID(alice, id)
	if item.Status != "accepted" {
		t.Errorf("expected status accepted, got %q", item.Status)
	}
}

func TestHandleAPIAcceptIntoTheArchiveRoot(t *testing.T) {
	e := newEnv(t)
	id := e.scan("scan.pdf", store.PendingItem{})
	rec := e.as(alice).do("POST", "/api/pending/"+itoa(id)+"/accept", acceptRequest{Dir: "", Filename: "x.pdf"})
	if rec.Code != 204 {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(e.archiveDir, "x.pdf")); err != nil {
		t.Error(err)
	}
	if cat, _ := e.srv.App.DB.AllCatalogEntries(alice); len(cat) != 1 || cat[0].Dir != "." || cat[0].Path != "x.pdf" {
		t.Errorf("catalog = %+v", cat)
	}
}

func TestHandleAPIAcceptConflictWhenDestExists(t *testing.T) {
	e := newEnv(t)
	id := e.scan("scan.pdf", store.PendingItem{})
	os.MkdirAll(filepath.Join(e.archiveDir, "Finance"), 0o755)
	os.WriteFile(filepath.Join(e.archiveDir, "Finance", "taken.pdf"), []byte("existing"), 0o644)

	rec := e.as(alice).do("POST", "/api/pending/"+itoa(id)+"/accept", acceptRequest{Dir: "Finance", Filename: "taken.pdf"})
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409 (body: %s)", rec.Code, rec.Body.String())
	}
	if b, _ := os.ReadFile(filepath.Join(e.archiveDir, "Finance", "taken.pdf")); string(b) != "existing" {
		t.Error("the existing file must not be overwritten")
	}
	if _, err := os.Stat(filepath.Join(e.uploadDir, "scan.pdf")); err != nil {
		t.Error("the source must stay when the move is refused")
	}
}

func TestHandleAPIAcceptRefusesPathsThatEscapeTheArchive(t *testing.T) {
	e := newEnv(t)
	id := e.scan("scan.pdf", store.PendingItem{})
	outside := filepath.Join(filepath.Dir(e.archiveDir), "escaped")
	for name, req := range map[string]acceptRequest{
		"dir ..":             {Dir: "../escaped", Filename: "x.pdf"},
		"deep dir ..":        {Dir: "a/../../escaped", Filename: "x.pdf"},
		"filename ..":        {Dir: "", Filename: "../x.pdf"},
		"filename with path": {Dir: "", Filename: "sub/x.pdf"},
		"backslash":          {Dir: "", Filename: `a\x.pdf`},
		"empty filename":     {Dir: "A", Filename: "  "},
	} {
		rec := e.as(alice).do("POST", "/api/pending/"+itoa(id)+"/accept", req)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400 (%s)", name, rec.Code, rec.Body.String())
		}
	}
	if _, err := os.Stat(outside); err == nil {
		t.Error("something was created outside the archive")
	}
	if _, err := os.Stat(filepath.Join(e.uploadDir, "scan.pdf")); err != nil {
		t.Error("the source must be untouched")
	}
}

func TestHandleAPIAcceptWhenTheFoldersAreNotAvailable(t *testing.T) {
	e := newEnv(t)
	db := e.srv.App.DB
	id, _ := db.InsertPending(bob, store.PendingItem{SourcePath: "scan.pdf"}) // bob has no folders
	rec := e.as(bob).do("POST", "/api/pending/"+itoa(id)+"/accept", acceptRequest{Dir: "A", Filename: "x.pdf"})
	if rec.Code != http.StatusConflict {
		t.Errorf("status %d, want 409", rec.Code)
	}
}

// --- ownCloud ---

func ownCloudServer(t *testing.T) (url, dir string) {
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

func putOwnCloudSettings(t *testing.T, c *client, url string) {
	t.Helper()
	rec := c.do("PUT", "/api/settings", settingsDTO{
		Uploads:  []folderDTO{{Kind: "owncloud", Path: "Scans"}},
		Archives: []folderDTO{{Kind: "owncloud", Path: "Archive"}},
		OwnCloud: ownCloudDTO{URL: url, Username: "alice", Password: "app-pw"},
	})
	if rec.Code != 200 {
		t.Fatalf("PUT /api/settings: %d %s", rec.Code, rec.Body.String())
	}
}

// The whole round trip with both folders in ownCloud: a scan lands in the
// upload folder, is previewed, then accepted into the archive folder.
func TestAcceptFromAndIntoOwnCloud(t *testing.T) {
	url, dir := ownCloudServer(t)
	os.MkdirAll(filepath.Join(dir, "Archive", "Finance"), 0o755)
	e := newEnv(t)
	b := e.as(bob)
	putOwnCloudSettings(t, b, url)

	os.WriteFile(filepath.Join(dir, "Scans", "scan.pdf"), []byte("%PDF-1.4 from owncloud"), 0o644)
	id, _ := e.srv.App.DB.InsertPending(bob, store.PendingItem{SourcePath: "scan.pdf", DocType: "invoice"})

	// The preview is proxied from ownCloud.
	rec := b.get("/api/pending/" + itoa(id) + "/file")
	if rec.Code != 200 || rec.Body.String() != "%PDF-1.4 from owncloud" {
		t.Fatalf("preview: %d %q", rec.Code, rec.Body.String())
	}
	rangeReq := httptest.NewRequest("GET", "/api/pending/"+itoa(id)+"/file", nil)
	rangeReq.AddCookie(b.cookie)
	rangeReq.Header.Set("Range", "bytes=0-7")
	rangeRec := httptest.NewRecorder()
	e.h.ServeHTTP(rangeRec, rangeReq)
	if rangeRec.Code != http.StatusPartialContent || rangeRec.Body.String() != "%PDF-1.4" {
		t.Errorf("range request: %d %q", rangeRec.Code, rangeRec.Body.String())
	}

	rec = b.do("POST", "/api/pending/"+itoa(id)+"/accept", acceptRequest{Dir: "Finance", Filename: "20250101_Bank.pdf"})
	if rec.Code != 204 {
		t.Fatalf("accept: %d %s", rec.Code, rec.Body.String())
	}
	if data, err := os.ReadFile(filepath.Join(dir, "Archive", "Finance", "20250101_Bank.pdf")); err != nil || string(data) != "%PDF-1.4 from owncloud" {
		t.Errorf("file in the ownCloud archive: %q, %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "Scans", "scan.pdf")); !os.IsNotExist(err) {
		t.Error("the scan should be gone from the ownCloud upload folder")
	}
}

func TestAcceptFromALocalUploadFolderIntoAnOwnCloudArchive(t *testing.T) {
	url, dir := ownCloudServer(t)
	os.MkdirAll(filepath.Join(dir, "Archive"), 0o755)
	e := newEnv(t)
	c := e.as(alice)
	rec := c.do("PUT", "/api/settings", settingsDTO{
		Uploads:  []folderDTO{{Kind: "local", Path: e.uploadDir}},
		Archives: []folderDTO{{Kind: "owncloud", Path: "Archive"}},
		OwnCloud: ownCloudDTO{URL: url, Username: "alice", Password: "app-pw"},
	})
	if rec.Code != 200 {
		t.Fatalf("settings: %d %s", rec.Code, rec.Body.String())
	}
	id := e.scan("scan.pdf", store.PendingItem{})

	rec = c.do("POST", "/api/pending/"+itoa(id)+"/accept", acceptRequest{Dir: "New Folder", Filename: "Büro.pdf"})
	if rec.Code != 204 {
		t.Fatalf("accept: %d %s", rec.Code, rec.Body.String())
	}
	if data, err := os.ReadFile(filepath.Join(dir, "Archive", "New Folder", "Büro.pdf")); err != nil || string(data) != "%PDF-1.4 scan.pdf" {
		t.Errorf("file in the ownCloud archive: %q, %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(e.uploadDir, "scan.pdf")); !os.IsNotExist(err) {
		t.Error("the local scan should be moved away")
	}
}

func TestArchiveBrowsingAndDownloadsWorkForAnOwnCloudArchive(t *testing.T) {
	url, dir := ownCloudServer(t)
	os.MkdirAll(filepath.Join(dir, "Archive", "Finance"), 0o755)
	os.WriteFile(filepath.Join(dir, "Archive", "Finance", "a b.pdf"), []byte("%PDF-1.4 abc"), 0o644)
	e := newEnv(t)
	b := e.as(bob)
	putOwnCloudSettings(t, b, url)

	var res archiveBrowseResponse
	rec := b.get("/api/archive/browse?path=Finance")
	if rec.Code != 200 {
		t.Fatalf("browse: %d %s", rec.Code, rec.Body.String())
	}
	json.Unmarshal(rec.Body.Bytes(), &res)
	if len(res.Entries) != 1 || res.Entries[0].Name != "a b.pdf" || res.Entries[0].Size != 12 || res.Parent != "" {
		t.Errorf("browse = %+v", res)
	}

	rec = b.get("/api/archive/file?path=Finance/a%20b.pdf&download=1")
	if rec.Code != 200 || rec.Body.String() != "%PDF-1.4 abc" || !strings.HasPrefix(rec.Header().Get("Content-Disposition"), "attachment") {
		t.Errorf("download: %d %q %q", rec.Code, rec.Body.String(), rec.Header().Get("Content-Disposition"))
	}
}

func TestSettingsWithOwnCloudNeverReturnTheStoredPassword(t *testing.T) {
	url, dir := ownCloudServer(t)
	os.MkdirAll(filepath.Join(dir, "Archive"), 0o755)
	e := newEnv(t)
	b := e.as(bob)
	putOwnCloudSettings(t, b, url)

	rec := b.get("/api/settings")
	if strings.Contains(rec.Body.String(), "app-pw") {
		t.Fatalf("the password is in the response: %s", rec.Body.String())
	}
	var got settingsDTO
	json.Unmarshal(rec.Body.Bytes(), &got)
	if !got.OwnCloud.PasswordSet || got.OwnCloud.URL != url || got.OwnCloud.Username != "alice" || len(got.Uploads) != 1 || got.Uploads[0].Kind != "owncloud" || !got.Configured {
		t.Errorf("settings = %+v", got)
	}

	// Bob's password is not visible to alice either.
	if got := e.as(alice).get("/api/settings"); strings.Contains(got.Body.String(), "owncloud.example") || strings.Contains(got.Body.String(), url) {
		t.Error("alice sees bob's ownCloud connection")
	}

	// Saving again without the password field keeps working.
	rec = b.do("PUT", "/api/settings", settingsDTO{
		Uploads:  []folderDTO{{Kind: "owncloud", Path: "Scans"}},
		Archives: []folderDTO{{Kind: "owncloud", Path: "Archive"}},
		OwnCloud: ownCloudDTO{URL: url, Username: "alice"},
	})
	if rec.Code != 200 {
		t.Errorf("saving with the stored password: %d %s", rec.Code, rec.Body.String())
	}
}

func TestPutSettingsWithAWrongOwnCloudPasswordIsRejected(t *testing.T) {
	url, dir := ownCloudServer(t)
	os.MkdirAll(filepath.Join(dir, "Archive"), 0o755)
	e := newEnv(t)
	rec := e.as(bob).do("PUT", "/api/settings", settingsDTO{
		Uploads:  []folderDTO{{Kind: "owncloud", Path: "Scans"}},
		Archives: []folderDTO{{Kind: "owncloud", Path: "Archive"}},
		OwnCloud: ownCloudDTO{URL: url, Username: "alice", Password: "wrong"},
	})
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "app password") {
		t.Errorf("status %d: %s", rec.Code, rec.Body.String())
	}
	if rec := e.as(bob).get("/api/settings"); strings.Contains(rec.Body.String(), `"configured":true`) {
		t.Error("nothing should have been saved")
	}
}

// --- rejecting, retrying, reprocessing ---

func TestHandleAPIReject(t *testing.T) {
	e := newEnv(t)
	id := e.scan("a.pdf", store.PendingItem{})
	if rec := e.as(alice).do("POST", "/api/pending/"+itoa(id)+"/reject", nil); rec.Code != 204 {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if item, _ := e.srv.App.DB.PendingByID(alice, id); item.Status != "rejected" {
		t.Errorf("expected status rejected, got %q", item.Status)
	}
	if rec := e.as(alice).do("POST", "/api/pending/999/reject", nil); rec.Code != 404 {
		t.Errorf("rejecting a missing item: status %d, want 404", rec.Code)
	}
}

func TestHandleAPIDeletePendingRemovesTheFileAndTheItem(t *testing.T) {
	e := newEnv(t)
	c := e.as(alice)
	db := e.srv.App.DB
	ready := e.scan("ready.pdf", store.PendingItem{DocType: "invoice"})
	failed := e.scan("failed.pdf", store.PendingItem{Error: "OCR unreachable"})
	setAside := e.scan("set-aside.pdf", store.PendingItem{})
	db.ResolvePending(alice, setAside, "rejected")

	for name, id := range map[string]int64{"ready.pdf": ready, "failed.pdf": failed, "set-aside.pdf": setAside} {
		if rec := c.do("DELETE", "/api/pending/"+itoa(id), nil); rec.Code != http.StatusNoContent {
			t.Fatalf("delete %s: status %d, body %s", name, rec.Code, rec.Body.String())
		}
		if _, err := os.Stat(filepath.Join(e.uploadDir, name)); !os.IsNotExist(err) {
			t.Errorf("%s should be gone from the upload folder, stat err = %v", name, err)
		}
		if _, err := db.PendingByID(alice, id); err == nil {
			t.Errorf("%s should be gone from the queue", name)
		}
	}
	if got := c.list(); len(got.Pending)+len(got.Errored)+len(got.Rejected) != 0 {
		t.Errorf("queue should be empty, got %+v", got)
	}
	if rec := c.do("DELETE", "/api/pending/999", nil); rec.Code != http.StatusNotFound {
		t.Errorf("deleting a missing item: status %d, want 404", rec.Code)
	}
}

func TestHandleAPIDeleteRejectedDeletesOnlyTheNotFiledList(t *testing.T) {
	e := newEnv(t)
	c := e.as(alice)
	db := e.srv.App.DB
	for _, name := range []string{"r1.pdf", "r2.pdf", "gone.pdf"} {
		db.ResolvePending(alice, e.scan(name, store.PendingItem{}), "rejected")
	}
	os.Remove(filepath.Join(e.uploadDir, "gone.pdf"))
	keep := e.scan("keep.pdf", store.PendingItem{DocType: "invoice"})
	failed := e.scan("failed.pdf", store.PendingItem{Error: "OCR unreachable"})

	rec := c.do("POST", "/api/pending/delete-rejected", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, body %s", rec.Code, rec.Body.String())
	}
	var got deleteRejectedResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Deleted != 3 || got.Failed != 0 {
		t.Errorf("response = %+v, want 3 deleted, 0 failed", got)
	}
	for _, name := range []string{"r1.pdf", "r2.pdf"} {
		if _, err := os.Stat(filepath.Join(e.uploadDir, name)); !os.IsNotExist(err) {
			t.Errorf("%s should be deleted, stat err = %v", name, err)
		}
	}
	list := c.list()
	if len(list.Rejected) != 0 || len(list.Pending) != 1 || len(list.Errored) != 1 {
		t.Errorf("only the Not filed list should be emptied, got %+v", list)
	}
	for name, id := range map[string]int64{"keep.pdf": keep, "failed.pdf": failed} {
		if _, err := os.Stat(filepath.Join(e.uploadDir, name)); err != nil {
			t.Errorf("%s must not be touched: %v", name, err)
		}
		if _, err := db.PendingByID(alice, id); err != nil {
			t.Errorf("%s must stay in the queue: %v", name, err)
		}
	}
}

func TestHandleAPIDeleteRejectedLeavesOtherUsersAlone(t *testing.T) {
	e := newEnv(t)
	id := e.scan("a.pdf", store.PendingItem{})
	e.srv.App.DB.ResolvePending(alice, id, "rejected")
	// Bob has no folders set up, so the request can't touch anything.
	e.as(bob).do("POST", "/api/pending/delete-rejected", nil)
	if got := e.as(alice).list(); len(got.Rejected) != 1 {
		t.Errorf("alice's Not filed list changed: %+v", got)
	}
	if _, err := os.Stat(filepath.Join(e.uploadDir, "a.pdf")); err != nil {
		t.Errorf("alice's file was touched: %v", err)
	}
}

func TestHandleAPIDeletePendingWhenTheFileIsAlreadyGone(t *testing.T) {
	e := newEnv(t)
	id := e.scan("a.pdf", store.PendingItem{})
	os.Remove(filepath.Join(e.uploadDir, "a.pdf"))
	if rec := e.as(alice).do("DELETE", "/api/pending/"+itoa(id), nil); rec.Code != http.StatusNoContent {
		t.Fatalf("status %d, body %s", rec.Code, rec.Body.String())
	}
	if _, err := e.srv.App.DB.PendingByID(alice, id); err == nil {
		t.Error("the item should be gone from the queue")
	}
}

func TestHandleAPIDeletePendingRefusesItemsBeingReadOrFiled(t *testing.T) {
	e := newEnv(t)
	c := e.as(alice)
	db := e.srv.App.DB

	busy := e.scan("busy.pdf", store.PendingItem{})
	db.MarkProcessing(alice, "busy.pdf")
	filed := e.scan("filed.pdf", store.PendingItem{})
	db.MarkAccepted(alice, filed, "Invoices/filed.pdf", 0)

	for name, id := range map[string]int64{"busy.pdf": busy, "filed.pdf": filed} {
		if rec := c.do("DELETE", "/api/pending/"+itoa(id), nil); rec.Code != http.StatusConflict {
			t.Errorf("delete %s: status %d, want 409", name, rec.Code)
		}
		if _, err := os.Stat(filepath.Join(e.uploadDir, name)); err != nil {
			t.Errorf("%s must not be touched: %v", name, err)
		}
		if _, err := db.PendingByID(alice, id); err != nil {
			t.Errorf("%s must stay in the queue: %v", name, err)
		}
	}
}

type processed struct{ user, rel string }

func recordHandler(srv *Server) chan processed {
	ch := make(chan processed, 10)
	srv.App.SetHandler(func(ctx context.Context, user, rel string) { ch <- processed{user, rel} })
	return ch
}

func TestHandleAPIRetryTriggersReprocessing(t *testing.T) {
	e := newEnv(t)
	id := e.scan("scan.pdf", store.PendingItem{Error: "boom", ErrorStage: "extract"})
	reprocessed := recordHandler(e.srv)

	if rec := e.as(alice).do("POST", "/api/pending/"+itoa(id)+"/retry", nil); rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	select {
	case got := <-reprocessed:
		if got != (processed{alice, "scan.pdf"}) {
			t.Errorf("got %+v", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("expected retry to trigger reprocessing of the source file")
	}
}

func TestHandleAPIRetryReprocessesPendingSuggestion(t *testing.T) {
	e := newEnv(t)
	id := e.scan("scan.pdf", store.PendingItem{DocType: "invoice", SuggestedDir: "Wrong"})
	reprocessed := recordHandler(e.srv)
	post := func() int {
		return e.as(alice).do("POST", "/api/pending/"+itoa(id)+"/retry", nil).Code
	}
	if code := post(); code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", code)
	}
	select {
	case <-reprocessed:
	case <-time.After(3 * time.Second):
		t.Fatal("expected reprocessing to start")
	}

	// The row is already "processing" by the time the response returns...
	if item, _ := e.srv.App.DB.PendingByID(alice, id); item.Status != "processing" {
		t.Errorf("status = %q, want processing", item.Status)
	}
	// ...so a second click while it runs is rejected instead of racing.
	if code := post(); code != http.StatusConflict {
		t.Errorf("second retry status = %d, want 409", code)
	}
	select {
	case <-reprocessed:
		t.Error("second retry must not start another run")
	case <-time.After(100 * time.Millisecond):
	}
}

func TestHandleAPIRetryFailsWhenSourceFileGone(t *testing.T) {
	e := newEnv(t)
	id, _ := e.srv.App.DB.InsertPending(alice, store.PendingItem{SourcePath: "gone.pdf", Error: "boom"})
	called := recordHandler(e.srv)

	rec := e.as(alice).do("POST", "/api/pending/"+itoa(id)+"/retry", nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 for a missing source file, got %d (%s)", rec.Code, rec.Body.String())
	}
	select {
	case <-called:
		t.Error("handler should not be invoked for a missing source file")
	case <-time.After(200 * time.Millisecond):
	}
}

func TestHandleAPIRetryNotFound(t *testing.T) {
	e := newEnv(t)
	if rec := e.as(alice).do("POST", "/api/pending/9999/retry", nil); rec.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", rec.Code)
	}
}

func TestRejectedItemsListedAndReprocessable(t *testing.T) {
	e := newEnv(t)
	id := e.scan("scan.pdf", store.PendingItem{DocType: "invoice"})
	c := e.as(alice)
	if rec := c.do("POST", "/api/pending/"+itoa(id)+"/reject", nil); rec.Code != 204 {
		t.Fatalf("reject status = %d", rec.Code)
	}
	if got := c.list(); len(got.Pending) != 0 || len(got.Rejected) != 1 || got.Rejected[0].ID != id {
		t.Fatalf("expected the item under rejected only, got %+v", got)
	}

	reprocessed := recordHandler(e.srv)
	if rec := c.do("POST", "/api/pending/"+itoa(id)+"/retry", nil); rec.Code != http.StatusAccepted {
		t.Fatalf("retry status = %d, body = %s", rec.Code, rec.Body.String())
	}
	select {
	case <-reprocessed:
	case <-time.After(3 * time.Second):
		t.Fatal("expected reprocessing to start")
	}
	if got := c.list(); len(got.Rejected) != 0 || len(got.Processing) != 1 {
		t.Errorf("expected the item to move from rejected to processing, got %+v", got)
	}
}

func TestHandleAPIReprocessAll(t *testing.T) {
	e := newEnv(t)
	db := e.srv.App.DB
	e.scan("ready.pdf", store.PendingItem{DocType: "invoice"})
	e.scan("failed.pdf", store.PendingItem{Error: "boom"})
	rejID := e.scan("rejected.pdf", store.PendingItem{})
	db.ResolvePending(alice, rejID, "rejected")
	os.WriteFile(filepath.Join(e.uploadDir, "busy.pdf"), []byte("x"), 0o644)
	db.MarkProcessing(alice, "busy.pdf")
	db.InsertPending(alice, store.PendingItem{SourcePath: "gone.pdf", DocType: "invoice"}) // no file
	bobID, _ := db.InsertPending(bob, store.PendingItem{SourcePath: "bobs.pdf"})

	var mu sync.Mutex
	var order []processed
	done := make(chan struct{})
	e.srv.App.SetHandler(func(ctx context.Context, user, rel string) {
		mu.Lock()
		order = append(order, processed{user, rel})
		n := len(order)
		mu.Unlock()
		if n == 2 {
			close(done)
		}
	})

	rec := e.as(alice).do("POST", "/api/pending/reprocess-all", nil)
	if rec.Code != 200 {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var got reprocessAllResponse
	json.Unmarshal(rec.Body.Bytes(), &got)
	if got.Started != 2 || got.Skipped != 1 {
		t.Errorf("got %+v, want started 2, skipped 1", got)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("expected both items to be reprocessed")
	}
	mu.Lock()
	defer mu.Unlock()
	if order[0] != (processed{alice, "ready.pdf"}) || order[1] != (processed{alice, "failed.pdf"}) {
		t.Errorf("expected ready then failed, one at a time, for alice: %v", order)
	}
	if processing, _ := db.PendingByStatus(alice, "processing"); len(processing) != 3 {
		t.Errorf("processing = %d items, want 3", len(processing))
	}
	if r, _ := db.PendingByStatus(alice, "rejected"); len(r) != 1 {
		t.Errorf("rejected item must stay rejected, got %d", len(r))
	}
	if item, _ := db.PendingByID(bob, bobID); item.Status != "pending" {
		t.Error("bob's items must not be reprocessed by alice")
	}
}

// --- archive ---

func TestHandleAPIArchiveStatusAndSync(t *testing.T) {
	e := newEnv(t)
	c := e.as(alice)
	// Saving the folders started an index run of the (empty) archive; let it finish.
	u := e.srv.App.User(alice)
	for i := 0; i < 300 && u.Tracker.Snapshot().Running; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	rec := c.get("/api/archive/status")
	if rec.Code != 200 {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var status archiveStatusDTO
	json.Unmarshal(rec.Body.Bytes(), &status)
	if status.CatalogCount != 0 || status.Running || status.Archive != e.archiveDir {
		t.Errorf("unexpected initial status: %+v", status)
	}
	if rec := c.do("POST", "/api/archive/sync", nil); rec.Code != 200 {
		t.Fatalf("sync status = %d, body = %s", rec.Code, rec.Body.String())
	}
}

func TestArchiveScanShowsHowManyDocumentsAreNotIndexed(t *testing.T) {
	e := newEnv(t)
	c := e.as(alice)
	u := e.srv.App.User(alice)
	status := func() archiveStatusDTO {
		var s archiveStatusDTO
		json.Unmarshal(c.get("/api/archive/status").Body.Bytes(), &s)
		return s
	}
	waitIdle := func() {
		for i := 0; i < 300 && (u.Tracker.Snapshot().Running || u.Tracker.Snapshot().Scanning); i++ {
			time.Sleep(10 * time.Millisecond)
		}
	}
	waitIdle()
	os.WriteFile(filepath.Join(e.archiveDir, "a.pdf"), []byte("a"), 0o644)
	os.WriteFile(filepath.Join(e.archiveDir, "b.pdf"), []byte("b"), 0o644)
	os.WriteFile(filepath.Join(e.archiveDir, "notes.txt"), []byte("c"), 0o644) // not a PDF: not counted
	e.srv.App.DB.InsertCatalogEntry(alice, store.CatalogEntry{Path: "a.pdf", Dir: ".", Filename: "a.pdf", EmbeddingSource: "content"})

	if rec := c.do("POST", "/api/archive/scan", nil); rec.Code != 200 {
		t.Fatalf("scan = %d, body = %s", rec.Code, rec.Body.String())
	}
	waitIdle()
	if s := status(); !s.Scanned || s.Files != 2 || s.Indexed != 1 || s.NotIndexed != 1 {
		t.Errorf("after scan: %+v", s)
	}

	// Pause, resume and stop with nothing running are harmless.
	for _, action := range []string{"pause", "resume", "stop"} {
		if rec := c.do("POST", "/api/archive/"+action, nil); rec.Code != 200 {
			t.Errorf("%s = %d", action, rec.Code)
		}
	}
	if rec := c.do("POST", "/api/archive/index", map[string]string{"mode": "bogus"}); rec.Code != 400 {
		t.Errorf("unknown mode = %d, want 400", rec.Code)
	}
}

func TestArchiveCountsAreThePersonsOwn(t *testing.T) {
	e := newEnv(t)
	e.srv.App.DB.InsertCatalogEntry(alice, store.CatalogEntry{Path: "a.pdf", Dir: ".", Filename: "a.pdf", EmbeddingSource: "path"})
	var a, b archiveStatusDTO
	json.Unmarshal(e.as(alice).get("/api/archive/status").Body.Bytes(), &a)
	json.Unmarshal(e.as(bob).get("/api/archive/status").Body.Bytes(), &b)
	if a.CatalogCount != 1 || b.CatalogCount != 0 {
		t.Errorf("alice %d, bob %d", a.CatalogCount, b.CatalogCount)
	}
}

func TestPurgeEmptiesOnlyTheCallersIndexAndReindexes(t *testing.T) {
	e := newEnv(t)
	u := e.srv.App.User(alice)
	waitIdle := func() {
		for i := 0; i < 300 && u.Tracker.Snapshot().Running; i++ {
			time.Sleep(10 * time.Millisecond)
		}
	}
	waitIdle()
	e.srv.App.DB.InsertCatalogEntry(alice, store.CatalogEntry{Path: "a.pdf", Dir: ".", Filename: "a.pdf", ContentText: "text", EmbeddingSource: "content"})
	e.srv.App.DB.InsertCatalogEntry(bob, store.CatalogEntry{Path: "b.pdf", Dir: ".", Filename: "b.pdf", EmbeddingSource: "path"})

	var before archiveStatusDTO
	json.Unmarshal(e.as(alice).get("/api/archive/status").Body.Bytes(), &before)
	if before.CatalogCount != 1 || before.CatalogBytes == 0 {
		t.Fatalf("before purge: %+v", before)
	}

	rec := e.as(alice).do("POST", "/api/archive/purge", nil)
	if rec.Code != 200 {
		t.Fatalf("purge = %d, body = %s", rec.Code, rec.Body.String())
	}
	waitIdle()
	if !u.Tracker.Snapshot().HasRunOnce {
		t.Error("purging did not start indexing again")
	}
	var after archiveStatusDTO
	json.Unmarshal(e.as(alice).get("/api/archive/status").Body.Bytes(), &after)
	if after.CatalogCount != 0 || after.CatalogBytes != 0 {
		t.Errorf("after purge (empty archive re-indexed): %+v", after)
	}
	if n, _ := e.srv.App.DB.CatalogCount(bob); n != 1 {
		t.Errorf("bob's index has %d entries, want 1", n)
	}
	// Without an archive there is nothing to re-index, but purging still works.
	if rec := e.as(bob).do("POST", "/api/archive/purge", nil); rec.Code != 200 {
		t.Errorf("purge without archive = %d", rec.Code)
	}
}

func TestHandleAPIArchiveBrowseAndFile(t *testing.T) {
	e := newEnv(t)
	os.MkdirAll(filepath.Join(e.archiveDir, "Finance", "2025"), 0o755)
	os.WriteFile(filepath.Join(e.archiveDir, "Finance", "a.pdf"), []byte("%PDF-1.4 a"), 0o644)
	os.WriteFile(filepath.Join(e.archiveDir, "Finance", "2025", "b.pdf"), []byte("12345"), 0o644)
	os.WriteFile(filepath.Join(e.archiveDir, ".hidden"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(e.archiveDir, "notes.html"), []byte("<script>alert(1)</script>"), 0o644)
	c := e.as(alice)

	var root archiveBrowseResponse
	json.Unmarshal(c.get("/api/archive/browse").Body.Bytes(), &root)
	if len(root.Entries) != 2 || root.Entries[0].Name != "Finance" || !root.Entries[0].IsDir || root.Entries[1].Name != "notes.html" {
		t.Fatalf("root = %+v", root)
	}
	if root.Entries[0].FileCount != 2 || root.Entries[0].DirSize != 15 {
		t.Errorf("folder stats = %+v", root.Entries[0])
	}

	var sub archiveBrowseResponse
	json.Unmarshal(c.get("/api/archive/browse?path=Finance").Body.Bytes(), &sub)
	if sub.Parent != "" || sub.Path != "Finance" || len(sub.Entries) != 2 {
		t.Errorf("sub = %+v", sub)
	}

	if rec := c.get("/api/archive/file?path=Finance/a.pdf"); rec.Code != 200 || rec.Body.String() != "%PDF-1.4 a" ||
		!strings.HasPrefix(rec.Header().Get("Content-Disposition"), "inline") {
		t.Errorf("file: %d %q %q", rec.Code, rec.Body.String(), rec.Header().Get("Content-Disposition"))
	}
	if rec := c.get("/api/archive/file?path=Finance/a.pdf&download=1"); !strings.HasPrefix(rec.Header().Get("Content-Disposition"), "attachment") {
		t.Errorf("download should be an attachment: %q", rec.Header().Get("Content-Disposition"))
	}
	if rec := c.get("/api/archive/file?path=notes.html"); !strings.HasPrefix(rec.Header().Get("Content-Disposition"), "attachment") {
		t.Errorf("an HTML file must never be displayed inline: %q", rec.Header().Get("Content-Disposition"))
	}
	if rec := c.get("/api/archive/file?path=missing.pdf"); rec.Code != 404 {
		t.Errorf("missing file: %d", rec.Code)
	}
	if rec := c.get("/api/archive/file"); rec.Code != 400 {
		t.Errorf("no path: %d", rec.Code)
	}
}

func TestArchiveBrowseShowsWhatIsIndexed(t *testing.T) {
	e := newEnv(t)
	c := e.as(alice)
	u := e.srv.App.User(alice)
	for i := 0; i < 300 && u.Tracker.Snapshot().Running; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	for _, p := range []string{"All/a.pdf", "All/b.pdf", "Some/a.pdf", "Some/deep/b.pdf", "None/a.pdf", "top.pdf", "name.pdf"} {
		os.MkdirAll(filepath.Join(e.archiveDir, filepath.Dir(p)), 0o755)
		os.WriteFile(filepath.Join(e.archiveDir, p), []byte("x"), 0o644)
	}
	os.MkdirAll(filepath.Join(e.archiveDir, "Empty"), 0o755)
	db := e.srv.App.DB
	for _, p := range []string{"All/a.pdf", "All/b.pdf", "Some/deep/b.pdf"} {
		db.InsertCatalogEntry(alice, store.CatalogEntry{Path: p, Dir: filepath.Dir(p), Filename: filepath.Base(p), EmbeddingSource: "content"})
	}
	db.InsertCatalogEntry(alice, store.CatalogEntry{Path: "name.pdf", Dir: ".", Filename: "name.pdf", EmbeddingSource: "path"})

	var got archiveBrowseResponse
	json.Unmarshal(c.get("/api/archive/browse").Body.Bytes(), &got)
	byName := map[string]archiveEntryDTO{}
	for _, en := range got.Entries {
		byName[en.Name] = en
	}
	for name, want := range map[string]string{"All": "indexed", "Some": "partial", "None": "none", "Empty": "", "top.pdf": "none", "name.pdf": "indexed"} {
		if byName[name].Index != want {
			t.Errorf("%s: index %q, want %q", name, byName[name].Index, want)
		}
	}
	if s := byName["Some"]; s.IndexedFiles != 1 || s.TotalFiles != 2 {
		t.Errorf("Some: %d of %d", s.IndexedFiles, s.TotalFiles)
	}
	if !byName["name.pdf"].NameOnly || byName["top.pdf"].NameOnly {
		t.Error("name-only flag is wrong")
	}
	// The review cards skip all of this.
	var bare archiveBrowseResponse
	json.Unmarshal(c.get("/api/archive/browse?stats=0").Body.Bytes(), &bare)
	for _, en := range bare.Entries {
		if en.Index != "" {
			t.Errorf("%s has an index state without stats", en.Name)
		}
	}
}

func TestArchiveBrowseAndStatsShowHowLongProcessingTook(t *testing.T) {
	e := newEnv(t)
	c := e.as(alice)
	u := e.srv.App.User(alice)
	for i := 0; i < 300 && u.Tracker.Snapshot().Running; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	for _, p := range []string{"timed.pdf", "untimed.pdf"} {
		os.WriteFile(filepath.Join(e.archiveDir, p), []byte("x"), 0o644)
	}
	db := e.srv.App.DB
	rec := timing.New()
	rec.Add(timing.OCR, 3*time.Second)
	rec.Add(timing.Embed, time.Second)
	rec.Pages, rec.OCRPages = 2, 2
	db.RecordProcessing(alice, store.StatsIndex, "timed.pdf", rec)
	review := timing.New()
	review.Add(timing.Analyze, 5*time.Second)
	db.RecordProcessing(alice, store.StatsReview, "scan.pdf", review)
	// Another user's statistics are not alice's.
	db.RecordProcessing(bob, store.StatsIndex, "timed.pdf", rec)

	var got archiveBrowseResponse
	json.Unmarshal(c.get("/api/archive/browse").Body.Bytes(), &got)
	byName := map[string]archiveEntryDTO{}
	for _, en := range got.Entries {
		byName[en.Name] = en
	}
	if st := byName["timed.pdf"].Stats; st == nil || st.Pages != 2 || len(st.Steps) != 2 || st.Steps[0].MS != 3000 {
		t.Errorf("timed.pdf: stats %+v", st)
	}
	if byName["untimed.pdf"].Stats != nil {
		t.Error("untimed.pdf has statistics")
	}

	var stats statsResponse
	json.Unmarshal(c.get("/api/stats").Body.Bytes(), &stats)
	if stats.Index.Files != 1 || stats.Index.Steps[0].Name != timing.OCR || stats.Review.Files != 1 || stats.Review.Steps[0].MS != 5000 {
		t.Errorf("stats: %+v", stats)
	}

	if rec := c.do("DELETE", "/api/stats", nil); rec.Code != http.StatusNoContent {
		t.Fatalf("clear: %d", rec.Code)
	}
	json.Unmarshal(c.get("/api/stats").Body.Bytes(), &stats)
	if stats.Index.Files != 0 || stats.Review.Files != 0 {
		t.Errorf("after clearing: %+v", stats)
	}
	if tot, _ := db.ProcessingTotalsOf(bob, store.StatsIndex); tot.Files != 1 {
		t.Error("clearing alice's statistics cleared bob's")
	}
}

func TestStatsShowHowOftenSuggestionsWereKept(t *testing.T) {
	e := newEnv(t)
	c := e.as(alice)
	quality := func() store.SuggestionQuality {
		t.Helper()
		var stats statsResponse
		if err := json.Unmarshal(c.get("/api/stats").Body.Bytes(), &stats); err != nil {
			t.Fatal(err)
		}
		return stats.Quality
	}

	kept := e.scan("kept.pdf", store.PendingItem{SuggestedDir: "Bills", SuggestedFilename: "Invoice.pdf"})
	moved := e.scan("moved.pdf", store.PendingItem{SuggestedDir: "Bills", SuggestedFilename: "Letter.pdf"})
	if rec := c.do("POST", "/api/pending/"+itoa(kept)+"/accept", acceptRequest{Dir: "Bills", Filename: "Invoice.pdf"}); rec.Code != http.StatusNoContent {
		t.Fatalf("accept: %d %s", rec.Code, rec.Body.String())
	}
	if rec := c.do("POST", "/api/pending/"+itoa(moved)+"/accept", acceptRequest{Dir: "Tax", Filename: "Letter.pdf"}); rec.Code != http.StatusNoContent {
		t.Fatalf("accept: %d %s", rec.Code, rec.Body.String())
	}
	q := quality()
	if q.QualityCounts != (store.QualityCounts{Decisions: 2, FolderKept: 1, FilenameKept: 2, BothKept: 1}) || len(q.Months) != 1 {
		t.Errorf("quality = %+v", q)
	}

	// Clearing the timings keeps the decisions; undoing a filing takes it out.
	c.do("DELETE", "/api/stats", nil)
	if rec := c.do("POST", "/api/pending/"+itoa(moved)+"/undo", nil); rec.Code != http.StatusNoContent {
		t.Fatalf("undo: %d %s", rec.Code, rec.Body.String())
	}
	if q := quality(); q.QualityCounts != (store.QualityCounts{Decisions: 1, FolderKept: 1, FilenameKept: 1, BothKept: 1}) {
		t.Errorf("after undo = %+v", q.QualityCounts)
	}
}

func TestBeingIndexedIn(t *testing.T) {
	for _, c := range []struct {
		dir, current string
		want         bool
	}{
		{"A", "A/x.pdf", true},
		{"A", "A/B/C/x.pdf", true},
		{"A/B", "A/B/x.pdf", true},
		{"A/B", "A/x.pdf", false},
		{"A", "AB/x.pdf", false},
		{"A", "A", false},
		{"A", "", false},
	} {
		if got := beingIndexedIn(c.dir, c.current); got != c.want {
			t.Errorf("beingIndexedIn(%q, %q) = %v, want %v", c.dir, c.current, got, c.want)
		}
	}
}

func TestFolderIndexCountsFromAListing(t *testing.T) {
	listed := []string{"top.pdf", "A/x.pdf", "A/y.pdf", "A/B/z.pdf", "C/w.pdf"}
	sources := map[string]string{"A/x.pdf": "content", "A/B/z.pdf": "path"}
	total, indexed := folderIndexCounts(listed, "", sources)
	if total["A"] != 3 || indexed["A"] != 2 || total["C"] != 1 || indexed["C"] != 0 || len(total) != 2 {
		t.Errorf("root: total %v, indexed %v", total, indexed)
	}
	total, indexed = folderIndexCounts(listed, "A", sources)
	if total["B"] != 1 || indexed["B"] != 1 || len(total) != 1 {
		t.Errorf("A: total %v, indexed %v", total, indexed)
	}
}

func TestArchiveBrowseCanSkipFolderStatistics(t *testing.T) {
	e := newEnv(t)
	os.MkdirAll(filepath.Join(e.archiveDir, "Finance"), 0o755)
	os.WriteFile(filepath.Join(e.archiveDir, "Finance", "a.pdf"), []byte("12345"), 0o644)
	os.WriteFile(filepath.Join(e.archiveDir, "top.pdf"), []byte("123"), 0o644)

	var res archiveBrowseResponse
	json.Unmarshal(e.as(alice).get("/api/archive/browse?stats=0").Body.Bytes(), &res)
	if len(res.Entries) != 2 || res.Entries[0].Name != "Finance" || res.Entries[0].FileCount != 0 || res.Entries[0].DirSize != 0 {
		t.Errorf("folder statistics should be left out: %+v", res.Entries)
	}
	if res.Entries[1].Name != "top.pdf" || res.Entries[1].Size != 3 {
		t.Errorf("files keep their size: %+v", res.Entries[1])
	}
}

func TestArchiveBrowsingCannotEscapeTheArchive(t *testing.T) {
	e := newEnv(t)
	secretFile := filepath.Join(filepath.Dir(e.archiveDir), "secret.txt")
	os.WriteFile(secretFile, []byte("secret"), 0o644)
	defer os.Remove(secretFile)
	c := e.as(alice)
	for _, p := range []string{"../secret.txt", "..%2Fsecret.txt", "a/../../secret.txt", "..", "%2e%2e/secret.txt"} {
		if rec := c.get("/api/archive/file?path=" + p); rec.Code == 200 {
			t.Errorf("path %q escaped the archive: %s", p, rec.Body.String())
		}
		if rec := c.get("/api/archive/browse?path=" + p); rec.Code == 200 {
			t.Errorf("browse of %q escaped the archive: %s", p, rec.Body.String())
		}
	}
}

func TestUsersSeeOnlyTheirOwnArchive(t *testing.T) {
	e := newEnv(t)
	os.WriteFile(filepath.Join(e.archiveDir, "alice-secret.pdf"), []byte("alice"), 0o644)
	bobArchive := t.TempDir()
	e.as(bob).do("PUT", "/api/settings", settingsDTO{Uploads: []folderDTO{{Kind: "local", Path: t.TempDir()}}, Archives: []folderDTO{{Kind: "local", Path: bobArchive}}})
	os.WriteFile(filepath.Join(bobArchive, "bob.pdf"), []byte("bob"), 0o644)

	var res archiveBrowseResponse
	json.Unmarshal(e.as(bob).get("/api/archive/browse").Body.Bytes(), &res)
	if len(res.Entries) != 1 || res.Entries[0].Name != "bob.pdf" {
		t.Errorf("bob sees %+v", res.Entries)
	}
	if rec := e.as(bob).get("/api/archive/file?path=alice-secret.pdf"); rec.Code != 404 {
		t.Errorf("bob reading alice's file: status %d, want 404", rec.Code)
	}
}

func TestArchiveEndpointsWithoutAnArchive(t *testing.T) {
	e := newEnv(t)
	b := e.as(bob) // bob has not configured anything
	if rec := b.get("/api/archive/browse"); rec.Code != http.StatusBadRequest {
		t.Errorf("browse: %d", rec.Code)
	}
	if rec := b.get("/api/archive/file?path=a.pdf"); rec.Code != http.StatusBadRequest {
		t.Errorf("file: %d", rec.Code)
	}
}

func TestSPAFallbackServesIndexForUnknownPath(t *testing.T) {
	e := newEnv(t)
	rec := e.as(alice).get("/archive")
	if rec.Code != 200 {
		t.Fatalf("status = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct == "" {
		t.Error("expected a Content-Type header for the SPA fallback")
	}
}

// --- settings and the folder picker ---

func TestHandleAPIGetSettingsReflectsConfiguredStatePerUser(t *testing.T) {
	e := newEnv(t)
	var a, b settingsDTO
	json.Unmarshal(e.as(alice).get("/api/settings").Body.Bytes(), &a)
	json.Unmarshal(e.as(bob).get("/api/settings").Body.Bytes(), &b)

	if !a.Configured || len(a.Uploads) != 1 || a.Uploads[0].Kind != "local" || a.Uploads[0].Path != e.uploadDir || len(a.Archives) != 1 || a.Archives[0].Path != e.archiveDir {
		t.Errorf("alice: %+v", a)
	}
	// Bob has not chosen folders: exactly the signal the frontend uses to
	// show the setup wizard.
	if b.Configured || len(b.Uploads) != 0 || len(b.Archives) != 0 {
		t.Errorf("bob: %+v", b)
	}
	// The models are the server's, the same for both, and read-only.
	if a.Models.VisionModel != "vision-model" || b.Models != a.Models {
		t.Errorf("models: %+v / %+v", a.Models, b.Models)
	}
}

func TestHandleAPIPutSettingsAppliesChangeAndBecomesConfigured(t *testing.T) {
	e := newEnv(t)
	b := e.as(bob)
	upload, archive := t.TempDir(), t.TempDir()
	rec := b.do("PUT", "/api/settings", settingsDTO{Uploads: []folderDTO{{Kind: "local", Path: upload}}, Archives: []folderDTO{{Kind: "local", Path: archive}}})
	if rec.Code != 200 {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var got settingsDTO
	json.Unmarshal(rec.Body.Bytes(), &got)
	if !got.Configured || len(got.Uploads) != 1 || got.Uploads[0].Path != upload {
		t.Errorf("response: %+v", got)
	}
	if s, _ := e.srv.App.DB.GetUserSettings(bob); len(s.Archives) != 1 || s.Archives[0].Path != archive {
		t.Errorf("not persisted: %+v", s)
	}
	// Alice is unaffected.
	if s := e.srv.App.User(alice).Settings(); s.Archives[0].Path != e.archiveDir {
		t.Errorf("alice's settings changed: %+v", s)
	}
}

func TestHandleAPIPutSettingsRejectsNonexistentArchiveDir(t *testing.T) {
	e := newEnv(t)
	rec := e.as(bob).do("PUT", "/api/settings", settingsDTO{
		Uploads:  []folderDTO{{Kind: "local", Path: t.TempDir()}},
		Archives: []folderDTO{{Kind: "local", Path: filepath.Join(t.TempDir(), "nope")}},
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d (%s)", rec.Code, rec.Body.String())
	}
}

func TestPutSettingsIgnoresAttemptsToSetTheModels(t *testing.T) {
	e := newEnv(t)
	rec := e.as(bob).do("PUT", "/api/settings", map[string]any{
		"uploads": []map[string]string{{"kind": "local", "path": t.TempDir()}}, "archives": []map[string]string{{"kind": "local", "path": t.TempDir()}},
		"models": map[string]string{"ollamaHost": "http://evil.example", "visionModel": "evil"},
	})
	if rec.Code != 200 {
		t.Fatalf("status = %d", rec.Code)
	}
	if m := e.srv.App.Models(); m.VisionModel != "vision-model" || m.OllamaHost != "http://127.0.0.1:1" {
		t.Errorf("a user changed the server's models: %+v", m)
	}
}

func browse(c *client, body browseRequest) (*httptest.ResponseRecorder, browseResponse) {
	rec := c.do("POST", "/api/browse", body)
	var res browseResponse
	json.Unmarshal(rec.Body.Bytes(), &res)
	return rec, res
}

func TestHandleAPIBrowseListsSubdirectories(t *testing.T) {
	e := newEnv(t)
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "beta"), 0o755)
	os.MkdirAll(filepath.Join(root, "Alpha"), 0o755)
	os.MkdirAll(filepath.Join(root, ".hidden"), 0o755)
	os.WriteFile(filepath.Join(root, "file.txt"), []byte("x"), 0o644)

	rec, res := browse(e.as(alice), browseRequest{Kind: "local", Path: root})
	if rec.Code != 200 {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if len(res.Entries) != 2 || res.Entries[0].Name != "Alpha" || res.Entries[1].Name != "beta" {
		t.Errorf("entries = %+v", res.Entries)
	}
	if res.Parent != filepath.Dir(res.Path) {
		t.Errorf("parent = %q", res.Parent)
	}
}

func TestHandleAPIBrowseEmptyDirReturnsEmptyArrayNotNull(t *testing.T) {
	e := newEnv(t)
	rec, _ := browse(e.as(alice), browseRequest{Kind: "local", Path: t.TempDir()})
	if !strings.Contains(rec.Body.String(), `"entries":[]`) {
		t.Errorf("expected an empty array, got %s", rec.Body.String())
	}
}

func TestHandleAPIBrowseRejectsNonDirectoryAndUnknownKinds(t *testing.T) {
	e := newEnv(t)
	file := filepath.Join(t.TempDir(), "f.txt")
	os.WriteFile(file, []byte("x"), 0o644)
	if rec, _ := browse(e.as(alice), browseRequest{Kind: "local", Path: file}); rec.Code != http.StatusBadRequest {
		t.Errorf("a file: status %d, want 400", rec.Code)
	}
	if rec, _ := browse(e.as(alice), browseRequest{Kind: "ftp"}); rec.Code != http.StatusBadRequest {
		t.Errorf("unknown kind: status %d, want 400", rec.Code)
	}
}

func TestHandleAPIBrowseOwnCloud(t *testing.T) {
	url, dir := ownCloudServer(t)
	os.MkdirAll(filepath.Join(dir, "Documents", "Scans"), 0o755)
	e := newEnv(t)
	rec, res := browse(e.as(bob), browseRequest{Kind: "owncloud", OwnCloud: ownCloudDTO{URL: url, Username: "alice", Password: "app-pw"}})
	if rec.Code != 200 || len(res.Entries) != 1 || res.Entries[0].Name != "Documents" {
		t.Fatalf("root: %d %s", rec.Code, rec.Body.String())
	}
	_, res = browse(e.as(bob), browseRequest{Kind: "owncloud", Path: "Documents", OwnCloud: ownCloudDTO{URL: url, Username: "alice", Password: "app-pw"}})
	if len(res.Entries) != 1 || res.Entries[0].Path != "Documents/Scans" {
		t.Errorf("sub: %+v", res)
	}
	if rec, _ := browse(e.as(bob), browseRequest{Kind: "owncloud", OwnCloud: ownCloudDTO{URL: url, Username: "alice", Password: "wrong"}}); rec.Code != http.StatusBadRequest {
		t.Errorf("wrong password: status %d", rec.Code)
	}
}

func TestHandleAPIMakeFolder(t *testing.T) {
	e := newEnv(t)
	root := t.TempDir()
	rec := e.as(alice).do("POST", "/api/browse/mkdir", makeFolderRequest{browseRequest: browseRequest{Kind: "local", Path: root}, Name: "Scans"})
	if rec.Code != 200 {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var res struct{ Path string }
	json.Unmarshal(rec.Body.Bytes(), &res)
	if fi, err := os.Stat(res.Path); err != nil || !fi.IsDir() || filepath.Base(res.Path) != "Scans" {
		t.Errorf("path %q: %v", res.Path, err)
	}
	rec = e.as(alice).do("POST", "/api/browse/mkdir", makeFolderRequest{browseRequest: browseRequest{Kind: "local", Path: root}, Name: "Scans"})
	if rec.Code != http.StatusBadRequest {
		t.Errorf("existing name: status %d, want 400", rec.Code)
	}
}

func TestSettingsShowTheUsersOwnRoot(t *testing.T) {
	e := newEnv(t)
	base, _ := filepath.EvalSymlinks(t.TempDir())
	box, _ := secret.FromPassphrase("test")
	a, err := app.New(e.srv.App.DB, app.Options{
		Models: app.Models{VisionModel: "v"}, Box: box, LocalRoot: filepath.Join(base, "{user}"),
	})
	if err != nil {
		t.Fatal(err)
	}
	e.srv.App = a

	var got settingsDTO
	json.Unmarshal(e.as(bob).get("/api/settings").Body.Bytes(), &got)
	if got.LocalRoot != filepath.Join(base, "bob") {
		t.Errorf("localRoot = %q, want bob's own", got.LocalRoot)
	}
	rec := e.as(bob).do("PUT", "/api/settings", settingsDTO{
		Uploads:  []folderDTO{{Kind: "local", Path: filepath.Join(base, "alice", "up")}},
		Archives: []folderDTO{{Kind: "local", Path: filepath.Join(base, "bob")}},
	})
	if rec.Code != http.StatusBadRequest {
		t.Errorf("bob using a folder outside his root: status %d, want 400", rec.Code)
	}
}

// --- undo ---

func (e *env) accept(c *client, id int64, dir, filename string) {
	e.t.Helper()
	if rec := c.do("POST", "/api/pending/"+itoa(id)+"/accept", acceptRequest{Dir: dir, Filename: filename}); rec.Code != 204 {
		e.t.Fatalf("accept: %d %s", rec.Code, rec.Body.String())
	}
}

func (c *client) accepted(query string) acceptedResponse {
	c.e.t.Helper()
	rec := c.get("/api/accepted" + query)
	if rec.Code != 200 {
		c.e.t.Fatalf("GET /api/accepted: %d %s", rec.Code, rec.Body.String())
	}
	var got acceptedResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		c.e.t.Fatal(err)
	}
	return got
}

func TestAcceptedDocumentsCanBeSearched(t *testing.T) {
	e := newEnv(t)
	c := e.as(alice)
	a := e.scan("Scan_1.pdf", store.PendingItem{DocType: "invoice", DocDate: "2026-03-01", Confidence: 0.35})
	b := e.scan("Scan_2.pdf", store.PendingItem{DocType: "letter"})
	e.accept(c, a, "Finance", "Acme.pdf")
	e.accept(c, b, "Letters", "Bank.pdf")

	got := c.accepted("?q=" + url.QueryEscape("finance acme"))
	if got.Total != 1 || len(got.Items) != 1 || got.Items[0].Destination != "Finance/Acme.pdf" ||
		got.Items[0].Confidence != 0.35 || got.Items[0].DocDate != "2026-03-01" {
		t.Errorf("search = %+v", got)
	}
	if got := c.accepted(""); got.Total != 2 {
		t.Errorf("without a search: %+v", got)
	}
	if got := e.as(bob).accepted("?q=finance"); got.Total != 0 {
		t.Errorf("bob found alice's documents: %+v", got)
	}
}

func TestUndoMovesTheFileBackWithItsOriginalNameAndRestoresTheQueue(t *testing.T) {
	e := newEnv(t)
	c := e.as(alice)
	id := e.scan("Scan_0042.pdf", store.PendingItem{DocType: "invoice", SuggestedDir: "Finance", SuggestedFilename: "guess.pdf", ExtractedText: "text", ThumbnailPNG: []byte("png")})
	e.accept(c, id, "Finance/Invoices", "20260101_Acme.pdf")

	// It is listed, with the name it will get back and where it is now.
	got := c.accepted("")
	if got.Total != 1 || len(got.Items) != 1 {
		t.Fatalf("accepted = %+v", got)
	}
	if it := got.Items[0]; it.ID != id || it.OriginalName != "Scan_0042.pdf" || it.Destination != "Finance/Invoices/20260101_Acme.pdf" ||
		it.DocType != "invoice" || it.AcceptedAt == "" {
		t.Errorf("item = %+v", it)
	}
	if len(c.list().Pending) != 0 {
		t.Error("an accepted item is not waiting for review")
	}

	if rec := c.do("POST", "/api/pending/"+itoa(id)+"/undo", nil); rec.Code != 204 {
		t.Fatalf("undo: %d %s", rec.Code, rec.Body.String())
	}

	// The file is back under its original name, and gone from the archive.
	if b, err := os.ReadFile(filepath.Join(e.uploadDir, "Scan_0042.pdf")); err != nil || string(b) != "%PDF-1.4 Scan_0042.pdf" {
		t.Errorf("the file should be back in the upload folder: %q, %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(e.archiveDir, "Finance/Invoices/20260101_Acme.pdf")); !os.IsNotExist(err) {
		t.Errorf("the file should be gone from the archive: %v", err)
	}

	// The decision is forgotten: catalog and correction.
	db := e.srv.App.DB
	if cat, _ := db.AllCatalogEntries(alice); len(cat) != 0 {
		t.Errorf("catalog = %+v", cat)
	}
	if corr, _ := db.AllCorrections(alice); len(corr) != 0 {
		t.Errorf("corrections = %+v", corr)
	}

	// It is waiting for review again, with the suggestion it had, and no longer listed as accepted.
	list := c.list()
	if len(list.Pending) != 1 || list.Pending[0].ID != id || list.Pending[0].SuggestedDir != "Finance" || list.Pending[0].DocType != "invoice" {
		t.Errorf("pending = %+v", list.Pending)
	}
	if got := c.accepted(""); got.Total != 0 || len(got.Items) != 0 {
		t.Errorf("accepted after undo = %+v", got)
	}
	if rec := c.get("/thumbnail/" + itoa(id)); rec.Code != 200 {
		t.Errorf("the preview should survive: %d", rec.Code)
	}

	// And it can be filed again, differently.
	e.accept(c, id, "Finance", "20260102_Other.pdf")
	if _, err := os.Stat(filepath.Join(e.archiveDir, "Finance/20260102_Other.pdf")); err != nil {
		t.Errorf("filing it again: %v", err)
	}
	if got := c.accepted(""); got.Total != 1 || got.Items[0].Destination != "Finance/20260102_Other.pdf" {
		t.Errorf("accepted = %+v", got)
	}
}

func TestUndoRefusesWhenTheOriginalNameIsTakenAndChangesNothing(t *testing.T) {
	e := newEnv(t)
	c := e.as(alice)
	id := e.scan("scan.pdf", store.PendingItem{})
	e.accept(c, id, "A", "x.pdf")
	// A new scan with the same name arrived in the meantime.
	os.WriteFile(filepath.Join(e.uploadDir, "scan.pdf"), []byte("a newer scan"), 0o644)

	rec := c.do("POST", "/api/pending/"+itoa(id)+"/undo", nil)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "scan.pdf") {
		t.Fatalf("undo: %d %s", rec.Code, rec.Body.String())
	}
	if b, _ := os.ReadFile(filepath.Join(e.uploadDir, "scan.pdf")); string(b) != "a newer scan" {
		t.Error("the newer scan must not be overwritten")
	}
	if _, err := os.Stat(filepath.Join(e.archiveDir, "A/x.pdf")); err != nil {
		t.Error("the filed document must stay where it is")
	}
	if got := c.accepted(""); got.Total != 1 {
		t.Error("it must still be listed as accepted")
	}
}

func TestUndoRefusesWhenTheFileIsNoLongerInTheArchive(t *testing.T) {
	e := newEnv(t)
	c := e.as(alice)
	id := e.scan("scan.pdf", store.PendingItem{})
	e.accept(c, id, "A", "x.pdf")
	os.MkdirAll(filepath.Join(e.archiveDir, "Elsewhere"), 0o755)
	os.Rename(filepath.Join(e.archiveDir, "A/x.pdf"), filepath.Join(e.archiveDir, "Elsewhere/x.pdf"))

	rec := c.do("POST", "/api/pending/"+itoa(id)+"/undo", nil)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "A/x.pdf") {
		t.Errorf("undo: %d %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(e.uploadDir, "scan.pdf")); !os.IsNotExist(err) {
		t.Error("nothing should have been created in the upload folder")
	}
}

func TestUndoOnlyWorksOnceAndOnlyOnAcceptedItems(t *testing.T) {
	e := newEnv(t)
	c := e.as(alice)
	waiting := e.scan("waiting.pdf", store.PendingItem{})
	if rec := c.do("POST", "/api/pending/"+itoa(waiting)+"/undo", nil); rec.Code != http.StatusConflict {
		t.Errorf("a waiting item: status %d, want 409", rec.Code)
	}
	id := e.scan("scan.pdf", store.PendingItem{})
	e.accept(c, id, "", "x.pdf")
	if rec := c.do("POST", "/api/pending/"+itoa(id)+"/undo", nil); rec.Code != 204 {
		t.Fatalf("first undo: %d", rec.Code)
	}
	if rec := c.do("POST", "/api/pending/"+itoa(id)+"/undo", nil); rec.Code != http.StatusConflict {
		t.Errorf("second undo: status %d, want 409", rec.Code)
	}
	if rec := c.do("POST", "/api/pending/999/undo", nil); rec.Code != http.StatusNotFound {
		t.Errorf("unknown item: status %d, want 404", rec.Code)
	}
}

func TestUsersCannotUndoOrSeeEachOthersAcceptedDocuments(t *testing.T) {
	e := newEnv(t)
	a := e.as(alice)
	id := e.scan("scan.pdf", store.PendingItem{})
	e.accept(a, id, "A", "x.pdf")

	b := e.as(bob)
	if rec := b.do("POST", "/api/pending/"+itoa(id)+"/undo", nil); rec.Code != http.StatusNotFound {
		t.Errorf("bob undoing alice's: status %d, want 404", rec.Code)
	}
	if got := b.accepted(""); got.Total != 0 {
		t.Errorf("bob sees %+v", got)
	}
	if _, err := os.Stat(filepath.Join(e.archiveDir, "A/x.pdf")); err != nil {
		t.Error("alice's file must not have moved")
	}
}

func TestAcceptedListIsPagedNewestFirst(t *testing.T) {
	e := newEnv(t)
	c := e.as(alice)
	for _, n := range []string{"a", "b", "c", "d", "e"} {
		e.accept(c, e.scan(n+".pdf", store.PendingItem{}), "", n+"_filed.pdf")
	}
	first := c.accepted("?limit=2")
	if first.Total != 5 || len(first.Items) != 2 || first.Items[0].OriginalName != "e.pdf" || first.Items[1].OriginalName != "d.pdf" {
		t.Errorf("first page = %+v", first)
	}
	next := c.accepted("?limit=2&offset=2")
	if len(next.Items) != 2 || next.Items[0].OriginalName != "c.pdf" {
		t.Errorf("second page = %+v", next)
	}
	if def := c.accepted(""); len(def.Items) != 5 {
		t.Errorf("the default page should hold these five: %+v", def)
	}
	if huge := c.accepted("?limit=100000"); len(huge.Items) != 5 {
		t.Errorf("limit is capped, not rejected: %+v", huge)
	}
}

// A scan on the server filed into the user's ownCloud, then taken back.
func TestUndoAcrossLocalUploadAndOwnCloudArchive(t *testing.T) {
	url, dir := ownCloudServer(t)
	os.MkdirAll(filepath.Join(dir, "Archive"), 0o755)
	e := newEnv(t)
	c := e.as(alice)
	rec := c.do("PUT", "/api/settings", settingsDTO{
		Uploads:  []folderDTO{{Kind: "local", Path: e.uploadDir}},
		Archives: []folderDTO{{Kind: "owncloud", Path: "Archive"}},
		OwnCloud: ownCloudDTO{URL: url, Username: "alice", Password: "app-pw"},
	})
	if rec.Code != 200 {
		t.Fatalf("settings: %d %s", rec.Code, rec.Body.String())
	}
	id := e.scan("scan.pdf", store.PendingItem{})
	e.accept(c, id, "Post/2026", "Büro 1.pdf")
	if _, err := os.Stat(filepath.Join(dir, "Archive/Post/2026/Büro 1.pdf")); err != nil {
		t.Fatalf("not filed in ownCloud: %v", err)
	}

	if rec := c.do("POST", "/api/pending/"+itoa(id)+"/undo", nil); rec.Code != 204 {
		t.Fatalf("undo: %d %s", rec.Code, rec.Body.String())
	}
	if b, err := os.ReadFile(filepath.Join(e.uploadDir, "scan.pdf")); err != nil || string(b) != "%PDF-1.4 scan.pdf" {
		t.Errorf("file back on the server: %q, %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "Archive/Post/2026/Büro 1.pdf")); !os.IsNotExist(err) {
		t.Errorf("file should be gone from ownCloud: %v", err)
	}
}

// ...and the other way round: a scan in ownCloud filed on the server.
func TestUndoAcrossOwnCloudUploadAndLocalArchive(t *testing.T) {
	url, dir := ownCloudServer(t)
	e := newEnv(t)
	c := e.as(alice)
	rec := c.do("PUT", "/api/settings", settingsDTO{
		Uploads:  []folderDTO{{Kind: "owncloud", Path: "Scans"}},
		Archives: []folderDTO{{Kind: "local", Path: e.archiveDir}},
		OwnCloud: ownCloudDTO{URL: url, Username: "alice", Password: "app-pw"},
	})
	if rec.Code != 200 {
		t.Fatalf("settings: %d %s", rec.Code, rec.Body.String())
	}
	os.WriteFile(filepath.Join(dir, "Scans", "Scan 7.pdf"), []byte("%PDF-1.4 seven"), 0o644)
	id, _ := e.srv.App.DB.InsertPending(alice, store.PendingItem{SourcePath: "Scan 7.pdf"})
	e.accept(c, id, "A", "x.pdf")
	if _, err := os.Stat(filepath.Join(dir, "Scans", "Scan 7.pdf")); !os.IsNotExist(err) {
		t.Fatal("the scan should have left ownCloud")
	}

	if rec := c.do("POST", "/api/pending/"+itoa(id)+"/undo", nil); rec.Code != 204 {
		t.Fatalf("undo: %d %s", rec.Code, rec.Body.String())
	}
	if b, err := os.ReadFile(filepath.Join(dir, "Scans", "Scan 7.pdf")); err != nil || string(b) != "%PDF-1.4 seven" {
		t.Errorf("file back in ownCloud under its original name: %q, %v", b, err)
	}
}

func TestUndoNeedsALogin(t *testing.T) {
	e := newEnv(t)
	for _, tc := range [][2]string{{"POST", "/api/pending/1/undo"}, {"GET", "/api/accepted"}} {
		if rec := (&client{e: e}).do(tc[0], tc[1], nil); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s: status %d, want 401", tc[0], tc[1], rec.Code)
		}
	}
}

// --- several folders ---

func putFolders(t *testing.T, c *client, uploads, archives []folderDTO) *httptest.ResponseRecorder {
	t.Helper()
	return c.do("PUT", "/api/settings", settingsDTO{Uploads: uploads, Archives: archives})
}

func local(path, name string) folderDTO { return folderDTO{Kind: "local", Path: path, Name: name} }

func TestSettingsWithSeveralFoldersRoundTrip(t *testing.T) {
	e := newEnv(t)
	b := e.as(bob)
	up1, up2, ar1, ar2 := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()

	rec := putFolders(t, b, []folderDTO{local(up1, ""), local(up2, "Hall")}, []folderDTO{local(ar1, "Family"), local(ar2, "")})
	if rec.Code != 200 {
		t.Fatalf("PUT: %d %s", rec.Code, rec.Body.String())
	}
	var got settingsDTO
	json.Unmarshal(b.get("/api/settings").Body.Bytes(), &got)
	if !got.Configured || len(got.Uploads) != 2 || len(got.Archives) != 2 {
		t.Fatalf("settings = %+v", got)
	}
	// Names are made up where left empty, and returned for the form to show.
	if got.Uploads[0].Name != filepath.Base(up1) || got.Uploads[1].Name != "Hall" || got.Archives[0].Name != "Family" || got.Archives[1].Name != filepath.Base(ar2) {
		t.Errorf("names = %+v / %+v", got.Uploads, got.Archives)
	}
	if got.Uploads[0].Path != up1 || got.Archives[1].Path != ar2 {
		t.Errorf("order or paths wrong: %+v / %+v", got.Uploads, got.Archives)
	}

	var status archiveStatusDTO
	json.Unmarshal(b.get("/api/archive/status").Body.Bytes(), &status)
	if !strings.Contains(status.Archive, "Family ("+ar1+")") || !strings.Contains(status.Archive, ar2) {
		t.Errorf("archive status = %q", status.Archive)
	}

	bad := putFolders(t, b, []folderDTO{local(up1, "")}, []folderDTO{local(ar1, "same"), local(ar2, "same")})
	if bad.Code != http.StatusBadRequest || !strings.Contains(bad.Body.String(), "called") {
		t.Errorf("two folders with one name: %d %s", bad.Code, bad.Body.String())
	}
}

// With several archives the destination is a folder inside one of them.
func TestAcceptNeedsAFolderInsideOneOfSeveralArchives(t *testing.T) {
	e := newEnv(t)
	c := e.as(alice)
	family, work := t.TempDir(), t.TempDir()
	if rec := putFolders(t, c, []folderDTO{local(e.uploadDir, "")}, []folderDTO{local(family, "Family"), local(work, "Work")}); rec.Code != 200 {
		t.Fatalf("PUT: %d %s", rec.Code, rec.Body.String())
	}
	id := e.scan("scan.pdf", store.PendingItem{DocType: "invoice"})

	for _, dir := range []string{"", "Nowhere", "Nowhere/Finance"} {
		rec := c.do("POST", "/api/pending/"+itoa(id)+"/accept", acceptRequest{Dir: dir, Filename: "x.pdf"})
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "Family") || !strings.Contains(rec.Body.String(), "Work") {
			t.Errorf("dir %q: %d %s", dir, rec.Code, rec.Body.String())
		}
	}
	if _, err := os.Stat(filepath.Join(e.uploadDir, "scan.pdf")); err != nil {
		t.Fatal("a refused accept must leave the scan alone")
	}

	e.accept(c, id, "Work/Invoices/2026", "20260101_Acme.pdf")
	if b, err := os.ReadFile(filepath.Join(work, "Invoices/2026/20260101_Acme.pdf")); err != nil || string(b) != "%PDF-1.4 scan.pdf" {
		t.Errorf("filed into the second archive: %q, %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(family, "Invoices")); !os.IsNotExist(err) {
		t.Error("nothing should be created in the other archive")
	}
	cat, _ := e.srv.App.DB.AllCatalogEntries(alice)
	if len(cat) != 1 || cat[0].Path != "Work/Invoices/2026/20260101_Acme.pdf" || cat[0].Dir != "Work/Invoices/2026" {
		t.Errorf("catalog = %+v", cat)
	}

	// The archive tab shows the folders as the top level, and the files of one inside it.
	var root archiveBrowseResponse
	json.Unmarshal(c.get("/api/archive/browse?stats=0").Body.Bytes(), &root)
	if len(root.Entries) != 2 || root.Entries[0].Name != "Family" || root.Entries[1].Name != "Work" || !root.Entries[0].IsDir {
		t.Errorf("root = %+v", root)
	}
	var sub archiveBrowseResponse
	json.Unmarshal(c.get("/api/archive/browse?path=Work/Invoices/2026").Body.Bytes(), &sub)
	if len(sub.Entries) != 1 || sub.Entries[0].Name != "20260101_Acme.pdf" || sub.Parent != "Work/Invoices" {
		t.Errorf("sub = %+v", sub)
	}
	if rec := c.get("/api/archive/file?path=Work/Invoices/2026/20260101_Acme.pdf"); rec.Code != 200 || rec.Body.String() != "%PDF-1.4 scan.pdf" {
		t.Errorf("file: %d %q", rec.Code, rec.Body.String())
	}
	// Folder statistics are worked out for local folders even inside a union.
	json.Unmarshal(c.get("/api/archive/browse").Body.Bytes(), &root)
	if root.Entries[1].FileCount != 1 {
		t.Errorf("the Work folder holds one file: %+v", root.Entries[1])
	}
}

func TestScansInASecondUploadFolderCanBePreviewedAcceptedAndUndone(t *testing.T) {
	e := newEnv(t)
	c := e.as(alice)
	hall := t.TempDir()
	if rec := putFolders(t, c, []folderDTO{local(e.uploadDir, "Desk"), local(hall, "Hall")}, []folderDTO{local(e.archiveDir, "")}); rec.Code != 200 {
		t.Fatalf("PUT: %d %s", rec.Code, rec.Body.String())
	}
	// Two scans of the same name, one in each folder, are two documents.
	os.WriteFile(filepath.Join(e.uploadDir, "scan.pdf"), []byte("%PDF-1.4 desk"), 0o644)
	os.WriteFile(filepath.Join(hall, "scan.pdf"), []byte("%PDF-1.4 hall"), 0o644)
	deskID, _ := e.srv.App.DB.InsertPending(alice, store.PendingItem{SourcePath: "Desk/scan.pdf"})
	hallID, err := e.srv.App.DB.InsertPending(alice, store.PendingItem{SourcePath: "Hall/scan.pdf"})
	if err != nil {
		t.Fatal(err)
	}

	if rec := c.get("/api/pending/" + itoa(hallID) + "/file"); rec.Code != 200 || rec.Body.String() != "%PDF-1.4 hall" {
		t.Errorf("preview of the second folder's scan: %d %q", rec.Code, rec.Body.String())
	}
	if rec := c.get("/api/pending/" + itoa(deskID) + "/file"); rec.Body.String() != "%PDF-1.4 desk" {
		t.Errorf("preview of the first folder's scan: %q", rec.Body.String())
	}

	e.accept(c, hallID, "Post", "20260101_Hall.pdf")
	if _, err := os.Stat(filepath.Join(hall, "scan.pdf")); !os.IsNotExist(err) {
		t.Error("the scan should have left the Hall folder")
	}
	if _, err := os.Stat(filepath.Join(e.uploadDir, "scan.pdf")); err != nil {
		t.Error("the Desk scan of the same name must be untouched")
	}

	if rec := c.do("POST", "/api/pending/"+itoa(hallID)+"/undo", nil); rec.Code != 204 {
		t.Fatalf("undo: %d %s", rec.Code, rec.Body.String())
	}
	if b, err := os.ReadFile(filepath.Join(hall, "scan.pdf")); err != nil || string(b) != "%PDF-1.4 hall" {
		t.Errorf("back in the folder it came from: %q, %v", b, err)
	}
	if b, _ := os.ReadFile(filepath.Join(e.uploadDir, "scan.pdf")); string(b) != "%PDF-1.4 desk" {
		t.Error("the Desk scan must not have been overwritten")
	}
}

// Adding a second archive after documents were filed must not break Undo.
func TestUndoStillWorksAfterAnArchiveWasAdded(t *testing.T) {
	e := newEnv(t)
	c := e.as(alice)
	id := e.scan("scan.pdf", store.PendingItem{})
	e.accept(c, id, "Finance", "20260101_Acme.pdf")

	other := t.TempDir()
	rec := putFolders(t, c, []folderDTO{local(e.uploadDir, "")}, []folderDTO{local(e.archiveDir, "Family"), local(other, "Work")})
	if rec.Code != 200 {
		t.Fatalf("PUT: %d %s", rec.Code, rec.Body.String())
	}

	got := c.accepted("")
	if len(got.Items) != 1 || got.Items[0].Destination != "Family/Finance/20260101_Acme.pdf" {
		t.Fatalf("accepted = %+v", got)
	}
	if rec := c.do("POST", "/api/pending/"+itoa(id)+"/undo", nil); rec.Code != 204 {
		t.Fatalf("undo: %d %s", rec.Code, rec.Body.String())
	}
	if b, err := os.ReadFile(filepath.Join(e.uploadDir, "scan.pdf")); err != nil || string(b) != "%PDF-1.4 scan.pdf" {
		t.Errorf("restored: %q, %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(e.archiveDir, "Finance/20260101_Acme.pdf")); !os.IsNotExist(err) {
		t.Error("gone from the archive")
	}
}

func TestTheQueueSurvivesAddingAnUploadFolder(t *testing.T) {
	e := newEnv(t)
	c := e.as(alice)
	id := e.scan("scan.pdf", store.PendingItem{DocType: "invoice", SuggestedDir: "Finance"})
	if rec := putFolders(t, c, []folderDTO{local(e.uploadDir, "Desk"), local(t.TempDir(), "Hall")}, []folderDTO{local(e.archiveDir, "")}); rec.Code != 200 {
		t.Fatalf("PUT: %d %s", rec.Code, rec.Body.String())
	}
	list := c.list()
	if len(list.Pending) != 1 || list.Pending[0].ID != id || list.Pending[0].SourcePath != "Desk/scan.pdf" || list.Pending[0].DocType != "invoice" {
		t.Errorf("pending = %+v", list.Pending)
	}
	// And it can still be filed: the suggestion's folder was not prefixed since the archive didn't change.
	e.accept(c, id, "Finance", "20260101_Acme.pdf")
	if _, err := os.Stat(filepath.Join(e.archiveDir, "Finance/20260101_Acme.pdf")); err != nil {
		t.Error(err)
	}
}

// --- no folders yet ---

func TestTheConnectionCanBeSavedBeforeChoosingFolders(t *testing.T) {
	url, _ := ownCloudServer(t)
	e := newEnv(t)
	b := e.as(bob)

	rec := b.do("PUT", "/api/settings", settingsDTO{OwnCloud: ownCloudDTO{URL: url, Username: "alice", Password: "app-pw"}})
	if rec.Code != 200 {
		t.Fatalf("PUT: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "app-pw") {
		t.Error("the password must not come back")
	}
	var got settingsDTO
	json.Unmarshal(rec.Body.Bytes(), &got)
	if got.Configured || len(got.Uploads) != 0 || len(got.Archives) != 0 {
		t.Errorf("no folders: %+v", got)
	}
	if got.OwnCloud.URL != url || got.OwnCloud.Username != "alice" || !got.OwnCloud.PasswordSet {
		t.Errorf("the connection is kept: %+v", got.OwnCloud)
	}
	if !strings.Contains(got.Warning, "nothing will be processed") {
		t.Errorf("warning = %q", got.Warning)
	}

	// It is still there when asked for again, and the pages work without folders.
	json.Unmarshal(b.get("/api/settings").Body.Bytes(), &got)
	if got.OwnCloud.URL != url || got.Warning == "" {
		t.Errorf("GET: %+v", got)
	}
	if list := b.list(); len(list.Pending)+len(list.Processing)+len(list.Errored)+len(list.Rejected) != 0 {
		t.Errorf("the queue is empty: %+v", list)
	}
	if rec := b.get("/api/archive/browse"); rec.Code != http.StatusBadRequest {
		t.Errorf("browsing a missing archive: %d", rec.Code)
	}
	var status archiveStatusDTO
	if rec := b.get("/api/archive/status"); rec.Code != 200 {
		t.Errorf("status: %d", rec.Code)
	} else {
		json.Unmarshal(rec.Body.Bytes(), &status)
		if status.Archive != "" || status.CatalogCount != 0 {
			t.Errorf("status = %+v", status)
		}
	}

	// A wrong password is reported, with no folders in the request either.
	bad := b.do("PUT", "/api/settings", settingsDTO{OwnCloud: ownCloudDTO{URL: url, Username: "alice", Password: "wrong"}})
	if bad.Code != http.StatusBadRequest || !strings.Contains(bad.Body.String(), "app password") {
		t.Errorf("wrong password: %d %s", bad.Code, bad.Body.String())
	}
}

func TestWarningsFollowWhatIsMissing(t *testing.T) {
	e := newEnv(t)
	b := e.as(bob)
	get := func() settingsDTO {
		var s settingsDTO
		json.Unmarshal(b.get("/api/settings").Body.Bytes(), &s)
		return s
	}
	if w := get().Warning; !strings.Contains(w, "No archive and no inbox folder") {
		t.Errorf("a new user: %q", w)
	}
	putFolders(t, b, []folderDTO{local(t.TempDir(), "")}, nil)
	if w := get().Warning; !strings.Contains(w, "No archive is") {
		t.Errorf("uploads only: %q", w)
	}
	putFolders(t, b, nil, []folderDTO{local(t.TempDir(), "")})
	if w := get().Warning; !strings.Contains(w, "No inbox folder") {
		t.Errorf("archive only: %q", w)
	}
	putFolders(t, b, []folderDTO{local(t.TempDir(), "")}, []folderDTO{local(t.TempDir(), "")})
	if s := get(); s.Warning != "" || !s.Configured {
		t.Errorf("complete: %+v", s)
	}
	// Alice, set up in newEnv, never had a warning.
	var a settingsDTO
	json.Unmarshal(e.as(alice).get("/api/settings").Body.Bytes(), &a)
	if a.Warning != "" {
		t.Errorf("alice: %q", a.Warning)
	}
}
