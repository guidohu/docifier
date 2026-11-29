package smb

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// pollInterval is how often the shares are looked at. Each look is a few
// stat calls, so it can be short; a var so tests can shrink it.
var pollInterval = time.Second

// Run empties the shares until ctx ends: every file that is closed and has
// not changed for the quiet period is moved into its account's inbox (a
// PDF), or deleted (anything else, or a file in a share nobody owns), so no
// scan stays readable over SMB.
func (s *Service) Run(ctx context.Context) {
	m := &mover{s: s, tracker: newOpenTracker(), seen: map[string]observed{}}
	defer m.tracker.Close()
	m.sweep()
	t := time.NewTicker(pollInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			m.sweep()
		}
	}
}

type mover struct {
	s       *Service
	tracker *openTracker
	// seen remembers each file's size and modification time as last looked
	// at, and when the mover last saw them change, so a client that sets an
	// old modification time can't make a growing file look finished.
	seen map[string]observed
}

type observed struct {
	size    int64
	mod     time.Time
	changed time.Time
}

func (m *mover) sweep() {
	entries, err := os.ReadDir(m.s.dropRoot())
	if err != nil {
		log.Printf("smb: list shares: %v", err)
		return
	}
	now := time.Now()
	visited := map[string]bool{}
	for _, e := range entries {
		p := filepath.Join(m.s.dropRoot(), e.Name())
		if !e.IsDir() {
			// Nothing but docifier writes here; clear it out.
			if m.ready(p, now, visited) {
				os.Remove(p)
			}
			continue
		}
		account := e.Name()
		_, known, err := m.s.Owner(account)
		if err != nil {
			log.Printf("smb: look up account %s: %v", account, err)
			continue
		}
		if !known || !ValidAccount(account) {
			// A share whose account is gone (removed while a scan came in).
			m.clear(p, now, visited)
			continue
		}
		m.empty(account, p, now, visited)
	}
	for p := range m.seen {
		if !visited[p] {
			delete(m.seen, p)
		}
	}
}

// empty moves every finished file below dir (subfolders included: some
// scanners make one per day) into the account's inbox, and removes
// subfolders left empty.
func (m *mover) empty(account, dir string, now time.Time, visited map[string]bool) {
	m.tracker.Watch(dir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			log.Printf("smb: list %s: %v", dir, err)
		}
		return
	}
	for _, e := range entries {
		p := filepath.Join(dir, e.Name())
		if e.IsDir() {
			m.empty(account, p, now, visited)
			if p != m.s.DropDir(account) && m.ready(p, now, visited) {
				os.Remove(p) // only succeeds once it is empty
			}
			continue
		}
		if !m.ready(p, now, visited) {
			continue
		}
		name := e.Name()
		switch {
		case !e.Type().IsRegular():
			os.Remove(p)
		case strings.HasPrefix(name, "."), !strings.EqualFold(filepath.Ext(name), ".pdf"):
			// Only PDFs can be processed; anything else (a JPEG, a temporary
			// file, macOS's ._ files) must not stay on the share either.
			os.Remove(p)
			if !strings.HasPrefix(name, ".") {
				m.s.problem(account, fmt.Sprintf("%s was deleted: only PDF files are processed — set the scanner to PDF", name))
			}
		default:
			if err := m.moveToInbox(account, p, name, now); err != nil {
				m.s.problem(account, fmt.Sprintf("%s could not be taken off the share: %v", name, err))
				continue
			}
			m.s.received(account, name)
		}
	}
}

// clear deletes everything in a share nobody owns, then the share itself.
func (m *mover) clear(dir string, now time.Time, visited map[string]bool) {
	m.tracker.Watch(dir)
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		p := filepath.Join(dir, e.Name())
		if e.IsDir() {
			m.clear(p, now, visited)
			continue
		}
		if m.ready(p, now, visited) {
			os.Remove(p)
		}
	}
	if m.ready(dir, now, visited) {
		os.Remove(dir)
	}
}

// ready reports whether p is closed and has not changed for the quiet
// period: by its own times (the change time can't be set by a client) and
// by what the mover has seen of it.
func (m *mover) ready(p string, now time.Time, visited map[string]bool) bool {
	visited[p] = true
	info, err := os.Lstat(p)
	if err != nil {
		return false
	}
	o, ok := m.seen[p]
	if !ok || o.size != info.Size() || !o.mod.Equal(info.ModTime()) {
		changed := now
		if !ok {
			// First look (e.g. after a restart): trust the file's own times.
			changed = latest(info.ModTime(), changeTime(info))
		}
		o = observed{size: info.Size(), mod: info.ModTime(), changed: changed}
		m.seen[p] = o
	}
	if !info.IsDir() && m.tracker.IsOpen(p) {
		return false
	}
	last := latest(o.changed, info.ModTime(), changeTime(info))
	return now.Sub(last) >= m.s.quiet
}

func latest(ts ...time.Time) time.Time {
	var max time.Time
	for _, t := range ts {
		if t.After(max) {
			max = t
		}
	}
	return max
}

// moveToInbox renames the file into the inbox under a name no other scan
// has: the time it arrived in front of the name the scanner gave it, since
// many scanners use the same name every time (the share looks empty to them
// once the earlier scan is gone).
func (m *mover) moveToInbox(account, src, name string, now time.Time) error {
	inbox := m.s.InboxDir(account)
	if err := os.MkdirAll(inbox, 0o700); err != nil {
		return err
	}
	stamp := now.Format("20060102-150405")
	base := strings.TrimSuffix(name, filepath.Ext(name))
	ext := filepath.Ext(name)
	for n := 1; n < 1000; n++ {
		candidate := stamp + "_" + name
		if n > 1 {
			candidate = fmt.Sprintf("%s_%s-%d%s", stamp, base, n, ext)
		}
		dst := filepath.Join(inbox, candidate)
		if _, err := os.Lstat(dst); err == nil {
			continue
		}
		return os.Rename(src, dst)
	}
	return errors.New("no free name in the inbox")
}
