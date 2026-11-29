package store

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// NotWritableError reports that the database, or the folder it is in,
// cannot be written by this process. SQLite on its own only says "attempt
// to write a readonly database", which names neither the file nor the
// reason; this error names both, and who owns the file.
type NotWritableError struct {
	Path  string // the file or folder that is not writable
	IsDir bool
	Err   error // what the operating system said
}

func (e *NotWritableError) Error() string {
	what := "database file"
	if e.IsDir {
		what = "database folder"
	}
	if errors.Is(e.Err, syscall.EROFS) {
		return fmt.Sprintf("%s %s is on a read-only file system (mounted read-only?)", what, e.Path)
	}
	msg := fmt.Sprintf("%s %s is not writable by this process (%s)", what, e.Path, processIdentity())
	if owner := ownerOf(e.Path); owner != "" {
		msg += "; it is owned by " + owner
	}
	return msg + ": " + e.Err.Error()
}

func (e *NotWritableError) Unwrap() error { return e.Err }

// checkWritable makes sure the database can be opened for writing before
// SQLite tries to, so a permission problem is reported in plain words.
// In WAL mode SQLite creates the -wal and -shm files next to the database,
// so the folder has to be writable too, not just the file.
func checkWritable(path string) error {
	dir := filepath.Dir(path)
	st, err := os.Stat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("database folder %s does not exist", dir)
	case errors.Is(err, fs.ErrPermission):
		return &NotWritableError{Path: dir, IsDir: true, Err: err}
	case err != nil:
		return fmt.Errorf("database folder %s: %w", dir, err)
	case !st.IsDir():
		return fmt.Errorf("database folder %s is not a folder", dir)
	}

	f, err := os.CreateTemp(dir, ".docifier-write-test-*")
	if err != nil {
		return &NotWritableError{Path: dir, IsDir: true, Err: unwrapPathError(err)}
	}
	f.Close()
	os.Remove(f.Name())

	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		f, err := os.OpenFile(p, os.O_RDWR, 0)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return &NotWritableError{Path: p, Err: unwrapPathError(err)}
		}
		f.Close()
	}
	return nil
}

// unwrapPathError drops the "open <path>:" prefix, which NotWritableError
// already states.
func unwrapPathError(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}

func processIdentity() string {
	return fmt.Sprintf("uid %d, gid %d", os.Getuid(), os.Getgid())
}
