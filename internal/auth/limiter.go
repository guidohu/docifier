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

// Blocked reports whether key has used up its budget.
func (l *limiter) Blocked(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.prune(key)) >= l.max
}

// Add records one event for key.
func (l *limiter) Add(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.prune(key)
	l.events[key] = append(l.events[key], l.now())
}

// Reset forgets key's events (after a successful login).
func (l *limiter) Reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.events, key)
}
