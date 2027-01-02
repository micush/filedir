package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"filedir/internal/core"
	"filedir/internal/files"
)

// A folder given a new path is moved there, and nothing is ever taken for deleted.
func TestFolderPathChangeMoves(t *testing.T) {
	newSiteEnv(t, true)
	base := t.TempDir()
	path := filepath.Join(base, "one")
	files.FdSvc.CfgFn = func() core.FilesConfig {
		return core.FilesConfig{Folders: []core.FolderCfg{{ID: "mv", Path: path}}}
	}
	os.MkdirAll(path, 0o755)
	os.WriteFile(filepath.Join(path, "f.txt"), []byte("x"), 0o644)
	open := func() *files.FdFolder {
		for i := 0; i < 200; i++ {
			files.FdSvc.Reconcile()
			if f := files.FdSvc.Get("mv"); f != nil && f.F != nil {
				return f
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("not opened at %s", path)
		return nil
	}
	open()
	files.FdSvc.ScanAll()
	was, _ := open().F.Entry("f.txt")
	same := func(dir string) {
		t.Helper()
		f := open()
		files.FdSvc.ScanAll()
		now, ok := f.F.Entry("f.txt")
		if b, err := os.ReadFile(filepath.Join(dir, "f.txt")); err != nil || string(b) != "x" {
			t.Fatalf("%s: %q %v", dir, b, err)
		}
		if !ok || now.Deleted || now.Version.Compare(was.Version) != 0 {
			t.Fatalf("%s: %v %+v", dir, ok, now)
		}
	}
	// to a path that is not there yet
	one := path
	path = filepath.Join(base, "deeper", "two")
	same(path)
	if _, err := os.Lstat(one); !os.IsNotExist(err) {
		t.Fatalf("the old folder is still there: %v", err)
	}
	// onto an empty directory
	path = filepath.Join(base, "three")
	os.MkdirAll(path, 0o755)
	same(path)
	// moved by hand first
	next := filepath.Join(base, "four")
	files.FdSvc.Get("mv").F.Retire()
	os.Rename(path, next)
	path = next
	same(path)
	// onto a directory with something in it: nothing happens
	full := filepath.Join(base, "full")
	os.MkdirAll(full, 0o755)
	os.WriteFile(filepath.Join(full, "other"), []byte("o"), 0o644)
	path = full
	for i := 0; i < 20; i++ {
		files.FdSvc.Reconcile()
		time.Sleep(20 * time.Millisecond)
	}
	if f := files.FdSvc.Get("mv"); f == nil || f.F != nil {
		t.Fatalf("opened onto other files")
	}
	if _, err := os.Stat(filepath.Join(next, "f.txt")); err != nil {
		t.Fatal(err)
	}
	// and put right again
	path = next
	same(path)
}
