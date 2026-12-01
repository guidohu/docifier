package store

import "testing"

func TestNamingPrefsRoundTrip(t *testing.T) {
	db := openTestDB(t)
	if p, err := db.NamingPrefs(alice); err != nil || p != (NamingPrefs{DateMode: DateAuto}) {
		t.Fatalf("default = %+v, %v", p, err)
	}
	want := NamingPrefs{DateMode: DateAlways, DateFormat: "YYMMDD"}
	if err := db.SetNamingPrefs(alice, want); err != nil {
		t.Fatal(err)
	}
	if p, _ := db.NamingPrefs(alice); p != want {
		t.Errorf("got %+v, want %+v", p, want)
	}
	if err := db.SetNamingPrefs(alice, NamingPrefs{DateMode: DateNever}); err != nil {
		t.Fatal(err)
	}
	if p, _ := db.NamingPrefs(alice); p != (NamingPrefs{DateMode: DateNever}) {
		t.Errorf("after overwrite = %+v", p)
	}
	if p, _ := db.NamingPrefs("bob"); p.DateMode != DateAuto {
		t.Errorf("bob = %+v", p)
	}
	if err := db.SetNamingPrefs(alice, NamingPrefs{DateFormat: "nonsense"}); err == nil {
		t.Error("an unknown format was saved")
	}
}
