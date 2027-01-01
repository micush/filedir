package web

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"filedir/filesync"
	"filedir/internal/core"
	"filedir/internal/files"
)

// Sync clients send and fetch files compressed.  Uploads have routes of their own (zput, zchunk), so that a node
// that knows nothing of it answers "not found" and does not store compressed bytes as the file.

// syncZipBody is the most a compressed request may hold: a piece that did not shrink, and room to spare.
const syncZipBody = 16 << 20

// syncUnzip reads a compressed request body.  The upload limit is on what crosses the network.
func syncUnzip(rw http.ResponseWriter, r *http.Request) (io.Reader, bool) {
	r.Body = http.MaxBytesReader(rw, r.Body, syncZipBody)
	z, err := gzip.NewReader(files.FdUploadFrom(r))
	if err != nil {
		core.JsonError(rw, http.StatusBadRequest, "bad request")
		return nil, false
	}
	return z, true
}

// handleSyncUploadZChunk is the next bytes of an upload, compressed.  offset counts the file's own bytes.
func (w *WebServer) handleSyncUploadZChunk(rw http.ResponseWriter, r *http.Request, who syncWho) {
	q := r.URL.Query()
	u, f := w.fdUploadOf(rw, q.Get("id"), who.sess)
	if u == nil {
		return
	}
	off, err := strconv.ParseInt(q.Get("offset"), 10, 64)
	if err != nil || off < 0 || off > u.Size {
		core.JsonError(rw, http.StatusBadRequest, "bad request")
		return
	}
	files.FdNoDeadlines(rw)
	body, ok := syncUnzip(rw, r)
	if !ok {
		return
	}
	n, err := f.F.ResumeAppend(u.Id, off, io.LimitReader(body, u.Size-off))
	if errors.Is(err, filesync.ErrOffset) {
		core.WriteJSON(rw, http.StatusConflict, map[string]any{"ok": false, "error": "the upload is at another place", "offset": n})
		return
	}
	if err != nil && r.Context().Err() == nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		files.FdFail(rw, err)
		return
	}
	syncOK(rw, map[string]any{"offset": n})
}

// syncSendZipped answers a download compressed, from the start or from where a Range of the form "bytes=n-" says.
// false: nothing was written, and the file is to go as it is (it would hardly shrink, or the request is another).
func syncSendZipped(rw http.ResponseWriter, r *http.Request, fh io.ReaderAt, size int64, etag string) bool {
	const least, look = 1 << 10, 64 << 10
	if r.Method != http.MethodGet || !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		return false
	}
	if m := r.Header.Get("If-Match"); m != "" && m != etag {
		return false
	}
	off, code := int64(0), http.StatusOK
	if rg := r.Header.Get("Range"); rg != "" {
		from, ok := strings.CutPrefix(rg, "bytes=")
		from, open := strings.CutSuffix(from, "-")
		n, err := strconv.ParseInt(from, 10, 64)
		if !ok || !open || err != nil || n < 0 || n >= size {
			return false
		}
		off, code = n, http.StatusPartialContent
	}
	if size-off < least {
		return false
	}
	sample := make([]byte, min(look, size-off))
	if _, err := fh.ReadAt(sample, off+(size-off-int64(len(sample)))/2); err != nil && err != io.EOF {
		return false
	}
	var try bytes.Buffer
	z, _ := gzip.NewWriterLevel(&try, gzip.BestSpeed)
	z.Write(sample)
	z.Close()
	if try.Len() > len(sample)*9/10 {
		return false
	}
	h := rw.Header()
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Content-Encoding", "gzip")
	h.Set("ETag", etag)
	if code == http.StatusPartialContent {
		h.Set("Content-Range", "bytes "+strconv.FormatInt(off, 10)+"-"+strconv.FormatInt(size-1, 10)+"/"+strconv.FormatInt(size, 10))
	}
	rw.WriteHeader(code)
	z.Reset(files.FdDownloadTo(rw, r))
	// a stream that is not closed tells the client it did not get all of it
	if _, err := io.Copy(z, io.NewSectionReader(fh, off, size-off)); err == nil {
		z.Close()
	}
	return true
}
