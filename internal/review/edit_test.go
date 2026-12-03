package review

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"docifier/internal/pdfdoc"
	"docifier/internal/pdfdoc/pdftest"
	"docifier/internal/store"
)

// scanPDF puts a real PDF with the given pages into alice's upload folder
// and queues it for her.
func (e *env) scanPDF(name string, item store.PendingItem, pages ...string) int64 {
	e.t.Helper()
	id := e.scan(name, item)
	if err := os.WriteFile(filepath.Join(e.uploadDir, name), pdftest.Build(pages...), 0o644); err != nil {
		e.t.Fatal(err)
	}
	return id
}

// pagesOf reads back the first word of each page of a file in alice's
// upload folder.
func (e *env) pagesOf(name string) []string {
	e.t.Helper()
	texts, err := pdfdoc.Texts(filepath.Join(e.uploadDir, name), 0)
	if err != nil {
		e.t.Fatalf("read %s: %v", name, err)
	}
	for i := range texts {
		texts[i] = strings.Fields(texts[i] + " -")[0]
	}
	return texts
}

func TestPagesListsBlankPagesAndVersion(t *testing.T) {
	e := newEnv(t)
	id := e.scanPDF("scan.pdf", store.PendingItem{}, "Letter", "", "More", "")
	rec := e.as(alice).get("/api/pending/" + itoa(id) + "/pages")
	var got pagesResponse
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &got) != nil {
		t.Fatalf("pages: status %d, body %s", rec.Code, rec.Body.String())
	}
	if got.Count != 4 || len(got.Blank) != 2 || got.Blank[0] != 2 || got.Blank[1] != 4 || got.Version == "" {
		t.Errorf("pages = %+v, want 4 pages with 2 and 4 blank", got)
	}
}

func TestDeletePagesRewritesTheFileAndKeepsTheSuggestion(t *testing.T) {
	e := newEnv(t)
	id := e.scanPDF("scan.pdf", store.PendingItem{SuggestedDir: "Bills", SuggestedFilename: "bill.pdf", ThumbnailPNG: []byte("old")}, "one", "", "three")
	a := e.as(alice)

	before := a.get("/api/pending/" + itoa(id) + "/pages").Body.String()
	rec := a.do("POST", "/api/pending/"+itoa(id)+"/delete-pages", deletePagesRequest{Pages: []int{2}})
	if rec.Code != 204 {
		t.Fatalf("delete pages: status %d, body %s", rec.Code, rec.Body.String())
	}
	if got := e.pagesOf("scan.pdf"); strings.Join(got, ",") != "one,three" {
		t.Errorf("pages = %v, want [one three]", got)
	}
	after := a.get("/api/pending/" + itoa(id) + "/pages").Body.String()
	if before == after {
		t.Error("the pages' version should change with the file")
	}
	item, _ := e.srv.App.DB.PendingByID(alice, id)
	if item.Status != "pending" || item.SuggestedFilename != "bill.pdf" {
		t.Errorf("item = %s %q, want the suggestion kept", item.Status, item.SuggestedFilename)
	}
	if png, _ := e.srv.App.DB.PendingThumbnail(alice, id); string(png) != "old" {
		t.Error("the thumbnail should stay while the first page does")
	}

	// Deleting the first page redraws the thumbnail.
	if rec := a.do("POST", "/api/pending/"+itoa(id)+"/delete-pages", deletePagesRequest{Pages: []int{1}}); rec.Code != 204 {
		t.Fatalf("delete page 1: status %d, body %s", rec.Code, rec.Body.String())
	}
	if png, _ := e.srv.App.DB.PendingThumbnail(alice, id); !strings.HasPrefix(string(png), "\x89PNG") {
		t.Error("the thumbnail should be redrawn from the new first page")
	}

	for name, tc := range map[string]struct {
		pages []int
		want  int
	}{
		"the last page":   {[]int{1}, 400},
		"past the end":    {[]int{5}, 400},
		"no pages at all": {nil, 400},
	} {
		if rec := a.do("POST", "/api/pending/"+itoa(id)+"/delete-pages", deletePagesRequest{Pages: tc.pages}); rec.Code != tc.want {
			t.Errorf("%s: status %d, want %d (%s)", name, rec.Code, tc.want, rec.Body.String())
		}
	}
	if got := e.pagesOf("scan.pdf"); strings.Join(got, ",") != "three" {
		t.Errorf("after refused edits, pages = %v, want [three]", got)
	}
}

func TestDeletePagesRefusesDocumentsBeingRead(t *testing.T) {
	e := newEnv(t)
	id := e.scanPDF("scan.pdf", store.PendingItem{}, "one", "two")
	if _, err := e.srv.App.DB.MarkProcessing(alice, "scan.pdf"); err != nil {
		t.Fatal(err)
	}
	if rec := e.as(alice).do("POST", "/api/pending/"+itoa(id)+"/delete-pages", deletePagesRequest{Pages: []int{2}}); rec.Code != 409 {
		t.Errorf("status %d, want 409", rec.Code)
	}
	if got := e.pagesOf("scan.pdf"); len(got) != 2 {
		t.Errorf("the file was changed: %v", got)
	}
}

func TestRotatePagesRewritesTheFileAndKeepsTheSuggestion(t *testing.T) {
	e := newEnv(t)
	id := e.scanPDF("scan.pdf", store.PendingItem{SuggestedFilename: "bill.pdf", ThumbnailPNG: []byte("old")}, "one", "two")
	a := e.as(alice)
	rotate := func(pages []int, degrees int) int {
		return a.do("POST", "/api/pending/"+itoa(id)+"/rotate-pages", rotatePagesRequest{Pages: pages, Degrees: degrees}).Code
	}

	before := a.get("/api/pending/" + itoa(id) + "/pages").Body.String()
	if code := rotate([]int{2}, 180); code != 204 {
		t.Fatalf("rotate page 2: status %d", code)
	}
	if after := a.get("/api/pending/" + itoa(id) + "/pages").Body.String(); before == after {
		t.Error("the pages' version should change with the file")
	}
	if got := e.pagesOf("scan.pdf"); strings.Join(got, ",") != "one,two" {
		t.Errorf("pages = %v, want both, in order", got)
	}
	item, _ := e.srv.App.DB.PendingByID(alice, id)
	if item.Status != "pending" || item.SuggestedFilename != "bill.pdf" {
		t.Errorf("item = %s %q, want the suggestion kept", item.Status, item.SuggestedFilename)
	}
	if png, _ := e.srv.App.DB.PendingThumbnail(alice, id); string(png) != "old" {
		t.Error("the thumbnail should stay while the first page does")
	}

	// Turning the first page redraws the thumbnail.
	if code := rotate([]int{1}, -90); code != 204 {
		t.Fatalf("rotate page 1: status %d", code)
	}
	if png, _ := e.srv.App.DB.PendingThumbnail(alice, id); !strings.HasPrefix(string(png), "\x89PNG") {
		t.Error("the thumbnail should be redrawn from the turned first page")
	}

	for name, tc := range map[string]struct {
		pages   []int
		degrees int
	}{
		"no turn":         {[]int{1}, 0},
		"not a quarter":   {[]int{1}, 45},
		"past the end":    {[]int{3}, 90},
		"no pages at all": {nil, 90},
	} {
		if code := rotate(tc.pages, tc.degrees); code != 400 {
			t.Errorf("%s: status %d, want 400", name, code)
		}
	}

	if _, err := e.srv.App.DB.MarkProcessing(alice, "scan.pdf"); err != nil {
		t.Fatal(err)
	}
	if code := rotate([]int{1}, 90); code != 409 {
		t.Errorf("while being read: status %d, want 409", code)
	}
}

func TestCombineJoinsDocumentsIntoTheFirst(t *testing.T) {
	e := newEnv(t)
	a1 := e.scanPDF("a.pdf", store.PendingItem{SuggestedFilename: "a.pdf"}, "a1", "a2")
	b1 := e.scanPDF("b.pdf", store.PendingItem{Error: "boom"}, "b1")
	c1 := e.scanPDF("c.pdf", store.PendingItem{}, "c1")
	if err := e.srv.App.DB.ResolvePending(alice, c1, "rejected"); err != nil {
		t.Fatal(err)
	}
	a := e.as(alice)

	// In the order asked for, not the order of the ids.
	rec := a.do("POST", "/api/pending/combine", combineRequest{IDs: []int64{b1, a1, c1}})
	var got combineResponse
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &got) != nil {
		t.Fatalf("combine: status %d, body %s", rec.Code, rec.Body.String())
	}
	if got.ID != b1 || got.Failed != 0 {
		t.Errorf("combine = %+v, want the first document's id and no failures", got)
	}
	if pages := e.pagesOf("b.pdf"); strings.Join(pages, ",") != "b1,a1,a2,c1" {
		t.Errorf("combined pages = %v, want [b1 a1 a2 c1]", pages)
	}
	for _, name := range []string{"a.pdf", "c.pdf"} {
		if _, err := os.Stat(filepath.Join(e.uploadDir, name)); !os.IsNotExist(err) {
			t.Errorf("%s should be deleted: %v", name, err)
		}
	}
	list := a.list()
	if len(list.Processing) != 1 || list.Processing[0].ID != b1 || len(list.Pending)+len(list.Errored)+len(list.Rejected) != 0 {
		t.Errorf("queue = %+v, want only the combined document, being read again", list)
	}
}

func TestCombineRefusesBadRequests(t *testing.T) {
	e := newEnv(t)
	x := e.scanPDF("x.pdf", store.PendingItem{}, "x")
	y := e.scanPDF("y.pdf", store.PendingItem{}, "y")
	busy := e.scanPDF("busy.pdf", store.PendingItem{}, "z")
	if _, err := e.srv.App.DB.MarkProcessing(alice, "busy.pdf"); err != nil {
		t.Fatal(err)
	}
	a := e.as(alice)
	for name, tc := range map[string]struct {
		ids  []int64
		want int
	}{
		"a single document": {[]int64{x}, 400},
		"twice the same":    {[]int64{x, x}, 400},
		"one being read":    {[]int64{x, busy}, 409},
		"unknown":           {[]int64{x, 9999}, 404},
	} {
		if rec := a.do("POST", "/api/pending/combine", combineRequest{IDs: tc.ids}); rec.Code != tc.want {
			t.Errorf("%s: status %d, want %d (%s)", name, rec.Code, tc.want, rec.Body.String())
		}
	}
	// Bob can't combine alice's documents.
	if rec := e.as(bob).do("POST", "/api/pending/combine", combineRequest{IDs: []int64{x, y}}); rec.Code != 404 {
		t.Errorf("bob: status %d, want 404", rec.Code)
	}
	if len(e.pagesOf("x.pdf")) != 1 || len(e.pagesOf("y.pdf")) != 1 {
		t.Error("refused combines must leave the files alone")
	}
}

func TestSplitCutsADocumentInTwoNextToEachOther(t *testing.T) {
	e := newEnv(t)
	if err := os.MkdirAll(filepath.Join(e.uploadDir, "Letters"), 0o755); err != nil {
		t.Fatal(err)
	}
	id := e.scanPDF("Letters/scan.pdf", store.PendingItem{SuggestedFilename: "letter.pdf"}, "a1", "a2", "b1", "b2")
	// The obvious name is taken by a document filed earlier.
	filed := e.scan("Letters/scan (2).pdf", store.PendingItem{})
	if err := e.srv.App.DB.ResolvePending(alice, filed, "accepted"); err != nil {
		t.Fatal(err)
	}
	os.Remove(filepath.Join(e.uploadDir, "Letters", "scan (2).pdf"))
	a := e.as(alice)

	rec := a.do("POST", "/api/pending/"+itoa(id)+"/split", splitRequest{At: 3})
	var got splitResponse
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &got) != nil {
		t.Fatalf("split: status %d, body %s", rec.Code, rec.Body.String())
	}
	if got.ID != id || got.NewID == 0 || got.NewID == id || got.Path != "Letters/scan (3).pdf" {
		t.Errorf("split = %+v, want the same id, a new one, and Letters/scan (3).pdf", got)
	}
	if pages := e.pagesOf("Letters/scan.pdf"); strings.Join(pages, ",") != "a1,a2" {
		t.Errorf("first part = %v, want [a1 a2]", pages)
	}
	if pages := e.pagesOf("Letters/scan (3).pdf"); strings.Join(pages, ",") != "b1,b2" {
		t.Errorf("second part = %v, want [b1 b2]", pages)
	}
	list := a.list()
	ids := map[int64]bool{}
	for _, it := range list.Processing {
		ids[it.ID] = true
	}
	if len(list.Processing) != 2 || !ids[id] || !ids[got.NewID] || len(list.Pending) != 0 {
		t.Errorf("queue = %+v, want both parts being read", list)
	}
}

func TestSplitRefusesBadRequests(t *testing.T) {
	e := newEnv(t)
	x := e.scanPDF("x.pdf", store.PendingItem{}, "x1", "x2")
	one := e.scanPDF("one.pdf", store.PendingItem{}, "only")
	busy := e.scanPDF("busy.pdf", store.PendingItem{}, "z1", "z2")
	if _, err := e.srv.App.DB.MarkProcessing(alice, "busy.pdf"); err != nil {
		t.Fatal(err)
	}
	a := e.as(alice)
	for name, tc := range map[string]struct {
		id   int64
		body any
		want int
	}{
		"no page":            {x, map[string]int{}, 400},
		"before page 1":      {x, splitRequest{At: 1}, 400},
		"past the end":       {x, splitRequest{At: 3}, 400},
		"a single page":      {one, splitRequest{At: 2}, 400},
		"one being read":     {busy, splitRequest{At: 2}, 409},
		"unknown":            {9999, splitRequest{At: 2}, 404},
		"not a request body": {x, "at 2", 400},
	} {
		if rec := a.do("POST", "/api/pending/"+itoa(tc.id)+"/split", tc.body); rec.Code != tc.want {
			t.Errorf("%s: status %d, want %d (%s)", name, rec.Code, tc.want, rec.Body.String())
		}
	}
	if rec := e.as(bob).do("POST", "/api/pending/"+itoa(x)+"/split", splitRequest{At: 2}); rec.Code != 404 {
		t.Errorf("bob: status %d, want 404", rec.Code)
	}
	if len(e.pagesOf("x.pdf")) != 2 || len(e.pagesOf("busy.pdf")) != 2 {
		t.Error("refused splits must leave the files alone")
	}
	if files := filesIn(t, e.uploadDir); len(files) != 3 {
		t.Errorf("refused splits must not add files: %v", files)
	}
}
