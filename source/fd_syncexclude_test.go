package main

import (
	"os"
	"path/filepath"
	"testing"

	"filedir/client/engine"
	"filedir/internal/files"
)

// What a computer leaves out is neither sent nor fetched, and nothing is deleted for it on either side.
func TestSyncExclude(t *testing.T) {
	e := newSiteEnv(t, true)
	pc := newComputer(t, e.site.URL, "pat", "pc", "", engine.TLSOptions{})
	onServer := func(name string) string { return filepath.Join(e.root, filepath.FromSlash(name)) }
	onPC := func(name string) string { return filepath.Join(pc.s.Pair.Local, filepath.FromSlash(name)) }
	put := func(p, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	has := func(p string) bool { _, err := os.Stat(p); return err == nil }
	run := func() engine.Result {
		t.Helper()
		var last engine.Result
		for i := 0; i < 3; i++ {
			files.FdSvc.ScanAll()
			r := pc.sync()
			last.Up += r.Up
			last.Down += r.Down
			last.DeletedHere += r.DeletedHere
			last.DeletedThere += r.DeletedThere
			last.Conflicts = append(last.Conflicts, r.Conflicts...)
		}
		files.FdSvc.ScanAll()
		return last
	}

	// left out from the start: not fetched, not sent
	put(onServer("big.ISO"), "image")
	put(onServer("work/doc.txt"), "doc")
	put(onServer("work/cache/c.bin"), "cache")
	put(onPC("mine.iso"), "my image")
	pc.s.Pair.Exclude = "*.iso, work/cache/"
	run()
	if has(onPC("big.ISO")) || has(onPC("work/cache")) || has(onServer("mine.iso")) || !has(onPC("work/doc.txt")) {
		t.Fatal("left out wrongly")
	}

	// let in, then left out again and deleted here: the server keeps it
	pc.s.Pair.Exclude = ""
	run()
	if !has(onPC("big.ISO")) || !has(onServer("mine.iso")) || !has(onPC("work/cache/c.bin")) {
		t.Fatal("not let in")
	}
	pc.s.Pair.Exclude = "*.iso, work/cache/"
	run()
	os.Remove(onPC("big.ISO"))
	os.RemoveAll(onPC("work/cache"))
	if r := run(); r.DeletedThere != 0 || !has(onServer("big.ISO")) || !has(onServer("work/cache/c.bin")) {
		t.Fatalf("deleted on the server: %+v", r)
	}
	// and comes back, not as a deletion, when let in
	pc.s.Pair.Exclude = ""
	if r := run(); r.DeletedThere != 0 || !has(onPC("big.ISO")) || !has(onPC("work/cache/c.bin")) {
		t.Fatalf("not fetched again: %+v", r)
	}

	// a folder deleted here that holds left-out files on the server stays there, and comes back empty of them
	pc.s.Pair.Exclude = "work/cache/"
	run()
	os.RemoveAll(onPC("work"))
	run()
	if !has(onServer("work/cache/c.bin")) || has(onServer("work/doc.txt")) || !has(onPC("work")) || has(onPC("work/cache")) {
		t.Fatalf("folder deleted here: server cache %v, server doc %v, here %v", has(onServer("work/cache/c.bin")), has(onServer("work/doc.txt")), has(onPC("work")))
	}

	// a folder deleted on the server that holds left-out files here keeps them
	put(onPC("proj/keep.log"), "log")
	put(onPC("proj/a.txt"), "a")
	pc.s.Pair.Exclude = "work/cache/, *.log"
	run()
	if has(onServer("proj/keep.log")) || !has(onServer("proj/a.txt")) {
		t.Fatal("proj not sent")
	}
	if err := os.RemoveAll(onServer("proj")); err != nil {
		t.Fatal(err)
	}
	run()
	if !has(onPC("proj/keep.log")) || has(onPC("proj/a.txt")) || has(onServer("proj")) {
		t.Fatalf("folder deleted on the server: log %v, a %v, server %v", has(onPC("proj/keep.log")), has(onPC("proj/a.txt")), has(onServer("proj")))
	}
}
