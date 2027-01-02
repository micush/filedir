package files

// A synced folder whose path is changed is moved there, on each node by itself.  The note in its index's directory says
// where it is; while that and the settings differ the folder is closed, moved, and the note rewritten.  Nothing that was
// there before is deleted or merged into.

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"filedir/filesync"
	"filedir/internal/core"
)

// copyingNote marks a directory that a folder is being copied into: what is there is our own, unfinished.
const copyingNote = ".filedir-copying"

type folderMove struct {
	to   string
	busy bool
	err  string
	at   time.Time
}

// movingFolder says whether a folder has to be moved before it can be opened, and starts that.  The stand-in it returns is what is shown
// until then.  old is the folder as it was open a moment ago, or nil.
func (s *FdService) movingFolder(fc core.FolderCfg, old *FdFolder) (*FdFolder, bool) {
	name, to := FdDBName(fc.ID), filepath.Clean(fc.Path)
	dir := filepath.Join(s.indexBase(), name)
	s.mmu.Lock()
	defer s.mmu.Unlock()
	m := s.moves[name]
	stand := func(note string) (*FdFolder, bool) {
		return &FdFolder{Cfg: fc, pct: s.config().DiskPct(), svc: s, moving: true, scanErr: note}, true
	}
	if m != nil && m.busy {
		closeForMove(old)
		return stand("Moving the folder")
	}
	b, err := os.ReadFile(filepath.Join(dir, fdRootNote))
	from := string(b)
	if err != nil || from == "" || from == to {
		delete(s.moves, name)
		return nil, false
	}
	// this is asked every few seconds: a move that failed is tried again only now and then, or for another place
	if m != nil && m.to == to && time.Since(m.at) < 10*time.Minute {
		closeForMove(old)
		return stand("Not moved: " + m.err)
	}
	m = &folderMove{to: to, busy: true}
	if s.moves == nil {
		s.moves = map[string]*folderMove{}
	}
	s.moves[name] = m
	go func() {
		closeForMove(old) // a scan that is under way is waited for
		keep, err := moveFolder(from, to)
		if err == nil && !keep {
			// what is at the new path is not this folder: it starts a list of its own, so nothing is taken for deleted
			os.RemoveAll(dir + "~old")
			if err = os.Rename(dir, dir+"~old"); err == nil {
				os.Remove(filepath.Join(dir+"~old", fdRootNote))
			}
		}
		if err == nil && keep {
			err = os.WriteFile(filepath.Join(dir, fdRootNote), []byte(to), 0o600)
		}
		s.mmu.Lock()
		m.busy, m.at = false, time.Now()
		if err != nil {
			m.err = err.Error()
			core.Warnf("files: %s: not moved from %s to %s: %v", fc.ID, from, to, err)
		} else {
			delete(s.moves, name)
		}
		s.mmu.Unlock()
		s.Mu.Lock()
		if f := s.Folders[fc.ID]; f != nil && f.moving {
			delete(s.Folders, fc.ID) // opened, or tried again, at the next round
		}
		s.Mu.Unlock()
	}()
	return stand("Moving the folder")
}

func closeForMove(f *FdFolder) {
	if f == nil || f.F == nil {
		return
	}
	if f.Watch != nil {
		f.Watch.Close()
	}
	f.F.Retire()
}

// isEmptyDir: nothing in it but what a new disk comes with.
func isEmptyDir(dir string) bool {
	es, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return true
	}
	if err != nil {
		return false
	}
	for _, e := range es {
		if e.Name() != "lost+found" {
			return false
		}
	}
	return true
}

func hasMarker(dir string) bool {
	st, err := os.Lstat(filepath.Join(dir, filesync.MetaDir))
	return err == nil && st.IsDir()
}

// moveFolder moves a folder from one path to another.  keep says that the folder at the new path is the one the index is of; when it is
// not, nothing was moved and there is nothing to compare it with.
func moveFolder(from, to string) (keep bool, err error) {
	if _, err := os.Lstat(from); errors.Is(err, fs.ErrNotExist) {
		return hasMarker(to), nil // moved by hand already, or gone
	} else if err != nil {
		return false, err
	}
	if within(to, from) || within(from, to) {
		return false, errors.New("the old and the new path are inside one another")
	}
	note := filepath.Join(to, copyingNote)
	if _, err := os.Lstat(note); err == nil { // a copy that was cut off: done again
		es, err := os.ReadDir(to)
		if err != nil {
			return false, err
		}
		for _, e := range es {
			if e.Name() != "lost+found" && e.Name() != copyingNote {
				if err := os.RemoveAll(filepath.Join(to, e.Name())); err != nil {
					return false, err
				}
			}
		}
	} else if !isEmptyDir(to) {
		if hasMarker(to) && isEmptyDir(from) {
			return true, nil // moved by hand, the old directory left behind
		}
		return false, fmt.Errorf("%s is not empty", to)
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return false, err
	}
	// an empty directory gives way; one that cannot (a mounted disk) is copied into
	if err := os.Remove(to); err == nil || errors.Is(err, fs.ErrNotExist) {
		if renameDir(from, to) == nil {
			return true, nil
		}
	}
	st, err := os.Stat(from)
	if err != nil {
		return false, err
	}
	if err := os.MkdirAll(to, st.Mode().Perm()|0o700); err != nil {
		return false, err
	}
	if err := os.WriteFile(note, nil, 0o600); err != nil {
		return false, err
	}
	if err := copyTree(from, to); err != nil {
		return false, fmt.Errorf("copying: %w", err) // the note stays: the next try starts over
	}
	if err := os.Remove(note); err != nil {
		return false, err
	}
	name := from + "~moved"
	for i := 2; ; i++ {
		if _, err := os.Lstat(name); err != nil {
			break
		}
		name = fmt.Sprintf("%s~moved-%d", from, i)
	}
	if err := os.Rename(from, name); err != nil {
		core.Warnf("files: %s was copied to %s and could not be set aside: %v", from, to, err)
	}
	return true, nil
}
