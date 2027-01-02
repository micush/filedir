package main

import (
	"os"
	"path/filepath"
	"testing"

	"filedir/internal/core"
	"filedir/internal/files"
)

// Private folders leave out what their patterns say: the default for all, a folder's own where set.  A change applies to a
// folder that is open, and nothing already there is taken for deleted.
func TestPrivateIgnore(t *testing.T) {
	newSiteEnv(t, true)
	old := files.FdSvc.CfgFn
	var ignore map[string][]string
	files.FdSvc.CfgFn = func() core.FilesConfig {
		cfg := old()
		cfg.PrivateIgnore = ignore
		return cfg
	}
	// set before the files are there: the folder's watcher lists what it sees at once
	ignore = map[string][]string{"": {"*.iso"}}
	f, err := files.FdSvc.PrivateFolder("local-pat")
	if err != nil {
		t.Fatal(err)
	}
	dir := f.Cfg.Path
	for _, name := range []string{"a.txt", "b.iso", "c.tmp"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want map[string]bool) {
		t.Helper()
		files.FdSvc.Reconcile()
		f, err := files.FdSvc.PrivateFolder("local-pat")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.F.Scan(); err != nil {
			t.Fatal(err)
		}
		for name, listed := range want {
			e, ok := f.F.Entry(name)
			if ok != listed || ok && e.Deleted {
				t.Fatalf("%s: listed %v %+v", name, ok, e)
			}
		}
	}
	check(map[string]bool{"a.txt": true, "b.iso": false, "c.tmp": true})
	// one's own takes the default's place
	ignore = map[string][]string{"": {"*.iso"}, "local-pat": {"*.tmp"}}
	check(map[string]bool{"a.txt": true, "b.iso": true, "c.tmp": true}) // c.tmp was there before: kept
	ignore = nil
	check(map[string]bool{"a.txt": true, "b.iso": true, "c.tmp": true})
}
