package review

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestNamingPreferencesAreSavedPerUser(t *testing.T) {
	e := newEnv(t)
	a, b := e.as(alice), e.as(bob)

	var got namingDTO
	rec := a.get("/api/settings/naming")
	if rec.Code != http.StatusOK {
		t.Fatalf("get: %d %s", rec.Code, rec.Body)
	}
	json.Unmarshal(rec.Body.Bytes(), &got)
	if got.DateMode != "auto" || got.DateFormat != "" || len(got.Formats) == 0 {
		t.Fatalf("default = %+v, want auto in the folder's format, with the formats listed", got)
	}

	if rec := a.do("PUT", "/api/settings/naming", namingDTO{DateMode: "always", DateFormat: "YYYYMMDD"}); rec.Code != http.StatusOK {
		t.Fatalf("put: %d %s", rec.Code, rec.Body)
	}
	json.Unmarshal(a.get("/api/settings/naming").Body.Bytes(), &got)
	if got.DateMode != "always" || got.DateFormat != "YYYYMMDD" {
		t.Errorf("after saving = %+v", got)
	}
	got = namingDTO{}
	json.Unmarshal(b.get("/api/settings/naming").Body.Bytes(), &got)
	if got.DateMode != "auto" {
		t.Errorf("bob sees alice's preference: %+v", got)
	}
}

func TestNamingPreferencesRejectUnknownValues(t *testing.T) {
	e := newEnv(t)
	for _, body := range []namingDTO{{DateMode: "sometimes"}, {DateMode: "always", DateFormat: "MM/DD/YYYY"}} {
		if rec := e.as(alice).do("PUT", "/api/settings/naming", body); rec.Code != http.StatusBadRequest {
			t.Errorf("%+v: status %d, want 400", body, rec.Code)
		}
	}
}
