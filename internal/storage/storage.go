// Package storage gives the upload and archive folders one interface,
// whether they are directories on the server or folders in a user's
// ownCloud reached over WebDAV. All paths passed in and out are
// slash-separated and relative to the folder's root ("" is the root itself).
package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The kinds of storage a user can choose for a folder.
const (
	KindLocal    = "local"
	KindOwnCloud = "owncloud"
	// KindSMB is an upload folder a scanner reaches over SMB. Its path is the
	// SMB account; what docifier watches is that account's private inbox, a
	// folder on the server (see package smb).
	KindSMB = "smb"
)

var (
	ErrNotExist = fs.ErrNotExist
	ErrExist    = fs.ErrExist
)

// Entry is a file or folder.
type Entry struct {
	Name    string
	IsDir   bool
	Size    int64
	ModTime time.Time
}

// FS is a folder tree.
type FS interface {
	Kind() string
	// Identity names the tree (server path, or WebDAV URL and user): two
	// FS values with the same identity are the same tree.
	Identity() string

	List(ctx context.Context, dir string) ([]Entry, error)
	Stat(ctx context.Context, rel string) (Entry, error)
	Open(ctx context.Context, rel string) (io.ReadCloser, error)
	// Write creates the file; it fails with ErrExist rather than overwrite.
	// The parent folder must exist.
	Write(ctx context.Context, rel string, r io.Reader) error
	MkdirAll(ctx context.Context, rel string) error
	Remove(ctx context.Context, rel string) error
	// Rename moves a file within the tree; it fails with ErrExist rather
	// than overwrite. The target's parent folder must exist.
	Rename(ctx context.Context, from, to string) error
	// Replace swaps an existing file's contents for r's in one step:
	// readers see the old file or the new one, never a half-written one.
	// The new contents are written next to the file under a hidden name
	// (which the watcher ignores) and then moved over it.
	Replace(ctx context.Context, rel string, r io.Reader) error
}

// ErrChanged means a file was not replaced because it changed since it was
// read.
var ErrChanged = errors.New("the file changed in the meantime")

// ReplaceIfUnchanged replaces the file at rel with data (see FS.Replace),
// unless its size or modification time differ from was, as Stat reported
// them before it was read: then it was changed (or swapped for another file
// of the same name) since, and is left alone with ErrChanged.
func ReplaceIfUnchanged(ctx context.Context, f FS, rel string, was Entry, data []byte) error {
	now, err := f.Stat(ctx, rel)
	if err != nil {
		return err
	}
	if now.IsDir || now.Size != was.Size || !now.ModTime.Equal(was.ModTime) {
		return ErrChanged
	}
	return f.Replace(ctx, rel, bytes.NewReader(data))
}

// replaceTempName is the hidden name a file's new contents are written to
// before they are moved over it.
func replaceTempName(name string) string {
	return fmt.Sprintf(".%s.docifier-%d.tmp", name, time.Now().UnixNano())
}

// Clean validates and normalizes a relative path: no absolute paths, no
// ".." that climbs out, no NUL bytes. The empty path (the root) is valid.
func Clean(rel string) (string, error) {
	if strings.ContainsRune(rel, 0) {
		return "", errors.New("invalid path")
	}
	rel = strings.ReplaceAll(rel, "\\", "/")
	// Resolve "." and ".." ourselves: ".." is fine as long as it doesn't
	// climb above the root ("a/b/../c"), which path.Clean would hide by
	// clamping "/../x" to "/x".
	var segs []string
	for _, seg := range strings.Split(rel, "/") {
		switch seg {
		case "", ".":
		case "..":
			if len(segs) == 0 {
				return "", errors.New("path escapes the folder")
			}
			segs = segs[:len(segs)-1]
		default:
			segs = append(segs, seg)
		}
	}
	return strings.Join(segs, "/"), nil
}

// Join returns dir/name relative to the root.
func Join(dir, name string) string {
	if dir == "" || dir == "." {
		return name
	}
	return dir + "/" + name
}

// IsHidden reports whether a file name is a dotfile (skipped everywhere).
func IsHidden(name string) bool { return strings.HasPrefix(name, ".") }

// IsPDF reports whether a file is one docifier can process: a PDF that is not
// hidden (a dotfile is often an incomplete transfer). Only these are taken
// from the inbox and indexed from the archive; videos, spreadsheets and the
// like are left alone. name may be a bare name or a path.
func IsPDF(name string) bool {
	base := path.Base(name)
	return !IsHidden(base) && strings.EqualFold(path.Ext(base), ".pdf")
}

// Exists reports whether rel exists.
func Exists(ctx context.Context, f FS, rel string) (bool, error) {
	_, err := f.Stat(ctx, rel)
	if errors.Is(err, ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// Walk calls fn for every file below dir (recursively, skipping dotfiles and
// dot folders), with its path relative to the root.
func Walk(ctx context.Context, f FS, dir string, fn func(rel string, e Entry) error) error {
	entries, err := f.List(ctx, dir)
	if err != nil {
		return err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
	for _, e := range entries {
		if IsHidden(e.Name) {
			continue
		}
		rel := Join(dir, e.Name)
		if e.IsDir {
			if err := Walk(ctx, f, rel, fn); err != nil {
				return err
			}
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := fn(rel, e); err != nil {
			return err
		}
	}
	return nil
}

// localPather is implemented by trees that are directories on this machine.
type localPather interface {
	LocalPath(rel string) (string, error)
}

// Fetch makes the file readable as a local path (the PDF renderer needs
// one): the file itself for a server folder, a temporary copy for anything
// else. Call cleanup when done; it is always safe to call.
func Fetch(ctx context.Context, f FS, rel string) (localPath string, cleanup func(), err error) {
	f, rel = Resolve(f, rel)
	if lp, ok := f.(localPather); ok {
		p, err := lp.LocalPath(rel)
		return p, func() {}, err
	}
	src, err := f.Open(ctx, rel)
	if err != nil {
		return "", func() {}, err
	}
	defer src.Close()

	tmp, err := os.CreateTemp("", "docifier-*"+path.Ext(rel))
	if err != nil {
		return "", func() {}, err
	}
	cleanup = func() { os.Remove(tmp.Name()) }
	if _, err := io.Copy(tmp, src); err != nil {
		tmp.Close()
		cleanup()
		return "", func() {}, fmt.Errorf("download %s: %w", rel, err)
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return "", func() {}, err
	}
	return tmp.Name(), cleanup, nil
}

// Transfer moves a file from one tree to another (or within one): a rename
// when both are the same tree, otherwise a copy followed by deleting the
// source — never in the other order, so a failure can't lose the file. The
// target's parent folder must exist; an existing target is never replaced.
func Transfer(ctx context.Context, src FS, srcRel string, dst FS, dstRel string) error {
	// Several folders presented as one: work with the folders themselves, so
	// two paths in one ownCloud are moved there, not downloaded and uploaded.
	src, srcRel = Resolve(src, srcRel)
	dst, dstRel = Resolve(dst, dstRel)
	if src.Identity() == dst.Identity() {
		return src.Rename(ctx, srcRel, dstRel)
	}
	r, err := src.Open(ctx, srcRel)
	if err != nil {
		return fmt.Errorf("read %s: %w", srcRel, err)
	}
	defer r.Close()
	if err := dst.Write(ctx, dstRel, r); err != nil {
		return fmt.Errorf("write %s: %w", dstRel, err)
	}
	if err := src.Remove(ctx, srcRel); err != nil {
		return fmt.Errorf("remove %s after copying: %w", srcRel, err)
	}
	return nil
}

// inlineTypes are the file types a browser may display from our own origin.
// Anything else (HTML, SVG, scripts, ...) is always sent as a download, so a
// hostile file in a shared folder can't run script in a user's session.
var inlineTypes = map[string]bool{".pdf": true, ".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".txt": true}

// ServeFile sends a file to a browser, inline (so PDFs open in the viewer)
// or as a download. Range requests work, so PDF viewers can seek.
func ServeFile(w http.ResponseWriter, r *http.Request, f FS, rel string, download bool) {
	name := path.Base(rel)
	f, rel = Resolve(f, rel)
	disposition := "inline"
	if download || !inlineTypes[strings.ToLower(path.Ext(name))] {
		disposition = "attachment"
	}
	cd := disposition + "; filename*=UTF-8''" + escapeHeaderFilename(name)

	switch f := f.(type) {
	case *Local:
		p, err := f.LocalPath(rel)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		file, err := os.Open(p)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer file.Close()
		info, err := file.Stat()
		if err != nil || info.IsDir() {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Disposition", cd)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		http.ServeContent(w, r, name, info.ModTime(), file)
	case *DAV:
		f.serve(w, r, rel, cd)
	default:
		r2, err := f.Open(r.Context(), rel)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer r2.Close()
		w.Header().Set("Content-Type", contentTypeFor(name))
		w.Header().Set("Content-Disposition", cd)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		io.Copy(w, r2)
	}
}

// contentTypeFor is the media type a file is served with, from its
// extension alone.
func contentTypeFor(name string) string {
	if t := mime.TypeByExtension(path.Ext(name)); t != "" {
		return t
	}
	return "application/octet-stream"
}

func escapeHeaderFilename(name string) string {
	var b strings.Builder
	for _, c := range []byte(name) {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', strings.IndexByte("-._~", c) >= 0:
			b.WriteByte(c)
		default:
			b.WriteString("%" + strings.ToUpper(strconv.FormatInt(int64(c)+256, 16)[1:]))
		}
	}
	return b.String()
}
