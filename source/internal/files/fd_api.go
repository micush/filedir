package files

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path"
	"sort"
	"strings"
	"sync"
	"time"

	"filedir/filesync"
	"filedir/internal/core"
)

// fdPeerView is what one node knows about syncing with another.
type fdPeerView struct {
	Node  string `json:"node"`
	Name  string `json:"name,omitempty"` // the host name of that node
	At    int64  `json:"at,omitempty"`   // when it last asked that node (unix seconds)
	Err   string `json:"error,omitempty"`
	Moved int    `json:"moved,omitempty"`
}

type fdFolderStatus struct {
	ID         string              `json:"id"`
	Path       string              `json:"path"`
	Paused     bool                `json:"paused,omitempty"`
	Files      int                 `json:"files"`
	Dirs       int                 `json:"dirs"`
	Links      int                 `json:"links"`
	Bytes      int64               `json:"bytes"`
	Deleted    int                 `json:"deleted"` // tombstones
	Conflict   int                 `json:"conflicts"`
	Scanned    int64               `json:"scanned,omitempty"`
	TrashBytes int64               `json:"trash_bytes,omitempty"` // what its trash holds on this node (counted at most once a minute)
	DiskUsed   uint64              `json:"disk_used,omitempty"`   // the disk that holds the folder: used, and what may still be used
	DiskFree   uint64              `json:"disk_free,omitempty"`
	DiskID     string              `json:"disk_id,omitempty"`
	Error      string              `json:"error,omitempty"`
	Peers      []fdPeerView        `json:"peers,omitempty"`
	Active     []filesync.Transfer `json:"active,omitempty"` // large files being pulled now
}

type FdNodeStatus struct {
	Node    string           `json:"node"`
	Name    string           `json:"name,omitempty"` // the host name of the node
	Addr    string           `json:"addr,omitempty"`
	Folders []fdFolderStatus `json:"folders"`
	Traffic []fdTrafficPoint `json:"traffic,omitempty"` // what replication moved, a sample every 5 s for the last half hour (fd_traffic.go)
}

// Status describes this node's folders.
func (s *FdService) Status() FdNodeStatus {
	st := FdNodeStatus{Node: s.SelfID(), Folders: []fdFolderStatus{}, Traffic: s.traffic.history()}
	st.Name = ByName(s.NodeNames(), st.Node)
	if s.cl != nil {
		st.Addr = s.cl.Node.Self().Addr
	}
	seen := map[string]bool{}
	names := s.NodeNames()
	for _, f := range s.list() {
		seen[f.Cfg.ID] = true
		fs := fdFolderStatus{ID: f.Cfg.ID, Path: f.Cfg.Path}
		f.Mu.Lock()
		if !f.Scanned.IsZero() {
			fs.Scanned = f.Scanned.Unix()
		}
		fs.Error = f.scanErr
		for id, p := range f.peers {
			pv := fdPeerView{Node: id, Name: ByName(names, id), At: p.At.Unix(), Err: p.Err, Moved: p.Moved}
			fs.Peers = append(fs.Peers, pv)
		}
		f.Mu.Unlock()
		sort.Slice(fs.Peers, func(i, j int) bool { return fs.Peers[i].Node < fs.Peers[j].Node })
		if u, av, id, err := filesync.DiskSpace(f.Cfg.Path); err == nil {
			fs.DiskUsed, fs.DiskFree, fs.DiskID = u, av, id
		}
		fs.TrashBytes = f.trashBytes()
		if f.F != nil {
			fs.Active = f.F.Transfers()
			for _, e := range f.F.Entries() {
				if !e.Deleted && f.F.Ignored(e.Name, e.Kind == filesync.KDir) {
					continue
				}
				switch {
				case e.Deleted:
					fs.Deleted++
					continue
				case e.Kind == filesync.KDir:
					fs.Dirs++
				case e.Kind == filesync.KSymlink:
					fs.Links++
				default:
					fs.Files++
					fs.Bytes += e.Size
				}
				if strings.Contains(e.Name, ".sync-conflict-") {
					fs.Conflict++
				}
			}
		}
		st.Folders = append(st.Folders, fs)
	}
	for _, fc := range s.config().Folders {
		if !seen[fc.ID] {
			st.Folders = append(st.Folders, fdFolderStatus{ID: fc.ID, Path: fc.Path, Paused: fc.Paused})
		}
	}
	sort.Slice(st.Folders, func(i, j int) bool { return st.Folders[i].ID < st.Folders[j].ID })
	return st
}

// AllStatus asks every node.  A node that does not answer is named, not fatal.
func (s *FdService) AllStatus(ctx context.Context) ([]FdNodeStatus, []NodeError) {
	out := []FdNodeStatus{s.Status()}
	var errs []NodeError
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, p := range s.OtherPeers() {
		wg.Add(1)
		go func(p core.ClusterPeer) {
			defer wg.Done()
			var st FdNodeStatus
			err := s.cl.CallFiles(ctx, p, "/cluster/files/status", []byte("{}"), func(rd io.Reader) error { return json.NewDecoder(rd).Decode(&st) }, 15*time.Second)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs = append(errs, NodeError{p.Addr, err.Error()})
				return
			}
			out = append(out, st)
		}(p)
	}
	wg.Wait()
	names := s.NodeNames()
	for i := range out {
		if out[i].Name == "" {
			out[i].Name = ByName(names, out[i].Node)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Node < out[j].Node })
	sort.Slice(errs, func(i, j int) bool { return errs[i].Node < errs[j].Node })
	return out, errs
}

func (s *FdService) peerFilesStatus(rw http.ResponseWriter, r *http.Request, caller core.ClusterPeer, body []byte) {
	if s == nil {
		core.JsonError(rw, http.StatusBadRequest, "bad request")
		return
	}
	b, _ := json.Marshal(s.Status())
	rw.Header().Set("Content-Type", "application/json")
	rw.Write(b)
}

// NodeError says which node could not answer.
type NodeError struct {
	Node  string `json:"node"`
	Error string `json:"error"`
}

// FileView is one entry as the API shows it.
type FileView struct {
	Name    string `json:"name"` // the last part
	Path    string `json:"path"` // from the folder's root
	Kind    string `json:"kind"` // file, dir or link
	Size    int64  `json:"size,omitempty"`
	Mod     int64  `json:"mod,omitempty"` // unix seconds
	Target  string `json:"target,omitempty"`
	By      string `json:"by,omitempty"`
	Conflct bool   `json:"conflict,omitempty"`
	Mount   string `json:"mount,omitempty"`    // a synced folder shown inside the root folder: its name (the entry opens that folder)
	Subdirs bool   `json:"has_dirs,omitempty"` // a folder that has folders in it (the tree shows an arrow for it only then)
}

// dirsWithDirs is the set of paths ("" is the folder itself) that have a folder directly in them.
func dirsWithDirs(f *FdFolder) map[string]bool {
	out := map[string]bool{}
	if f == nil || f.F == nil {
		return out
	}
	for _, e := range f.F.Entries() {
		if e.Deleted || e.Kind != filesync.KDir || f.F.Ignored(e.Name, true) {
			continue
		}
		d := path.Dir(e.Name)
		if d == "." {
			d = ""
		}
		out[d] = true
	}
	return out
}

// List returns the entries directly under a path of a folder, folders first.  It answers from this node's index.
func (s *FdService) List(folder, dir string, limit int, dirsOnly ...bool) ([]FileView, int, bool) {
	return s.ListFolder(s.Get(folder), folder, dir, limit, dirsOnly...)
}

// ListFolder is List of the folder f, which folder names.
func (s *FdService) ListFolder(f *FdFolder, folder, dir string, limit int, dirsOnly ...bool) ([]FileView, int, bool) {
	onlyDirs := len(dirsOnly) > 0 && dirsOnly[0]
	if f == nil || f.F == nil {
		return nil, 0, false
	}
	dir = strings.Trim(path.Clean("/"+dir), "/")
	prefix := ""
	if dir != "" {
		prefix = dir + "/"
	}
	var out []FileView
	mounts := map[string]bool{} // the root folder shows the other synced folders at its top; one of them hides a real entry of the same name
	if folder == core.FdRootID && dir == "" {
		for _, o := range s.list() {
			if o.Cfg.ID != core.FdRootID && o.F != nil {
				mounts[o.Cfg.ID] = true
				out = append(out, FileView{Name: o.Cfg.ID, Path: o.Cfg.ID, Kind: "dir", Mount: o.Cfg.ID})
			}
		}
	}
	for _, e := range f.F.Entries() {
		if e.Deleted || !strings.HasPrefix(e.Name, prefix) || strings.Contains(e.Name[len(prefix):], "/") || e.Name == dir || mounts[e.Name] {
			continue
		}
		if onlyDirs && e.Kind != filesync.KDir || f.F.Ignored(e.Name, e.Kind == filesync.KDir) {
			continue // left out, also when the index knew it before it was
		}
		v := FileView{Name: e.Name[len(prefix):], Path: e.Name, Size: e.Size, Target: e.Target, By: string(e.By), Conflct: strings.Contains(e.Name, ".sync-conflict-")}
		switch e.Kind {
		case filesync.KDir:
			v.Kind = "dir"
		case filesync.KSymlink:
			v.Kind = "link"
		default:
			v.Kind = "file"
		}
		if e.ModNs != 0 {
			v.Mod = e.ModNs / 1e9
		}
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool {
		if (out[i].Kind == "dir") != (out[j].Kind == "dir") {
			return out[i].Kind == "dir"
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	var hasDirs map[string]bool
	for i := range out {
		if out[i].Kind != "dir" {
			continue
		}
		if out[i].Mount != "" {
			out[i].Subdirs = dirsWithDirs(s.Get(out[i].Mount))[""]
			continue
		}
		if hasDirs == nil {
			hasDirs = dirsWithDirs(f)
		}
		out[i].Subdirs = hasDirs[out[i].Path]
	}
	total := len(out)
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, total, true
}

// FileHit is one match of a search: a FileView and the folder it is in.
type FileHit struct {
	FileView
	Folder string `json:"folder"`
}

// Search finds the files and folders of every synced folder whose path (inside its folder) holds every word of q, ignoring case.  It
// answers from this node's index, like List.  Folders come in the order of their names, matches within one by path.  total is how many
// matched, out holds at most limit of them.  With a scope (a folder id, and a path in it) only that folder is searched, and only what is
// under that path, and the words are matched against the part of the path below it.
func (s *FdService) Search(q string, limit int, scope ...string) (out []FileHit, total int) {
	return s.SearchWith(nil, q, limit, scope...)
}

// SearchWith is Search that also looks in own, the private folder of whoever asks (nil: none), under the name "private".
func (s *FdService) SearchWith(own *FdFolder, q string, limit int, scope ...string) (out []FileHit, total int) {
	words := strings.Fields(strings.ToLower(q))
	if len(words) == 0 {
		return nil, 0
	}
	only, under := "", ""
	if len(scope) > 0 && scope[0] != "" {
		only = scope[0]
		if len(scope) > 1 {
			if d := strings.Trim(path.Clean("/"+scope[1]), "/"); d != "" {
				under = d + "/"
			}
		}
	}
	folders := s.list()
	if own != nil {
		folders = append(folders, own)
	}
	for _, f := range folders {
		id := f.Cfg.ID
		if f == own {
			id = core.PrivateName
		}
		if f.F == nil || only != "" && id != only {
			continue
		}
		var part []FileHit
		for _, e := range f.F.Entries() {
			if e.Deleted || e.Name == "" || !strings.HasPrefix(e.Name, under) || e.Name == strings.TrimSuffix(under, "/") {
				continue
			}
			low := strings.ToLower(e.Name[len(under):])
			ok := true
			for _, w := range words {
				if !strings.Contains(low, w) {
					ok = false
					break
				}
			}
			if !ok || f.F.Ignored(e.Name, e.Kind == filesync.KDir) {
				continue
			}
			v := FileView{Name: e.Name[strings.LastIndexByte(e.Name, '/')+1:], Path: e.Name, Size: e.Size, Target: e.Target, By: string(e.By), Conflct: strings.Contains(e.Name, ".sync-conflict-")}
			switch e.Kind {
			case filesync.KDir:
				v.Kind = "dir"
			case filesync.KSymlink:
				v.Kind = "link"
			default:
				v.Kind = "file"
			}
			if e.ModNs != 0 {
				v.Mod = e.ModNs / 1e9
			}
			part = append(part, FileHit{v, id})
		}
		sort.Slice(part, func(i, j int) bool { return strings.ToLower(part[i].Path) < strings.ToLower(part[j].Path) })
		total += len(part)
		for _, h := range part {
			if limit <= 0 || len(out) < limit {
				out = append(out, h)
			}
		}
	}
	return out, total
}

// filesMCPTools are the file tools, added to the list in mcp.go's init.
// mcpFileChunk is how much of a file files_read sends by default (raw bytes; base64 makes it a third larger).
const McpFileChunk = 512 << 10

// fdErrText says what went wrong in words an MCP client can act on.
func FdErrText(err error) string {
	switch {
	case errors.Is(err, filesync.ErrBadName):
		return "that name is not allowed"
	case errors.Is(err, filesync.ErrNotFound):
		return "not found"
	case errors.Is(err, filesync.ErrIsDir):
		return "that is a folder"
	case errors.Is(err, filesync.ErrExists):
		return "that name is already there"
	case errors.Is(err, filesync.ErrQuota):
		return "your private folder is full"
	case errors.Is(err, filesync.ErrTooBig):
		return "the file is larger than this folder allows"
	case errors.Is(err, filesync.ErrBadOffset):
		return "offset is not where the file so far ends (it must be the number of bytes already sent; start again with offset 0)"
	case errors.Is(err, filesync.ErrNoMarker):
		return "the folder is not there (is its disk mounted?)"
	}
	core.Warnf("files: %v", err)
	return "that did not work"
}

// nodeNames maps the ids of the cluster's nodes to their host names (what a person knows them by).
func (s *FdService) NodeNames() map[string]string {
	m := map[string]string{}
	if s.cl != nil && s.cl.Enabled() {
		for _, p := range s.cl.View().Peers {
			if p.NodeID != "" && p.Hostname != "" {
				short, _, _ := strings.Cut(p.Hostname, ".")
				m[p.NodeID] = short
			}
		}
	}
	if id := s.SelfID(); id != "" && m[id] == "" {
		short, _, _ := strings.Cut(core.SelfHost(), ".")
		m[id] = short
	}
	return m
}

// byName is the name of the node an entry was last changed by, or its id when that node is not known any more.
func ByName(names map[string]string, id string) string {
	if n := names[id]; n != "" {
		return n
	}
	return id
}
