package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"filedir/internal/core"
	"filedir/internal/files"
)

// What desktops leave behind is not listed, searched or counted, also when the folder knew it before it was left out.
func TestFilesPageHidesJunk(t *testing.T) {
	e := newSiteEnv(t, true)
	f := files.FdSvc.Get("docs")
	for _, n := range []string{".DS_Store", "._.DS_Store", "sub/Thumbs.db", ".Trashes/x", "kept.txt"} {
		os.MkdirAll(filepath.Dir(filepath.Join(e.root, n)), 0o755)
		os.WriteFile(filepath.Join(e.root, n), []byte("x"), 0o644)
	}
	files.FdSvc.ScanAll()
	for _, n := range []string{".DS_Store", "._.DS_Store", "sub/Thumbs.db", ".Trashes"} {
		if _, ok := f.F.Entry(n); ok {
			t.Error("indexed:", n)
		}
	}
	names := func(path string) string {
		list, _, _ := files.FdSvc.List("docs", path, 100)
		out := []string{}
		for _, v := range list {
			out = append(out, v.Name)
		}
		return strings.Join(out, " ")
	}
	if got := names(""); got != "sub a.txt kept.txt" {
		t.Error(got)
	}
	if hits, n := files.FdSvc.Search("ds_store", 10); n != 0 {
		t.Error(hits)
	}
	// a file the index already has when it comes to be left out (by a new pattern, or a new version of filedir)
	files.FdSvc.CfgFn = func() core.FilesConfig {
		return core.FilesConfig{Folders: []core.FolderCfg{{ID: "docs", Path: e.root, Ignore: []string{"kept.txt"}}}}
	}
	files.FdSvc.Reconcile()
	files.FdSvc.ScanAll()
	f = files.FdSvc.Get("docs")
	if _, ok := f.F.Entry("kept.txt"); !ok {
		t.Fatal("kept.txt is no longer in the index")
	}
	if got := names(""); got != "sub a.txt" {
		t.Error(got)
	}
	if hits, n := files.FdSvc.Search("kept", 10); n != 0 {
		t.Error(hits)
	}
}
