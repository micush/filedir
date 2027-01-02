package files

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"filedir/filesync"
	"filedir/internal/cluster"
	"filedir/internal/core"
)

// Files in the cluster.
//
// Every node keeps its own copy of every synced folder.  A node asks each other node, over the signed and certificate-pinned peer
// channel of clusternet.go, for the entries that changed since it last asked (/cluster/files/index), and fetches the blocks it
// lacks (/cluster/files/block).  A file is fetched from every peer that holds that version, a few blocks from each at once, so the
// more nodes have a file the faster it reaches the next one.  The engine (filesync) does the deciding; this file only carries.

const (
	fdScanEvery   = 30 * time.Second
	fdSyncEvery   = 10 * time.Second
	fdIndexBatch  = 5000
	fdMaxBlock    = 16 << 20
	fdPeerTimeout = 60 * time.Second
)

type FdFolder struct {
	Cfg     core.FolderCfg   `json:"-"`
	pct     int              // the disk limit it was opened with
	F       *filesync.Folder `json:"-"`
	Mu      sync.Mutex       `json:"-"`
	Scanned time.Time        `json:"-"`
	scanErr string
	peers   map[string]*fdPeerState

	trashMu    sync.Mutex // what the trash holds, counted now and then (a walk of a big trash takes a while), see trashBytes
	trashB     int64
	trashAt    time.Time
	trashBusy  bool
	rsMu       sync.Mutex // the rescan after a change made here: one at a time (rescan)
	rsRunning  bool
	rsDirty    bool
	svc        *FdService
	converting bool            // a stand-in while the index is converted to the current block hash (convert); f is nil
	moving     bool            // a stand-in while the folder goes to a new path (movingFolder); f is nil
	convFailed atomic.Bool     // the conversion did not work
	dbDir      string          // where the index is, for the stand-in
	told       bool            // a notice to the other nodes is going out or waiting (tellPeers)
	tellDue    bool            // a change came while it was
	pulling    map[string]bool // peers being asked now because they said they have something new (syncSoon)
	Watch      *fdWatch        `json:"-"` // inotify on the folder's directories (fd_watch.go); nil when it could not start
}

type fdPeerState struct {
	At    time.Time
	Err   string
	Moved int
}

type FdService struct {
	sup      *core.Supervisor
	cl       *cluster.Cluster // nil: not clustered (tests)
	stateDir string           // where the file sync keeps its own state ("" in tests: a temporary folder)

	Mu                 sync.Mutex `json:"-"`
	cancel             context.CancelFunc
	Folders            map[string]*FdFolder   `json:"-"`
	private            map[string]*FdFolder   // people's private folders, by key; apart, so that nothing that goes through Folders reaches them
	mmu                sync.Mutex             `json:"-"`
	moves              map[string]*folderMove `json:"-"`
	pmu                sync.Mutex             // the four below
	pbase              string                 // where the private folders are
	pmoving            bool
	pfailed, pfailedTo string
	pfailedAt          time.Time
	rounds             int                  // of SyncAll
	srcs               map[string]*fdSource // by peer node id

	CfgFn   func() core.FilesConfig `json:"-"` // a test's own configuration
	Served  atomic.Int64            `json:"-"` // blocks this node has sent to peers
	traffic fdTraffic               // the bytes of that, and of what it has fetched, over time (fd_traffic.go)

	vmu  sync.Mutex
	view map[string]map[string]map[string]filesync.Vector // peer → folder → name → version last seen in its index
}

var FdSvc *FdService

func NewFdService(sup *core.Supervisor, cl *cluster.Cluster, stateDir string) *FdService {
	s := &FdService{sup: sup, cl: cl, stateDir: stateDir, Folders: map[string]*FdFolder{}, srcs: map[string]*fdSource{},
		view: map[string]map[string]map[string]filesync.Vector{}}
	if cl != nil {
		cl.SetFileRoutes(s.peerRoutes())
	}
	return s
}

func (s *FdService) config() core.FilesConfig {
	if s.CfgFn != nil {
		return s.CfgFn()
	}
	if s.sup == nil {
		return core.FilesConfig{}
	}
	dc := s.sup.Config()
	if dc == nil || dc.Settings.Files == nil {
		return core.FilesConfig{}
	}
	return *dc.Settings.Files
}

func (s *FdService) SelfID() string {
	if s.cl == nil {
		return "local"
	}
	return s.cl.Node.Self().NodeID
}

func (s *FdService) Start() {
	ctx, cancel := context.WithCancel(context.Background())
	s.Mu.Lock()
	s.cancel = cancel
	s.Mu.Unlock()
	go s.loop(ctx, 3*time.Second, s.Reconcile)
	go s.loop(ctx, fdScanEvery, s.ScanAll)
	go s.loop(ctx, fdSyncEvery, s.SyncAll)
	go s.loop(ctx, 6*time.Hour, s.maintain)
	go s.loop(ctx, fdTrafficEvery, func() { s.traffic.sample(time.Now()) })
}

func (s *FdService) loop(ctx context.Context, every time.Duration, f func()) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			f()
		}
	}
}

func (s *FdService) Stop() {
	s.Mu.Lock()
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	fs := s.Folders
	s.Folders = map[string]*FdFolder{}
	ps := s.private
	s.private = nil
	s.Mu.Unlock()
	for _, f := range fs {
		f.close()
	}
	for _, f := range ps {
		f.close()
	}
}

// close stops the watch and closes the folder's index.  A folder that did not open has neither.
func (f *FdFolder) close() {
	if f.Watch != nil {
		f.Watch.Close()
	}
	if f.F != nil {
		f.F.Close()
	}
}

func (s *FdService) Get(id string) *FdFolder {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	return s.Folders[id]
}

func (s *FdService) list() []*FdFolder {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	out := make([]*FdFolder, 0, len(s.Folders))
	for _, f := range s.Folders {
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Cfg.ID < out[j].Cfg.ID })
	return out
}

// Open gives the folders that are open on this node, sorted by ID.  Unlike Status it counts nothing, so what it costs
// does not grow with the files.
func (s *FdService) Open() []*FdFolder {
	var out []*FdFolder
	for _, f := range s.list() {
		if f.F != nil {
			out = append(out, f)
		}
	}
	return out
}

// reconcile opens the folders the configuration names and closes the ones it no longer does (or that are paused, or moved).
func (s *FdService) Reconcile() {
	FdSetLimits(s.config())
	want := map[string]core.FolderCfg{}
	for _, fc := range s.config().Folders {
		if !fc.Paused {
			want[fc.ID] = fc
		}
	}
	s.Mu.Lock()
	var drop []*FdFolder
	for id, f := range s.Folders {
		if w, ok := want[id]; !ok || !fdSameCfg(w, f.Cfg) || f.pct != s.config().DiskPct() {
			drop = append(drop, f)
			delete(s.Folders, id)
		}
	}
	s.Mu.Unlock()
	leaving := map[string]*FdFolder{} // folders whose path changed: closed by the move, which waits for a scan first
	for _, f := range drop {
		if w, ok := want[f.Cfg.ID]; ok && w.Path != f.Cfg.Path && f.F != nil {
			leaving[f.Cfg.ID] = f
			continue
		}
		f.close()
	}
	s.carryIndexes()
	for id, fc := range want {
		if ex := s.Get(id); ex != nil {
			// a conversion that is done is replaced by the folder itself
			if !ex.moving && (!ex.converting || ex.convFailed.Load() || filesync.Migrating(ex.dbDir)) {
				continue
			}
		}
		f, moving := s.movingFolder(fc, leaving[id])
		var err error
		if !moving {
			if old := leaving[id]; old != nil {
				old.close() // the same place, written another way
			}
			f, err = s.open(fc)
		}
		s.Mu.Lock()
		if err != nil {
			core.Warnf("files: %s: %v", id, err)
			s.Folders[id] = &FdFolder{Cfg: fc, pct: s.config().DiskPct(), scanErr: err.Error()}
		} else {
			s.Folders[id] = f
		}
		s.Mu.Unlock()
	}
	s.reconcilePrivate()
}

func fdSameCfg(a, b core.FolderCfg) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

// fdRootNote is the file in an index's directory that says which path the index is of.
const fdRootNote = "root"

func (s *FdService) indexBase() string {
	if s.stateDir != "" {
		return filepath.Join(s.stateDir, "files")
	}
	return "/var/lib/filedir/files"
}

// carryIndexes gives a renamed folder (a new name on the same path) the index it had: without it the folder would show nothing until every
// file had been read and hashed again.  The note of an index that no folder uses is removed, so a folder added later starts afresh.
func (s *FdService) carryIndexes() {
	base, folders := s.indexBase(), s.config().Folders
	used := map[string]bool{}
	for _, fc := range folders {
		used[FdDBName(fc.ID)] = true
	}
	old := map[string]string{} // path → an index of it that has lost its name
	dirs, _ := os.ReadDir(base)
	for _, d := range dirs {
		dir := filepath.Join(base, d.Name())
		if b, err := os.ReadFile(filepath.Join(dir, fdRootNote)); err == nil && !used[d.Name()] && !filesync.Migrating(dir) {
			old[string(b)] = dir
		}
	}
	for _, fc := range folders {
		from, dir := old[filepath.Clean(fc.Path)], filepath.Join(base, FdDBName(fc.ID))
		if from == "" {
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, "index.jsonl")); !errors.Is(err, os.ErrNotExist) {
			continue // the new name has an index of its own
		}
		os.Remove(dir) // only if empty
		if err := os.Rename(from, dir); err != nil {
			core.Warnf("files: %s: the index under the old name could not be kept, every file is read again: %v", fc.ID, err)
		}
	}
	for _, dir := range old {
		os.Remove(filepath.Join(dir, fdRootNote))
	}
}

func (s *FdService) open(fc core.FolderCfg) (*FdFolder, error) {
	cfg := filesync.Config{
		ID: fc.ID, Root: fc.Path, DBDir: filepath.Join(s.indexBase(), FdDBName(fc.ID)), Node: filesync.NodeID(s.SelfID()),
		Ignore: fc.Ignore, IgnorePerms: fc.IgnorePerms, MaxFileSize: int64(fc.MaxFileMB) << 20, MaxUsedPct: s.config().DiskPct(), TrashDays: fc.TrashDays,
		Create: true, Reserved: fdReserved(fc.ID), Peers: func(name string, v filesync.Vector) []filesync.Source { return s.holders(fc.ID, name, v) },
		Swarm: s.swarm,
		Logf:  func(format string, args ...any) { core.Warnf("files: "+fc.ID+": "+format, args...) },
	}
	f, err := filesync.Open(cfg)
	if err == nil || errors.Is(err, filesync.ErrLegacyIndex) {
		if werr := os.WriteFile(filepath.Join(cfg.DBDir, fdRootNote), []byte(filepath.Clean(fc.Path)), 0o600); werr != nil {
			core.Warnf("files: %s: %v", fc.ID, werr)
		}
	}
	if errors.Is(err, filesync.ErrLegacyIndex) {
		return s.convert(fc, cfg), nil
	}
	if err != nil {
		return nil, err
	}
	nf := &FdFolder{Cfg: fc, pct: cfg.MaxUsedPct, F: f, peers: map[string]*fdPeerState{}, svc: s}
	nf.Watch = startFdWatch(nf)
	go nf.scanNow() // what is there is known at once, not at the next round
	return nf, nil
}

// convert makes the index of a folder that was written with SHA-256 block hashes (before version 81) one with the current hash.  It reads
// every file once, which takes as long as that takes, so it runs on its own; what the folder shows meanwhile is its progress, and it is
// opened when it is done (reconcile).  The nodes that have not got to it yet are not synced with: they are told so (Index).
func (s *FdService) convert(fc core.FolderCfg, cfg filesync.Config) *FdFolder {
	ph := &FdFolder{Cfg: fc, pct: cfg.MaxUsedPct, svc: s, converting: true, dbDir: cfg.DBDir, scanErr: "Converting the index to the new block hash"}
	if filesync.Migrating(cfg.DBDir) {
		return ph
	}
	go func() {
		err := filesync.MigrateIndex(cfg, func(done, total int) {
			ph.Mu.Lock()
			ph.scanErr = fmt.Sprintf("Converting the index to the new block hash (%s): %d of %d files", filesync.HashName, done, total)
			ph.Mu.Unlock()
		})
		if err != nil {
			core.Warnf("files: %s: converting the index: %v", fc.ID, err)
			ph.Mu.Lock()
			ph.scanErr = "Converting the index to the new block hash failed: " + err.Error()
			ph.Mu.Unlock()
			ph.convFailed.Store(true)
		}
	}()
	return ph
}

func (s *FdService) ScanAll() {
	for _, f := range append(s.list(), s.privates()...) {
		f.scanNow()
	}
}

// scanNow scans the folder and notes when and how it went.  A scan that found changes tells the other nodes, so they come and fetch
// them at once instead of at their next round.
func (f *FdFolder) scanNow() {
	if f.F == nil {
		return
	}
	n, err := f.F.Scan()
	if err == nil && f.Cfg.ID == core.FdRootID && f.moveReservedAside() {
		n++
	}
	f.Mu.Lock()
	f.Scanned = time.Now()
	f.scanErr = ""
	if err != nil {
		f.scanErr = err.Error()
	}
	f.Mu.Unlock()
	if n > 0 && err == nil && f.svc != nil {
		f.svc.tellPeers(f.Cfg.ID)
	}
}

func (s *FdService) maintain() {
	for _, f := range append(s.list(), s.privates()...) {
		if f.F != nil {
			f.F.Maintain()
		}
	}
}

func (s *FdService) OtherPeers() []core.ClusterPeer {
	if s.cl == nil || !s.cl.Enabled() {
		return nil
	}
	return s.cl.Node.Snapshot().Peers
}

// source is the connection to one peer; the same value every time, so the engine can tell it from the others.
func (s *FdService) Source(p core.ClusterPeer) *fdSource {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	if x := s.srcs[p.NodeID]; x != nil {
		x.mu.Lock()
		x.peer = p
		x.mu.Unlock()
		return x
	}
	x := &fdSource{svc: s, peer: p}
	s.srcs[p.NodeID] = x
	return x
}

func (s *FdService) SyncAll() {
	peers := s.OtherPeers()
	folders := s.list()
	s.Mu.Lock()
	all := s.rounds%fdPrivateRounds == 0
	s.rounds++
	s.Mu.Unlock()
	if all { // private folders: a change is told at once (tellPeers), so they are asked about now and then only
		s.findPrivate(peers)
		folders = append(folders, s.privates()...)
	}
	var wg sync.WaitGroup
	for _, f := range folders {
		if f.F == nil {
			continue
		}
		for _, p := range peers {
			wg.Add(1)
			go func(f *FdFolder, p core.ClusterPeer) {
				defer wg.Done()
				s.syncOne(f, p)
			}(f, p)
		}
	}
	wg.Wait()
}

// syncOne asks one peer about one folder until it has nothing more (or a batch of rounds is done).
func (s *FdService) syncOne(f *FdFolder, p core.ClusterPeer) {
	src := s.Source(p)
	st := &fdPeerState{}
	moved := 0
	var err error
	for round := 0; round < 20; round++ {
		var n int
		n, err = f.F.SyncFrom(filesync.NodeID(p.NodeID), src)
		moved += n
		if err != nil || n == 0 {
			break
		}
	}
	st.At, st.Moved = time.Now(), moved
	if err != nil {
		st.Err = err.Error()
	}
	f.Mu.Lock()
	was := ""
	if old := f.peers[p.NodeID]; old != nil {
		was = old.Err
	}
	f.peers[p.NodeID] = st
	f.Mu.Unlock()
	if st.Err != was { // said when it starts or changes, not at every round
		if st.Err != "" {
			core.Warnf("files: %s: syncing with %s failed: %s", f.Cfg.ID, p.Addr, st.Err)
		} else {
			core.Infof("files: %s: syncing with %s works again", f.Cfg.ID, p.Addr)
		}
	}
}

// holders are the sources of the peers that hold this version of a file, going by the indexes they have sent.
func (s *FdService) holders(folder, name string, v filesync.Vector) []filesync.Source {
	s.vmu.Lock()
	var ids []string
	for peer, fs := range s.view {
		if cur, ok := fs[folder][name]; ok && cur.Compare(v) == filesync.Equal {
			ids = append(ids, peer)
		}
	}
	s.vmu.Unlock()
	var out []filesync.Source
	snap := s.OtherPeers()
	for _, id := range ids {
		for _, p := range snap {
			if p.NodeID == id {
				out = append(out, s.Source(p))
			}
		}
	}
	return out
}

// swarm names every other node that is connected: each may be pulling the file that this one is, and can be asked which blocks of it it has.
func (s *FdService) swarm() []filesync.Source {
	var out []filesync.Source
	for _, p := range s.OtherPeers() {
		out = append(out, s.Source(p))
	}
	return out
}

func (s *FdService) note(peer, folder string, es []filesync.FileInfo) {
	s.vmu.Lock()
	defer s.vmu.Unlock()
	fs := s.view[peer]
	if fs == nil {
		fs = map[string]map[string]filesync.Vector{}
		s.view[peer] = fs
	}
	m := fs[folder]
	if m == nil {
		m = map[string]filesync.Vector{}
		fs[folder] = m
	}
	for _, e := range es {
		if e.Deleted {
			delete(m, e.Name)
		} else {
			m[e.Name] = e.Version
		}
	}
}

// fdSource is a peer, as the engine sees it.
type fdSource struct {
	svc  *FdService
	mu   sync.Mutex
	peer core.ClusterPeer // as last learned; read through get (it is refreshed while calls are going on)
}

func (x *fdSource) get() core.ClusterPeer {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.peer
}

type fdIndexReq struct {
	Folder string `json:"folder"`
	After  int64  `json:"after"`
	Alg    string `json:"alg,omitempty"` // the hash of the blocks (filesync.HashName): a node that does not say is on SHA-256
}

type fdIndexReply struct {
	Entries []filesync.FileInfo `json:"entries"`
	Max     int64               `json:"max"`
	Alg     string              `json:"alg,omitempty"`
}

type fdBlockReq struct {
	Folder string        `json:"folder"`
	Name   string        `json:"name"`
	Off    int64         `json:"off"`
	Size   int           `json:"size"`
	Hash   filesync.Hash `json:"hash"`
}

func (x *fdSource) Index(folder string, after int64) ([]filesync.FileInfo, int64, error) {
	cl := x.svc.cl
	ctx, cancel := context.WithTimeout(context.Background(), fdPeerTimeout)
	defer cancel()
	var r fdIndexReply
	qb, _ := json.Marshal(fdIndexReq{folder, after, filesync.HashName})
	if err := cl.CallFiles(ctx, x.get(), "/cluster/files/index", qb, func(rd io.Reader) error { return json.NewDecoder(rd).Decode(&r) }, fdPeerTimeout); err != nil {
		return nil, 0, err
	}
	if r.Alg != filesync.HashName { // an older node: its blocks are hashed with SHA-256, and ours could not be checked against them
		return nil, 0, fmt.Errorf("%s still hashes blocks with SHA-256 and this node uses %s: it has to be updated to the same version of filedir", x.get().Addr, filesync.HashName)
	}
	x.svc.note(x.get().NodeID, folder, r.Entries)
	return r.Entries, r.Max, nil
}

func (x *fdSource) Block(folder, name string, off int64, size int, h filesync.Hash) ([]byte, error) {
	if size <= 0 || size > fdMaxBlock {
		return nil, fmt.Errorf("a block of %d bytes", size)
	}
	cl := x.svc.cl
	// a big block from a node that is held to a few Mbit/s takes its time: a second more for every 128 KB
	tmo := fdPeerTimeout + time.Duration(size>>17)*time.Second
	ctx, cancel := context.WithTimeout(context.Background(), tmo)
	defer cancel()
	body, _ := json.Marshal(fdBlockReq{folder, name, off, size, h})
	var data []byte
	err := cl.CallFiles(ctx, x.get(), "/cluster/files/block", body, func(rd io.Reader) error {
		// the size is known: one buffer, not the copies and doublings that ReadAll makes of a big block
		b := filesync.GetBuf(size) // handed back by the engine when it has written the block (RecyclesBlocks)
		n, err := io.ReadFull(rd, b)
		if err == io.ErrUnexpectedEOF || err == io.EOF {
			err = nil // a short block: the caller says it does not match
		}
		x.svc.traffic.rx.Add(int64(n))
		var one [1]byte
		if m, _ := rd.Read(one[:]); m > 0 && err == nil {
			data = append(append([]byte(nil), b[:n]...), one[0]) // longer than asked: it does not match either
			filesync.PutBuf(b)
			return err
		}
		data = b[:n]
		return err
	}, tmo)
	return data, err
}

// RecyclesBlocks says that the blocks Block gives are the engine's to hand back to the pool (filesync.BlockRecycler).
func (x *fdSource) RecyclesBlocks() {}

type fdBlocksReq struct {
	Folder string `json:"folder"`
	Items  []struct {
		Name string        `json:"name"`
		Off  int64         `json:"off"`
		Size int           `json:"size"`
		Hash filesync.Hash `json:"hash"`
	} `json:"items"`
}

const fdMaxBatch = 256 // blocks in one batched request

// Blocks fetches many small blocks in one request.  The answer is a frame for each: one byte (1: here, 0: not), four bytes of length,
// the data.  A block that is not here comes back nil, and is asked for singly.
func (x *fdSource) Blocks(folder string, reqs []filesync.BlockReq) ([][]byte, error) {
	if len(reqs) == 0 || len(reqs) > fdMaxBatch {
		return nil, fmt.Errorf("a batch of %d blocks", len(reqs))
	}
	var q fdBlocksReq
	q.Folder = folder
	total := 0
	for _, r := range reqs {
		if r.Size <= 0 || r.Size > fdMaxBlock {
			return nil, fmt.Errorf("a block of %d bytes", r.Size)
		}
		total += r.Size
		q.Items = append(q.Items, struct {
			Name string        `json:"name"`
			Off  int64         `json:"off"`
			Size int           `json:"size"`
			Hash filesync.Hash `json:"hash"`
		}{r.Name, r.Off, r.Size, r.Hash})
	}
	if total > fdMaxBlock {
		return nil, fmt.Errorf("a batch of %d bytes", total)
	}
	tmo := fdPeerTimeout + time.Duration(total>>17)*time.Second
	ctx, cancel := context.WithTimeout(context.Background(), tmo)
	defer cancel()
	body, _ := json.Marshal(q)
	out := make([][]byte, len(reqs))
	err := x.svc.cl.CallFiles(ctx, x.get(), "/cluster/files/blocks", body, func(rd io.Reader) error {
		for i, r := range reqs {
			var h [5]byte
			if _, err := io.ReadFull(rd, h[:]); err != nil {
				return err
			}
			n := int(binary.BigEndian.Uint32(h[1:]))
			if n < 0 || n > r.Size {
				return fmt.Errorf("a frame of %d bytes for a block of %d", n, r.Size)
			}
			if h[0] == 0 {
				continue
			}
			b := make([]byte, n)
			if _, err := io.ReadFull(rd, b); err != nil {
				return err
			}
			out[i] = b
			x.svc.traffic.rx.Add(int64(n))
		}
		return nil
	}, tmo)
	if err != nil {
		return nil, err
	}
	return out, nil
}

type fdHaveReq struct {
	Folder  string          `json:"folder"`
	Name    string          `json:"name"`
	Version filesync.Vector `json:"version"`
}

type fdHaveResp struct {
	Complete bool   `json:"complete"`
	N        int    `json:"n"`
	Bits     []byte `json:"bits,omitempty"`
}

// Have asks which blocks of a version of a file the peer holds, including those that have arrived of a pull it has under way.
func (x *fdSource) Have(folder, name string, v filesync.Vector) (filesync.Availability, error) {
	ctx, cancel := context.WithTimeout(context.Background(), fdPeerTimeout)
	defer cancel()
	body, _ := json.Marshal(fdHaveReq{folder, name, v})
	var out fdHaveResp
	err := x.svc.cl.CallFiles(ctx, x.get(), "/cluster/files/have", body, func(rd io.Reader) error {
		return json.NewDecoder(io.LimitReader(rd, 1<<16)).Decode(&out)
	}, fdPeerTimeout)
	if err != nil {
		return filesync.Availability{}, err
	}
	if out.N < 0 || out.N > 1<<20 || len(out.Bits) > (out.N+7)/8 {
		return filesync.Availability{}, fmt.Errorf("a list of %d blocks", out.N)
	}
	return filesync.Availability{Complete: out.Complete, N: out.N, Bits: out.Bits}, nil
}

func (s *FdService) peerFilesHave(rw http.ResponseWriter, r *http.Request, caller core.ClusterPeer, body []byte) {
	var q fdHaveReq
	if json.Unmarshal(body, &q) != nil || s == nil || len(q.Name) > 4096 {
		core.JsonError(rw, http.StatusBadRequest, "bad request")
		return
	}
	f := s.getAny(q.Folder)
	if f == nil || f.F == nil {
		core.JsonError(rw, http.StatusNotFound, "no such folder here")
		return
	}
	a := f.F.Have(q.Name, q.Version)
	rw.Header().Set("Content-Type", "application/json")
	json.NewEncoder(rw).Encode(fdHaveResp{a.Complete, a.N, a.Bits})
}

func (s *FdService) peerFilesBlocks(rw http.ResponseWriter, r *http.Request, caller core.ClusterPeer, body []byte) {
	var q fdBlocksReq
	if json.Unmarshal(body, &q) != nil || s == nil || len(q.Items) == 0 || len(q.Items) > fdMaxBatch {
		core.JsonError(rw, http.StatusBadRequest, "bad request")
		return
	}
	total := 0
	for _, it := range q.Items {
		if it.Size <= 0 || it.Size > fdMaxBlock {
			core.JsonError(rw, http.StatusBadRequest, "bad request")
			return
		}
		total += it.Size
	}
	if total > fdMaxBlock {
		core.JsonError(rw, http.StatusBadRequest, "bad request")
		return
	}
	f := s.getAny(q.Folder)
	if f == nil || f.F == nil {
		core.JsonError(rw, http.StatusNotFound, "no such folder here")
		return
	}
	rw.Header().Set("Content-Type", "application/octet-stream")
	out := fdThrottleWriter{rw, &fdLimRepl, r.Context()} // what this node sends the others, within its replication limit
	for _, it := range q.Items {
		data, release, err := f.F.BlockPooled(it.Name, it.Off, it.Size, it.Hash)
		var h [5]byte
		if err != nil {
			out.Write(h[:])
			continue
		}
		h[0] = 1
		binary.BigEndian.PutUint32(h[1:], uint32(len(data)))
		_, werr := out.Write(h[:])
		if werr == nil {
			_, werr = out.Write(data)
		}
		s.Served.Add(1)
		s.traffic.tx.Add(int64(len(data)))
		if release != nil {
			release()
		}
		if werr != nil {
			return
		}
	}
}

// peerRoutes are this node's answers on the file transfer port.
func (s *FdService) peerRoutes() map[string]core.PeerHandler {
	return map[string]core.PeerHandler{
		"/cluster/files/index":   s.peerFilesIndex,
		"/cluster/files/block":   s.peerFilesBlock,
		"/cluster/files/blocks":  s.peerFilesBlocks,
		"/cluster/files/speed":   s.peerFilesSpeed,
		"/cluster/files/have":    s.peerFilesHave,
		"/cluster/files/status":  s.peerFilesStatus,
		"/cluster/files/notify":  s.peerFilesNotify,
		"/cluster/files/private": s.peerFilesPrivate,
	}
}

// fdNotify says a folder has changed on the node that sent it.
type fdNotify struct {
	Folder string `json:"folder"`
}

// fdNoTell switches the notices off (tests that count which node served what need the nodes to ask for themselves).
var FdNoTell atomic.Bool

// fdTellEvery is the least time between two notices of one folder to the other nodes; a change that comes sooner is told when it is up.
const fdTellEvery = time.Second

// tellPeers lets the other nodes know a folder has changed here, so they ask for it now and not at their next round.  It is only a nudge:
// a node that does not answer, or is of a version without the call, finds the change at its next round (fdSyncEvery) all the same.
func (s *FdService) tellPeers(folder string) {
	if FdNoTell.Load() {
		return
	}
	if s.cl == nil || !s.cl.Enabled() {
		return
	}
	f := s.getAny(folder)
	if f == nil {
		return
	}
	f.Mu.Lock()
	if f.told {
		f.tellDue = true // one is on its way: it will see this change too
		f.Mu.Unlock()
		return
	}
	f.told = true
	f.Mu.Unlock()
	go func() {
		for {
			s.tellNow(folder)
			time.Sleep(fdTellEvery)
			f.Mu.Lock()
			again := f.tellDue
			f.tellDue = false
			if !again {
				f.told = false
			}
			f.Mu.Unlock()
			if !again {
				return
			}
		}
	}()
}

func (s *FdService) tellNow(folder string) {
	body, _ := json.Marshal(fdNotify{Folder: folder})
	var wg sync.WaitGroup
	for _, p := range s.OtherPeers() {
		wg.Add(1)
		go func(p core.ClusterPeer) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			err := s.cl.CallFiles(ctx, p, "/cluster/files/notify", body, func(io.Reader) error { return nil }, 10*time.Second)
			if err != nil {
				core.Debugf("files: %s: could not tell %s of a change: %v", folder, p.Addr, err)
			}
		}(p)
	}
	wg.Wait()
}

// handleFilesNotify: the caller changed a folder; ask it for what is new, now.
func (s *FdService) peerFilesNotify(rw http.ResponseWriter, r *http.Request, caller core.ClusterPeer, body []byte) {
	var q fdNotify
	if json.Unmarshal(body, &q) != nil || s == nil {
		core.JsonError(rw, http.StatusBadRequest, "bad request")
		return
	}
	if f := s.getAny(q.Folder); f != nil && f.F != nil {
		s.syncSoon(f, caller)
	}
	rw.Header().Set("Content-Type", "application/json")
	rw.Write([]byte(`{}`))
}

// syncSoon asks one peer about one folder in the background, unless that is already going on.
func (s *FdService) syncSoon(f *FdFolder, caller core.ClusterPeer) {
	p := caller
	for _, q := range s.OtherPeers() { // the member as this node knows it (its addresses), not as it described itself
		if q.NodeID == caller.NodeID {
			p = q
		}
	}
	key := p.NodeID
	f.Mu.Lock()
	if f.pulling[key] {
		f.Mu.Unlock()
		return
	}
	if f.pulling == nil {
		f.pulling = map[string]bool{}
	}
	f.pulling[key] = true
	f.Mu.Unlock()
	go func() {
		s.syncOne(f, p)
		f.Mu.Lock()
		delete(f.pulling, key)
		f.Mu.Unlock()
	}()
}

func (s *FdService) peerFilesIndex(rw http.ResponseWriter, r *http.Request, caller core.ClusterPeer, body []byte) {
	var q fdIndexReq
	if json.Unmarshal(body, &q) != nil || s == nil {
		core.JsonError(rw, http.StatusBadRequest, "bad request")
		return
	}
	if q.Alg != filesync.HashName {
		core.JsonError(rw, http.StatusConflict, "this node hashes blocks with "+filesync.HashName+" (filedir 81 or later) and you do not: update this node to the same version of filedir as the others")
		return
	}
	f := s.getAny(q.Folder)
	if f == nil || f.F == nil {
		core.JsonError(rw, http.StatusNotFound, "no such folder here")
		return
	}
	es, max := f.F.Index(q.After)
	if len(es) > fdIndexBatch { // the peer asks again from where this ends
		es = es[:fdIndexBatch]
		max = es[len(es)-1].Seq
	}
	b, _ := json.Marshal(fdIndexReply{Entries: es, Max: max, Alg: filesync.HashName})
	rw.Header().Set("Content-Type", "application/json")
	rw.Write(b)
}

func (s *FdService) peerFilesBlock(rw http.ResponseWriter, r *http.Request, caller core.ClusterPeer, body []byte) {
	var q fdBlockReq
	if json.Unmarshal(body, &q) != nil || s == nil || q.Size <= 0 || q.Size > fdMaxBlock {
		core.JsonError(rw, http.StatusBadRequest, "bad request")
		return
	}
	f := s.getAny(q.Folder)
	if f == nil || f.F == nil {
		core.JsonError(rw, http.StatusNotFound, "no such folder here")
		return
	}
	data, release, err := f.F.BlockPooled(q.Name, q.Off, q.Size, q.Hash)
	if err != nil {
		core.JsonError(rw, http.StatusConflict, "block not available")
		return
	}
	if release != nil {
		defer release()
	}
	s.Served.Add(1)
	s.traffic.tx.Add(int64(len(data)))
	rw.Header().Set("Content-Type", "application/octet-stream")
	fdThrottleWriter{rw, &fdLimRepl, r.Context()}.Write(data) // what this node sends the others, within its replication limit
}

// emptyTrashOn empties the trash of every synced folder that is on the filesystem mounted at mount (a "Disk nearly full" alert is open
// for it): the trash is a copy kept for 30 days, and the disk's room matters more.  A folder whose trash is empty is left alone.
func (s *FdService) EmptyTrashOn(mount string) {
	var md syscall.Stat_t
	if syscall.Stat(mount, &md) != nil {
		return
	}
	for _, f := range append(s.list(), s.privates()...) {
		if f.F == nil {
			continue
		}
		var fd syscall.Stat_t
		if syscall.Stat(f.Cfg.Path, &fd) != nil || fd.Dev != md.Dev {
			continue
		}
		if _, n := f.F.TrashSize(); n == 0 {
			continue
		}
		b, n, err := f.F.EmptyTrash()
		if err != nil {
			core.Warnf("files: %s: emptying the trash on %s (disk nearly full) failed: %v", f.Cfg.ID, mount, err)
			continue
		}
		f.TrashStale()
		core.Warnf("files: %s: the disk %s is nearly full: emptied the trash (%d files, %d bytes)", f.Cfg.ID, mount, n, b)
	}
}

// trashBytes is what the folder's trash holds on this node.  The trash is counted by walking it, so the status page gets the last count
// (at most a minute old) and a fresh one is made in the background when that is older; the first call has nothing yet.
func (f *FdFolder) trashBytes() int64 {
	f.trashMu.Lock()
	defer f.trashMu.Unlock()
	if !f.trashBusy && f.F != nil && time.Since(f.trashAt) > time.Minute {
		f.trashBusy = true
		go func(fl *filesync.Folder) {
			b, _ := fl.TrashSize()
			f.trashMu.Lock()
			f.trashB, f.trashAt, f.trashBusy = b, time.Now(), false
			f.trashMu.Unlock()
		}(f.F)
	}
	return f.trashB
}

// trashStale makes the next status count the trash again: it was emptied, restored from, or something was deleted for good.
func (f *FdFolder) TrashStale() {
	f.trashMu.Lock()
	f.trashAt = time.Time{}
	f.trashMu.Unlock()
}

// fdReserved are the names that cannot be made at a folder's top.
func fdReserved(id string) []string {
	if id == core.FdRootID {
		return []string{core.PrivateName}
	}
	return nil
}
