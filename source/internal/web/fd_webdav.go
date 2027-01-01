package web

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"filedir/filesync"
	"filedir/internal/core"
	"filedir/internal/files"
)

// davCheck is one check of a name and password, shared by every request that arrives with them while it runs.
type davCheck struct {
	done       chan struct{} // closed when the fields below are set
	code       int           // 0: signed in
	msg        string
	retryAfter int // seconds; 0: no Retry-After header
	ro         bool
}

// davAuth asks for and checks the Basic sign-in.  When it returns false the answer has been sent.
//
// A client sends many requests at once, all with the same password.  When the remembered sign-in has run out, only
// the first of them checks it; the others wait for that answer.  If each took a reservation of its own, they would
// use up the allowance of failed logins between them and be refused although the password is right.
func (w *WebServer) davAuth(rw http.ResponseWriter, r *http.Request) (user string, ro, ok bool) {
	ask := func() {
		rw.Header().Set("WWW-Authenticate", `Basic realm="FileDirector", charset="UTF-8"`)
		http.Error(rw, "sign in", http.StatusUnauthorized)
	}
	user, pass, has := r.BasicAuth()
	if !has {
		ask()
		return "", false, false
	}
	if cr, good, _ := w.dav.Get(user, pass); good {
		return user, cr.Ro, true
	}
	ip := core.ClientIP(r)
	// by address too: an answer about one address's lockout must not be given to another
	key := sha256.Sum256([]byte(ip + "\x00" + user + "\x00" + pass))
	w.davMu.Lock()
	c := w.davChecks[key]
	first := c == nil
	if first {
		// until the check says otherwise: what the others are told if it does not finish
		c = &davCheck{done: make(chan struct{}), code: http.StatusServiceUnavailable, msg: "the sign-in could not be checked", retryAfter: 2}
		if w.davChecks == nil {
			w.davChecks = map[[32]byte]*davCheck{}
		}
		w.davChecks[key] = c
	}
	w.davMu.Unlock()
	if first {
		func() {
			defer func() {
				w.davMu.Lock()
				delete(w.davChecks, key)
				w.davMu.Unlock()
				close(c.done)
			}()
			w.davVerify(c, ip, user, pass)
		}()
	} else {
		select {
		case <-c.done:
		case <-r.Context().Done():
			return "", false, false
		}
	}
	if c.code == 0 {
		return user, c.ro, true
	}
	if c.retryAfter > 0 {
		rw.Header().Set("Retry-After", strconv.Itoa(c.retryAfter))
	}
	if c.code == http.StatusUnauthorized {
		ask()
	} else {
		http.Error(rw, c.msg, c.code)
	}
	return "", false, false
}

// davVerify checks a name and password under the sign-in page's lockout, and sets the answer in c.
func (w *WebServer) davVerify(c *davCheck, ip, user, pass string) {
	// a check that ended between the caller's look and now has already remembered it
	if cr, good, _ := w.dav.Get(user, pass); good {
		c.code, c.retryAfter, c.ro = 0, 0, cr.Ro
		return
	}
	keys := LoginKeys(ip, user)
	select {
	case w.LoginQ <- struct{}{}:
		defer func() { <-w.LoginQ }()
	default:
		c.code, c.msg, c.retryAfter = http.StatusServiceUnavailable, "too many sign-ins at once", 2
		return
	}
	if wait, ok := w.Reserve(keys...); !ok {
		w.logLockedOut(ip, user, wait)
		c.code, c.msg, c.retryAfter = http.StatusTooManyRequests, "too many failed sign-ins; wait", int(wait.Seconds())+1
		return
	}
	readOnly, viaLDAP, reason := w.verifyCreds(core.SiteFiles, user, pass, w.Policy.Load())
	if reason != "" {
		lockedFor := w.Release(true, keys...)
		core.Warnf("web: WebDAV sign-in failed for %q from %s: %s", user, ip, reason)
		time.Sleep(FailDelay)
		if lockedFor > 0 {
			core.Warnf("web: locking out %q from %s for %s after repeated failed logins", user, ip, lockedFor.Round(time.Second))
			c.code, c.msg, c.retryAfter = http.StatusTooManyRequests, "too many failed sign-ins; wait", int(lockedFor.Seconds())+1
			return
		}
		c.code, c.retryAfter = http.StatusUnauthorized, 0
		return
	}
	w.Release(false, keys...)
	w.clearFailures(keys...)
	if _, _, recent := w.dav.Get(user, pass); !recent {
		core.Infof("web: login: %q signed in to WebDAV from %s (%s)", user, ip, AccessWord(readOnly))
	}
	w.dav.Put(user, pass, readOnly, viaLDAP)
	c.code, c.retryAfter, c.ro = 0, 0, readOnly
}

func (w *WebServer) handleDAV(rw http.ResponseWriter, r *http.Request) {
	user, ro, ok := w.davAuth(rw, r)
	if !ok {
		return
	}
	h := rw.Header()
	h.Set("DAV", "1, 2")
	h.Set("MS-Author-Via", "DAV")
	switch r.Method {
	case http.MethodOptions:
		h.Set("Allow", files.DavAllow)
		rw.WriteHeader(http.StatusOK)
		return
	case http.MethodGet, http.MethodHead, "PROPFIND":
	case "PUT", "DELETE", "MKCOL", "MOVE", "COPY", "PROPPATCH", "LOCK", "UNLOCK":
		if !sameOrigin(r) {
			http.Error(rw, "cross-origin request refused", http.StatusForbidden)
			return
		}
		if ro {
			http.Error(rw, readOnlyMsg, http.StatusForbidden)
			return
		}
	default:
		h.Set("Allow", files.DavAllow)
		http.Error(rw, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	own := w.davPrivate(r, user, ro)
	t, found := files.DavResolveFor(r.URL.Path, own)
	segs := files.DavSegs(r.URL.Path)
	if !found {
		http.Error(rw, "not found", http.StatusNotFound)
		return
	}
	// nothing in the clients' folder is changed over WebDAV; it can be read, and copied from
	if t.F != nil && files.InClientsDir(t.Rel) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, "PROPFIND", "COPY":
		default:
			http.Error(rw, files.ClientsOnly, http.StatusForbidden)
			return
		}
	}
	aud := &core.Session{User: user}
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		w.davGet(rw, r, t, segs)
	case "PROPFIND":
		w.davPropfind(rw, r, t, segs)
	case "PROPPATCH":
		it, err := files.DavStat(t, segs)
		if err != nil {
			files.DavFail(rw, err)
			return
		}
		body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		var b strings.Builder
		b.WriteString("<D:response><D:href>" + files.DavXML(it.Href) + "</D:href><D:propstat><D:prop>")
		for _, n := range files.DavParseProps(body).Props { // the times and flags a client sets are not kept: they are the file's own
			b.WriteString("<" + files.DavXML(n.Local) + ` xmlns="` + files.DavXML(n.Space) + `"/>`)
		}
		b.WriteString("</D:prop><D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response>")
		files.DavMulti(rw, b.String())
	case "LOCK":
		io.Copy(io.Discard, io.LimitReader(r.Body, 1<<20))
		var tok [16]byte
		rand.Read(tok[:])
		u := "opaquelocktoken:" + hex.EncodeToString(tok[:])
		h.Set("Lock-Token", "<"+u+">")
		h.Set("Content-Type", `application/xml; charset="utf-8"`)
		io.WriteString(rw, `<?xml version="1.0" encoding="utf-8"?><D:prop xmlns:D="DAV:"><D:lockdiscovery><D:activelock><D:locktype><D:write/></D:locktype>`+
			`<D:lockscope><D:exclusive/></D:lockscope><D:depth>infinity</D:depth><D:timeout>Second-600</D:timeout>`+
			`<D:locktoken><D:href>`+u+`</D:href></D:locktoken><D:lockroot><D:href>`+files.DavXML(r.URL.Path)+`</D:href></D:lockroot></D:activelock></D:lockdiscovery></D:prop>`)
	case "UNLOCK":
		rw.WriteHeader(http.StatusNoContent)
	case "PUT":
		w.davPut(rw, r, t, aud)
	case "DELETE":
		if t.F == nil || t.Top() {
			http.Error(rw, "a folder is removed under Synced Folders", http.StatusForbidden)
			return
		}
		if err := t.F.F.LocalDelete(t.Rel); err != nil {
			files.DavFail(rw, err)
			return
		}
		t.F.Rescan()
		files.FdAudit(aud, "webdav: %s: deleted %s (kept in the trash)", t.Id, t.Rel)
		rw.WriteHeader(http.StatusNoContent)
	case "MKCOL":
		if n, _ := io.Copy(io.Discard, io.LimitReader(r.Body, 1)); n > 0 {
			http.Error(rw, "a folder has no body", http.StatusUnsupportedMediaType)
			return
		}
		if t.F == nil || t.Top() {
			http.Error(rw, "that already exists", http.StatusMethodNotAllowed)
			return
		}
		if _, err := t.F.F.Stat(t.Rel); err == nil {
			http.Error(rw, "that already exists", http.StatusMethodNotAllowed)
			return
		}
		if !files.DavParentThere(t) {
			http.Error(rw, "the folder above is not there", http.StatusConflict)
			return
		}
		if err := t.F.F.Mkdir(t.Rel); err != nil {
			files.DavFail(rw, err)
			return
		}
		t.F.Rescan()
		files.FdAudit(aud, "webdav: %s: made folder %s", t.Id, t.Rel)
		rw.WriteHeader(http.StatusCreated)
	case "MOVE", "COPY":
		w.davMoveCopy(rw, r, t, own, aud)
	}
}

func (w *WebServer) davGet(rw http.ResponseWriter, r *http.Request, t files.DavTarget, segs []string) {
	if t.F == nil || t.Top() {
		http.Redirect(rw, r, "/", http.StatusSeeOther) // a browser pointed here is sent to the Files page
		return
	}
	fh, st, err := t.F.F.LocalOpenRead(t.Rel)
	if errors.Is(err, filesync.ErrIsDir) {
		http.Redirect(rw, r, "/", http.StatusSeeOther)
		return
	}
	if err != nil {
		files.DavFail(rw, err)
		return
	}
	defer fh.Close()
	files.FdNoDeadlines(rw)
	rw = files.FdDownloadTo(rw, r)
	it := files.DavItemOf("", path.Base(t.Rel), st)
	rw.Header().Set("Content-Type", files.DavType(it.Name))
	rw.Header().Set("ETag", files.DavEtag(it))
	http.ServeContent(rw, r, "", st.ModTime(), fh)
}

func (w *WebServer) davPropfind(rw http.ResponseWriter, r *http.Request, t files.DavTarget, segs []string) {
	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	rq := files.DavParseProps(body)
	depth := r.Header.Get("Depth")
	if depth == "infinity" {
		rw.Header().Set("Content-Type", `application/xml; charset="utf-8"`)
		rw.WriteHeader(http.StatusForbidden)
		io.WriteString(rw, `<?xml version="1.0" encoding="utf-8"?><D:error xmlns:D="DAV:"><D:propfind-finite-depth/></D:error>`)
		return
	}
	it, err := files.DavStat(t, segs)
	if err != nil {
		files.DavFail(rw, err)
		return
	}
	var b strings.Builder
	files.DavWriteItem(&b, it, rq)
	if it.Dir && depth != "0" {
		kids, err := files.DavChildren(t, segs)
		if err != nil {
			files.DavFail(rw, err)
			return
		}
		for _, k := range kids {
			files.DavWriteItem(&b, k, rq)
		}
	}
	files.DavMulti(rw, b.String())
}

func (w *WebServer) davPut(rw http.ResponseWriter, r *http.Request, t files.DavTarget, aud *core.Session) {
	if t.F == nil || t.Top() {
		http.Error(rw, "that is a folder", http.StatusMethodNotAllowed)
		return
	}
	existed := false
	if st, err := t.F.F.LocalStat(t.Rel); err == nil {
		if st.IsDir() {
			http.Error(rw, "that is a folder", http.StatusMethodNotAllowed)
			return
		}
		existed = true
	}
	if !files.DavParentThere(t) {
		http.Error(rw, "the folder above is not there", http.StatusConflict)
		return
	}
	files.FdNoDeadlines(rw)
	n, err := t.F.F.LocalWriteFile(t.Rel, files.FdUploadFrom(r))
	if err != nil {
		files.DavFail(rw, err)
		return
	}
	t.F.Rescan()
	files.FdAudit(aud, "webdav: %s: wrote %s (%d bytes)", t.Id, t.Rel, n)
	if existed {
		rw.WriteHeader(http.StatusNoContent)
	} else {
		rw.WriteHeader(http.StatusCreated)
	}
}

func (w *WebServer) davMoveCopy(rw http.ResponseWriter, r *http.Request, src files.DavTarget, own *files.FdFolder, aud *core.Session) {
	move := r.Method == "MOVE"
	if src.F == nil || src.Top() {
		http.Error(rw, "a folder under Synced Folders cannot be moved or copied here", http.StatusForbidden)
		return
	}
	du, err := url.Parse(r.Header.Get("Destination"))
	if err != nil || du.Path == "" || (du.Host != "" && du.Host != r.Host) || !strings.HasPrefix(du.Path, files.DavPrefix+"/") {
		http.Error(rw, "the destination is not here", http.StatusBadGateway)
		return
	}
	dst, found := files.DavResolveFor(du.Path, own)
	if !found || dst.F == nil || dst.Top() {
		http.Error(rw, "that destination is not allowed", http.StatusForbidden)
		return
	}
	if files.InClientsDir(dst.Rel) {
		http.Error(rw, files.ClientsOnly, http.StatusForbidden)
		return
	}
	// a file that is left out of the sync can be moved within its folder, also onto a synced name (filesync/local.go)
	stat := (*filesync.Folder).Stat
	ignored := false
	if move && src.Id == dst.Id && src.F.F.Ignored(src.Rel, false) {
		if st, err := src.F.F.LocalStat(src.Rel); err == nil && st.Mode().IsRegular() {
			stat, ignored = (*filesync.Folder).LocalStat, true
		}
	}
	if _, err := stat(src.F.F, src.Rel); err != nil {
		files.DavFail(rw, err)
		return
	}
	if src.Id == dst.Id && (src.Rel == dst.Rel || strings.HasPrefix(dst.Rel, src.Rel+"/")) {
		http.Error(rw, "that cannot be put into itself", http.StatusForbidden)
		return
	}
	if !files.DavParentThere(dst) {
		http.Error(rw, "the folder above the destination is not there", http.StatusConflict)
		return
	}
	existed := false
	if st, err := stat(dst.F.F, dst.Rel); err == nil {
		existed = true
		if strings.EqualFold(r.Header.Get("Overwrite"), "F") {
			http.Error(rw, "the destination is there", http.StatusPreconditionFailed)
			return
		}
		if ignored && st.IsDir() {
			http.Error(rw, "that is a folder", http.StatusMethodNotAllowed)
			return
		}
		if ignored {
			// RenameIgnored replaces it in one step
		} else if err := dst.F.F.Delete(dst.Rel); err != nil { // to the trash, like any other delete
			files.DavFail(rw, err)
			return
		}
	}
	switch {
	case ignored:
		err = src.F.F.RenameIgnored(src.Rel, dst.Rel)
	case move && src.Id == dst.Id:
		err = src.F.F.Rename(src.Rel, dst.Rel)
	default:
		err = files.DavCopyTree(src, dst, r.Header.Get("Depth") == "0")
		if err == nil && move {
			err = src.F.F.Delete(src.Rel)
		}
	}
	if err != nil {
		files.DavFail(rw, err)
		return
	}
	src.F.Rescan()
	dst.F.Rescan()
	files.FdAudit(aud, "webdav: %s: %s %s/%s to %s/%s", dst.Id, map[bool]string{true: "moved", false: "copied"}[move], src.Id, src.Rel, dst.Id, dst.Rel)
	if existed {
		rw.WriteHeader(http.StatusNoContent)
	} else {
		rw.WriteHeader(http.StatusCreated)
	}
}

// davPrivate is the private folder of the WebDAV sign-in that r carries, which davAuth has just checked.
func (w *WebServer) davPrivate(r *http.Request, user string, ro bool) *files.FdFolder {
	_, pass, _ := r.BasicAuth()
	cr, _, known := w.dav.Get(user, pass)
	if !known { // what kind of account it is decides which folder: not guessed
		return nil
	}
	return ownFolder(sessionPrivate(&core.Session{User: user, ReadOnly: ro, Ldap: cr.AD}))
}
