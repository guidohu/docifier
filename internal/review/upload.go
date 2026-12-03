package review

// Adding documents to the inbox from the browser: PDFs dragged onto the
// list are written into an inbox folder and read at once, without waiting
// for the watcher to come across them (which may take a while: change
// events are unreliable on some mounts, and an ownCloud folder is only
// listed every so often).

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	stdpath "path"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"docifier/internal/app"
	"docifier/internal/storage"
)

// maxUploadFiles bounds how many documents one upload adds.
const maxUploadFiles = 50

// uploadTimeout is how long an upload may take to arrive.
const uploadTimeout = 30 * time.Minute

// uploadPath is where documents are added.
const uploadPath = "/api/pending/upload"

// maxUploadBytes bounds the whole upload (see secure); each file is bounded
// by maxEditBytes, like a document that is edited.
const maxUploadBytes = 1 << 30

type uploadResult struct {
	// Name is the file's name as it was sent.
	Name string `json:"name"`
	// Path is where it is now in the inbox, as the queue will list it; it
	// differs from Name when that was taken. Empty if it failed.
	Path string `json:"path,omitempty"`
	// ID is its queue item, being read already.
	ID    int64  `json:"id,omitempty"`
	Error string `json:"error,omitempty"`
}

type uploadResponse struct {
	Files []uploadResult `json:"files"`
}

// handleAPIUpload writes the PDFs of a multipart upload (fields "file") into
// the inbox folder named by ?folder= (the first one if left out), each under
// its own name or, if that is taken, a numbered variant of it, and starts
// reading each: it is in the queue by the time the response is sent. Each
// file is reported on its own: one that isn't a PDF doesn't stop the others.
func (s *Server) handleAPIUpload(w http.ResponseWriter, r *http.Request) {
	user, u := s.userOf(r)
	upload := u.Upload()
	if upload == nil {
		writeJSONError(w, http.StatusConflict, "the inbox folder is not available — check it in Settings")
		return
	}
	prefix, err := uploadTarget(upload, r.URL.Query().Get("folder"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	// The server gives a request a minute to arrive; a few large scans over
	// a slow connection may need longer.
	if err := http.NewResponseController(w).SetReadDeadline(time.Now().Add(uploadTimeout)); err != nil && !errors.Is(err, http.ErrNotSupported) {
		log.Printf("upload: extend read deadline: %v", err)
	}
	mr, err := r.MultipartReader()
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "send the documents as multipart/form-data, in fields called \"file\"")
		return
	}
	resp := uploadResponse{Files: []uploadResult{}}
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			var tooBig *http.MaxBytesError
			if errors.As(err, &tooBig) {
				writeJSONError(w, http.StatusRequestEntityTooLarge, "that is too much at once — add fewer documents")
				return
			}
			writeJSONError(w, http.StatusBadRequest, "read the upload: "+err.Error())
			return
		}
		if part.FormName() != "file" || part.FileName() == "" {
			part.Close()
			continue
		}
		if len(resp.Files) == maxUploadFiles {
			part.Close()
			writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("add at most %d documents at once", maxUploadFiles))
			return
		}
		res := uploadResult{Name: part.FileName()}
		rel, err := s.saveUpload(r.Context(), user, u, upload, prefix, part)
		part.Close()
		if err != nil {
			var tooBig *http.MaxBytesError
			if errors.As(err, &tooBig) {
				writeJSONError(w, http.StatusRequestEntityTooLarge, "that is too much at once — add fewer documents")
				return
			}
			res.Error = err.Error()
		} else {
			res.Path, res.ID = rel, s.startReading(user, rel)
		}
		resp.Files = append(resp.Files, res)
	}
	if len(resp.Files) == 0 {
		writeJSONError(w, http.StatusBadRequest, "no documents were sent")
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// uploadTarget returns the inbox folder to write into, as the path its
// files have in the queue: with several inbox folders, the one called
// folder ("" for the first); with one, that one (folder must be "" or its
// name — it is the root, "").
func uploadTarget(upload storage.FS, folder string) (string, error) {
	un, ok := upload.(*storage.Union)
	if !ok {
		return "", nil
	}
	mounts := un.Mounts()
	if len(mounts) == 0 {
		return "", errors.New("no inbox folder is available right now")
	}
	if folder == "" {
		return mounts[0].Name, nil
	}
	for _, m := range mounts {
		if m.Name == folder {
			return m.Name, nil
		}
	}
	return "", fmt.Errorf("the inbox folder %q is not available right now", folder)
}

// startReading puts an added document into the queue as being read, and
// reads it, as the watcher would for a new scan. It returns its queue item.
func (s *Server) startReading(user, rel string) int64 {
	db := s.App.DB
	if _, err := db.MarkProcessing(user, rel); err != nil {
		log.Printf("upload: queue %s: %v", rel, err)
	}
	id, err := db.PendingIDByPath(user, rel)
	if err != nil {
		log.Printf("upload: find %s in the queue: %v", rel, err)
	}
	go s.App.Reprocess(context.Background(), user, rel)
	return id
}

// errNotPDF is returned for an upload that isn't a PDF.
var errNotPDF = errors.New("only PDF documents can be added")

// saveUpload writes one uploaded file into the folder prefix of the inbox f
// (see addFile) and returns its path in the queue.
func (s *Server) saveUpload(ctx context.Context, user string, u *app.UserState, f storage.FS, prefix string, part *multipart.Part) (string, error) {
	name := uploadName(part.FileName())
	if name == "" {
		return "", errors.New("the file has no usable name")
	}
	// A PDF starts with its header, though the format lets a few bytes of
	// junk come first.
	br := bufio.NewReaderSize(&cappedReader{r: part, left: maxEditBytes}, 1024)
	head, err := br.Peek(1024)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, bufio.ErrBufferFull) {
		return "", err
	}
	if !bytes.Contains(head, []byte("%PDF-")) {
		return "", errNotPDF
	}
	return s.addFile(ctx, user, u, f, prefix, name, br)
}

// addFile writes r as a new file called name, or a numbered variant of it
// ("scan (2).pdf") if that is taken, into the folder dir of the inbox f,
// whose paths are those the queue lists, and returns its path. The file is
// written under a hidden name first, which the watcher ignores, and only
// then given its real name, so it is never read half-written; that name is
// claimed first, so the watcher leaves the file to the caller.
func (s *Server) addFile(ctx context.Context, user string, u *app.UserState, f storage.FS, dir, name string, r io.Reader) (string, error) {
	tmp := storage.Join(dir, fmt.Sprintf(".%s.docifier-upload-%d.tmp", name, time.Now().UnixNano()))
	if err := f.Write(ctx, tmp, r); err != nil {
		f.Remove(context.WithoutCancel(ctx), tmp)
		if errors.Is(err, errTooLarge) {
			return "", err
		}
		return "", fmt.Errorf("save it in the inbox folder: %w", err)
	}
	ext := stdpath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	for n := 1; n <= 1000; n++ {
		candidate := name
		if n > 1 {
			candidate = fmt.Sprintf("%s (%d)%s", base, n, ext)
		}
		// Not a name the queue knows either: a filed document keeps the
		// name it arrived under (Undo puts it back there).
		rel := storage.Join(dir, candidate)
		if status, err := s.App.DB.PendingStatus(user, rel); err != nil {
			f.Remove(context.WithoutCancel(ctx), tmp)
			return "", err
		} else if status != "" {
			continue
		}
		u.Claim(rel)
		err := f.Rename(ctx, tmp, rel)
		if err != nil {
			u.Unclaim(rel)
		}
		if errors.Is(err, storage.ErrExist) {
			continue
		}
		if err != nil {
			f.Remove(context.WithoutCancel(ctx), tmp)
			return "", fmt.Errorf("save it in the inbox folder: %w", err)
		}
		return rel, nil
	}
	f.Remove(context.WithoutCancel(ctx), tmp)
	return "", fmt.Errorf("there are too many files called %s already", name)
}

// uploadName makes a file name sent by a browser safe to use in the inbox:
// just the name (no folders), without control characters, not hidden, not
// too long, ending in .pdf. "" if nothing usable is left.
func uploadName(sent string) string {
	sent = strings.ReplaceAll(sent, "\\", "/")
	sent = sent[strings.LastIndex(sent, "/")+1:]
	sent = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, sent)
	base := strings.TrimSpace(sent)
	if strings.EqualFold(stdpath.Ext(base), ".pdf") {
		base = base[:len(base)-len(".pdf")]
	}
	base = strings.TrimSpace(strings.TrimLeft(base, ". "))
	// Room for " (1000)" and the extension within the usual 255 bytes.
	if len(base) > 200 {
		cut := 200
		for cut > 0 && !utf8.RuneStart(base[cut]) {
			cut--
		}
		base = strings.TrimSpace(base[:cut])
	}
	if base == "" {
		return ""
	}
	return base + ".pdf"
}

var errTooLarge = fmt.Errorf("the document is too large (more than %d MB)", maxEditBytes>>20)

// cappedReader reads r, failing with errTooLarge past left bytes.
type cappedReader struct {
	r    io.Reader
	left int64
}

func (c *cappedReader) Read(p []byte) (int, error) {
	if c.left <= 0 {
		// Anything more at all is too much.
		var one [1]byte
		n, err := c.r.Read(one[:])
		if n > 0 {
			return 0, errTooLarge
		}
		return 0, err
	}
	if int64(len(p)) > c.left {
		p = p[:c.left]
	}
	n, err := c.r.Read(p)
	c.left -= int64(n)
	return n, err
}
