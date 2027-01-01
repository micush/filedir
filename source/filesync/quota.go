package filesync

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

// A folder may have a size limit of its own (Config.Quota) and names that may not be made at its top (Config.Reserved).
// Both hold for what is written on this node, by a person or a program signed in to it.  What comes from another node
// is taken as it is: refusing it would leave the nodes different for good.

// ErrQuota is a write that would take a folder past its size limit.
var ErrQuota = errors.New("filesync: over the folder's size limit")

// Quota is the folder's size limit in bytes; 0: none.
func (f *Folder) Quota() int64 {
	if f.cfg.Quota == nil {
		return 0
	}
	return f.cfg.Quota()
}

// Used is what the files in the folder add up to: not the trash, and not unfinished uploads.
func (f *Folder) Used() int64 {
	f.qmu.Lock()
	defer f.qmu.Unlock()
	return f.usedLocked("")
}

// usedLocked counts all files but skip.  qpend are files written here that the index may not have yet.
func (f *Folder) usedLocked(skip string) int64 {
	var sum int64
	for name, n := range f.qpend {
		p, err := f.resolveAny(name)
		if err != nil {
			delete(f.qpend, name)
			continue
		}
		st, err := os.Lstat(p)
		if e, ok := f.ix.get(name); err != nil || !st.Mode().IsRegular() || ok && !e.Deleted && e.Size == n {
			delete(f.qpend, name) // gone, or in the index by now
		}
	}
	for _, e := range f.ix.snapshot() {
		if _, pending := f.qpend[e.Name]; !pending && !e.Deleted && e.Kind == KFile && e.Name != skip {
			sum += e.Size
		}
	}
	for name, n := range f.qpend {
		if name != skip {
			sum += n
		}
	}
	return sum
}

// CheckRoomFor says whether a file of size bytes can be written as name: under the disk limit and the folder's own.
func (f *Folder) CheckRoomFor(name string, size int64) error {
	if err := f.room(size); err != nil {
		return err
	}
	if q := f.Quota(); q > 0 {
		f.qmu.Lock()
		defer f.qmu.Unlock()
		if size > q-f.usedLocked(name) {
			return ErrQuota
		}
	}
	return nil
}

// underQuota puts n bytes in place as name with put, if they fit.  Two writes cannot both take the last of the room.
func (f *Folder) underQuota(name string, n int64, put func() error) error {
	q := f.Quota()
	if q <= 0 {
		return put()
	}
	f.qmu.Lock()
	defer f.qmu.Unlock()
	if n > q-f.usedLocked(name) {
		return ErrQuota
	}
	if err := put(); err != nil {
		return err
	}
	f.pendLocked(name, n)
	return nil
}

func (f *Folder) pendLocked(name string, n int64) {
	if f.qpend == nil {
		f.qpend = map[string]int64{}
	}
	f.qpend[name] = n
}

// reserved refuses to make a name whose first part is one of Config.Reserved, in any letter case.
func (f *Folder) reserved(name string) error {
	first, _, _ := strings.Cut(name, "/")
	for _, r := range f.cfg.Reserved {
		if strings.EqualFold(first, r) {
			return fmt.Errorf("%w: %q is a reserved name", ErrBadName, r)
		}
	}
	return nil
}
