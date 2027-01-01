package web

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"filedir/internal/core"
	"filedir/internal/files"
)

func (w *WebServer) handleFilesStatus(rw http.ResponseWriter, r *http.Request, s *core.Session) {
	if files.FdSvc == nil {
		core.WriteJSON(rw, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "file sync is not running"})
		return
	}
	if r.URL.Query().Get("local") == "1" {
		own := files.FdSvc.Status()
		if st, _, ok := ownStatus(s); ok {
			own.Folders = append(own.Folders, st)
		}
		core.WriteJSON(rw, http.StatusOK, map[string]any{"ok": true, "data": map[string]any{"nodes": []files.FdNodeStatus{own}, "link_host": filesLinkHost(w.Status.Sup().Config())}})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	st, errs := files.FdSvc.AllStatus(ctx)
	core.WriteJSON(rw, http.StatusOK, map[string]any{"ok": true, "data": map[string]any{"nodes": st, "node_errors": errs, "link_host": filesLinkHost(w.Status.Sup().Config())}})
}

func (w *WebServer) handleFilesSearch(rw http.ResponseWriter, r *http.Request, s *core.Session) {
	if files.FdSvc == nil {
		core.WriteJSON(rw, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "file sync is not running"})
		return
	}
	q := r.URL.Query()
	if len(q.Get("q")) > 200 {
		core.WriteJSON(rw, http.StatusBadRequest, map[string]any{"ok": false, "error": "the filter is too long"})
		return
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 || limit > 1000 {
		limit = 500
	}
	list, total := files.FdSvc.SearchWith(ownFolder(sessionPrivate(s)), q.Get("q"), limit, q.Get("folder"), q.Get("path"))
	if s.Site == core.SiteFiles { // which node changed a file is the cluster's business
		for i := range list {
			list[i].By = ""
		}
	} else {
		names := files.FdSvc.NodeNames()
		for i := range list {
			list[i].By = files.ByName(names, list[i].By)
		}
	}
	if list == nil {
		list = []files.FileHit{}
	}
	core.WriteJSON(rw, http.StatusOK, map[string]any{"ok": true, "data": map[string]any{"entries": list, "total": total, "truncated": total > len(list)}})
}

func (w *WebServer) handleFilesList(rw http.ResponseWriter, r *http.Request, s *core.Session) {
	if files.FdSvc == nil {
		core.WriteJSON(rw, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "file sync is not running"})
		return
	}
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 || limit > 5000 {
		limit = 1000
	}
	key, dirs := sessionPrivate(s), q.Get("dirs") == "1"
	var own *files.FdFolder
	folder := q.Get("folder")
	if folder == core.PrivateName || folder == core.FdRootID && strings.Trim(q.Get("path"), "/") == "" {
		own = ownFolder(key)
	}
	var list []files.FileView
	var total int
	var ok bool
	if folder == core.PrivateName {
		list, total, ok = files.FdSvc.ListFolder(own, folder, q.Get("path"), limit, dirs)
	} else {
		list, total, ok = files.FdSvc.List(folder, q.Get("path"), limit, dirs)
		if ok && own != nil { // shown at the top, like a folder that is kept elsewhere
			_, sub, _ := files.FdSvc.ListFolder(own, core.PrivateName, "", 1, true)
			list = append([]files.FileView{{Name: core.PrivateName, Path: core.PrivateName, Kind: "dir", Mount: core.PrivateName, Subdirs: sub > 0}}, list...)
			total++
		}
	}
	if s.Site == core.SiteFiles { // which node changed a file is the cluster's business
		for i := range list {
			list[i].By = ""
		}
	} else {
		names := files.FdSvc.NodeNames()
		for i := range list {
			list[i].By = files.ByName(names, list[i].By)
		}
	}
	if !ok {
		core.WriteJSON(rw, http.StatusNotFound, map[string]any{"ok": false, "error": "no such folder on this node"})
		return
	}
	if list == nil {
		list = []files.FileView{}
	}
	data := map[string]any{"entries": list, "total": total, "truncated": total > len(list)}
	core.WriteJSON(rw, http.StatusOK, map[string]any{"ok": true, "data": data})
}
