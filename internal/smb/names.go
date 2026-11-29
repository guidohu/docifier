package smb

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"math/big"
	"regexp"
	"strings"
	"unicode/utf16"

	"golang.org/x/crypto/md4" //nolint:staticcheck // NTLM needs MD4; there is no alternative.
)

// accountRe is what an SMB account name may look like: also a Linux user
// name in the Samba container (lowercase, starting with a letter, at most 32
// characters) and the share name the scanner is pointed at.
var accountRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

// ValidAccount reports whether s is a well-formed account name.
func ValidAccount(s string) bool { return accountRe.MatchString(s) }

// reserved are account names that exist in the Samba container already or
// could be confused with system accounts. Generated names always contain a
// "-", so only names with one need to be listed, plus a prefix.
var reserved = map[string]bool{"www-data": true, "systemd-network": true, "systemd-resolve": true, "systemd-timesync": true}

func isReserved(name string) bool {
	return reserved[name] || strings.HasPrefix(name, "systemd-")
}

// slug turns a name into lowercase letters, digits and single dashes.
func slug(s string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			dash = false
		case r == 'ä':
			b.WriteString("ae")
			dash = false
		case r == 'ö':
			b.WriteString("oe")
			dash = false
		case r == 'ü':
			b.WriteString("ue")
			dash = false
		default:
			if !dash && b.Len() > 0 {
				b.WriteByte('-')
				dash = true
			}
		}
	}
	return strings.Trim(b.String(), "-")
}

// maxBase leaves room for a "-NN" suffix within the 32 characters.
const maxBase = 28

// accountName makes an account name for user's folder called folder:
// "alice-hall", or "alice-hall-2" if that is taken.
func accountName(user, folder string, taken func(string) (bool, error)) (string, error) {
	u, f := slug(user), slug(folder)
	if u == "" {
		u = "user"
	}
	if f == "" {
		f = "scan"
	}
	base := u + "-" + f
	if base[0] < 'a' || base[0] > 'z' {
		base = "scan-" + base
	}
	if len(base) > maxBase {
		base = strings.TrimRight(base[:maxBase], "-")
	}
	for n := 1; n < 100; n++ {
		name := base
		if n > 1 {
			name = fmt.Sprintf("%s-%d", base, n)
		}
		if !ValidAccount(name) || isReserved(name) {
			continue
		}
		t, err := taken(name)
		if err != nil {
			return "", err
		}
		if !t {
			return name, nil
		}
	}
	return "", fmt.Errorf("no free SMB account name for %q", base)
}

// passwordAlphabet avoids characters that are easy to mix up when typed into
// a printer's panel (0/O, 1/l/I) and any punctuation, which some scanners
// reject.
const passwordAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnpqrstuvwxyz23456789"

// passwordLength: 16 characters of the alphabet above are about 92 bits,
// and short enough for scanners that limit the length.
const passwordLength = 16

func newPassword() (string, error) {
	b := make([]byte, passwordLength)
	max := big.NewInt(int64(len(passwordAlphabet)))
	for i := range b {
		n, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", err
		}
		b[i] = passwordAlphabet[n.Int64()]
	}
	return string(b), nil
}

// NTHash is the NT hash of a password (MD4 of its UTF-16LE encoding), the
// form in which Samba stores passwords, in uppercase hex.
func NTHash(password string) string {
	h := md4.New()
	for _, c := range utf16.Encode([]rune(password)) {
		h.Write([]byte{byte(c), byte(c >> 8)})
	}
	return strings.ToUpper(hex.EncodeToString(h.Sum(nil)))
}
