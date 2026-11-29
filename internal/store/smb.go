package store

import (
	"database/sql"
	"errors"
)

// SMBAccount is the login a scanner uses to drop files into one SMB upload
// folder. Account is both the SMB username and the share name.
type SMBAccount struct {
	Account   string
	Username  string // the docifier user the folder belongs to
	NTHashEnc string // encrypted NT hash of the password
}

// InsertSMBAccount adds an account; it fails if the name is taken.
func (d *DB) InsertSMBAccount(a SMBAccount) error {
	_, err := d.Exec(`INSERT INTO smb_accounts (account, username, nt_hash_enc) VALUES (?, ?, ?)`,
		a.Account, a.Username, a.NTHashEnc)
	return err
}

// SMBAccount returns one account, or ok=false if there is none of that name.
func (d *DB) SMBAccount(account string) (a SMBAccount, ok bool, err error) {
	err = d.QueryRow(`SELECT account, username, nt_hash_enc FROM smb_accounts WHERE account = ?`, account).
		Scan(&a.Account, &a.Username, &a.NTHashEnc)
	if errors.Is(err, sql.ErrNoRows) {
		return a, false, nil
	}
	return a, err == nil, err
}

// SMBAccounts returns every account of every user, sorted by name.
func (d *DB) SMBAccounts() ([]SMBAccount, error) {
	rows, err := d.Query(`SELECT account, username, nt_hash_enc FROM smb_accounts ORDER BY account`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SMBAccount
	for rows.Next() {
		var a SMBAccount
		if err := rows.Scan(&a.Account, &a.Username, &a.NTHashEnc); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// SetSMBHash replaces an account's password hash.
func (d *DB) SetSMBHash(account, ntHashEnc string) error {
	_, err := d.Exec(`UPDATE smb_accounts SET nt_hash_enc = ? WHERE account = ?`, ntHashEnc, account)
	return err
}

// DeleteSMBAccount removes an account (no error if it is already gone).
func (d *DB) DeleteSMBAccount(account string) error {
	_, err := d.Exec(`DELETE FROM smb_accounts WHERE account = ?`, account)
	return err
}
