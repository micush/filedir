package engine

// Moving a synced directory on this computer, with the record of what was agreed, so that nothing is transferred again.

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

var renameTree = os.Rename // a test stands another disk in

// Synced says whether dir holds the marker of a synced directory: an empty mount point does not.
func Synced(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, metaDir, markerFile))
	return err == nil
}

// MoveDir moves a directory to a path that is missing or empty.  Where it cannot be renamed (another disk) it is copied, and
// kept says that the original is still there.
func MoveDir(from, to string) (kept bool, err error) {
	if es, err := os.ReadDir(to); err == nil && len(es) > 0 {
		return false, errors.New(to + " is not empty")
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return false, err
	}
	there := os.Remove(to) != nil // an empty directory gives way; a mounted disk does not
	if _, err := os.Lstat(to); errors.Is(err, fs.ErrNotExist) {
		there = false
		if renameTree(from, to) == nil {
			return false, nil
		}
	}
	src, err := filepath.EvalSymlinks(from) // a linked directory: what is in it is copied
	if err == nil {
		err = copyDir(src, to)
	}
	if err != nil { // only what was just copied is in it
		es, _ := os.ReadDir(to)
		for _, e := range es {
			os.RemoveAll(filepath.Join(to, e.Name()))
		}
		if !there {
			os.Remove(to)
		}
		return false, err
	}
	return true, nil
}

// copyDir copies a directory with the modes and times of what is in it: the times are how a file is known to be unchanged.
func copyDir(from, to string) error {
	type dir struct {
		path string
		info fs.FileInfo
	}
	var dirs []dir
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
			dirs = append(dirs, dir{q, info})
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
		if err := os.Chtimes(q, info.ModTime(), info.ModTime()); err != nil {
			return err
		}
		return os.Chmod(q, info.Mode().Perm())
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

// MoveState gives the record of a pair the name it has after a change of directory.
func MoveState(from, to string) error {
	ForgetState(to)
	for _, f := range [][2]string{{from, to}, {journalPath(from), journalPath(to)}} {
		if err := os.Rename(f[0], f[1]); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}
