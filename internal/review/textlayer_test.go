package review

import (
	"encoding/json"
	"testing"
)

func TestTextLayerSettingIsPerUser(t *testing.T) {
	e := newEnv(t)
	a, b := e.as(alice), e.as(bob)

	textLayer := func(c *client) bool {
		t.Helper()
		rec := c.get("/api/settings")
		if rec.Code != 200 {
			t.Fatalf("GET /api/settings: %d %s", rec.Code, rec.Body.String())
		}
		var s settingsDTO
		json.Unmarshal(rec.Body.Bytes(), &s)
		return s.TextLayer
	}
	if textLayer(a) || textLayer(b) {
		t.Fatal("the text layer is off until a user turns it on")
	}

	rec := a.do("PUT", "/api/settings/text-layer", map[string]bool{"enabled": true})
	if rec.Code != 200 {
		t.Fatalf("turn on: %d %s", rec.Code, rec.Body.String())
	}
	var s settingsDTO
	if json.Unmarshal(rec.Body.Bytes(), &s); !s.TextLayer {
		t.Error("the response should show the new setting")
	}
	if !textLayer(a) || textLayer(b) {
		t.Errorf("alice = %v, bob = %v; want only alice on", textLayer(a), textLayer(b))
	}

	// Saving folders leaves it as it is.
	rec = a.do("PUT", "/api/settings", settingsDTO{
		Uploads:  []folderDTO{{Kind: "local", Path: e.uploadDir}},
		Archives: []folderDTO{{Kind: "local", Path: e.archiveDir}},
	})
	if rec.Code != 200 {
		t.Fatalf("save folders: %d %s", rec.Code, rec.Body.String())
	}
	if !textLayer(a) {
		t.Error("saving folders must not turn the text layer off")
	}

	if rec := a.do("PUT", "/api/settings/text-layer", map[string]bool{"enabled": false}); rec.Code != 200 || textLayer(a) {
		t.Errorf("turn off: %d, on = %v", rec.Code, textLayer(a))
	}
	if rec := a.do("PUT", "/api/settings/text-layer", map[string]string{}); rec.Code != 400 {
		t.Errorf("missing enabled: status %d, want 400", rec.Code)
	}
}
