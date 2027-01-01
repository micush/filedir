package files

// Where the private folders are, and moving them when that is changed.  A node keeps a note of where its folders are
// (private-base in its state directory).  While the note and the settings differ, the folders are closed, moved, and
// the note rewritten; nothing is ever deleted to do it.

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"filedir/internal/core"
)

var renameDir = os.Rename // a test stands another disk in

func (s *FdService) stateFiles() string {
	if s.stateDir != "" {
		return s.stateDir
	}
	return "/var/lib/filedir"
}

// defaultPrivateBase is beside the root folder, so on its disk and outside everything that walks it.
func (s *FdService) defaultPrivateBase() string {
	for _, fc := range s.config().Folders {
		if fc.ID == core.FdRootID {
			return filepath.Clean(fc.Path) + ".private"
		}
	}
	return filepath.Join(s.stateFiles(), "private")
}

// wantedPrivateBase is where the settings say.
func (s *FdService) wantedPrivateBase() string {
	if d := s.config().PrivateDir; d != "" {
		return filepath.Clean(d)
	}
	return s.defaultPrivateBase()
}

// privateBase is where the private folders are on this node now.
func (s *FdService) privateBase() string {
	s.pmu.Lock()
	defer s.pmu.Unlock()
	if s.pbase == "" {
		b, _ := os.ReadFile(filepath.Join(s.stateFiles(), "private-base"))
		if s.pbase = strings.TrimSpace(string(b)); s.pbase == "" {
			s.pbase = s.defaultPrivateBase()
			s.notePrivateBase(s.pbase)
		}
	}
	return s.pbase
}

// notePrivateBase writes the note; s.pmu is held.
func (s *FdService) notePrivateBase(dir string) {
	p := filepath.Join(s.stateFiles(), "private-base")
	os.MkdirAll(s.stateFiles(), 0o700)
	err := os.WriteFile(p+".tmp", []byte(dir+"\n"), 0o600)
	if err == nil {
		err = os.Rename(p+".tmp", p)
	}
	if err != nil {
		core.Warnf("files: where the private folders are could not be noted: %v", err)
	}
}

// PrivateDirs is where the private folders are, where they are by default, and what is wrong with them, if anything.
func (s *FdService) PrivateDirs() (now, def, note string) {
	now, def = s.privateBase(), s.defaultPrivateBase()
	s.pmu.Lock()
	defer s.pmu.Unlock()
	if s.pmoving {
		note = "Moving the folders"
	} else if s.pfailed != "" {
		note = "Not moved: " + s.pfailed
	}
	return now, def, note
}

// movePrivateIfAsked starts moving the folders when the settings name another place than where they are.
func (s *FdService) movePrivateIfAsked() {
	from, to := s.privateBase(), s.wantedPrivateBase()
	s.pmu.Lock()
	defer s.pmu.Unlock()
	if s.pmoving {
		return
	}
	if from == to {
		s.pfailed = ""
		return
	}
	// this is asked every few seconds: a move that failed is tried again only now and then, or for another place
	if s.pfailed != "" && s.pfailedTo == to && time.Since(s.pfailedAt) < 10*time.Minute {
		return
	}
	s.pfailed, s.pmoving = "", true
	go func() {
		// no folder is open while its files move; a scan that is under way is waited for
		s.Mu.Lock()
		open := s.private
		s.private = nil
		s.Mu.Unlock()
		for _, f := range open {
			if f.Watch != nil {
				f.Watch.Close()
			}
			if f.F != nil {
				f.F.Retire()
			}
		}
		err := movePrivateDirs(from, to)
		s.pmu.Lock()
		s.pmoving = false
		if err == nil {
			s.pbase = to
			s.notePrivateBase(to)
		} else {
			s.pfailed, s.pfailedTo, s.pfailedAt = err.Error(), to, time.Now()
		}
		s.pmu.Unlock()
		if err != nil {
			core.Warnf("files: private folders stay in %s: %v", from, err)
		}
		s.openPrivate()
	}()
}

// within says whether p is dir or inside it.
func within(p, dir string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// movePrivateDirs moves every private folder from one directory to another, all of them or none.  A folder that cannot
// be renamed there (another disk) is copied, and what was copied is left behind under a name ending in "~moved".
func movePrivateDirs(from, to string) (err error) {
	if within(to, from) || within(from, to) {
		return errors.New("the old and the new folder are inside one another")
	}
	es, err := os.ReadDir(from)
	if errors.Is(err, fs.ErrNotExist) {
		return os.MkdirAll(to, 0o700)
	} else if err != nil {
		return err
	}
	if err := os.MkdirAll(to, 0o700); err != nil {
		return err
	}
	var keys, renamed, copied []string
	for _, e := range es {
		if _, _, ok := PrivateAccount(e.Name()); ok && e.IsDir() {
			if _, err := os.Lstat(filepath.Join(to, e.Name())); err == nil {
				return fmt.Errorf("%s is already there in %s", e.Name(), to)
			}
			keys = append(keys, e.Name())
		}
	}
	part := func(key string) string { return filepath.Join(to, ".moving~"+key) }
	defer func() {
		if err == nil {
			return
		}
		for _, k := range renamed {
			if e := renameDir(filepath.Join(to, k), filepath.Join(from, k)); e != nil {
				core.Warnf("files: private folder %s is left in %s: %v", k, to, e)
			}
		}
		for _, k := range copied {
			os.RemoveAll(part(k)) // our own unfinished copy
		}
	}()
	for _, k := range keys {
		if renameDir(filepath.Join(from, k), filepath.Join(to, k)) == nil {
			renamed = append(renamed, k)
			continue
		}
		os.RemoveAll(part(k))
		copied = append(copied, k)
		if err := copyTree(filepath.Join(from, k), part(k)); err != nil {
			return fmt.Errorf("copying %s: %w", k, err)
		}
	}
	for _, k := range copied {
		if err := os.Rename(part(k), filepath.Join(to, k)); err != nil {
			return err
		}
		old := filepath.Join(from, k)
		name := old + "~moved"
		for i := 2; ; i++ {
			if _, err := os.Lstat(name); err != nil {
				break
			}
			name = fmt.Sprintf("%s~moved-%d", old, i)
		}
		if err := os.Rename(old, name); err != nil {
			core.Warnf("files: %s was copied to %s and could not be set aside: %v", old, to, err)
		}
	}
	return nil
}

// copyTree copies a directory with the modes and times of what is in it.
func copyTree(from, to string) error {
	type stamp struct {
		path string
		info fs.FileInfo
	}
	var dirs []stamp
	err := filepath.WalkDir(from, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(from, p)
		if err != nil {
			return err
		}
		q := filepath.Join(to, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			dirs = append(dirs, stamp{q, info})
			return os.MkdirAll(q, 0o700)
		case info.Mode()&fs.ModeSymlink != 0:
			link, err := os.Readlink(p)
			if err != nil {
				return err
			}
			return os.Symlink(link, q)
		case !info.Mode().IsRegular():
			return nil
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(q, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return err
		}
		_, err = io.Copy(out, in)
		if err == nil {
			err = out.Sync()
		}
		if e := out.Close(); err == nil {
			err = e
		}
		if err != nil {
			return err
		}
		if err := os.Chmod(q, info.Mode().Perm()); err != nil {
			return err
		}
		return os.Chtimes(q, info.ModTime(), info.ModTime())
	})
	if err != nil {
		return err
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		os.Chmod(dirs[i].path, dirs[i].info.Mode().Perm())
		os.Chtimes(dirs[i].path, dirs[i].info.ModTime(), dirs[i].info.ModTime())
	}
	return nil
}
