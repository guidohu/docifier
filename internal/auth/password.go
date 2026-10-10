// Package auth provides password hashing, the set of configured users,
// login sessions and the HTTP middleware that protects the API.
package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/argon2"
)

// Argon2id parameters for new hashes: 64 MiB, 3 passes, 2 lanes — above the
// OWASP minimum for argon2id (19 MiB, 2 passes, 1 lane) while still taking
// well under a second on a small server. They are stored in each hash, so
// they can be raised later without invalidating existing hashes.
const (
	argonMemoryKiB = 64 * 1024
	argonTime      = 3
	argonThreads   = 2
	argonKeyLen    = 32
	saltLen        = 16

	// MaxPasswordLen bounds the input to the (deliberately expensive) hash.
	MaxPasswordLen = 256

	// Bounds on parameters read from a stored hash, so a typo in the config
	// can't make a login allocate gigabytes.
	maxArgonMemoryKiB = 1024 * 1024
	maxArgonTime      = 20
)

var b64 = base64.RawStdEncoding

// HashPassword returns the argon2id hash of password in the standard PHC
// string format ($argon2id$v=19$m=65536,t=3,p=2$<salt>$<hash>), which is
// what goes into the configuration file.
func HashPassword(password string) (string, error) {
	if password == "" {
		return "", errors.New("password must not be empty")
	}
	if len(password) > MaxPasswordLen {
		return "", fmt.Errorf("password must be at most %d bytes", MaxPasswordLen)
	}
	salt := make([]byte, saltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("generate salt: %w", err)
	}
	key := argon2.IDKey([]byte(password), salt, argonTime, argonMemoryKiB, argonThreads, argonKeyLen)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, argonMemoryKiB, argonTime, argonThreads, b64.EncodeToString(salt), b64.EncodeToString(key)), nil
}

type argonHash struct {
	memory  uint32
	time    uint32
	threads uint8
	salt    []byte
	key     []byte
}

func parseHash(encoded string) (argonHash, error) {
	var h argonHash
	parts := strings.Split(encoded, "$")
	// "", "argon2id", "v=19", "m=..,t=..,p=..", salt, key
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" {
		return h, errors.New("not an argon2id hash")
	}
	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return h, errors.New("unsupported argon2 version")
	}
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &h.memory, &h.time, &h.threads); err != nil {
		return h, errors.New("malformed argon2 parameters")
	}
	if h.memory == 0 || h.memory > maxArgonMemoryKiB || h.time == 0 || h.time > maxArgonTime || h.threads == 0 {
		return h, errors.New("argon2 parameters out of range")
	}
	var err error
	if h.salt, err = b64.DecodeString(parts[4]); err != nil || len(h.salt) == 0 {
		return h, errors.New("malformed argon2 salt")
	}
	if h.key, err = b64.DecodeString(parts[5]); err != nil || len(h.key) == 0 {
		return h, errors.New("malformed argon2 hash")
	}
	return h, nil
}

// ValidateHash reports whether encoded is a well-formed argon2id hash.
func ValidateHash(encoded string) error {
	_, err := parseHash(encoded)
	return err
}

// VerifyPassword reports whether password matches the encoded hash. A
// malformed hash never matches.
func VerifyPassword(encoded, password string) bool {
	h, err := parseHash(encoded)
	if err != nil || len(password) > MaxPasswordLen {
		return false
	}
	key := argon2.IDKey([]byte(password), h.salt, h.time, h.memory, h.threads, uint32(len(h.key)))
	return subtle.ConstantTimeCompare(key, h.key) == 1
}
