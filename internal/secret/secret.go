// Package secret encrypts the few credentials docifier has to keep (a
// user's ownCloud app password) so they are not readable in the database
// file or its backups.
package secret

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"strings"
)

const prefix = "v1:"

// Box encrypts and decrypts short strings with AES-256-GCM.
type Box struct {
	aead cipher.AEAD
}

// NewBox returns a Box for a 32-byte key.
func NewBox(key []byte) (*Box, error) {
	if len(key) != 32 {
		return nil, errors.New("secret key must be 32 bytes")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Box{aead: aead}, nil
}

// FromPassphrase derives a Box from an operator-chosen secret (the
// DOCIFIER_SECRET_KEY setting).
func FromPassphrase(passphrase string) (*Box, error) {
	sum := sha256.Sum256([]byte(passphrase))
	return NewBox(sum[:])
}

// FromKeyFile returns a Box using the random key stored in path, creating
// the file (mode 0600) with a fresh key on first use. Losing the file makes
// stored credentials unreadable; users then just enter them again.
func FromKeyFile(path string) (*Box, error) {
	data, err := os.ReadFile(path)
	if err == nil {
		key, derr := base64.StdEncoding.DecodeString(strings.TrimSpace(string(data)))
		if derr != nil {
			return nil, fmt.Errorf("key file %s is damaged: %w", path, derr)
		}
		return NewBox(key)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, []byte(base64.StdEncoding.EncodeToString(key)+"\n"), 0o600); err != nil {
		return nil, fmt.Errorf("create key file: %w", err)
	}
	return NewBox(key)
}

// Seal encrypts plain. The empty string stays empty, so "no password" needs
// no special handling.
func (b *Box) Seal(plain string) (string, error) {
	if plain == "" {
		return "", nil
	}
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := b.aead.Seal(nonce, nonce, []byte(plain), nil)
	return prefix + base64.StdEncoding.EncodeToString(sealed), nil
}

// Open decrypts what Seal produced. It fails if the key is not the one
// used to encrypt, or if the value was altered.
func (b *Box) Open(enc string) (string, error) {
	if enc == "" {
		return "", nil
	}
	if !strings.HasPrefix(enc, prefix) {
		return "", errors.New("unrecognized stored secret")
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(enc, prefix))
	if err != nil || len(raw) < b.aead.NonceSize() {
		return "", errors.New("stored secret is damaged")
	}
	nonce, ct := raw[:b.aead.NonceSize()], raw[b.aead.NonceSize():]
	plain, err := b.aead.Open(nil, nonce, ct, nil)
	if err != nil {
		return "", errors.New("stored secret cannot be decrypted (was the secret key changed?)")
	}
	return string(plain), nil
}
