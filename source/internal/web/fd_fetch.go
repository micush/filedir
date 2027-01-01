package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"filedir/internal/core"
	"filedir/internal/files"
)

// handleFilesFetch starts a fetch.  The connection and the server's answer are dealt with here, so an address that is refused or a server
// that says no is answered at once; the file itself then comes in the background (handleFilesFetchStatus says how far).
func (w *WebServer) handleFilesFetch(rw http.ResponseWriter, r *http.Request, s *core.Session) {
	var in struct{ Folder, Dir, URL, Name string }
	if json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&in) != nil {
		core.JsonError(rw, http.StatusBadRequest, "bad request")
		return
	}
	u, err := url.Parse(strings.TrimSpace(in.URL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		core.JsonError(rw, http.StatusBadRequest, "give a web address that starts with http:// or https://")
		return
	}
	f := w.fdFolderOf(rw, in.Folder, sessionPrivate(s))
	if f == nil {
		return
	}
	files.FdFetchMu.Lock()
	files.FdFetchGC()
	running := 0
	for _, j := range files.FdFetchJobs {
		j.Mu.Lock()
		if j.State == "running" {
			running++
		}
		j.Mu.Unlock()
	}
	files.FdFetchMu.Unlock()
	if running >= files.FdFetchMaxRunning {
		core.JsonError(rw, http.StatusTooManyRequests, "this node is already fetching several files; wait for one to finish")
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	stop := context.AfterFunc(r.Context(), cancel) // the person gave up before the server answered
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	req.Header.Set("User-Agent", "filedir/"+core.Version())
	res, err := files.FdFetchClient().Do(req)
	stop()
	if err != nil {
		cancel()
		core.JsonError(rw, http.StatusBadGateway, "could not fetch it: "+files.FdFetchErr(err))
		return
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		cancel()
		core.JsonError(rw, http.StatusBadGateway, fmt.Sprintf("the server answered %s", res.Status))
		return
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = files.FdFetchName(res.Request.URL, res.Header.Get("Content-Disposition"))
	}
	if strings.ContainsAny(name, "/\\") {
		res.Body.Close()
		cancel()
		core.JsonError(rw, http.StatusBadRequest, "that name is not allowed")
		return
	}
	dest := path.Join(in.Dir, name)
	if clientsRefused(rw, s, dest) {
		res.Body.Close()
		cancel()
		return
	}
	job := &files.FdFetchJob{Id: RandToken(), User: jobOwner(s), Dest: dest, Host: u.Host, Total: res.ContentLength, State: "running", Cancel: cancel}
	files.FdFetchMu.Lock()
	files.FdFetchJobs[job.Id] = job
	files.FdFetchMu.Unlock()
	files.FdAudit(s, "files: %s: fetching %s from %s", f.Cfg.ID, dest, u.Host)
	go func() {
		defer cancel()
		defer res.Body.Close()
		// With the size known the blocks are hashed as the file comes in and it is in the index when it is done, so it shows at once; without,
		// the scan has to read all of it again (minutes for a big file, with nothing to see).
		body := files.FdThrottleReader{R: files.FdCountReader{R: res.Body, N: &job.Received}, L: &files.FdLimUp, Ctx: ctx}
		var n int64
		var err error
		if res.ContentLength >= 0 {
			n, err = f.F.WriteFileHashed(dest, body, res.ContentLength)
		} else {
			n, err = f.F.WriteFile(dest, body)
		}
		job.Mu.Lock()
		job.Ended, job.Size = time.Now(), n
		switch {
		case ctx.Err() != nil:
			job.State, job.Err = "cancelled", "cancelled"
		case err != nil:
			job.State, job.Err = "failed", files.FdFetchErr(err)
			if res.ContentLength >= 0 && job.Received.Load() < res.ContentLength {
				job.Err = "the connection ended before the whole file came: " + job.Err
			}
		default:
			job.State = "done"
		}
		state, jerr := job.State, job.Err
		job.Mu.Unlock()
		if state == "done" {
			f.Rescan()
			core.Infof("files: %s: fetched %s from %s (%d bytes)", f.Cfg.ID, dest, u.Host, n)
		} else {
			core.Warnf("files: %s: fetching %s from %s did not finish: %s", f.Cfg.ID, dest, u.Host, jerr)
		}
	}()
	core.WriteJSON(rw, http.StatusOK, map[string]any{"ok": true, "data": map[string]any{"id": job.Id, "path": dest, "name": name, "total": job.Total}})
}

// handleFilesFetchStatus says how far a fetch is.
func (w *WebServer) handleFilesFetchStatus(rw http.ResponseWriter, r *http.Request, s *core.Session) {
	j := files.FdFetchJobOf(r.URL.Query().Get("id"), jobOwner(s))
	if j == nil {
		core.JsonError(rw, http.StatusNotFound, "no such fetch on this node (it may have finished long ago, or be on another node)")
		return
	}
	j.Mu.Lock()
	out := map[string]any{"state": j.State, "received": j.Received.Load(), "total": j.Total, "path": j.Dest, "error": j.Err}
	j.Mu.Unlock()
	core.WriteJSON(rw, http.StatusOK, map[string]any{"ok": true, "data": out})
}

// handleFilesFetchCancel stops a fetch; what was received so far is not kept.
func (w *WebServer) handleFilesFetchCancel(rw http.ResponseWriter, r *http.Request, s *core.Session) {
	var in struct{ ID string }
	json.NewDecoder(io.LimitReader(r.Body, 1<<12)).Decode(&in)
	j := files.FdFetchJobOf(in.ID, jobOwner(s))
	if j == nil {
		core.JsonError(rw, http.StatusNotFound, "no such fetch on this node")
		return
	}
	j.Cancel()
	core.WriteJSON(rw, http.StatusOK, map[string]any{"ok": true})
}
