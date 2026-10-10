package auth

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// User is one account from the configuration: a plain-text username and
// the argon2id hash of its password.
type User struct {
	Username     string `json:"username"`
	PasswordHash string `json:"password_hash"`
}

// usernameRe is deliberately narrow: usernames end up in the database, in
// logs and in cookies' lookups, so no whitespace, separators or control
// characters.
var usernameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._@-]{0,63}$`)

// ParseUsersEnv parses the value of the DOCIFIER_USERS environment
// variable: entries "username:hash" separated by semicolons or newlines.
// Blank entries are ignored. (Hashes contain "$" and ",", but never ":" or
// ";", so this is unambiguous.)
func ParseUsersEnv(value string) ([]User, error) {
	var out []User
	for _, entry := range strings.FieldsFunc(value, func(r rune) bool { return r == ';' || r == '\n' || r == '\r' }) {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		name, hash, ok := strings.Cut(entry, ":")
		if !ok {
			return nil, fmt.Errorf("user entry %q is not of the form username:hash", truncate(entry, 24))
		}
		out = append(out, User{Username: strings.TrimSpace(name), PasswordHash: strings.TrimSpace(hash)})
	}
	return out, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// Users is the set of accounts that may log in.
type Users struct {
	hash  map[string]string
	order []string
}

// NewUsers builds the user set from one or more lists. A username given in
// a later list replaces the same name from an earlier one (so the
// environment can override the configuration file). Every username and hash
// is validated, so a mistake in the config fails at startup, not at login.
func NewUsers(lists ...[]User) (*Users, error) {
	u := &Users{hash: map[string]string{}}
	for _, list := range lists {
		for _, user := range list {
			if !usernameRe.MatchString(user.Username) {
				return nil, fmt.Errorf("invalid username %q: use letters, digits and . _ @ - (max 64 characters)", user.Username)
			}
			if err := ValidateHash(user.PasswordHash); err != nil {
				hint := "create one at /password or with `docifier hash-password`"
				if !strings.HasPrefix(user.PasswordHash, "$") {
					// A hash that doesn't even start with "$" has usually been
					// mangled: Docker Compose and .env files read $name as a variable.
					hint = "it does not start with \"$\" — if it comes from a Docker Compose file or .env, every $ in it must be written $$; otherwise " + hint
				}
				return nil, fmt.Errorf("user %q: password hash: %w (%s)", user.Username, err, hint)
			}
			if _, exists := u.hash[user.Username]; !exists {
				u.order = append(u.order, user.Username)
			}
			u.hash[user.Username] = user.PasswordHash
		}
	}
	if len(u.order) == 0 {
		return nil, errors.New("no users configured")
	}
	return u, nil
}

// Names returns the usernames in configuration order.
func (u *Users) Names() []string { return append([]string(nil), u.order...) }

// Has reports whether username is a configured account.
func (u *Users) Has(username string) bool {
	_, ok := u.hash[username]
	return ok
}

// dummyHash is verified against when the username is unknown, so a login
// for a nonexistent account takes as long as one with a wrong password and
// doesn't reveal which usernames exist.
var dummyHash = func() string {
	h, err := HashPassword("docifier-dummy")
	if err != nil {
		panic(err)
	}
	return h
}()

// Authenticate reports whether username and password are correct.
func (u *Users) Authenticate(username, password string) bool {
	hash, ok := u.hash[username]
	if !ok {
		VerifyPassword(dummyHash, password)
		return false
	}
	return VerifyPassword(hash, password)
}
