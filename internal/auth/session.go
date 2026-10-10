package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"sync"
	"time"
)

// SessionTTL is how long a login stays valid.
const SessionTTL = 14 * 24 * time.Hour

type session struct {
	user    string
	expires time.Time
}

// Sessions keeps logged-in sessions in memory, keyed by the SHA-256 of the
// random token held in the browser's cookie (so the map never holds a usable
// token). A restart logs everyone out.
type Sessions struct {
	mu  sync.Mutex
	m   map[[32]byte]session
	now func() time.Time
}

func NewSessions() *Sessions {
	return &Sessions{m: map[[32]byte]session{}, now: time.Now}
}

// Create starts a session for user and returns the token for the cookie.
func (s *Sessions) Create(user string) (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)

	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweepLocked()
	s.m[sha256.Sum256([]byte(token))] = session{user: user, expires: s.now().Add(SessionTTL)}
	return token, nil
}

// User returns the user a token belongs to, if the session exists and has
// not expired.
func (s *Sessions) User(token string) (string, bool) {
	if token == "" {
		return "", false
	}
	key := sha256.Sum256([]byte(token))
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.m[key]
	if !ok {
		return "", false
	}
	if !s.now().Before(sess.expires) {
		delete(s.m, key)
		return "", false
	}
	return sess.user, true
}

func (s *Sessions) Delete(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, sha256.Sum256([]byte(token)))
}

// DeleteUser ends every session of user, e.g. when the account is removed.
func (s *Sessions) DeleteUser(user string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, sess := range s.m {
		if sess.user == user {
			delete(s.m, k)
		}
	}
}

func (s *Sessions) sweepLocked() {
	now := s.now()
	for k, sess := range s.m {
		if !now.Before(sess.expires) {
			delete(s.m, k)
		}
	}
}
