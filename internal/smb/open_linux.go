//go:build linux

package smb

import (
	"log"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// openTracker knows which files in the shares are open right now, from
// inotify's open and close events, so a scan is never moved while Samba
// still has it open — not even when the scanner pauses longer than the quiet
// period (waiting for the next page on the glass). Samba runs in another
// container, but on the same kernel, so its opens are seen here.
//
// It can only miss an open that happened before it started watching (or
// when the kernel drops events); such a file is then judged by the quiet
// period alone.
type openTracker struct {
	f  *os.File
	fd int // the raw descriptor; f.Fd() would switch it to blocking mode

	mu   sync.Mutex
	wds  map[int32]string // watch descriptor → folder
	dirs map[string]int32
	open map[string]int // file → open handles
}

const watchMask = unix.IN_OPEN | unix.IN_CLOSE_WRITE | unix.IN_CLOSE_NOWRITE |
	unix.IN_MOVED_FROM | unix.IN_DELETE | unix.IN_DELETE_SELF | unix.IN_MOVE_SELF | unix.IN_EXCL_UNLINK

func newOpenTracker() *openTracker {
	t := &openTracker{wds: map[int32]string{}, dirs: map[string]int32{}, open: map[string]int{}}
	fd, err := unix.InotifyInit1(unix.IN_CLOEXEC | unix.IN_NONBLOCK)
	if err != nil {
		log.Printf("smb: no inotify (%v); files are judged by the quiet period alone", err)
		return t
	}
	// Non-blocking and wrapped in an os.File, so reads go through Go's poller
	// and Close ends the reading goroutine.
	t.fd = fd
	t.f = os.NewFile(uintptr(fd), "inotify")
	go t.read()
	return t
}

// Watch starts following the files of dir (no-op if already followed).
func (t *openTracker) Watch(dir string) {
	if t.f == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, ok := t.dirs[dir]; ok {
		return
	}
	wd, err := unix.InotifyAddWatch(t.fd, dir, watchMask)
	if err != nil {
		return
	}
	t.wds[int32(wd)] = dir
	t.dirs[dir] = int32(wd)
}

// IsOpen reports whether the file has an open handle.
func (t *openTracker) IsOpen(path string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.open[path] > 0
}

func (t *openTracker) Close() {
	if t.f != nil {
		t.f.Close()
	}
}

func (t *openTracker) read() {
	buf := make([]byte, 64*(unix.SizeofInotifyEvent+unix.NAME_MAX+1))
	for {
		n, err := t.f.Read(buf)
		if err != nil {
			if pe, ok := err.(*os.PathError); ok && pe.Err == syscall.EAGAIN {
				time.Sleep(50 * time.Millisecond)
				continue
			}
			return // closed
		}
		t.handle(buf[:n])
	}
}

func (t *openTracker) handle(buf []byte) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for off := 0; off+unix.SizeofInotifyEvent <= len(buf); {
		ev := (*unix.InotifyEvent)(unsafe.Pointer(&buf[off]))
		nameBytes := buf[off+unix.SizeofInotifyEvent : off+unix.SizeofInotifyEvent+int(ev.Len)]
		off += unix.SizeofInotifyEvent + int(ev.Len)

		if ev.Mask&unix.IN_Q_OVERFLOW != 0 {
			// Events were lost: forget what is open rather than keep a file
			// blocked forever; the quiet period still applies.
			t.open = map[string]int{}
			continue
		}
		dir, ok := t.wds[ev.Wd]
		if !ok {
			continue
		}
		if ev.Mask&(unix.IN_IGNORED|unix.IN_DELETE_SELF|unix.IN_MOVE_SELF) != 0 {
			if ev.Mask&unix.IN_IGNORED != 0 {
				delete(t.wds, ev.Wd)
				delete(t.dirs, dir)
			}
			continue
		}
		if ev.Mask&unix.IN_ISDIR != 0 || ev.Len == 0 {
			continue
		}
		name := string(nameBytes)
		for i := 0; i < len(name); i++ {
			if name[i] == 0 {
				name = name[:i]
				break
			}
		}
		p := filepath.Join(dir, name)
		switch {
		case ev.Mask&unix.IN_OPEN != 0:
			t.open[p]++
		case ev.Mask&(unix.IN_CLOSE_WRITE|unix.IN_CLOSE_NOWRITE) != 0:
			if t.open[p] <= 1 {
				delete(t.open, p)
			} else {
				t.open[p]--
			}
		case ev.Mask&(unix.IN_DELETE|unix.IN_MOVED_FROM) != 0:
			delete(t.open, p)
		}
	}
}
