package web

import (
	"context"
	"net/http"
	"strconv"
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
		core.WriteJSON(rw, http.StatusOK, map[string]any{"ok": true, "data": map[string]any{"nodes": []files.FdNodeStatus{files.FdSvc.Status()}, "link_host": filesLinkHost(w.Status.Sup().Config())}})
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
	list, total := files.FdSvc.Search(q.Get("q"), limit, q.Get("folder"), q.Get("path"))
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
	list, total, ok := files.FdSvc.List(q.Get("folder"), q.Get("path"), limit, q.Get("dirs") == "1")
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
	core.WriteJSON(rw, http.StatusOK, map[string]any{"ok": true, "data": map[string]any{"entries": list, "total": total, "truncated": total > len(list)}})
}
