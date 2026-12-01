package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"
)

// Mount is one folder of a Union, shown under Name.
type Mount struct {
	Name string
	FS   FS
}

// Union presents several folders as one tree: each is a top-level folder,
// named by its mount name, so the file "Finance/a.pdf" in the folder mounted as
// "Family" is "Family/Finance/a.pdf" in the union. Users with several upload
// or archive folders get one of these; the rest of the app then works on a
// single tree, as it always did.
type Union struct {
	mounts []Mount
	byName map[string]FS
}

// NoMountError is returned for a path that is not inside any folder of a
// Union (the top level of a union holds only the folders themselves).
type NoMountError struct{ Names []string }

func (e *NoMountError) Error() string {
	return "choose a folder inside one of: " + strings.Join(e.Names, ", ")
}

// mountNameRe is what a mount name may look like: one path segment that is
// not hidden and has no separators or control characters.
var mountNameRe = regexp.MustCompile(`^[^./\\\x00-\x1f][^/\\\x00-\x1f]{0,63}$`)

// ValidMountName reports whether name can be used as a folder's name.
func ValidMountName(name string) bool {
	return mountNameRe.MatchString(name) && strings.TrimSpace(name) == name
}

// NewUnion returns the union of mounts. Names must be valid and distinct.
func NewUnion(mounts []Mount) (*Union, error) {
	u := &Union{byName: map[string]FS{}}
	for _, m := range mounts {
		if !ValidMountName(m.Name) {
			return nil, fmt.Errorf("%q is not a usable folder name", m.Name)
		}
		if _, dup := u.byName[m.Name]; dup {
			return nil, fmt.Errorf("two folders are called %q", m.Name)
		}
		if m.FS == nil {
			return nil, fmt.Errorf("folder %q has no storage", m.Name)
		}
		u.byName[m.Name] = m.FS
		u.mounts = append(u.mounts, m)
	}
	return u, nil
}

// Mounts returns the folders in the order they were given.
func (u *Union) Mounts() []Mount { return append([]Mount(nil), u.mounts...) }

func (u *Union) names() []string {
	out := make([]string, len(u.mounts))
	for i, m := range u.mounts {
		out[i] = m.Name
	}
	return out
}

func (u *Union) Kind() string { return "union" }

// Identity is independent of the order of the mounts.
func (u *Union) Identity() string {
	parts := make([]string, len(u.mounts))
	for i, m := range u.mounts {
		parts[i] = m.Name + "=" + m.FS.Identity()
	}
	sort.Strings(parts)
	return "union:" + strings.Join(parts, "|")
}

// split returns the mount a path is in and the path inside it. At the top
// level (rel == "") the mount is nil.
func (u *Union) split(rel string) (name string, fs FS, rest string, err error) {
	rel, err = Clean(rel)
	if err != nil {
		return "", nil, "", err
	}
	if rel == "" {
		return "", nil, "", nil
	}
	name, rest, _ = strings.Cut(rel, "/")
	fs, ok := u.byName[name]
	if !ok {
		return name, nil, "", &NoMountError{Names: u.names()}
	}
	return name, fs, rest, nil
}

// Resolve returns the folder rel is in and the path inside it; ok is false
// for the top level and for paths in no folder.
func (u *Union) Resolve(rel string) (FS, string, bool) {
	_, fs, rest, err := u.split(rel)
	if err != nil || fs == nil {
		return u, "", false
	}
	return fs, rest, true
}

// resolver is implemented by trees made of other trees.
type resolver interface {
	Resolve(rel string) (FS, string, bool)
}

// Resolve follows rel to the folder that really holds it (through any Unions)
// and returns that folder and the path inside it. For an ordinary tree it
// returns the arguments unchanged.
func Resolve(f FS, rel string) (FS, string) {
	for {
		r, ok := f.(resolver)
		if !ok {
			return f, rel
		}
		leaf, rest, ok := r.Resolve(rel)
		if !ok {
			return f, rel
		}
		f, rel = leaf, rest
	}
}

func (u *Union) topEntries() []Entry {
	out := make([]Entry, len(u.mounts))
	for i, m := range u.mounts {
		out[i] = Entry{Name: m.Name, IsDir: true}
	}
	return out
}

func (u *Union) List(ctx context.Context, dir string) ([]Entry, error) {
	_, fs, rest, err := u.split(dir)
	if err != nil {
		if errors.As(err, new(*NoMountError)) {
			return nil, fmt.Errorf("list %s: %w", dir, ErrNotExist)
		}
		return nil, err
	}
	if fs == nil {
		return u.topEntries(), nil
	}
	return fs.List(ctx, rest)
}

func (u *Union) Stat(ctx context.Context, rel string) (Entry, error) {
	name, fs, rest, err := u.split(rel)
	if err != nil {
		if errors.As(err, new(*NoMountError)) {
			return Entry{}, fmt.Errorf("stat %s: %w", rel, ErrNotExist)
		}
		return Entry{}, err
	}
	if fs == nil {
		return Entry{IsDir: true}, nil
	}
	e, err := fs.Stat(ctx, rest)
	if err == nil && rest == "" {
		e.Name = name
	}
	return e, err
}

func (u *Union) Open(ctx context.Context, rel string) (io.ReadCloser, error) {
	_, fs, rest, err := u.split(rel)
	if err != nil {
		if errors.As(err, new(*NoMountError)) {
			return nil, fmt.Errorf("open %s: %w", rel, ErrNotExist)
		}
		return nil, err
	}
	if fs == nil || rest == "" {
		return nil, fmt.Errorf("%s is a folder", rel)
	}
	return fs.Open(ctx, rest)
}

// mounted is split for the operations that need a folder to write into.
func (u *Union) mounted(rel string) (FS, string, error) {
	_, fs, rest, err := u.split(rel)
	if err != nil {
		return nil, "", err
	}
	if fs == nil {
		return nil, "", &NoMountError{Names: u.names()}
	}
	return fs, rest, nil
}

func (u *Union) Write(ctx context.Context, rel string, r io.Reader) error {
	fs, rest, err := u.mounted(rel)
	if err != nil {
		return err
	}
	if rest == "" {
		return fmt.Errorf("%s is a folder", rel)
	}
	return fs.Write(ctx, rest, r)
}

func (u *Union) Replace(ctx context.Context, rel string, r io.Reader) error {
	fs, rest, err := u.mounted(rel)
	if err != nil {
		return err
	}
	if rest == "" {
		return fmt.Errorf("%s is a folder", rel)
	}
	return fs.Replace(ctx, rest, r)
}

func (u *Union) MkdirAll(ctx context.Context, rel string) error {
	rel, err := Clean(rel)
	if err != nil {
		return err
	}
	if rel == "" {
		return nil
	}
	fs, rest, err := u.mounted(rel)
	if err != nil {
		return err
	}
	return fs.MkdirAll(ctx, rest)
}

func (u *Union) Remove(ctx context.Context, rel string) error {
	fs, rest, err := u.mounted(rel)
	if err != nil {
		return err
	}
	if rest == "" {
		return fmt.Errorf("%s is one of your folders and cannot be removed here", rel)
	}
	return fs.Remove(ctx, rest)
}

// Rename moves a file within one folder. (Between folders, use Transfer,
// which copies.)
func (u *Union) Rename(ctx context.Context, from, to string) error {
	srcFS, srcRest, err := u.mounted(from)
	if err != nil {
		return err
	}
	dstFS, dstRest, err := u.mounted(to)
	if err != nil {
		return err
	}
	if srcFS.Identity() != dstFS.Identity() {
		return errors.New("a rename cannot cross folders")
	}
	return srcFS.Rename(ctx, srcRest, dstRest)
}

// MountNames derives a distinct, valid name for each folder, in order. A
// folder with a name of its own keeps it (errors if two clash); the others
// are named after the last part of their path, with "-2", "-3" ... added to
// avoid clashes.
func MountNames(folders []NamedFolder) ([]string, error) {
	out := make([]string, len(folders))
	taken := map[string]bool{}
	for i, f := range folders {
		name := strings.TrimSpace(f.Name)
		if name == "" {
			continue
		}
		if !ValidMountName(name) {
			return nil, fmt.Errorf("%q is not a usable folder name: use one word or phrase without slashes or a leading dot (up to 64 characters)", f.Name)
		}
		if taken[strings.ToLower(name)] {
			return nil, fmt.Errorf("two folders are called %q", name)
		}
		taken[strings.ToLower(name)] = true
		out[i] = name
	}
	for i, f := range folders {
		if out[i] != "" {
			continue
		}
		base := baseName(f.Path)
		name := base
		for n := 2; taken[strings.ToLower(name)]; n++ {
			name = fmt.Sprintf("%s-%d", base, n)
		}
		taken[strings.ToLower(name)] = true
		out[i] = name
	}
	return out, nil
}

// NamedFolder is what MountNames needs to know about a folder.
type NamedFolder struct {
	Name string // chosen by the user; may be empty
	Path string // the folder's path (or, in ownCloud, its path in the account)
}

// baseName is the last part of a path, cleaned into something usable as a
// folder name.
func baseName(path string) string {
	path = strings.ReplaceAll(strings.TrimSpace(path), "\\", "/")
	path = strings.TrimRight(path, "/")
	name := path
	if i := strings.LastIndex(path, "/"); i >= 0 {
		name = path[i+1:]
	}
	name = strings.TrimLeft(strings.TrimSpace(name), ".")
	var b strings.Builder
	for _, r := range name {
		if r < 0x20 || r == '/' || r == '\\' {
			continue
		}
		b.WriteRune(r)
	}
	name = strings.TrimSpace(b.String())
	if r := []rune(name); len(r) > 56 { // room for a "-NN" suffix
		name = string(r[:56])
	}
	if name == "" {
		return "folder"
	}
	return name
}
