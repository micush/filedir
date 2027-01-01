package filesync

import (
	"io"
	"os"
	"path/filepath"
)

// The ignore patterns say what is not synced.  A program that saves through WebDAV writes a temporary file (often
// name.tmp) and renames it over the document, so WebDAV has to take such a file although it is left out.  The calls
// here do that: what they write stays on this node, gets no index entry and reaches no other node.  They are for a
// person signed in to this node; what comes from a peer goes through the ordinary calls, which refuse an ignored name.

// LocalStat is Stat, and also describes a name the sync leaves out.
func (f *Folder) LocalStat(name string) (os.FileInfo, error) {
	if name == "" {
		return f.Stat(name)
	}
	return statAt(f.resolveAny(name))
}

// LocalOpenRead is OpenRead, and also opens a file the sync leaves out.
func (f *Folder) LocalOpenRead(name string) (*os.File, os.FileInfo, error) {
	p, err := f.resolveAny(name)
	if err != nil {
		return nil, nil, err
	}
	return openRead(name, p)
}

// LocalWriteFile is WriteFile, and also writes a file the sync leaves out.
func (f *Folder) LocalWriteFile(name string, r io.Reader) (int64, error) {
	p, err := f.resolveAny(name)
	if err != nil {
		return 0, err
	}
	return f.writeAt(name, p, r, -1)
}

// LocalDelete is Delete, and also deletes a file the sync leaves out (to the trash, like any other).
func (f *Folder) LocalDelete(name string) error {
	p, err := f.resolveAny(name)
	if err != nil {
		return err
	}
	return f.deleteAt(name, p)
}

// RenameIgnored renames a file the sync leaves out, which may give it a name that is synced: the last step of a save
// through a temporary file.  A file that is there is replaced in one step and kept in the trash, so the other nodes see
// it change, not go and come back.  A folder is neither moved nor replaced.
func (f *Folder) RenameIgnored(from, to string) error {
	a, err := f.resolveAny(from)
	if err != nil {
		return err
	}
	b, err := f.resolveAny(to)
	if err != nil {
		return err
	}
	if err := f.reserved(to); err != nil {
		return err
	}
	st, err := os.Lstat(a)
	if os.IsNotExist(err) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() {
		return ErrBadName
	}
	if old, err := os.Lstat(b); err == nil {
		if old.IsDir() {
			return ErrIsDir
		}
		if old.Mode().IsRegular() {
			if err := f.toTrashCopy(b, to); err != nil {
				return err
			}
			if err := os.Chmod(a, old.Mode().Perm()); err != nil {
				return err
			}
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.Rename(a, b); err != nil {
		return err
	}
	syncDir(filepath.Dir(b))
	if f.Quota() > 0 {
		f.qmu.Lock()
		f.pendLocked(to, st.Size())
		f.qmu.Unlock()
	}
	return nil // the next scan records what is at the new name
}
