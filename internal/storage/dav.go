package storage

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path"
	"strings"
	"syscall"
	"time"
)

// Conn is how to reach a user's ownCloud: the WebDAV URL (for ownCloud
// https://host/remote.php/dav/files/<user>/ or the older
// https://host/remote.php/webdav/), the account name and — better than the
// real password — an app password created in ownCloud's security settings.
type Conn struct {
	URL      string
	Username string
	Password string
}

// Open returns the tree for a configured folder: a directory on the server,
// or a folder (relative to the WebDAV URL) in the user's ownCloud.
func Open(kind, folder string, c Conn) (FS, error) {
	switch kind {
	case KindLocal:
		return NewLocal(folder)
	case KindOwnCloud:
		return NewDAV(c, folder)
	}
	return nil, fmt.Errorf("unknown storage kind %q", kind)
}

// DAV is a folder on a WebDAV server such as ownCloud.
type DAV struct {
	base *url.URL // the folder; Path has no trailing slash
	user string
	pass string
	http *http.Client
}

// requestTimeout bounds one WebDAV request, including moving a whole file.
const requestTimeout = 10 * time.Minute

// NewDAV returns the tree for folder (relative to c.URL).
func NewDAV(c Conn, folder string) (*DAV, error) {
	u, err := url.Parse(strings.TrimSpace(c.URL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("the ownCloud URL must be a full http:// or https:// WebDAV address")
	}
	if u.User != nil {
		return nil, errors.New("put the ownCloud username and password in their own fields, not in the URL")
	}
	u.RawQuery, u.Fragment = "", ""
	folder, err = Clean(folder)
	if err != nil {
		return nil, err
	}
	u.Path = strings.TrimSuffix(path.Join("/", u.Path, folder), "/")
	u.RawPath = ""
	return &DAV{base: u, user: c.Username, pass: c.Password, http: &http.Client{Timeout: requestTimeout, Transport: davTransport}}, nil
}

// davTransport is used for every WebDAV request. The URL is whatever a user
// typed in, so the addresses it may connect to are checked when connecting
// (after DNS resolution, and again for every redirect), see checkDAVAddress.
var davTransport = func() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	d := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second, Control: checkDAVAddress}
	t.DialContext = d.DialContext
	return t
}()

// checkDAVAddress refuses connections that can't be an ownCloud server but
// could leak secrets from the machine docifier runs on: link-local addresses
// (169.254.169.254 is the instance-metadata service of most clouds, which
// hands out credentials), unspecified and multicast addresses. Servers on the
// local network stay reachable, since that is where a self-hosted ownCloud
// usually is.
func checkDAVAddress(network, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return fmt.Errorf("unexpected address %q", address)
	}
	ip = ip.Unmap()
	if ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() ||
		ip.IsMulticast() || ip.IsUnspecified() {
		return fmt.Errorf("connecting to %s is not allowed", ip)
	}
	return nil
}

func (d *DAV) Kind() string     { return KindOwnCloud }
func (d *DAV) Identity() string { return "dav:" + d.user + "@" + d.base.String() }

// urlFor is the URL of rel; collections get a trailing slash.
func (d *DAV) urlFor(rel string, collection bool) (*url.URL, error) {
	rel, err := Clean(rel)
	if err != nil {
		return nil, err
	}
	u := *d.base
	u.Path = path.Join(d.base.Path, rel)
	if collection && !strings.HasSuffix(u.Path, "/") {
		u.Path += "/"
	}
	return &u, nil
}

func (d *DAV) do(ctx context.Context, method string, u *url.URL, header map[string]string, body io.Reader, length int64) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.ContentLength = length
	}
	req.SetBasicAuth(d.user, d.pass)
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := d.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("reach ownCloud at %s: %w", d.base.Host, err)
	}
	return resp, nil
}

// statusError turns an unexpected response into an error that callers can
// test with errors.Is(err, ErrNotExist) / ErrExist.
func statusError(resp *http.Response, what string) error {
	io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	switch resp.StatusCode {
	case http.StatusNotFound:
		return fmt.Errorf("%s: %w", what, ErrNotExist)
	case http.StatusPreconditionFailed:
		return fmt.Errorf("%s: %w", what, ErrExist)
	case http.StatusUnauthorized, http.StatusForbidden:
		return fmt.Errorf("%s: ownCloud refused the login or access (HTTP %d) — check the username and app password", what, resp.StatusCode)
	}
	return fmt.Errorf("%s: ownCloud answered HTTP %d", what, resp.StatusCode)
}

const propfindBody = `<?xml version="1.0" encoding="utf-8"?>
<d:propfind xmlns:d="DAV:"><d:prop><d:resourcetype/><d:getcontentlength/><d:getlastmodified/></d:prop></d:propfind>`

type multistatus struct {
	Responses []struct {
		Href     string `xml:"href"`
		Propstat []struct {
			Status string `xml:"status"`
			Prop   struct {
				ResourceType struct {
					Collection *struct{} `xml:"collection"`
				} `xml:"resourcetype"`
				Length   int64  `xml:"getcontentlength"`
				Modified string `xml:"getlastmodified"`
			} `xml:"prop"`
		} `xml:"propstat"`
	} `xml:"response"`
}

type item struct {
	rel string // relative to the folder, no leading or trailing slash
	Entry
}

func (d *DAV) propfind(ctx context.Context, rel string, depth string) ([]item, error) {
	u, err := d.urlFor(rel, depth == "1")
	if err != nil {
		return nil, err
	}
	resp, err := d.do(ctx, "PROPFIND", u, map[string]string{"Depth": depth, "Content-Type": "application/xml"}, strings.NewReader(propfindBody), int64(len(propfindBody)))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusMultiStatus {
		return nil, statusError(resp, "list "+displayPath(rel))
	}
	var ms multistatus
	if err := xml.NewDecoder(io.LimitReader(resp.Body, 64<<20)).Decode(&ms); err != nil {
		return nil, fmt.Errorf("read ownCloud's answer: %w", err)
	}

	basePath := strings.TrimSuffix(d.base.Path, "/")
	var out []item
	for _, r := range ms.Responses {
		hu, err := url.Parse(strings.TrimSpace(r.Href))
		if err != nil {
			continue
		}
		p := hu.Path
		if !strings.HasPrefix(p, basePath) {
			continue
		}
		itemRel := strings.Trim(strings.TrimPrefix(p, basePath), "/")
		it := item{rel: itemRel, Entry: Entry{Name: path.Base(itemRel)}}
		for _, ps := range r.Propstat {
			if !strings.Contains(ps.Status, " 200") {
				continue
			}
			it.IsDir = ps.Prop.ResourceType.Collection != nil
			it.Size = ps.Prop.Length
			if t, err := http.ParseTime(strings.TrimSpace(ps.Prop.Modified)); err == nil {
				it.ModTime = t
			}
		}
		out = append(out, it)
	}
	return out, nil
}

func displayPath(rel string) string {
	if rel == "" {
		return "the folder"
	}
	return rel
}

func (d *DAV) List(ctx context.Context, dir string) ([]Entry, error) {
	dir, err := Clean(dir)
	if err != nil {
		return nil, err
	}
	items, err := d.propfind(ctx, dir, "1")
	if err != nil {
		return nil, err
	}
	var out []Entry
	for _, it := range items {
		if it.rel == dir { // the folder itself
			continue
		}
		out = append(out, it.Entry)
	}
	return out, nil
}

func (d *DAV) Stat(ctx context.Context, rel string) (Entry, error) {
	rel, err := Clean(rel)
	if err != nil {
		return Entry{}, err
	}
	items, err := d.propfind(ctx, rel, "0")
	if err != nil {
		return Entry{}, err
	}
	for _, it := range items {
		if it.rel == rel {
			return it.Entry, nil
		}
	}
	return Entry{}, fmt.Errorf("stat %s: %w", displayPath(rel), ErrNotExist)
}

// Ping checks that the folder can be reached with the given login.
func (d *DAV) Ping(ctx context.Context) error {
	_, err := d.propfind(ctx, "", "0")
	return err
}

func (d *DAV) Open(ctx context.Context, rel string) (io.ReadCloser, error) {
	u, err := d.urlFor(rel, false)
	if err != nil {
		return nil, err
	}
	resp, err := d.do(ctx, http.MethodGet, u, nil, nil, 0)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		return nil, statusError(resp, "download "+rel)
	}
	return resp.Body, nil
}

// Write uploads r to rel. The body is spooled to a temporary file first so
// the request carries a Content-Length, which PHP-based servers need.
func (d *DAV) Write(ctx context.Context, rel string, r io.Reader) error {
	u, err := d.urlFor(rel, false)
	if err != nil {
		return err
	}
	// If-None-Match below makes a compliant server refuse to overwrite, but
	// not every server honors it, so check first.
	if _, err := d.Stat(ctx, rel); err == nil {
		return fmt.Errorf("upload %s: %w", rel, ErrExist)
	} else if !errors.Is(err, ErrNotExist) {
		return err
	}
	tmp, err := os.CreateTemp("", "docifier-upload-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	size, err := io.Copy(tmp, r)
	if err != nil {
		return err
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return err
	}

	resp, err := d.do(ctx, http.MethodPut, u, map[string]string{"If-None-Match": "*"}, tmp, size)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusCreated, http.StatusNoContent, http.StatusOK:
		return nil
	}
	return statusError(resp, "upload "+rel)
}

func (d *DAV) MkdirAll(ctx context.Context, rel string) error {
	rel, err := Clean(rel)
	if err != nil {
		return err
	}
	cur := ""
	for _, seg := range strings.Split(rel, "/") {
		if seg == "" {
			continue
		}
		cur = Join(cur, seg)
		u, err := d.urlFor(cur, true)
		if err != nil {
			return err
		}
		resp, err := d.do(ctx, "MKCOL", u, nil, nil, 0)
		if err != nil {
			return err
		}
		code := resp.StatusCode
		resp.Body.Close()
		// 405: it already exists.
		if code != http.StatusCreated && code != http.StatusMethodNotAllowed {
			return fmt.Errorf("create folder %s: ownCloud answered HTTP %d", cur, code)
		}
	}
	return nil
}

func (d *DAV) Remove(ctx context.Context, rel string) error {
	u, err := d.urlFor(rel, false)
	if err != nil {
		return err
	}
	resp, err := d.do(ctx, http.MethodDelete, u, nil, nil, 0)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK, http.StatusNoContent, http.StatusAccepted:
		return nil
	}
	return statusError(resp, "delete "+rel)
}

func (d *DAV) Rename(ctx context.Context, from, to string) error {
	src, err := d.urlFor(from, false)
	if err != nil {
		return err
	}
	dst, err := d.urlFor(to, false)
	if err != nil {
		return err
	}
	resp, err := d.do(ctx, "MOVE", src, map[string]string{"Destination": dst.String(), "Overwrite": "F"}, nil, 0)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusCreated, http.StatusNoContent, http.StatusOK:
		return nil
	}
	return statusError(resp, "move "+from)
}

// Replace uploads the new contents under a hidden name next to the file and
// then moves them over it on the server (MOVE with Overwrite), so a sync
// client or another reader never sees a half-uploaded file. ownCloud keeps
// the replaced contents as an earlier version of the file.
func (d *DAV) Replace(ctx context.Context, rel string, r io.Reader) error {
	rel, err := Clean(rel)
	if err != nil {
		return err
	}
	if e, err := d.Stat(ctx, rel); err != nil {
		return err
	} else if e.IsDir {
		return fmt.Errorf("%s is not a file", rel)
	}
	tmpRel := path.Join(path.Dir(rel), replaceTempName(path.Base(rel)))
	if err := d.Write(ctx, tmpRel, r); err != nil {
		return err
	}
	src, err := d.urlFor(tmpRel, false)
	if err != nil {
		d.Remove(ctx, tmpRel)
		return err
	}
	dst, err := d.urlFor(rel, false)
	if err != nil {
		d.Remove(ctx, tmpRel)
		return err
	}
	resp, err := d.do(ctx, "MOVE", src, map[string]string{"Destination": dst.String(), "Overwrite": "T"}, nil, 0)
	if err != nil {
		d.Remove(context.WithoutCancel(ctx), tmpRel)
		return err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusCreated, http.StatusNoContent, http.StatusOK:
		return nil
	}
	err = statusError(resp, "replace "+rel)
	d.Remove(context.WithoutCancel(ctx), tmpRel)
	return err
}

// serve streams a file to a browser, passing Range requests through so a
// PDF viewer can jump around without downloading the whole file first.
func (d *DAV) serve(w http.ResponseWriter, r *http.Request, rel, contentDisposition string) {
	u, err := d.urlFor(rel, false)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	header := map[string]string{}
	for _, h := range []string{"Range", "If-Range"} {
		if v := r.Header.Get(h); v != "" {
			header[h] = v
		}
	}
	resp, err := d.do(r.Context(), http.MethodGet, u, header, nil, 0)
	if err != nil {
		http.Error(w, "could not reach ownCloud", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK, http.StatusPartialContent, http.StatusRequestedRangeNotSatisfiable:
	case http.StatusNotFound:
		http.NotFound(w, r)
		return
	default:
		http.Error(w, "ownCloud refused the request", http.StatusBadGateway)
		return
	}

	for _, h := range []string{"Content-Length", "Content-Range", "Accept-Ranges", "Last-Modified", "Etag"} {
		if v := resp.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	// The type comes from the file's extension, never from the WebDAV
	// server: a server (or a file in a shared folder) that labels "x.pdf" as
	// text/html would otherwise get HTML rendered inline on our origin.
	w.Header().Set("Content-Type", contentTypeFor(rel))
	w.Header().Set("Content-Disposition", contentDisposition)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(resp.StatusCode)
	io.Copy(w, resp.Body)
}
