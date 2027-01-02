package web

import (
	"net/http"
	"sort"

	"filedir/filesync"
	"filedir/internal/core"
	"filedir/internal/files"
)

// Who may open which private folder is decided here and nowhere else.  The files page, WebDAV and the sync client all
// call a person's own folder "private"; which one that is comes from who is signed in, never from the request.  So
// there is nothing a request can name to get another person's.

// sessionPrivate is the key of the private folder of the person signed in, "" for none: a read-only account has none,
// nor has a program's key (MCP), nor a request handed over by another node, which says a name but not what kind of
// account it is.
func sessionPrivate(s *core.Session) string {
	switch {
	case s == nil || s.ReadOnly || s.Mcp || s.Hop:
		return ""
	case s.Sso:
		return files.PrivateKey(files.PrivateSSO, s.User)
	case s.Ldap:
		return files.PrivateKey(files.PrivateAD, s.User)
	}
	return files.PrivateKey(files.PrivateLocal, s.User)
}

// private is sessionPrivate for a sync client.
func (who syncWho) private() string {
	return sessionPrivate(&core.Session{User: who.claims.User, ReadOnly: who.ro, Sso: who.claims.SSO != "", Ldap: who.claims.LDAP})
}

// ownFolder is the private folder of key, made if it is not there yet; nil for none.  While private folders are
// switched off there is none for anybody: this is the one way from a request to such a folder.
func ownFolder(key string) *files.FdFolder {
	if key == "" || files.FdSvc == nil || files.FdSvc.Config().PrivateOff {
		return nil
	}
	f, err := files.FdSvc.PrivateFolder(key)
	if err != nil {
		core.Warnf("files: private folder %s: %v", key, err)
		return nil
	}
	return f
}

// jobOwner is what a copy or a fetch is kept under, so that an account of the same name but another kind has no sight
// of it.
func jobOwner(s *core.Session) string { return s.User + "\x00" + sessionPrivate(s) }

// ownStatus is the line the files page gets for the private folder of whoever asks, and its size limit in bytes.
func ownStatus(s *core.Session) (st files.FdFolderStatus, limit int64, ok bool) {
	f := ownFolder(sessionPrivate(s))
	if f == nil || f.F == nil {
		return st, 0, false
	}
	st.ID = core.PrivateName
	for _, e := range f.F.Entries() {
		switch {
		case e.Deleted || e.Name == "":
		case e.Kind == filesync.KDir:
			st.Dirs++
		case e.Kind == filesync.KFile:
			st.Files++
		}
	}
	st.Bytes = f.F.Used()
	return st, f.F.Quota(), true
}

// trashRefused keeps the files site, where the shared trash is not offered, to one's own.
func trashRefused(rw http.ResponseWriter, s *core.Session, folder string) bool {
	if s.Site != core.SiteFiles || folder == core.PrivateName {
		return false
	}
	core.JsonError(rw, http.StatusNotFound, "not found")
	return true
}

// handlePrivateList is the private folders page of the management GUI: who has one, how much is in it on this node, and
// the limits.  It names the folders and counts them; what is in them cannot be had here.
func (w *WebServer) handlePrivateList(rw http.ResponseWriter, r *http.Request, s *core.Session) {
	if files.FdSvc == nil {
		core.JsonError(rw, http.StatusServiceUnavailable, "file sync is not running")
		return
	}
	cfg := files.FdSvc.Config()
	type row struct {
		Key   string `json:"key"`
		User  string `json:"user"`
		Kind  string `json:"kind"`
		Used  int64  `json:"used"`
		Limit int64  `json:"limit_bytes"`
		OwnGB int    `json:"own_gb,omitempty"`

		OwnIgnore []string `json:"own_ignore,omitempty"`
	}
	rows := []row{}
	var keys []string
	if !cfg.PrivateOff {
		keys = files.FdSvc.PrivateKeys()
	}
	for _, key := range keys {
		kind, user, _ := files.PrivateAccount(key)
		f := ownFolder(key)
		if f == nil {
			continue
		}
		rows = append(rows, row{key, user, kind, f.F.Used(), f.F.Quota(), cfg.PrivateLimits[key], cfg.PrivateIgnore[key]})
	}
	sort.Slice(rows, func(i, j int) bool {
		return rows[i].User < rows[j].User || rows[i].User == rows[j].User && rows[i].Kind < rows[j].Kind
	})
	def := cfg.PrivateLimitGB("")
	_, defDir, note := files.FdSvc.PrivateDirs()
	core.WriteJSON(rw, http.StatusOK, map[string]any{"ok": true, "data": map[string]any{"on": !cfg.PrivateOff, "dir": cfg.PrivateDir, "default_dir": defDir, "note": note, "default_gb": def, "default_ignore": cfg.PrivateIgnore[""], "folders": rows}})
}
