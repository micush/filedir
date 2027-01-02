package web

import (
	"compress/gzip"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"filedir/filesync"
	"filedir/internal/core"
	"filedir/internal/files"
)

// The API of the sync client, on the files site under /api/sync/.  A person signs in once with name and password and
// the client keeps the token it gets instead of the password.  The token travels in the Authorization header, never
// in a cookie, so a web page cannot make a browser use it.  Who may do what is as on the Files page: the same groups,
// all folders, and a read-only account changes nothing.

const (
	syncKeyContext = "filedir sync device token v1"
	syncIdle       = 90 * 24 * time.Hour // a token not used for this long runs out
	syncRenew      = 24 * time.Hour      // a token older than this is answered with a fresh one
	syncRecheck    = 4 * time.Hour       // how long a sign-in lasts when only the password can check the account
	syncPage       = 2000                // entries in one answer of the change feed
	syncTokenHdr   = "X-Filedir-Token"
)

type syncClaims struct {
	User   string `json:"u"`
	Device string `json:"d"`
	Born   int64  `json:"b"` // the sign-in with the password
	Issued int64  `json:"i"`
	Exp    int64  `json:"e"`
	LDAP   bool   `json:"l,omitempty"`
	// NoBind: a directory account with no service account to look it up with.  The token then ends after
	// syncRecheck, is not renewed, and carries what the sign-in found (RO).
	NoBind bool `json:"n,omitempty"`
	RO     bool `json:"r,omitempty"`
	// SSO is the single sign-on provider that vouched for User, an e-mail address; "" for a password sign-in.
	SSO string `json:"s,omitempty"`
}

func syncSign(key []byte, c syncClaims) string { return syncSignAny(key, c) }

func syncSignAny(key []byte, v any) string {
	b, _ := json.Marshal(v)
	body := base64.RawURLEncoding.EncodeToString(b)
	m := hmac.New(sha256.New, key)
	m.Write([]byte(body))
	return body + "." + base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func syncOpen(key []byte, tok string, now time.Time) (c syncClaims, ok bool) {
	if !syncOpenAny(key, tok, &c) || c.User == "" || now.Unix() > c.Exp {
		return syncClaims{}, false
	}
	return c, true
}

// syncOpenAny reads what syncSignAny made with key, into v.
func syncOpenAny(key []byte, tok string, v any) bool {
	body, sig, found := strings.Cut(tok, ".")
	got, err := base64.RawURLEncoding.DecodeString(sig)
	if !found || err != nil || len(key) == 0 {
		return false
	}
	m := hmac.New(sha256.New, key)
	m.Write([]byte(body))
	if !hmac.Equal(got, m.Sum(nil)) {
		return false
	}
	raw, err := base64.RawURLEncoding.DecodeString(body)
	return err == nil && json.Unmarshal(raw, v) == nil
}

// syncAccess remembers for a minute what an account may do, so that a client's many requests do not each ask.
type syncAccess struct {
	mu sync.Mutex
	m  map[string]syncLevel
}

type syncLevel struct {
	at     time.Time
	ok, ro bool
}

func (a *syncAccess) clear() {
	a.mu.Lock()
	a.m = nil
	a.mu.Unlock()
}

// syncLevelOf looks an account up again: the groups, and for an account of this machine whether it was locked, has
// expired, or had its password changed since the sign-in (to the day: that is all the system records).
func (w *WebServer) syncLevelOf(c syncClaims) (ok, ro bool) {
	key := c.User + "\x00" + strconv.FormatInt(c.Born, 10) + "\x00" + strconv.FormatBool(c.LDAP) + strconv.FormatBool(c.NoBind) + strconv.FormatBool(c.RO) + "\x00" + c.SSO
	w.syncSeen.mu.Lock()
	l, have := w.syncSeen.m[key]
	w.syncSeen.mu.Unlock()
	if have && time.Since(l.at) < time.Minute {
		return l.ok, l.ro
	}
	pol := w.Policy.Load()
	if c.SSO != "" { // never a local account, whatever the address looks like
		ok, ro = w.ssoAllowed(c.User, c.SSO)
	} else if c.LDAP {
		if lc := pol.LdapFor(core.SiteFiles); lc.Enabled() && lc.HasBind() {
			o := lc.LdapFind(c.User, "", false)
			ok, ro = o.OK && !o.Failed, o.ReadOnly
		} else if lc.Enabled() && c.NoBind {
			ok, ro = true, c.RO // as the password showed, at most syncRecheck ago
		}
	} else if shadowStillGood(c.User, c.Born, time.Now()) {
		var err error
		ok, ro, err = w.filesAccess(c.User, pol)
		ok = ok && err == nil
	}
	w.syncSeen.mu.Lock()
	if w.syncSeen.m == nil || len(w.syncSeen.m) > 1024 {
		w.syncSeen.m = map[string]syncLevel{}
	}
	w.syncSeen.m[key] = syncLevel{time.Now(), ok, ro}
	w.syncSeen.mu.Unlock()
	return ok, ro
}

// shadowStillGood reads the account's line in the shadow file.  An account that has none (a directory account) is
// left to the group lookup.
func shadowStillGood(user string, born int64, now time.Time) bool {
	b, err := os.ReadFile(UsersShadowFile)
	if err != nil {
		return true // not readable (not root): the groups still count
	}
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Split(line, ":")
		if len(f) < 8 || f[0] != user {
			continue
		}
		if strings.HasPrefix(f[1], "!") {
			return false // locked
		}
		if d, err := strconv.ParseInt(f[2], 10, 64); err == nil && (d == 0 || d > born/86400) {
			return false // the password was changed, or has to be
		}
		if d, err := strconv.ParseInt(f[7], 10, 64); err == nil && d > 0 && now.Unix()/86400 >= d {
			return false // expired
		}
		return true
	}
	return true
}

type syncWho struct {
	claims syncClaims
	ro     bool
	sess   *core.Session // for the audit log and the upload handlers
}

func (w *WebServer) syncAuth(rw http.ResponseWriter, r *http.Request) (syncWho, bool) {
	tok, has := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	key := w.LinkKey(syncKeyContext)
	now := time.Now()
	c, ok := syncOpen(key, tok, now)
	ok = ok && c.SSO == ""
	if !ok {
		c, ok = syncOpen(w.LinkKey(syncSSOKeyContext), tok, now)
		ok = ok && c.SSO != ""
	}
	var ro bool
	if has && ok && !w.syncIsRevoked(c.User, c.Device, c.Born) {
		ok, ro = w.syncLevelOf(c)
	} else {
		ok = false
	}
	if !ok {
		rw.Header().Set("WWW-Authenticate", `Bearer realm="FileDirector sync"`)
		core.JsonError(rw, http.StatusUnauthorized, "sign in")
		return syncWho{}, false
	}
	if !c.NoBind && c.SSO == "" && now.Unix()-c.Issued > int64(syncRenew/time.Second) {
		n := c
		n.Issued, n.Exp = now.Unix(), now.Add(syncIdle).Unix()
		rw.Header().Set(syncTokenHdr, syncSign(key, n))
	}
	return syncWho{claims: c, ro: ro, sess: &core.Session{User: c.User, Site: core.SiteFiles}}, true
}

func (w *WebServer) syncRoutes(mux *http.ServeMux, on func(http.Handler) http.Handler) {
	mux.Handle("POST /api/sync/token", on(http.HandlerFunc(w.handleSyncToken)))
	mux.Handle("GET /api/sync/providers", on(http.HandlerFunc(w.handleSyncProviders)))
	mux.Handle("GET /api/sync/sso", on(http.HandlerFunc(w.handleSyncSSOPage)))
	mux.Handle("GET /api/sync/sso/start", on(http.HandlerFunc(w.handleSyncSSOStart)))
	mux.Handle("POST /api/sync/sso/token", on(http.HandlerFunc(w.handleSyncSSOToken)))
	handle := func(pattern string, write bool, h func(http.ResponseWriter, *http.Request, syncWho)) {
		mux.Handle(pattern, on(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			who, ok := w.syncAuth(rw, r)
			if !ok {
				return
			}
			if write && (who.ro || !sameOrigin(r)) {
				core.JsonError(rw, http.StatusForbidden, readOnlyMsg)
				return
			}
			h(rw, r, who)
		})))
	}
	handle("POST /api/sync/signout", false, w.handleSyncSignout)
	handle("GET /api/sync/folders", false, w.handleSyncFolders)
	handle("GET /api/sync/changes", false, w.handleSyncChanges)
	handle("GET /api/sync/dirs", false, w.handleSyncDirs)
	handle("GET /api/sync/blocks", false, w.handleSyncBlocks)
	handle("GET /api/sync/file", false, w.handleSyncFile)
	handle("POST /api/sync/upload/begin", true, w.handleSyncUploadBegin)
	handle("POST /api/sync/upload/chunk", true, func(rw http.ResponseWriter, r *http.Request, who syncWho) {
		w.handleFilesUploadChunk(rw, r, who.sess)
	})
	handle("POST /api/sync/upload/finish", true, w.handleSyncUploadFinish)
	handle("POST /api/sync/upload/put", true, w.handleSyncUploadPut)
	handle("POST /api/sync/upload/zput", true, w.handleSyncUploadZPut)
	handle("POST /api/sync/upload/zchunk", true, w.handleSyncUploadZChunk)
	handle("POST /api/sync/mkdir", true, w.handleSyncMkdir)
	handle("POST /api/sync/delete", true, w.handleSyncDelete)
	handle("POST /api/sync/rename", true, w.handleSyncRename)
}

func syncOK(rw http.ResponseWriter, data map[string]any) {
	core.WriteJSON(rw, http.StatusOK, map[string]any{"ok": true, "data": data})
}

// syncFail answers an error; a write on a condition that did not hold says what is there now.
func syncFail(rw http.ResponseWriter, rev string, err error) {
	if errors.Is(err, filesync.ErrStale) {
		core.WriteJSON(rw, http.StatusConflict, map[string]any{"ok": false, "error": "it changed on the server", "rev": rev})
		return
	}
	if errors.Is(err, filesync.ErrBadInfo) {
		core.JsonError(rw, http.StatusUnprocessableEntity, "what arrived is not what was announced; send it again")
		return
	}
	files.FdFail(rw, err)
}

func syncIn(rw http.ResponseWriter, r *http.Request, v any) bool {
	if json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(v) != nil {
		core.JsonError(rw, http.StatusBadRequest, "bad request")
		return false
	}
	return true
}

func (w *WebServer) handleSyncToken(rw http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		core.JsonError(rw, http.StatusForbidden, "cross-origin request refused")
		return
	}
	var in struct{ Username, Password, Device string }
	if !core.ReadJSON(rw, r, maxLoginBody, &in) {
		return
	}
	ip := core.ClientIP(r)
	keys := LoginKeys(ip, in.Username)
	select {
	case w.LoginQ <- struct{}{}:
		defer func() { <-w.LoginQ }()
	default:
		rw.Header().Set("Retry-After", "2")
		core.JsonError(rw, http.StatusServiceUnavailable, "Too many logins at once; try again in a moment.")
		return
	}
	if wait, ok := w.Reserve(keys...); !ok {
		w.logLockedOut(ip, in.Username, wait)
		lockoutError(rw, wait)
		return
	}
	pol := w.Policy.Load()
	ro, viaLDAP, reason := w.verifyCreds(core.SiteFiles, in.Username, in.Password, pol)
	if reason != "" {
		lockedFor := w.Release(true, keys...)
		core.Warnf("web: sync sign-in failed for %q from %s: %s", in.Username, ip, reason)
		time.Sleep(FailDelay)
		if lockedFor > 0 {
			lockoutError(rw, lockedFor)
			return
		}
		core.JsonError(rw, http.StatusUnauthorized, "Login failed")
		return
	}
	w.Release(false, keys...)
	w.clearFailures(keys...)
	key := w.LinkKey(syncKeyContext)
	if len(key) == 0 {
		core.JsonError(rw, http.StatusServiceUnavailable, "this node has no key to sign with")
		return
	}
	now := time.Now()
	c := syncClaims{User: in.Username, Device: RandToken(), Born: now.Unix(), Issued: now.Unix(), Exp: now.Add(syncIdle).Unix(), LDAP: viaLDAP}
	out := map[string]any{"user": c.User, "read_only": ro}
	if viaLDAP && !pol.LdapFor(core.SiteFiles).HasBind() {
		// without one nothing but the password can tell later that the account was closed: ask for it again soon
		c.NoBind, c.RO, c.Exp = true, ro, now.Add(syncRecheck).Unix()
		out["recheck_seconds"] = int(syncRecheck / time.Second)
	}
	out["token"] = syncSign(key, c)
	core.Infof("web: login: %q signed in a sync client (%q) from %s (%s)", in.Username, cut(in.Device, 64), ip, AccessWord(ro))
	syncOK(rw, out)
}

func cut(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

func (w *WebServer) handleSyncSignout(rw http.ResponseWriter, r *http.Request, who syncWho) {
	w.revokeSync("d:" + who.claims.Device)
	core.Infof("web: logout: %q signed out a sync client", who.claims.User)
	syncOK(rw, map[string]any{})
}

func (w *WebServer) handleSyncFolders(rw http.ResponseWriter, r *http.Request, who syncWho) {
	if files.FdSvc == nil {
		core.JsonError(rw, http.StatusServiceUnavailable, "file sync is not running")
		return
	}
	list := []map[string]any{}
	// every client asks at every look, so this must not count the files, as Status does
	for _, f := range files.FdSvc.Open() {
		list = append(list, map[string]any{"id": f.Cfg.ID, "ignore": f.Cfg.Ignore, "max_file_mb": f.Cfg.MaxFileMB})
	}
	if f := ownFolder(who.private()); f != nil {
		list = append(list, map[string]any{"id": core.PrivateName, "private": true, "ignore": f.Cfg.Ignore, "max_file_mb": 0,
			"owner": who.private(), "used": f.F.Used(), "limit": f.F.Quota()})
	}
	// put: this server takes a small file in one request; gzip: and files compressed
	syncOK(rw, map[string]any{"folders": list, "user": who.claims.User, "read_only": who.ro, "put": true, "gzip": true, "version": core.Version()})
}

// handleSyncDirs names the folders inside a folder, without its files.
func (w *WebServer) handleSyncDirs(rw http.ResponseWriter, r *http.Request, who syncWho) {
	if f := w.fdFolderOf(rw, r.URL.Query().Get("folder"), who.private()); f != nil {
		syncOK(rw, map[string]any{"dirs": f.F.Dirs()})
	}
}

// handleSyncChanges is the change feed.  The cursor names the node and its index, so one that was made elsewhere, or
// is too old for the deletions it would have to be told of to be remembered still, starts the list over ("reset").
// After a reset a client deletes only what the list says is deleted: a node that is still catching up lacks files.
func (w *WebServer) handleSyncChanges(rw http.ResponseWriter, r *http.Request, who syncWho) {
	q := r.URL.Query()
	f := w.fdFolderOf(rw, q.Get("folder"), who.private())
	if f == nil {
		return
	}
	epoch, last := f.F.Position()
	self := files.FdSvc.SelfID()
	now := time.Now()
	var after int64
	reset := false
	if cur := q.Get("cursor"); cur != "" {
		p := strings.Split(cur, ".")
		ok := len(p) == 4 && p[0] == self && p[1] == epoch
		if ok {
			seq, err1 := strconv.ParseInt(p[2], 10, 64)
			at, err2 := strconv.ParseInt(p[3], 10, 64)
			ok = err1 == nil && err2 == nil && seq >= 0 && seq <= last && now.Unix()-at < int64(f.F.TombDays()-1)*86400
			after = seq
		}
		if !ok {
			after, reset = 0, true
		}
	}
	limit := syncPage
	if n, err := strconv.Atoi(q.Get("limit")); err == nil && n > 0 && n < syncPage {
		limit = n
	}
	entries, next, more := f.F.Changes(after, limit, q["path"])
	body := map[string]any{"ok": true, "data": map[string]any{"entries": entries, "more": more, "reset": reset,
		"cursor": self + "." + epoch + "." + strconv.FormatInt(next, 10) + "." + strconv.FormatInt(now.Unix(), 10)}}
	if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		core.WriteJSON(rw, http.StatusOK, body)
		return
	}
	rw.Header().Set("Content-Type", "application/json")
	rw.Header().Set("Content-Encoding", "gzip")
	z := gzip.NewWriter(rw)
	json.NewEncoder(z).Encode(body)
	z.Close()
}

// handleSyncBlocks lists a file's blocks, so that a client fetches only the ones it does not have (with Range on file).
func (w *WebServer) handleSyncBlocks(rw http.ResponseWriter, r *http.Request, who syncWho) {
	q := r.URL.Query()
	f := w.fdFolderOf(rw, q.Get("folder"), who.private())
	if f == nil {
		return
	}
	files.FdNoDeadlines(rw)
	rev, size, blocks, st, err := f.F.Current(q.Get("path"))
	if err == nil && (st == nil || st.IsDir() || !st.Mode().IsRegular()) {
		err = filesync.ErrNotFound
	}
	if err != nil {
		files.FdFail(rw, err)
		return
	}
	syncOK(rw, map[string]any{"rev": rev, "size": size, "blocks": blocks})
}

// handleSyncFile sends a file, or with Range a part of it.  With If-Match and the revision, a part of a file that has
// changed since is refused (412) and not glued to the parts of the old one.
func (w *WebServer) handleSyncFile(rw http.ResponseWriter, r *http.Request, who syncWho) {
	q := r.URL.Query()
	f := w.fdFolderOf(rw, q.Get("folder"), who.private())
	if f == nil {
		return
	}
	files.FdNoDeadlines(rw)
	rev, _, _, _, err := f.F.Current(q.Get("path"))
	if err != nil {
		files.FdFail(rw, err)
		return
	}
	fh, st, err := f.F.OpenRead(q.Get("path"))
	if err != nil {
		files.FdFail(rw, err)
		return
	}
	defer fh.Close()
	if q.Get("gzip") == "1" && syncSendZipped(rw, r, fh, st.Size(), `"`+rev+`"`) {
		return
	}
	rw = files.FdDownloadTo(rw, r)
	rw.Header().Set("Content-Type", "application/octet-stream")
	rw.Header().Set("ETag", `"`+rev+`"`)
	http.ServeContent(rw, r, "", st.ModTime(), fh)
}

// handleSyncUploadBegin starts an upload, or takes one up again: the same folder, path, size, base and rev give the
// same upload and how much of it is here.  rev is the revision of what is being sent.
func (w *WebServer) handleSyncUploadBegin(rw http.ResponseWriter, r *http.Request, who syncWho) {
	var in syncUpload
	if !syncIn(rw, r, &in) {
		return
	}
	u, _, off := w.syncStartUpload(rw, who, in)
	if u == nil {
		return
	}
	syncOK(rw, map[string]any{"id": u.Id, "offset": off})
}

// syncUploadPutMax is the most a file sent in one request may hold.
const syncUploadPutMax = 8 << 20

// handleSyncUploadPut takes a small file whole: begin, the bytes and finish in one round trip.  What arrives of a
// request that breaks off is kept, as for an upload in pieces.
func (w *WebServer) handleSyncUploadPut(rw http.ResponseWriter, r *http.Request, who syncWho) {
	w.syncPut(rw, r, who, r.ContentLength, func() (io.Reader, bool) { return files.FdUploadFrom(r), true })
}

// handleSyncUploadZPut is handleSyncUploadPut with a compressed body; size is the file's.
func (w *WebServer) handleSyncUploadZPut(rw http.ResponseWriter, r *http.Request, who syncWho) {
	size, err := strconv.ParseInt(r.URL.Query().Get("size"), 10, 64)
	if err != nil {
		size = -1
	}
	w.syncPut(rw, r, who, size, func() (io.Reader, bool) { return syncUnzip(rw, r) })
}

func (w *WebServer) syncPut(rw http.ResponseWriter, r *http.Request, who syncWho, size int64, open func() (io.Reader, bool)) {
	q := r.URL.Query()
	in := syncUpload{Folder: q.Get("folder"), Path: q.Get("path"), Base: q.Get("base"), Rev: q.Get("rev"), Size: size}
	if in.Size > syncUploadPutMax {
		core.JsonError(rw, http.StatusRequestEntityTooLarge, "send it in pieces")
		return
	}
	u, f, off := w.syncStartUpload(rw, who, in)
	if u == nil {
		return
	}
	body, ok := open()
	if !ok {
		return
	}
	// what an earlier try left here is not written twice
	_, err := io.CopyN(io.Discard, body, off)
	if err == nil {
		_, err = f.F.ResumeAppend(u.Id, off, io.LimitReader(body, in.Size-off))
	}
	if errors.Is(err, filesync.ErrOffset) {
		core.JsonError(rw, http.StatusServiceUnavailable, "it is being sent already; try again")
		return
	}
	if err != nil {
		if r.Context().Err() == nil {
			files.FdFail(rw, err)
		}
		return
	}
	w.syncFinishUpload(rw, who, u, f)
}

type syncUpload struct {
	Folder, Path, Base, Rev string
	Size                    int64
}

// syncStartUpload checks that in may be uploaded and finds or makes its record, with how much of it is here.  nil:
// the request has been answered, with an error or because the file is here already.
func (w *WebServer) syncStartUpload(rw http.ResponseWriter, who syncWho, in syncUpload) (*files.FdUpload, *files.FdFolder, int64) {
	if in.Size < 0 || in.Path == "" || len(in.Rev) != 64 {
		core.JsonError(rw, http.StatusBadRequest, "bad request")
		return nil, nil, 0
	}
	if clientsRefused(rw, who.sess, in.Path) {
		return nil, nil, 0
	}
	f := w.fdFolderOf(rw, in.Folder, who.private())
	if f == nil {
		return nil, nil, 0
	}
	files.FdNoDeadlines(rw)
	cur, _, _, _, err := f.F.Current(in.Path)
	if err != nil {
		files.FdFail(rw, err)
		return nil, nil, 0
	}
	if cur == in.Rev { // it is here already
		syncOK(rw, map[string]any{"done": true, "rev": cur})
		return nil, nil, 0
	}
	if cur != in.Base {
		syncFail(rw, cur, filesync.ErrStale)
		return nil, nil, 0
	}
	if err := f.F.CheckRoomFor(in.Path, in.Size); err != nil {
		files.FdFail(rw, err)
		return nil, nil, 0
	}
	if max := int64(f.Cfg.MaxFileMB) << 20; max > 0 && in.Size > max {
		files.FdFail(rw, filesync.ErrTooBig)
		return nil, nil, 0
	}
	k, _ := json.Marshal([]any{"sync", who.claims.Device, in.Folder, in.Path, in.Size, in.Base, in.Rev})
	key := string(k)
	files.FdUpMu.Lock()
	files.FdUpExpire()
	u := files.FdUps[files.FdUpKey[key]]
	if u == nil || u.Done {
		id := make([]byte, 16)
		rand.Read(id)
		u = &files.FdUpload{Id: hex.EncodeToString(id), User: who.claims.User, Folder: in.Folder, Path: in.Path, Size: in.Size, Key: key, Base: in.Base, Want: in.Rev}
		files.FdUps[u.Id] = u
		files.FdUpKey[key] = u.Id
	}
	u.Last = time.Now()
	files.FdUpMu.Unlock()
	off, err := f.F.ResumeSize(u.Id)
	if err == nil && in.Size == 0 {
		_, err = f.F.ResumeAppend(u.Id, off, strings.NewReader("")) // no piece will come to make the file
	}
	if err != nil {
		files.FdFail(rw, err)
		return nil, nil, 0
	}
	return u, f, off
}

func (w *WebServer) handleSyncUploadFinish(rw http.ResponseWriter, r *http.Request, who syncWho) {
	var in struct{ ID string }
	if !syncIn(rw, r, &in) {
		return
	}
	u, f := w.fdUploadOf(rw, in.ID, who.sess)
	if u == nil {
		return
	}
	w.syncFinishUpload(rw, who, u, f)
}

// syncFinishUpload puts a complete upload in place.
func (w *WebServer) syncFinishUpload(rw http.ResponseWriter, who syncWho, u *files.FdUpload, f *files.FdFolder) {
	files.FdUpMu.Lock()
	done, rev, sync := u.Done, u.Rev, u.Want != ""
	files.FdUpMu.Unlock()
	if !sync {
		core.JsonError(rw, http.StatusNotFound, "no such upload on this node")
		return
	}
	if done {
		syncOK(rw, map[string]any{"rev": rev})
		return
	}
	files.FdNoDeadlines(rw)
	rev, err := f.F.ResumeFinishIf(u.Path, u.Id, u.Size, u.Base, u.Want)
	if errors.Is(err, filesync.ErrOffset) {
		have, _ := f.F.ResumeSize(u.Id)
		core.WriteJSON(rw, http.StatusConflict, map[string]any{"ok": false, "error": "the upload is not all here", "offset": have})
		return
	}
	if err != nil {
		syncFail(rw, rev, err)
		return
	}
	files.FdUpMu.Lock()
	u.Done, u.Rev = true, rev
	files.FdUpMu.Unlock()
	f.Rescan()
	files.FdAudit(who.sess, "sync: %s: wrote %s (%d bytes)", f.Cfg.ID, u.Path, u.Size)
	syncOK(rw, map[string]any{"rev": rev})
}

func (w *WebServer) handleSyncMkdir(rw http.ResponseWriter, r *http.Request, who syncWho) {
	var in struct{ Folder, Path string }
	if !syncIn(rw, r, &in) {
		return
	}
	if clientsRefused(rw, who.sess, in.Path) {
		return
	}
	f := w.fdFolderOf(rw, in.Folder, who.private())
	if f == nil {
		return
	}
	if err := f.F.MkdirRecorded(in.Path); err != nil {
		files.FdFail(rw, err)
		return
	}
	f.Rescan()
	files.FdAudit(who.sess, "sync: %s: made folder %s", f.Cfg.ID, in.Path)
	syncOK(rw, map[string]any{"rev": filesync.RevDir})
}

func (w *WebServer) handleSyncDelete(rw http.ResponseWriter, r *http.Request, who syncWho) {
	var in struct{ Folder, Path, Base string }
	if !syncIn(rw, r, &in) {
		return
	}
	if clientsRefused(rw, who.sess, in.Path) {
		return
	}
	f := w.fdFolderOf(rw, in.Folder, who.private())
	if f == nil {
		return
	}
	files.FdNoDeadlines(rw)
	rev, err := f.F.DeleteIf(in.Path, in.Base)
	if err != nil {
		syncFail(rw, rev, err)
		return
	}
	f.Rescan()
	files.FdAudit(who.sess, "sync: %s: deleted %s (kept in the trash)", f.Cfg.ID, in.Path)
	syncOK(rw, map[string]any{})
}

func (w *WebServer) handleSyncRename(rw http.ResponseWriter, r *http.Request, who syncWho) {
	var in struct{ Folder, From, To, Base string }
	if !syncIn(rw, r, &in) {
		return
	}
	if clientsRefused(rw, who.sess, in.From, in.To) {
		return
	}
	f := w.fdFolderOf(rw, in.Folder, who.private())
	if f == nil {
		return
	}
	files.FdNoDeadlines(rw)
	rev, err := f.F.RenameIf(in.From, in.To, in.Base)
	if errors.Is(err, filesync.ErrStale) || errors.Is(err, filesync.ErrNotFound) {
		// done already, and the answer was lost
		was, _, _, _, e1 := f.F.Current(in.From)
		now, _, _, _, e2 := f.F.Current(in.To)
		if e1 == nil && e2 == nil && was == filesync.RevNone && now == in.Base && in.Base != filesync.RevNone {
			syncOK(rw, map[string]any{"rev": now})
			return
		}
	}
	if err != nil {
		syncFail(rw, rev, err)
		return
	}
	f.Rescan()
	files.FdAudit(who.sess, "sync: %s: renamed %s to %s", f.Cfg.ID, in.From, in.To)
	syncOK(rw, map[string]any{"rev": rev})
}
