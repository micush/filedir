package files

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"filedir/filesync"
	"filedir/internal/core"
)

// Private folders.  Each is a synced folder of its own, beside the shared files, with an index, a trash and a size
// limit of its own.  It is named "~" and a key that says whose it is; no configured folder can have such a name.
// They are kept apart from the other folders (FdService.private): Get, Open, List, Search and Status do not know them,
// so what reaches one is only what asks for it by its key, and that is the web server for the person signed in
// (web/private.go) and the other nodes of the cluster.

const fdPrivateRounds = 30 // SyncAll asks about every private folder once in so many rounds

// The kinds of account.  The same name in two of them is two people.
const (
	PrivateLocal = "local" // an account of the host
	PrivateAD    = "ad"    // Active Directory or LDAP: the account name, whose case does not matter
	PrivateSSO   = "sso"   // single sign-on: an e-mail address
)

const privateSafe = "abcdefghijklmnopqrstuvwxyz0123456789._@-"

// PrivateKey is the key of an account's private folder, safe as a file name; "" for an account that cannot have one.
func PrivateKey(kind, user string) string {
	switch kind {
	case PrivateAD:
		user = strings.ToLower(user[strings.LastIndexByte(user, '\\')+1:])
	case PrivateSSO:
		user = strings.ToLower(user)
	case PrivateLocal:
	default:
		return ""
	}
	var b strings.Builder
	b.WriteString(kind + "-")
	for _, c := range []byte(user) {
		if strings.IndexByte(privateSafe, c) >= 0 {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02x", c)
		}
	}
	if user == "" || b.Len() > 200 {
		return ""
	}
	return b.String()
}

// PrivateAccount reads a key back; ok is false for what PrivateKey would not have made.
func PrivateAccount(key string) (kind, user string, ok bool) {
	kind, enc, _ := strings.Cut(key, "-")
	var b []byte
	for i := 0; i < len(enc); i++ {
		c := enc[i]
		if c == '%' && i+2 < len(enc) {
			var v byte
			if _, err := fmt.Sscanf(enc[i+1:i+3], "%02x", &v); err != nil {
				return "", "", false
			}
			c, i = v, i+2
		}
		b = append(b, c)
	}
	return kind, string(b), PrivateKey(kind, string(b)) == key && key != ""
}

// Config is the files settings in force.
func (s *FdService) Config() core.FilesConfig { return s.config() }

func (s *FdService) privates() []*FdFolder {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	out := make([]*FdFolder, 0, len(s.private))
	for _, f := range s.private {
		if f.F != nil {
			out = append(out, f)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Cfg.ID < out[j].Cfg.ID })
	return out
}

// PrivateFolder is the private folder of key, made if it is not there yet.
func (s *FdService) PrivateFolder(key string) (*FdFolder, error) {
	if _, _, ok := PrivateAccount(key); !ok {
		return nil, filesync.ErrBadName
	}
	base := s.privateBase()
	s.Mu.Lock()
	defer s.Mu.Unlock()
	s.pmu.Lock()
	moving := s.pmoving
	s.pmu.Unlock()
	if moving {
		return nil, fmt.Errorf("the private folders are being moved")
	}
	path := filepath.Join(base, key)
	if s.privateStale(key, path) {
		return nil, fmt.Errorf("the folder is being deleted")
	}
	ignore := s.config().PrivateIgnoreFor(key)
	if f := s.private[key]; f != nil && f.Cfg.Path == path && slices.Equal(f.Cfg.Ignore, ignore) {
		return f, nil
	} else if f != nil {
		f.close()
		delete(s.private, key)
	}
	if err := os.MkdirAll(base, 0o700); err != nil {
		return nil, err
	}
	// A folder this node has had before is never made afresh: one that is missing (a disk not mounted) must not read
	// as its owner having deleted everything.
	db := filepath.Join(s.stateFiles(), "files-private", key)
	had, _ := os.ReadDir(db)
	gen := s.privateGen(key)
	if len(had) == 0 {
		gen = s.config().PrivateDeleted[key]
	}
	// The name the other nodes know it by tells a folder made since a deletion from the one deleted.
	fc := core.FolderCfg{ID: "~" + privateName(key, gen), Path: path, Ignore: ignore, IgnorePerms: true}
	f, err := filesync.Open(filesync.Config{
		ID: fc.ID, Root: path, DBDir: db, Node: filesync.NodeID(s.SelfID()),
		Ignore: fc.Ignore, IgnorePerms: true, MaxUsedPct: s.config().DiskPct(), Create: len(had) == 0,
		Quota: func() int64 {
			c := s.config()
			return int64(c.PrivateLimitGB(key)) << 30
		},
		Peers: func(name string, v filesync.Vector) []filesync.Source { return s.holders(fc.ID, name, v) },
		Swarm: s.swarm,
		Logf:  func(format string, args ...any) { core.Warnf("files: "+fc.ID+": "+format, args...) },
	})
	if err != nil {
		return nil, err
	}
	if len(had) == 0 && gen != 0 {
		if err := os.WriteFile(filepath.Join(db, privateGenNote), []byte(strconv.FormatInt(gen, 10)), 0o600); err != nil {
			f.Close()
			return nil, err
		}
	}
	nf := &FdFolder{Cfg: fc, F: f, pct: s.config().DiskPct(), peers: map[string]*fdPeerState{}, svc: s}
	if s.private == nil {
		s.private = map[string]*FdFolder{}
	}
	s.private[key] = nf
	go nf.scanNow()
	return nf, nil
}

// getAny is Get for the other nodes, which keep private folders in step too.
func (s *FdService) getAny(id string) *FdFolder {
	if name, private := strings.CutPrefix(id, "~"); private {
		key, gen, ok := s.wantedPrivate(name)
		if !ok {
			return nil
		}
		f, err := s.PrivateFolder(key)
		if err != nil || s.privateGen(key) != gen {
			return nil
		}
		return f
	}
	return s.Get(id)
}

// PrivateKeys are the private folders this node has on its disk.
func (s *FdService) PrivateKeys() []string {
	es, _ := os.ReadDir(s.privateBase())
	var out []string
	for _, e := range es {
		if _, _, ok := PrivateAccount(e.Name()); ok && e.IsDir() {
			out = append(out, e.Name())
		}
	}
	return out
}

// applyPrivateIgnore opens again the private folders whose ignore patterns were changed.
func (s *FdService) applyPrivateIgnore() {
	cfg := s.config()
	var changed []string
	s.Mu.Lock()
	for key, f := range s.private {
		if !slices.Equal(f.Cfg.Ignore, cfg.PrivateIgnoreFor(key)) {
			changed = append(changed, key)
		}
	}
	s.Mu.Unlock()
	for _, key := range changed {
		if _, err := s.PrivateFolder(key); err != nil {
			core.Warnf("files: private folder %s: %v", key, err)
		}
	}
}

// privateGenNote, in a private folder's index, is the deletion it was made after.
const privateGenNote = "gen"

func privateName(key string, gen int64) string {
	if gen == 0 {
		return key
	}
	return key + "#" + strconv.FormatInt(gen, 10)
}

// wantedPrivate reads the name another node uses for a private folder, and refuses one from before its deletion.
func (s *FdService) wantedPrivate(name string) (key string, gen int64, ok bool) {
	key, g, _ := strings.Cut(name, "#")
	gen, _ = strconv.ParseInt(g, 10, 64)
	return key, gen, gen >= s.config().PrivateDeleted[key]
}

func (s *FdService) privateGen(key string) int64 {
	b, _ := os.ReadFile(filepath.Join(s.stateFiles(), "files-private", key, privateGenNote))
	n, _ := strconv.ParseInt(string(b), 10, 64)
	return n
}

// privateStale says that what is on this disk for key was deleted and is still to be removed.
func (s *FdService) privateStale(key, path string) bool {
	at := s.config().PrivateDeleted[key]
	if at == 0 || s.privateGen(key) >= at {
		return false
	}
	for _, p := range []string{path, filepath.Join(s.stateFiles(), "files-private", key)} {
		if _, err := os.Lstat(p); err == nil {
			return true
		}
	}
	return false
}

// purgePrivate removes the private folders that were deleted: the files with their trash, then the index.
func (s *FdService) purgePrivate() {
	s.pmu.Lock()
	moving := s.pmoving
	s.pmu.Unlock()
	if moving {
		return
	}
	base := s.privateBase()
	for key := range s.config().PrivateDeleted {
		path := filepath.Join(base, key)
		if _, _, ok := PrivateAccount(key); !ok || !s.privateStale(key, path) {
			continue
		}
		s.Mu.Lock()
		f := s.private[key]
		delete(s.private, key)
		s.Mu.Unlock()
		if f != nil && f.F != nil {
			if f.Watch != nil {
				f.Watch.Close()
			}
			f.F.Retire() // a scan under way is waited for
		}
		err := os.RemoveAll(path)
		if err == nil {
			err = os.RemoveAll(filepath.Join(s.stateFiles(), "files-private", key))
		}
		if err != nil {
			core.Warnf("files: private folder %s is not deleted yet: %v", key, err)
		} else {
			core.Infof("files: private folder %s deleted", key)
		}
	}
}

// reconcilePrivate moves the folders if the settings ask for it, and opens those there are on the disk.
func (s *FdService) reconcilePrivate() {
	s.purgePrivate()
	s.movePrivateIfAsked()
	s.applyPrivateIgnore()
	s.openPrivate()
}

func (s *FdService) openPrivate() {
	s.pmu.Lock()
	moving := s.pmoving
	s.pmu.Unlock()
	if moving {
		return
	}
	for _, key := range s.PrivateKeys() {
		if _, err := s.PrivateFolder(key); err != nil {
			core.Warnf("files: private folder %s: %v", key, err)
		}
	}
}

// findPrivate makes the private folders the other nodes have and this one lacks; the sync then fills them.
func (s *FdService) findPrivate(peers []core.ClusterPeer) {
	if s.cl == nil {
		return
	}
	for _, p := range peers {
		var keys []string
		ctx, cancel := context.WithTimeout(context.Background(), fdPeerTimeout)
		err := s.cl.CallFiles(ctx, p, "/cluster/files/private", []byte("{}"), func(r io.Reader) error {
			return json.NewDecoder(io.LimitReader(r, 64<<20)).Decode(&keys)
		}, 10*time.Second)
		cancel()
		if err != nil {
			core.Debugf("files: asking %s for its private folders: %v", p.Addr, err) // an older version has none
			continue
		}
		for _, name := range keys {
			key, _, ok := s.wantedPrivate(name)
			if !ok {
				continue // deleted: that node has not removed it yet
			}
			if _, err := s.PrivateFolder(key); err != nil {
				core.Warnf("files: private folder %s: %v", key, err)
			}
		}
	}
}

func (s *FdService) peerFilesPrivate(rw http.ResponseWriter, r *http.Request, caller core.ClusterPeer, body []byte) {
	rw.Header().Set("Content-Type", "application/json")
	names := []string{}
	for _, key := range s.PrivateKeys() {
		names = append(names, privateName(key, s.privateGen(key)))
	}
	json.NewEncoder(rw).Encode(names)
}

// moveReservedAside renames what is at the top of the root folder under the name of people's private folders, which
// it cannot keep: a folder made before there were private folders, or on the disk by hand.  Nothing is deleted.
func (f *FdFolder) moveReservedAside() bool {
	es, err := f.F.ReadDir("")
	if err != nil {
		return false
	}
	moved := false
	for _, e := range es {
		if !strings.EqualFold(e.Name(), core.PrivateName) {
			continue
		}
		to := core.PrivateMoved
		for i := 2; i < 100; i++ {
			if _, err := f.F.LocalStat(to); err != nil {
				break
			}
			to = fmt.Sprintf("%s-%d", core.PrivateMoved, i)
		}
		if err := f.F.Rename(e.Name(), to); err != nil {
			core.Warnf("files: %q is the name of people's private folders and could not be moved to %q: %v", e.Name(), to, err)
			continue
		}
		core.Warnf("files: %q is the name of people's private folders: what had it is now %q", e.Name(), to)
		moved = true
	}
	return moved
}

// FdFolderStatus is what Status says of a folder.
type FdFolderStatus = fdFolderStatus

// PrivateBaseForTest is where this node keeps the private folders, for the tests of other packages.
func (s *FdService) PrivateBaseForTest() string { return s.privateBase() }

// GetAnyForTest is the folder another node gets by that name.
func (s *FdService) GetAnyForTest(id string) *FdFolder { return s.getAny(id) }
