package web

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"time"

	"filedir/internal/core"
	"filedir/internal/files"
)

func (w *WebServer) PubLinkKey() []byte { return w.LinkKey(files.PubLinkContext) }

// linkKey is the signing key for one kind of link.  Download and upload links use different contexts, so a token of one kind is never
// valid as the other, and a node of an older version, which knows only the download context, refuses an upload link.
func (w *WebServer) LinkKey(context string) []byte {
	secret := w.Mg.Cluster().Node.Secret()
	if len(secret) == 0 {
		return nil
	}
	m := hmac.New(sha256.New, secret)
	m.Write([]byte(context))
	return m.Sum(nil)
}

// handleFilesShare makes a public link to one file.  Only an account that may change files can: a read-only account is refused by the
// read-only rule for POST, as for every change.
func (w *WebServer) handleFilesShare(rw http.ResponseWriter, r *http.Request, s *core.Session) {
	var in struct {
		Folder, Path string
		Days         int
	}
	if json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&in) != nil {
		core.JsonError(rw, http.StatusBadRequest, "bad request")
		return
	}
	if in.Days < 1 || in.Days > files.PubLinkMaxDays {
		core.JsonError(rw, http.StatusBadRequest, "a public link lasts 1 to 30 days")
		return
	}
	key := w.PubLinkKey()
	if key == nil {
		core.JsonError(rw, http.StatusServiceUnavailable, "no key to sign a public link with on this node")
		return
	}
	f := w.fdFolderOf(rw, in.Folder, "") // a link is never made to a private folder
	if f == nil {
		return
	}
	fh, st, err := f.F.OpenRead(in.Path)
	if err != nil {
		files.FdFail(rw, err)
		return
	}
	fh.Close()
	exp := time.Now().Add(time.Duration(in.Days) * 24 * time.Hour)
	tok := files.PubLinkSign(key, files.PubLink{Folder: in.Folder, Path: in.Path, Exp: exp.Unix()})
	files.FdAudit(s, "files: %s: made a public link to %s, valid %d day(s)", f.Cfg.ID, in.Path, in.Days)
	core.WriteJSON(rw, http.StatusOK, map[string]any{"ok": true, "url": "/dl/" + tok + "/" + url.PathEscape(st.Name()), "expires": exp.Unix()})
}

// handlePublicDownload serves the one file a valid link names, with no session.  Nothing about the cause of a refusal is given.
func (w *WebServer) handlePublicDownload(rw http.ResponseWriter, r *http.Request) {
	l, ok := files.PubLinkOpen(w.PubLinkKey(), r.PathValue("token"), time.Now())
	if !ok {
		http.Error(rw, "This link is not valid, or it has expired.", http.StatusNotFound)
		return
	}
	rw.Header().Set("Cache-Control", "no-store")
	rw.Header().Set("Referrer-Policy", "no-referrer")
	core.Infof("files: public link used for %s:%s (from %s)", l.Folder, l.Path, core.ClientIP(r))
	q := r.URL.Query()
	q.Set("folder", l.Folder)
	q.Set("path", l.Path)
	r2 := r.Clone(r.Context())
	r2.URL.RawQuery = q.Encode()
	w.handleFilesDownload(rw, r2, nil)
}

// handleLinkUpload takes the body of a PUT or POST as the file an upload link names.
func (w *WebServer) handleLinkUpload(rw http.ResponseWriter, r *http.Request) {
	l, ok := files.PubLinkOpen(w.LinkKey(files.PubUpContext), r.PathValue("token"), time.Now())
	if !ok {
		http.Error(rw, "This link is not valid, or it has expired.", http.StatusNotFound)
		return
	}
	if clientsRefused(rw, nil, l.Path) {
		return
	}
	f := w.fdFolderOf(rw, l.Folder, "")
	if f == nil {
		return
	}
	files.FdNoDeadlines(rw)
	n, err := f.F.WriteFile(l.Path, files.FdUploadFrom(r))
	if err != nil {
		files.FdFail(rw, err)
		return
	}
	f.Rescan()
	core.Infof("files: %s: wrote %s (%d bytes) through an upload link (from %s)", f.Cfg.ID, l.Path, n, core.ClientIP(r))
	core.WriteJSON(rw, http.StatusOK, map[string]any{"ok": true, "data": map[string]any{"size": n}})
}
