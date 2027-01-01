package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"filedir/client/engine"
	"filedir/internal/files"
)

// A pass with nothing new does nothing; a change on either side is taken up at the next one.
func TestSyncQuietPass(t *testing.T) {
	e := newSiteEnv(t, true)
	pc := newComputer(t, e.site.URL, "pat", "pc", "", engine.TLSOptions{})
	pc.s.Quiet = &engine.Quiet{}
	ctx := context.Background()
	if pc.s.ServerMoved(ctx) {
		t.Fatal("news before any pass")
	}
	pc.sync()
	// what this computer sent comes back in the feed, so it takes a further pass or two to settle
	settle := func() {
		t.Helper()
		for i := 0; i < 5; i++ {
			files.FdSvc.ScanAll()
			before := *pc.s.Quiet
			pc.sync()
			if pc.s.Quiet.Same(before) {
				return
			}
		}
		t.Fatal("never quiet")
	}
	settle()
	if pc.s.ServerMoved(ctx) {
		t.Fatal("news when there is none")
	}

	// written on the server
	if err := os.WriteFile(filepath.Join(e.root, "new.txt"), []byte("from the server"), 0o644); err != nil {
		t.Fatal(err)
	}
	files.FdSvc.ScanAll()
	if !pc.s.ServerMoved(ctx) {
		t.Fatal("the server's new file was not seen")
	}
	if r := pc.sync(); r.Down != 1 {
		t.Fatalf("%+v", r)
	}
	settle()

	// written here
	pc.write("here.txt", "from this computer")
	if r := pc.sync(); r.Up != 1 {
		t.Fatalf("%+v", r)
	}
	settle()

	// deleted here
	if err := os.Remove(filepath.Join(pc.s.Pair.Local, "here.txt")); err != nil {
		t.Fatal(err)
	}
	if r := pc.sync(); r.DeletedThere != 1 {
		t.Fatalf("%+v", r)
	}
	settle()

	// the record is gone: everything is looked at again
	engine.ForgetState(pc.s.StateFile)
	before := *pc.s.Quiet
	if r := pc.sync(); r.Up+r.Down+r.DeletedHere+r.DeletedThere != 0 || pc.s.Quiet.Same(before) {
		t.Fatalf("%+v", r)
	}
}
