package store

import (
	"database/sql"
	"fmt"
	"time"
)

// How a user wants dates in the filenames docifier suggests.

// Date modes.
const (
	// DateAuto dates a filename only when the files it is filed next to are
	// dated (the archive's own convention decides). The default.
	DateAuto = "auto"
	// DateAlways dates every filename, whatever the folder does.
	DateAlways = "always"
	// DateNever leaves the date out of every filename.
	DateNever = "never"
)

// DateFormats are the date spellings a user can choose, most common first.
// The empty format (not listed) means "as the folder's files write it".
var DateFormats = []string{
	"YYYY-MM-DD",
	"YYYYMMDD",
	"YYMMDD",
	"YYYY_MM_DD",
	"YYYY.MM.DD",
	"DD.MM.YYYY",
	"DD-MM-YYYY",
	"DD_MM_YYYY",
}

// NamingPrefs is how a user wants their filenames dated. The zero value is
// the default: Auto, in the folder's own format.
type NamingPrefs struct {
	DateMode   string // DateAuto, DateAlways or DateNever; "" is DateAuto
	DateFormat string // one of DateFormats, or "" for the folder's own
}

// Mode is DateMode with the default filled in.
func (p NamingPrefs) Mode() string {
	if p.DateMode == "" {
		return DateAuto
	}
	return p.DateMode
}

// Validate reports a mode or format that isn't one of the known ones.
func (p NamingPrefs) Validate() error {
	switch p.DateMode {
	case "", DateAuto, DateAlways, DateNever:
	default:
		return fmt.Errorf("unknown date mode %q", p.DateMode)
	}
	if p.DateFormat == "" {
		return nil
	}
	for _, f := range DateFormats {
		if f == p.DateFormat {
			return nil
		}
	}
	return fmt.Errorf("unknown date format %q", p.DateFormat)
}

const namingSchema = `
-- How a user wants the filenames docifier suggests dated. No row means the
-- default: dated only when the folder's files are, in their format.
CREATE TABLE IF NOT EXISTS user_naming (
	username     TEXT PRIMARY KEY,
	date_mode    TEXT NOT NULL DEFAULT 'auto',
	date_format  TEXT NOT NULL DEFAULT '',
	updated_at   DATETIME
);`

// NamingPrefs returns the user's filename preferences, or the default if
// they haven't saved any.
func (d *DB) NamingPrefs(user string) (NamingPrefs, error) {
	var p NamingPrefs
	err := d.QueryRow(`SELECT date_mode, date_format FROM user_naming WHERE username = ?`, user).Scan(&p.DateMode, &p.DateFormat)
	if err == sql.ErrNoRows {
		return NamingPrefs{DateMode: DateAuto}, nil
	}
	if err != nil {
		return NamingPrefs{DateMode: DateAuto}, err
	}
	p.DateMode = p.Mode()
	return p, nil
}

// SetNamingPrefs saves the user's filename preferences.
func (d *DB) SetNamingPrefs(user string, p NamingPrefs) error {
	if err := p.Validate(); err != nil {
		return err
	}
	_, err := d.Exec(`
		INSERT INTO user_naming (username, date_mode, date_format, updated_at) VALUES (?, ?, ?, ?)
		ON CONFLICT(username) DO UPDATE SET date_mode=excluded.date_mode, date_format=excluded.date_format, updated_at=excluded.updated_at`,
		user, p.Mode(), p.DateFormat, time.Now().UTC())
	return err
}
