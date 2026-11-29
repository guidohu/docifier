package review

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCrossSiteRequestsCannotChangeAnything(t *testing.T) {
	e := newEnv(t)
	c := e.as(alice)
	for _, h := range []map[string]string{
		{"Sec-Fetch-Site": "cross-site"},
		{"Sec-Fetch-Site": "same-site"}, // another port or subdomain
		{"Origin": "https://evil.example"},
	} {
		req := httptest.NewRequest("POST", "/api/pending/reprocess-all", strings.NewReader("{}"))
		req.AddCookie(c.cookie)
		for k, v := range h {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		e.h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%v: status %d, want 403", h, rec.Code)
		}
	}

	// The UI's own requests still work.
	req := httptest.NewRequest("POST", "/api/pending/reprocess-all", strings.NewReader("{}"))
	req.AddCookie(c.cookie)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("same-origin: status %d, want 200: %s", rec.Code, rec.Body.String())
	}

	// Reading is not affected (a cross-site page can't read the answer).
	req = httptest.NewRequest("GET", "/api/pending", nil)
	req.AddCookie(c.cookie)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	rec = httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("cross-site GET: status %d, want 200", rec.Code)
	}
}

func TestSecurityHeaders(t *testing.T) {
	e := newEnv(t)
	ui := (&client{e: e}).get("/")
	if csp := ui.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "script-src 'self'") || !strings.Contains(csp, "frame-ancestors 'self'") {
		t.Errorf("UI CSP = %q", csp)
	}
	api := e.as(alice).get("/api/pending")
	for _, rec := range []*httptest.ResponseRecorder{ui, api} {
		if rec.Header().Get("X-Content-Type-Options") != "nosniff" || rec.Header().Get("X-Frame-Options") != "SAMEORIGIN" {
			t.Errorf("missing nosniff / X-Frame-Options: %v", rec.Header())
		}
	}
	if cc := api.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("API Cache-Control = %q, want no-store", cc)
	}
}

func TestHugeRequestBodiesAreRefused(t *testing.T) {
	e := newEnv(t)
	c := e.as(alice)
	body := `{"dir":"` + strings.Repeat("a", maxAPIBody) + `","filename":"x.pdf"}`
	req := httptest.NewRequest("POST", "/api/pending/1/accept", bytes.NewReader([]byte(body)))
	req.AddCookie(c.cookie)
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status %d, want 400", rec.Code)
	}
}
