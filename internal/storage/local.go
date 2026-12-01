package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// Local is a directory on the machine docifier runs on.
type Local struct {
	root string // absolute, symlinks resolved
}

// NewLocal returns the tree rooted at the existing directory root.
func NewLocal(root string) (*Local, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(real)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", root)
	}
	return &Local{root: real}, nil
}

func (l *Local) Kind() string     { return KindLocal }
func (l *Local) Identity() string { return "local:" + l.root }
func (l *Local) Root() string     { return l.root }

// resolve maps rel to an absolute path and makes sure that, symlinks
// included, it stays inside the root. The path itself need not exist, but
// its nearest existing ancestor must be inside.
func (l *Local) resolve(rel string) (string, error) {
	rel, err := Clean(rel)
	if err != nil {
		return "", err
	}
	abs := filepath.Join(l.root, filepath.FromSlash(rel))

	existing := abs
	for {
		real, err := filepath.EvalSymlinks(existing)
		if err == nil {
			if !isWithin(l.root, real) {
				return "", errors.New("path escapes the folder")
			}
			// Re-attach the part that doesn't exist yet.
			suffix, _ := filepath.Rel(existing, abs)
			if suffix == "." {
				return real, nil
			}
			return filepath.Join(real, suffix), nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			return "", err
		}
		existing = parent
	}
}

// isWithin reports whether path is root or inside it. (A root of "/" is a
// special case: "/" + separator would be "//".)
func isWithin(root, path string) bool {
	if path == root {
		return true
	}
	return strings.HasPrefix(path, strings.TrimSuffix(root, string(filepath.Separator))+string(filepath.Separator))
}

// LocalPath returns the absolute path of rel on this machine.
func (l *Local) LocalPath(rel string) (string, error) { return l.resolve(rel) }

func (l *Local) List(ctx context.Context, dir string) ([]Entry, error) {
	abs, err := l.resolve(dir)
	if err != nil {
		return nil, err
	}
	des, err := os.ReadDir(abs)
	if err != nil {
		return nil, err
	}
	out := make([]Entry, 0, len(des))
	for _, de := range des {
		// os.Stat follows symlinks, so a link to a folder lists as a folder.
		info, err := os.Stat(filepath.Join(abs, de.Name()))
		if err != nil {
			continue // dangling link
		}
		out = append(out, Entry{Name: de.Name(), IsDir: info.IsDir(), Size: info.Size(), ModTime: info.ModTime()})
	}
	return out, nil
}

func (l *Local) Stat(ctx context.Context, rel string) (Entry, error) {
	abs, err := l.resolve(rel)
	if err != nil {
		return Entry{}, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return Entry{}, err
	}
	return Entry{Name: info.Name(), IsDir: info.IsDir(), Size: info.Size(), ModTime: info.ModTime()}, nil
}

func (l *Local) Open(ctx context.Context, rel string) (io.ReadCloser, error) {
	abs, err := l.resolve(rel)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(abs)
	if err != nil {
		return nil, err
	}
	if info, err := f.Stat(); err != nil || info.IsDir() {
		f.Close()
		return nil, fmt.Errorf("%s is not a file", rel)
	}
	return f, nil
}

func (l *Local) Write(ctx context.Context, rel string, r io.Reader) error {
	abs, err := l.resolve(rel)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(abs, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, r); err != nil {
		f.Close()
		os.Remove(abs)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(abs)
		return err
	}
	return nil
}

func (l *Local) Replace(ctx context.Context, rel string, r io.Reader) error {
	abs, err := l.resolve(rel)
	if err != nil {
		return err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a file", rel)
	}
	// In the same folder, so the rename below stays on one file system and
	// is atomic.
	dir := filepath.Dir(abs)
	tmp, err := os.OpenFile(filepath.Join(dir, replaceTempName(filepath.Base(abs))), os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
	if err != nil {
		return err
	}
	name := tmp.Name()
	_, err = io.Copy(tmp, r)
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(name, abs)
	}
	if err != nil {
		os.Remove(name)
	}
	return err
}

func (l *Local) MkdirAll(ctx context.Context, rel string) error {
	abs, err := l.resolve(rel)
	if err != nil {
		return err
	}
	return os.MkdirAll(abs, 0o755)
}

func (l *Local) Remove(ctx context.Context, rel string) error {
	abs, err := l.resolve(rel)
	if err != nil {
		return err
	}
	return os.Remove(abs)
}

// Rename moves a file, falling back to copy-and-delete when source and
// target are on different devices (os.Rename can't cross them, which is the
// normal case for a Docker bind mount next to another).
func (l *Local) Rename(ctx context.Context, from, to string) error {
	src, err := l.resolve(from)
	if err != nil {
		return err
	}
	dst, err := l.resolve(to)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(dst); err == nil {
		return ErrExist
	}
	err = os.Rename(src, dst)
	if err == nil {
		return nil
	}
	var linkErr *os.LinkError
	if !errors.As(err, &linkErr) || !errors.Is(linkErr.Err, syscall.EXDEV) {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := l.Write(ctx, to, in); err != nil {
		return err
	}
	return os.Remove(src)
}
