package main

import (
	"os"
	"path/filepath"
	"testing"

	"filedir/internal/core"
	"filedir/internal/files"
)

// A folder given a new name keeps its index: what is in it is there at once, and nothing gets a new version.
func TestFolderRenameKeepsIndex(t *testing.T) {
	newSiteEnv(t, true)
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "f.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	var folders []core.FolderCfg
	files.FdSvc.CfgFn = func() core.FilesConfig { return core.FilesConfig{Folders: folders} }
	set := func(name string) {
		folders = nil
		if name != "" {
			folders = []core.FolderCfg{{ID: name, Path: root}}
		}
		files.FdSvc.Reconcile()
	}
	set("ren")
	files.FdSvc.ScanAll()
	was, ok := files.FdSvc.Get("ren").F.Entry("f.txt")
	if !ok {
		t.Fatal("not scanned")
	}
	for _, name := range []string{"papers", core.FdRootID, "ren"} {
		set(name)
		now, ok := files.FdSvc.Get(name).F.Entry("f.txt") // no scan asked for
		if !ok || now.Seq != was.Seq || now.Version.Compare(was.Version) != 0 {
			t.Fatalf("%s: %v %+v, was %+v", name, ok, now, was)
		}
	}
	// removed, and added later under another name: a new folder
	set("")
	os.Remove(filepath.Join(root, "f.txt"))
	set("later")
	files.FdSvc.ScanAll()
	if e, ok := files.FdSvc.Get("later").F.Entry("f.txt"); ok {
		t.Fatalf("the old index came back: %+v", e)
	}
}
