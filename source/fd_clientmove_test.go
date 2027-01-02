package main

import (
	"path/filepath"
	"testing"

	"filedir/client/engine"
)

// A synced directory moved on the computer, with its record: nothing is sent, fetched or deleted again.
func TestSyncAfterMove(t *testing.T) {
	e := newSiteEnv(t, true)
	pat := newComputer(t, e.site.URL, "pat", "one", "", engine.TLSOptions{})
	pat.write("a.txt", "a")
	pat.write("d/b.txt", "b")
	pat.sync()
	pat.sync()
	to := filepath.Join(t.TempDir(), "moved")
	if _, err := engine.MoveDir(pat.s.Pair.Local, to); err != nil {
		t.Fatal(err)
	}
	pat.s.Pair.Local = to
	state := pat.s.StateFile + "-new"
	if err := engine.MoveState(pat.s.StateFile, state); err != nil {
		t.Fatal(err)
	}
	pat.s.StateFile = state
	r := pat.sync()
	if r.Up != 0 || r.Down != 0 || r.DeletedHere != 0 || r.DeletedThere != 0 {
		t.Fatalf("%+v", r)
	}
	pat.write("c.txt", "c")
	if r := pat.sync(); r.Up != 1 || r.DeletedThere != 0 {
		t.Fatalf("%+v", r)
	}
}
