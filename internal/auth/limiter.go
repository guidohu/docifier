package auth

import (
	"sync"
	"time"
)

// limiter is a small in-memory sliding-window counter: at most max events
// per key within window.
type limiter struct {
	mu     sync.Mutex
	max    int
	window time.Duration
	events map[string][]time.Time
	now    func() time.Time
}

// maxLimiterKeys is how many keys a limiter tracks before it sweeps out
// every key whose events have all expired, so a flood of distinct keys
// (client addresses, usernames) can't grow it without bound.
const maxLimiterKeys = 10000

func newLimiter(max int, window time.Duration) *limiter {
	return &limiter{max: max, window: window, events: map[string][]time.Time{}, now: time.Now}
}

// prune drops events outside the window; callers hold the lock.
func (l *limiter) prune(key string) []time.Time {
	cutoff := l.now().Add(-l.window)
	kept := l.events[key][:0]
	for _, t := range l.events[key] {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	if len(kept) == 0 {
		delete(l.events, key)
		return nil
	}
	l.events[key] = kept
	return kept
}

// sweepLocked prunes every key once the map has grown large.
func (l *limiter) sweepLocked() {
	if len(l.events) < maxLimiterKeys {
		return
	}
	for key := range l.events {
		l.prune(key)
	}
}

// Blocked reports whether key has used up its budget.
func (l *limiter) Blocked(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.prune(key)) >= l.max
}

// Take records one event for key if its budget allows it, and reports
// whether it did. Checking and recording happen under one lock, so
// concurrent requests can't all slip through before any of them is counted.
func (l *limiter) Take(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.sweepLocked()
	if len(l.prune(key)) >= l.max {
		return false
	}
	l.events[key] = append(l.events[key], l.now())
	return true
}

// Add records one event for key.
func (l *limiter) Add(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.sweepLocked()
	l.prune(key)
	l.events[key] = append(l.events[key], l.now())
}

// Undo forgets the most recent event of key (one Take that turned out not
// to count, such as a successful login).
func (l *limiter) Undo(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	ev := l.events[key]
	switch len(ev) {
	case 0:
	case 1:
		delete(l.events, key)
	default:
		l.events[key] = ev[:len(ev)-1]
	}
}

// Reset forgets key's events (after a successful login).
func (l *limiter) Reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.events, key)
}
