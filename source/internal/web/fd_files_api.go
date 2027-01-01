package web

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"filedir/filesync"
	"filedir/internal/core"
	"filedir/internal/files"
)

// fdFolderOf is the folder a request names; own is the key of the private folder of whoever asks ("": none).
func (w *WebServer) fdFolderOf(rw http.ResponseWriter, id, own string) *files.FdFolder {
	if files.FdSvc == nil {
		core.WriteJSON(rw, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "file sync is not running"})
		return nil
	}
	f := files.FdSvc.Get(id)
	if id == core.PrivateName {
		f = ownFolder(own)
	}
	if f == nil || f.F == nil {
		core.WriteJSON(rw, http.StatusNotFound, map[string]any{"ok": false, "error": "no such folder on this node"})
		return nil
	}
	return f
}

func (w *WebServer) handleFilesDownload(rw http.ResponseWriter, r *http.Request, s *core.Session) {
	q := r.URL.Query()
	f := w.fdFolderOf(rw, q.Get("folder"), sessionPrivate(s))
	if f == nil {
		return
	}
	fh, st, err := f.F.OpenRead(q.Get("path"))
	if err != nil {
		files.FdFail(rw, err)
		return
	}
	defer fh.Close()
	files.FdNoDeadlines(rw)
	rw = files.FdDownloadTo(rw, r)
	rw.Header().Set("Content-Type", "application/octet-stream")
	rw.Header().Set("X-Content-Type-Options", "nosniff")
	rw.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(st.Name()))
	http.ServeContent(rw, r, "", st.ModTime(), fh)
}

// handleFilesZip sends files and folders as one zip, written as it is read.  The names are repeated path= parameters ("" or none for the
// whole folder).  It is a GET so the browser can save it as it arrives, which a fetch into memory could not do for a large folder.
func (w *WebServer) handleFilesZip(rw http.ResponseWriter, r *http.Request, s *core.Session) {
	q := r.URL.Query()
	f := w.fdFolderOf(rw, q.Get("folder"), sessionPrivate(s))
	if f == nil {
		return
	}
	names := q["path"]
	if len(names) == 0 {
		names = []string{""}
	}
	name := f.Cfg.ID
	if strings.HasPrefix(name, "~") {
		name = core.PrivateName
	}
	out := "download"
	switch {
	case len(names) == 1 && names[0] == "":
		out = name
		if out == core.FdRootID {
			out = "root"
		}
	case len(names) == 1:
		out = path.Base(names[0])
	default:
		out = strings.Trim(name, "/") + "-selection"
		if f.Cfg.ID == core.FdRootID {
			out = "root-selection"
		}
	}
	// refuse before sending anything: a bad name is an error the page can show, not half an archive
	for _, n := range names {
		if n == "" {
			continue
		}
		if fh, _, err := f.F.OpenRead(n); err == nil {
			fh.Close()
		} else if !errors.Is(err, filesync.ErrIsDir) {
			files.FdFail(rw, err)
			return
		}
	}
	files.FdNoDeadlines(rw)
	h := rw.Header()
	h.Set("Content-Type", "application/zip")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(out+".zip"))
	st, err := f.F.WriteZip(files.FdDownloadTo(rw, r), names, name)
	if err != nil {
		core.Warnf("files: %s: zip for %s stopped: %v", f.Cfg.ID, s.User, err) // the status line is sent: all that is left is to cut the stream
		panic(http.ErrAbortHandler)
	}
	files.FdAudit(s, "files: %s: downloaded %d item(s) as a zip (%d files, %d bytes, %d left out)", f.Cfg.ID, len(names), st.Files, st.Bytes, st.Skipped)
}

// handleFilesText returns a small text file for the editor.
func (w *WebServer) handleFilesText(rw http.ResponseWriter, r *http.Request, s *core.Session) {
	q := r.URL.Query()
	f := w.fdFolderOf(rw, q.Get("folder"), sessionPrivate(s))
	if f == nil {
		return
	}
	fh, st, err := f.F.OpenRead(q.Get("path"))
	if err != nil {
		files.FdFail(rw, err)
		return
	}
	defer fh.Close()
	if st.Size() > files.FdTextMax {
		core.WriteJSON(rw, http.StatusOK, map[string]any{"ok": true, "data": map[string]any{"size": st.Size(), "too_big": true}})
		return
	}
	b, err := io.ReadAll(io.LimitReader(fh, files.FdTextMax+1))
	if err != nil {
		files.FdFail(rw, err)
		return
	}
	if !utf8.Valid(b) || strings.IndexByte(string(b), 0) >= 0 {
		core.WriteJSON(rw, http.StatusOK, map[string]any{"ok": true, "data": map[string]any{"size": st.Size(), "binary": true}})
		return
	}
	core.WriteJSON(rw, http.StatusOK, map[string]any{"ok": true, "data": map[string]any{"size": st.Size(), "text": string(b), "mod": st.ModTime().Unix()}})
}

// handleFilesUpload takes a file as the raw request body.
func (w *WebServer) handleFilesUpload(rw http.ResponseWriter, r *http.Request, s *core.Session) {
	q := r.URL.Query()
	if clientsRefused(rw, s, r.URL.Query().Get("path")) {
		return
	}
	f := w.fdFolderOf(rw, q.Get("folder"), sessionPrivate(s))
	if f == nil {
		return
	}
	if f.F.Ignored(q.Get("path"), false) { // left out by the folder's ignore list: not an error, so a dropped folder goes on with the rest
		io.Copy(io.Discard, io.LimitReader(r.Body, core.MaxUploadBytes+1<<20))
		core.WriteJSON(rw, http.StatusOK, map[string]any{"ok": true, "data": map[string]any{"skipped": true}})
		return
	}
	files.FdNoDeadlines(rw)
	n, err := f.F.WriteFile(q.Get("path"), files.FdUploadFrom(r))
	if err != nil {
		files.FdFail(rw, err)
		return
	}
	f.Rescan()
	files.FdAudit(s, "files: %s: wrote %s (%d bytes)", f.Cfg.ID, q.Get("path"), n)
	core.WriteJSON(rw, http.StatusOK, map[string]any{"ok": true, "data": map[string]any{"size": n}})
}

func (w *WebServer) handleFilesUploadBegin(rw http.ResponseWriter, r *http.Request, s *core.Session) {
	var in struct {
		Folder, Path string
		Size         int64
	}
	if json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&in) != nil || in.Size < 0 || in.Path == "" {
		core.JsonError(rw, http.StatusBadRequest, "bad request")
		return
	}
	if clientsRefused(rw, s, in.Path) {
		return
	}
	f := w.fdFolderOf(rw, in.Folder, sessionPrivate(s))
	if f == nil {
		return
	}
	if f.F.Ignored(in.Path, false) {
		core.WriteJSON(rw, http.StatusOK, map[string]any{"ok": true, "data": map[string]any{"skipped": true}})
		return
	}
	if err := f.F.CheckRoomFor(in.Path, in.Size); err != nil {
		files.FdFail(rw, err)
		return
	}
	key := s.User + "|" + f.Cfg.ID + "|" + in.Path + "|" + strconv.FormatInt(in.Size, 10)
	files.FdUpMu.Lock()
	files.FdUpExpire()
	u := files.FdUps[files.FdUpKey[key]]
	if u == nil || u.Done {
		b := make([]byte, 16)
		rand.Read(b)
		u = &files.FdUpload{Id: hex.EncodeToString(b), User: s.User, Folder: in.Folder, Path: in.Path, Size: in.Size}
		files.FdUps[u.Id] = u
		files.FdUpKey[key] = u.Id
	}
	u.Last = time.Now()
	id := u.Id
	files.FdUpMu.Unlock()
	off, err := f.F.ResumeSize(id)
	if err != nil {
		files.FdFail(rw, err)
		return
	}
	core.WriteJSON(rw, http.StatusOK, map[string]any{"ok": true, "data": map[string]any{"id": id, "offset": off}})
}

func (w *WebServer) fdUploadOf(rw http.ResponseWriter, id string, s *core.Session) (*files.FdUpload, *files.FdFolder) {
	files.FdUpMu.Lock()
	u := files.FdUps[id]
	if u != nil && u.User != s.User {
		u = nil
	}
	if u != nil {
		u.Last = time.Now()
	}
	files.FdUpMu.Unlock()
	if u == nil {
		core.JsonError(rw, http.StatusNotFound, "no such upload on this node")
		return nil, nil
	}
	if clientsRefused(rw, s, u.Path) {
		return nil, nil
	}
	f := w.fdFolderOf(rw, u.Folder, sessionPrivate(s))
	if f == nil {
		return nil, nil
	}
	return u, f
}

func (w *WebServer) handleFilesUploadChunk(rw http.ResponseWriter, r *http.Request, s *core.Session) {
	q := r.URL.Query()
	u, f := w.fdUploadOf(rw, q.Get("id"), s)
	if u == nil {
		return
	}
	off, err := strconv.ParseInt(q.Get("offset"), 10, 64)
	if err != nil || off < 0 {
		core.JsonError(rw, http.StatusBadRequest, "bad request")
		return
	}
	files.FdNoDeadlines(rw)
	n, err := f.F.ResumeAppend(u.Id, off, io.LimitReader(files.FdUploadFrom(r), u.Size-off))
	if errors.Is(err, filesync.ErrOffset) {
		core.WriteJSON(rw, http.StatusConflict, map[string]any{"ok": false, "error": "the upload is at another place", "offset": n})
		return
	}
	if err != nil && r.Context().Err() == nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		files.FdFail(rw, err)
		return
	}
	core.WriteJSON(rw, http.StatusOK, map[string]any{"ok": true, "data": map[string]any{"offset": n}})
}

func (w *WebServer) handleFilesUploadFinish(rw http.ResponseWriter, r *http.Request, s *core.Session) {
	var in struct{ ID string }
	if json.NewDecoder(io.LimitReader(r.Body, 1<<12)).Decode(&in) != nil {
		core.JsonError(rw, http.StatusBadRequest, "bad request")
		return
	}
	u, f := w.fdUploadOf(rw, in.ID, s)
	if u == nil {
		return
	}
	files.FdUpMu.Lock()
	done, n := u.Done, u.N
	files.FdUpMu.Unlock()
	if done { // the answer was lost on the way: it is the same
		core.WriteJSON(rw, http.StatusOK, map[string]any{"ok": true, "data": map[string]any{"size": n}})
		return
	}
	files.FdNoDeadlines(rw)
	n, err := f.F.ResumeFinish(u.Path, u.Id, u.Size)
	if errors.Is(err, filesync.ErrOffset) {
		have, _ := f.F.ResumeSize(u.Id)
		core.WriteJSON(rw, http.StatusConflict, map[string]any{"ok": false, "error": "the upload is not all here", "offset": have})
		return
	}
	if err != nil {
		files.FdFail(rw, err)
		return
	}
	files.FdUpMu.Lock()
	u.Done, u.N = true, n
	files.FdUpMu.Unlock()
	f.Rescan()
	files.FdAudit(s, "files: %s: wrote %s (%d bytes)", f.Cfg.ID, u.Path, n)
	core.WriteJSON(rw, http.StatusOK, map[string]any{"ok": true, "data": map[string]any{"size": n}})
}

func (w *WebServer) handleFilesMkdir(rw http.ResponseWriter, r *http.Request, s *core.Session) {
	var in struct{ Folder, Path string }
	if json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&in) != nil {
		core.JsonError(rw, http.StatusBadRequest, "bad request")
		return
	}
	if clientsRefused(rw, s, in.Path) {
		return
	}
	f := w.fdFolderOf(rw, in.Folder, sessionPrivate(s))
	if f == nil {
		return
	}
	if f.F.Ignored(in.Path, true) {
		core.WriteJSON(rw, http.StatusOK, map[string]any{"ok": true, "skipped": true})
		return
	}
	if err := f.F.Mkdir(in.Path); err != nil {
		files.FdFail(rw, err)
		return
	}
	f.Rescan()
	files.FdAudit(s, "files: %s: made folder %s", f.Cfg.ID, in.Path)
	core.WriteJSON(rw, http.StatusOK, map[string]any{"ok": true})
}

func (w *WebServer) handleFilesRename(rw http.ResponseWriter, r *http.Request, s *core.Session) {
	var in struct{ Folder, From, To string }
	if json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&in) != nil {
		core.JsonError(rw, http.StatusBadRequest, "bad request")
		return
	}
	if clientsRefused(rw, s, in.From, in.To) {
		return
	}
	f := w.fdFolderOf(rw, in.Folder, sessionPrivate(s))
	if f == nil {
		return
	}
	if err := f.F.Rename(in.From, in.To); err != nil {
		files.FdFail(rw, err)
		return
	}
	f.Rescan()
	files.FdAudit(s, "files: %s: renamed %s to %s", f.Cfg.ID, in.From, in.To)
	core.WriteJSON(rw, http.StatusOK, map[string]any{"ok": true})
}

func (w *WebServer) handleFilesDelete(rw http.ResponseWriter, r *http.Request, s *core.Session) {
	var in struct {
		Folder, Path string
		Permanent    bool // Shift+Delete: not kept in any node's trash
	}
	if json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&in) != nil {
		core.JsonError(rw, http.StatusBadRequest, "bad request")
		return
	}
	if clientsRefused(rw, s, in.Path) {
		return
	}
	f := w.fdFolderOf(rw, in.Folder, sessionPrivate(s))
	if f == nil {
		return
	}
	del, kept := f.F.Delete, "kept in the trash"
	if in.Permanent {
		del, kept = f.F.DeleteForGood, "not kept in the trash"
	}
	if err := del(in.Path); err != nil {
		files.FdFail(rw, err)
		return
	}
	f.Rescan()
	files.FdAudit(s, "files: %s: deleted %s (%s)", f.Cfg.ID, in.Path, kept)
	core.WriteJSON(rw, http.StatusOK, map[string]any{"ok": true})
}

// handleFilesCopy copies or moves a file or folder to another place, which may be in another synced folder (drag and drop, paste, and
// duplicate on the Files page).  A name that is taken is an error, unless "unique" asks for a free one ("name copy").
func (w *WebServer) handleFilesCopy(rw http.ResponseWriter, r *http.Request, s *core.Session) {
	var in struct {
		Folder, Path, ToFolder, To string
		Move, Unique, Async        bool
	}
	if json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&in) != nil {
		core.JsonError(rw, http.StatusBadRequest, "bad request")
		return
	}
	if clientsRefused(rw, s, in.To) || in.Move && clientsRefused(rw, s, in.Path) {
		return
	}
	src, dst := w.fdFolderOf(rw, in.Folder, sessionPrivate(s)), (*files.FdFolder)(nil)
	if src == nil {
		return
	}
	if dst = w.fdFolderOf(rw, in.ToFolder, sessionPrivate(s)); dst == nil {
		return
	}
	from, to := strings.Trim(path.Clean("/"+in.Path), "/"), strings.Trim(path.Clean("/"+in.To), "/")
	if from == "" || to == "" {
		core.JsonError(rw, http.StatusBadRequest, "that cannot be copied or moved")
		return
	}
	if src == dst && (strings.HasPrefix(to, from+"/") || (to == from && (in.Move || !in.Unique))) {
		core.JsonError(rw, http.StatusConflict, "that cannot be put into itself")
		return
	}
	if _, err := src.F.Stat(from); err != nil {
		files.FdFail(rw, err)
		return
	}
	if p := path.Dir(to); p != "." {
		if st, err := dst.F.Stat(p); err != nil || !st.IsDir() {
			core.JsonError(rw, http.StatusConflict, "the folder it goes into is not there")
			return
		}
	}
	if _, err := dst.F.Stat(to); err == nil {
		if !in.Unique {
			core.JsonError(rw, http.StatusConflict, "that name is already there")
			return
		}
		n, err := files.FdFreeName(dst, to)
		if err != nil {
			files.FdFail(rw, err)
			return
		}
		to = n
	}
	if in.Async && !(in.Move && src == dst) { // the copy goes on in the background, and the page asks how far it is
		a, b := files.DavTarget{F: src, Id: src.Cfg.ID, Rel: from}, files.DavTarget{F: dst, Id: dst.Cfg.ID, Rel: to}
		job := &files.FdCopyJob{Id: RandToken(), User: jobOwner(s), Dest: to, Total: files.DavTreeSize(a), State: "running"}
		var ctx context.Context
		ctx, job.Cancel = context.WithCancel(context.Background())
		files.FdCopyMu.Lock()
		running := 0
		for id, j := range files.FdCopyJobs {
			j.Mu.Lock()
			if j.State == "running" {
				running++
			} else if time.Since(j.Ended) > 10*time.Minute {
				delete(files.FdCopyJobs, id)
			}
			j.Mu.Unlock()
		}
		if running >= files.FdFetchMaxRunning {
			files.FdCopyMu.Unlock()
			core.JsonError(rw, http.StatusTooManyRequests, "this node is already copying several things; wait for one to finish")
			return
		}
		files.FdCopyJobs[job.Id] = job
		files.FdCopyMu.Unlock()
		go func() {
			defer job.Cancel()
			err := files.DavCopyTreeN(ctx, a, b, false, &job.Done)
			if err == nil && in.Move {
				err = src.F.Delete(from)
			}
			cancelled := ctx.Err() != nil && err != nil
			if cancelled {
				dst.F.Delete(to) // what was copied so far is not kept; the source is untouched
			}
			src.Rescan()
			dst.Rescan()
			job.Mu.Lock()
			job.Ended = time.Now()
			if cancelled {
				job.State, job.Err = "cancelled", "cancelled"
			} else if err != nil {
				job.State, job.Err = "failed", err.Error()
			} else {
				job.State = "done"
			}
			job.Mu.Unlock()
			if cancelled {
				core.Infof("files: %s: copying %s/%s to %s/%s was cancelled", dst.Cfg.ID, src.Cfg.ID, from, dst.Cfg.ID, to)
				return
			}
			if err != nil {
				core.Warnf("files: %s: copying %s/%s to %s/%s did not finish: %v", dst.Cfg.ID, src.Cfg.ID, from, dst.Cfg.ID, to, err)
				return
			}
			files.FdAudit(s, "files: %s: %s %s/%s to %s/%s", dst.Cfg.ID, map[bool]string{true: "moved", false: "copied"}[in.Move], src.Cfg.ID, from, dst.Cfg.ID, to)
		}()
		core.WriteJSON(rw, http.StatusOK, map[string]any{"ok": true, "data": map[string]any{"path": to, "id": job.Id, "total": job.Total}})
		return
	}
	var err error
	if in.Move && src == dst {
		err = src.F.Rename(from, to)
	} else {
		a, b := files.DavTarget{F: src, Id: src.Cfg.ID, Rel: from}, files.DavTarget{F: dst, Id: dst.Cfg.ID, Rel: to}
		if err = files.DavCopyTree(a, b, false); err == nil && in.Move {
			err = src.F.Delete(from)
		}
	}
	if err != nil {
		files.FdFail(rw, err)
		return
	}
	src.Rescan()
	dst.Rescan()
	files.FdAudit(s, "files: %s: %s %s/%s to %s/%s", dst.Cfg.ID, map[bool]string{true: "moved", false: "copied"}[in.Move], src.Cfg.ID, from, dst.Cfg.ID, to)
	core.WriteJSON(rw, http.StatusOK, map[string]any{"ok": true, "data": map[string]any{"path": to}})
}

// handleFilesSize adds up what is under a folder (or all of a synced folder when the path is empty), from the index: no reading of the disk.
func (w *WebServer) handleFilesSize(rw http.ResponseWriter, r *http.Request, s *core.Session) {
	f := w.fdFolderOf(rw, r.URL.Query().Get("folder"), sessionPrivate(s))
	if f == nil {
		return
	}
	p := strings.Trim(r.URL.Query().Get("path"), "/")
	var files, dirs, bytes int64
	for _, e := range f.F.Entries() {
		if e.Deleted || (p != "" && e.Name != p && !strings.HasPrefix(e.Name, p+"/")) || e.Name == p || f.F.Ignored(e.Name, e.Kind == filesync.KDir) {
			continue
		}
		switch e.Kind {
		case filesync.KFile:
			files++
			bytes += e.Size
		case filesync.KDir:
			dirs++
		}
	}
	out := map[string]any{"files": files, "dirs": dirs, "bytes": bytes}
	if self, ok := f.F.Entry(p); ok && p != "" && !self.Deleted { // the folder's own time and who changed it last
		out["mod"], out["by"] = self.ModNs/1e9, self.By
	}
	core.WriteJSON(rw, http.StatusOK, map[string]any{"ok": true, "data": out})
}

// handleFilesCopyStatus says how far a copy is.
func (w *WebServer) handleFilesCopyStatus(rw http.ResponseWriter, r *http.Request, s *core.Session) {
	files.FdCopyMu.Lock()
	j := files.FdCopyJobs[r.URL.Query().Get("id")]
	files.FdCopyMu.Unlock()
	if j == nil || j.User != jobOwner(s) {
		core.JsonError(rw, http.StatusNotFound, "no such copy on this node")
		return
	}
	j.Mu.Lock()
	out := map[string]any{"state": j.State, "done": j.Done.Load(), "total": j.Total, "path": j.Dest, "error": j.Err}
	j.Mu.Unlock()
	core.WriteJSON(rw, http.StatusOK, map[string]any{"ok": true, "data": out})
}

// handleFilesCopyCancel stops a copy; what was copied so far is removed again.
func (w *WebServer) handleFilesCopyCancel(rw http.ResponseWriter, r *http.Request, s *core.Session) {
	var in struct{ ID string }
	json.NewDecoder(io.LimitReader(r.Body, 1<<12)).Decode(&in)
	files.FdCopyMu.Lock()
	j := files.FdCopyJobs[in.ID]
	files.FdCopyMu.Unlock()
	if j == nil || j.User != jobOwner(s) {
		core.JsonError(rw, http.StatusNotFound, "no such copy on this node")
		return
	}
	j.Cancel()
	core.WriteJSON(rw, http.StatusOK, map[string]any{"ok": true})
}

// handleFilesTrash says what the trash of a folder holds on this node.
func (w *WebServer) HandleFilesTrash(rw http.ResponseWriter, r *http.Request, s *core.Session) {
	if trashRefused(rw, s, r.URL.Query().Get("folder")) {
		return
	}
	f := w.fdFolderOf(rw, r.URL.Query().Get("folder"), sessionPrivate(s))
	if f == nil {
		return
	}
	b, n := f.F.TrashSize()
	core.WriteJSON(rw, http.StatusOK, map[string]any{"ok": true, "data": map[string]any{"bytes": b, "files": n}})
}

// handleFilesTrashEmpty empties the trash of a folder on this node.  What is in it cannot be got back.
func (w *WebServer) HandleFilesTrashEmpty(rw http.ResponseWriter, r *http.Request, s *core.Session) {
	var in struct{ Folder string }
	if json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&in) != nil {
		core.JsonError(rw, http.StatusBadRequest, "bad request")
		return
	}
	if trashRefused(rw, s, in.Folder) {
		return
	}
	f := w.fdFolderOf(rw, in.Folder, sessionPrivate(s))
	if f == nil {
		return
	}
	b, n, err := f.F.EmptyTrash()
	if err != nil {
		files.FdFail(rw, err)
		return
	}
	f.TrashStale()
	files.FdAudit(s, "files: %s: emptied the trash (%d files, %d bytes)", f.Cfg.ID, n, b)
	core.WriteJSON(rw, http.StatusOK, map[string]any{"ok": true, "data": map[string]any{"bytes": b, "files": n}})
}

// handleFilesTrashList lists one level of the trash of a folder on this node, like a folder's listing.
func (w *WebServer) handleFilesTrashList(rw http.ResponseWriter, r *http.Request, s *core.Session) {
	if trashRefused(rw, s, r.URL.Query().Get("folder")) {
		return
	}
	f := w.fdFolderOf(rw, r.URL.Query().Get("folder"), sessionPrivate(s))
	if f == nil {
		return
	}
	items, total, err := f.F.TrashEntries(r.URL.Query().Get("when"), r.URL.Query().Get("path"), 5000)
	if err != nil {
		files.FdFail(rw, err)
		return
	}
	if items == nil {
		items = []filesync.TrashEntry{}
	}
	core.WriteJSON(rw, http.StatusOK, map[string]any{"ok": true, "data": map[string]any{"entries": items, "total": total, "truncated": total > len(items)}})
}

// handleFilesTrashRestore puts a file or folder of the trash back in its folder.
func (w *WebServer) handleFilesTrashRestore(rw http.ResponseWriter, r *http.Request, s *core.Session) {
	var in struct{ Folder, When, Name string }
	if json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&in) != nil {
		core.JsonError(rw, http.StatusBadRequest, "bad request")
		return
	}
	if trashRefused(rw, s, in.Folder) {
		return
	}
	f := w.fdFolderOf(rw, in.Folder, sessionPrivate(s))
	if f == nil {
		return
	}
	n, err := f.F.RestoreTrash(in.When, in.Name)
	if err != nil {
		files.FdFail(rw, err)
		return
	}
	f.TrashStale()
	f.Rescan()
	files.FdAudit(s, "files: %s: restored %s from the trash (%d files)", f.Cfg.ID, in.Name, n)
	core.WriteJSON(rw, http.StatusOK, map[string]any{"ok": true, "data": map[string]any{"files": n}})
}

// handleFilesTrashDelete removes a file or folder of the trash for good.
func (w *WebServer) handleFilesTrashDelete(rw http.ResponseWriter, r *http.Request, s *core.Session) {
	var in struct{ Folder, When, Name string }
	if json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&in) != nil {
		core.JsonError(rw, http.StatusBadRequest, "bad request")
		return
	}
	if trashRefused(rw, s, in.Folder) {
		return
	}
	f := w.fdFolderOf(rw, in.Folder, sessionPrivate(s))
	if f == nil {
		return
	}
	b, n, err := f.F.DeleteTrash(in.When, in.Name)
	if err != nil {
		files.FdFail(rw, err)
		return
	}
	f.TrashStale()
	files.FdAudit(s, "files: %s: deleted %s from the trash for good (%d files, %d bytes)", f.Cfg.ID, in.Name, n, b)
	core.WriteJSON(rw, http.StatusOK, map[string]any{"ok": true, "data": map[string]any{"bytes": b, "files": n}})
}
