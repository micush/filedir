package filesync

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// What the sync client for a person's computer needs of a folder: what changed since it last asked, and writes that
// happen only if the file here is still the one the client last saw.  The client is not a node of the cluster: it has
// no version vectors.  It knows a file by its revision, which is made from the content alone, so it is the same on
// every node and the client can work it out for its own copy.

const (
	RevDir  = "dir"  // the revision of a folder
	RevNone = ""     // nothing there
	revLink = "link" // a symbolic link, which the client does not sync
)

// ErrStale: the file here is not the one the caller has seen.
var ErrStale = errors.New("filesync: it changed here since it was last seen")

// Rev is the revision of a file of size bytes with these blocks.
func Rev(size int64, blocks []Block) string {
	h := sha256.New()
	var n [8]byte
	binary.BigEndian.PutUint64(n[:], uint64(size))
	h.Write(n[:])
	for _, b := range blocks {
		h.Write(b.Hash[:])
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Current describes what is at name on disk now.  A file the scan has seen unchanged is taken from the index; any
// other is read and hashed.
func (f *Folder) Current(name string) (rev string, size int64, blocks []Block, st os.FileInfo, err error) {
	p, err := f.resolve(name)
	if err != nil {
		return "", 0, nil, nil, err
	}
	st, err = os.Lstat(p)
	switch {
	case os.IsNotExist(err):
		return RevNone, 0, nil, nil, nil
	case err != nil:
		return "", 0, nil, nil, err
	case st.IsDir():
		return RevDir, 0, nil, st, nil
	case !st.Mode().IsRegular():
		return revLink, 0, nil, st, nil
	}
	if l, ok := f.ix.get(name); ok && !l.Deleted && l.Kind == KFile && l.Size == st.Size() && l.ModNs == st.ModTime().UnixNano() {
		return Rev(l.Size, l.Blocks), l.Size, l.Blocks, st, nil
	}
	fh, st, err := openRead(name, p)
	if err != nil {
		return "", 0, nil, nil, err
	}
	defer fh.Close()
	blocks, n, err := HashBlocks(fh, st.Size())
	if err != nil {
		return "", 0, nil, nil, err
	}
	return Rev(n, blocks), n, blocks, st, nil
}

// ifRev runs act if name is still at revision base.  The file is read before the lock is taken, and looked at again
// under it, so that a big file does not hold up other writes.  The revision found is returned with ErrStale.
func (f *Folder) ifRev(name, base string, act func() error) (string, error) {
	rev, _, _, was, err := f.Current(name)
	if err != nil {
		return "", err
	}
	if rev != base {
		return rev, ErrStale
	}
	f.wmu.Lock()
	defer f.wmu.Unlock()
	p, err := f.resolve(name)
	if err != nil {
		return "", err
	}
	now, err := os.Lstat(p)
	switch {
	case err != nil && !os.IsNotExist(err):
		return "", err
	case (now == nil) != (was == nil),
		now != nil && (now.Mode() != was.Mode() || !now.IsDir() && (now.Size() != was.Size() || !now.ModTime().Equal(was.ModTime()))):
		return "", ErrStale
	}
	return rev, act()
}

// DeleteIf moves name to the trash if it is still at revision base.  A folder (base RevDir) goes only when nothing
// synced is left in it.  A name that is gone already is not an error.
func (f *Folder) DeleteIf(name, base string) (string, error) {
	if rev, _, _, _, err := f.Current(name); err != nil {
		return "", err
	} else if rev == RevNone {
		if err := f.Delete(name); err != nil && !errors.Is(err, ErrNotFound) { // records it if only the index still has it
			return "", err
		}
		return RevNone, nil
	}
	return f.ifRev(name, base, func() error {
		if base == RevDir {
			p, err := f.resolve(name)
			if err != nil {
				return err
			}
			ents, err := os.ReadDir(p)
			if err != nil {
				return err
			}
			for _, e := range ents {
				if !f.ignored(name+"/"+e.Name(), e.IsDir()) {
					return ErrStale
				}
			}
		}
		return f.Delete(name)
	})
}

// RenameIf renames from, still at revision base, to a name that is free.
func (f *Folder) RenameIf(from, to, base string) (string, error) {
	if base == RevNone {
		return "", ErrNotFound
	}
	return f.ifRev(from, base, func() error { return f.Rename(from, to) })
}

// Change is one entry of the change feed.
type Change struct {
	Name    string `json:"path"`
	Dir     bool   `json:"dir,omitempty"`
	Size    int64  `json:"size,omitempty"`
	ModNs   int64  `json:"mod,omitempty"`
	Rev     string `json:"rev,omitempty"`
	Deleted bool   `json:"deleted,omitempty"`
}

// Changes lists what the index got after position after, oldest first, at most about limit entries.  next is where the
// following call goes on; more says there is more.  under, when not empty, keeps only those names and what is in them.
func (f *Folder) Changes(after int64, limit int, under []string) (out []Change, next int64, more bool) {
	list, max, more := f.ix.page(after, limit, func(e *FileInfo) bool {
		return within(e.Name, under) && e.Kind != KSymlink && ValidName(e.Name) == nil && !f.ignored(e.Name, e.Kind == KDir)
	})
	out = make([]Change, 0, len(list))
	for _, e := range list {
		c := Change{Name: e.Name, Dir: e.Kind == KDir, Deleted: e.Deleted}
		if !e.Deleted {
			c.ModNs = e.ModNs
			if c.Dir {
				c.Rev = RevDir
			} else {
				c.Size, c.Rev = e.Size, Rev(e.Size, e.Blocks)
			}
		}
		out = append(out, c)
	}
	if more {
		return out, list[len(list)-1].Seq, true
	}
	return out, max, false
}

// Dirs lists the folders the change feed would tell of, sorted: one pass over the index, for a client that asks a
// person to choose one.  Reading the whole feed for them takes long on a large folder.
func (f *Folder) Dirs() []string {
	var all []string
	f.ix.mu.RLock()
	for name, fi := range f.ix.files {
		if fi.Kind == KDir && !fi.Deleted {
			all = append(all, name)
		}
	}
	f.ix.mu.RUnlock()
	out := []string{}
	for _, name := range all {
		if ValidName(name) == nil && !f.ignored(name, true) {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

func within(name string, under []string) bool {
	if len(under) == 0 {
		return true
	}
	for _, u := range under {
		if u == "" || name == u || strings.HasPrefix(name, u+"/") {
			return true
		}
	}
	return false
}

// Position is the index's last position, and the name of this index: an index that is made anew counts from the start
// again, under another name.
func (f *Folder) Position() (epoch string, seq int64) {
	f.ix.mu.RLock()
	defer f.ix.mu.RUnlock()
	return f.ix.epoch, f.ix.seq
}

// TombDays is how long a deletion is remembered.
func (f *Folder) TombDays() int { return f.cfg.TombDays }

// loadEpoch reads the name of the index kept in dir, and makes one for an index that is new or has none.
func loadEpoch(dir string, fresh bool) (string, error) {
	p := filepath.Join(dir, "epoch")
	if !fresh {
		if b, err := os.ReadFile(p); err == nil && len(b) == 16 {
			return string(b), nil
		}
	}
	var r [8]byte
	if _, err := rand.Read(r[:]); err != nil {
		return "", err
	}
	e := hex.EncodeToString(r[:])
	return e, os.WriteFile(p, []byte(e), 0o600)
}

// MkdirRecorded is Mkdir that puts the folder, and any above it that the index lacks, into the index at once: a client
// that has just made them is told of them, and a deletion that follows is recorded, without waiting for a scan.
func (f *Folder) MkdirRecorded(name string) error {
	if err := f.Mkdir(name); err != nil {
		return err
	}
	f.recordDirs(name)
	return nil
}

// recordDirs indexes the directory name and those above it, as a scan would.
func (f *Folder) recordDirs(name string) {
	var out []FileInfo
	for i := 0; i <= len(name); i++ {
		if i < len(name) && name[i] != '/' || i == 0 {
			continue
		}
		d := name[:i]
		p, err := f.resolve(d)
		if err != nil {
			return
		}
		st, err := os.Lstat(p)
		if err != nil || !st.IsDir() {
			return
		}
		l, have := f.ix.get(d)
		if have && !l.Deleted && l.Kind == KDir {
			continue
		}
		nf := FileInfo{Name: d, Kind: KDir, ModNs: st.ModTime().UnixNano(), Version: l.Version.Bump(f.cfg.Node), By: f.cfg.Node}
		if !f.cfg.IgnorePerms {
			nf.Mode = uint32(st.Mode().Perm())
		}
		out = append(out, nf)
	}
	f.ix.put(out...)
}
