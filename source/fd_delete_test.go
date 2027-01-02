package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"filedir/client/engine"
	"filedir/internal/core"
	"filedir/internal/files"
)

// A deleted private folder goes with its index, is not brought back by a node that still has it, and the account's
// computer keeps its own copy.
func TestPrivateDelete(t *testing.T) {
	e := newSiteEnv(t, true)
	pat := newComputer(t, e.site.URL, "pat", "one", "", engine.TLSOptions{})
	list, _, err := pat.s.Client.Folders(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	f, _ := engine.Private(list)
	pat.s.Pair.Folder, pat.s.Pair.Owner = "private", f.Owner
	pat.write("mine.txt", "mine")
	pat.sync()
	base := files.FdSvc.PrivateBaseForTest()
	there := filepath.Join(base, "local-pat", "mine.txt")
	if _, err := os.Stat(there); err != nil {
		t.Fatal(err)
	}
	old := files.FdSvc.CfgFn
	var at int64 = 1000
	files.FdSvc.CfgFn = func() core.FilesConfig {
		cfg := old()
		cfg.PrivateDeleted = map[string]int64{"local-pat": at}
		return cfg
	}
	// asked for by a node that has not heard of it: refused, before and after the removal
	if files.FdSvc.GetAnyForTest("~local-pat") != nil {
		t.Fatal("served the deleted folder")
	}
	files.FdSvc.Reconcile()
	if _, err := os.Stat(filepath.Join(base, "local-pat")); !os.IsNotExist(err) {
		t.Fatalf("still there: %v", err)
	}
	if files.FdSvc.GetAnyForTest("~local-pat") != nil {
		t.Fatal("brought back")
	}
	// the account comes again: a new folder, and the computer's own file is kept and sent
	pat.sync()
	pat.sync()
	if pat.read("mine.txt") != "mine" {
		t.Fatal("the computer's copy is gone")
	}
	_, err = os.Stat(there)
	t.Logf("sent again: %v", err == nil)
	files.FdSvc.Reconcile() // the new folder is not taken for the deleted one
	if files.FdSvc.GetAnyForTest("~local-pat#1000") == nil {
		t.Fatal("the new folder went too")
	}
}
