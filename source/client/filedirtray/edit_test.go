//go:build linux

package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"filedir/client/engine"
)

func TestChangeFolder(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".config", "filedir-sync")
	cfg, err := engine.LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Server, cfg.Token = srv.URL, "t"
	a := &app{ctx: context.Background(), cfg: cfg, dir: dir, told: map[string]bool{}}
	one, two := filepath.Join(home, "one"), filepath.Join(home, "deep", "two")
	if err := a.addFolder("docs", "", one, ""); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(one, "f"), []byte("x"), 0o644)
	old := a.pairs[0]
	os.WriteFile(cfg.StateFile(old), []byte("record"), 0o600)
	change := func(id, sub, to, ex string) engine.Pair {
		t.Helper()
		if err := a.changeFolder(a.pairs[0], id, sub, to, ex); err != nil {
			t.Fatal(err)
		}
		if len(cfg.Pairs) != 1 || cfg.Pairs[0] != a.pairs[0] {
			t.Fatalf("%+v %+v", cfg.Pairs, a.pairs)
		}
		return a.pairs[0]
	}
	has := func(p, want string) {
		t.Helper()
		if b, err := os.ReadFile(p); string(b) != want {
			t.Fatalf("%s: %q %v", p, b, err)
		}
	}
	// what is left out: the record stays
	p := change("docs", "", one, "*.iso")
	has(cfg.StateFile(p), "record")
	// another directory: moved, with its record
	p = change("docs", "", two, "*.iso")
	has(filepath.Join(two, "f"), "x")
	has(cfg.StateFile(p), "record")
	if _, err := os.Lstat(one); !os.IsNotExist(err) {
		t.Fatalf("old directory: %v", err)
	}
	// not into itself
	if err := a.changeFolder(p, "docs", "", filepath.Join(two, "in"), ""); err == nil {
		t.Fatal("moved into itself")
	}
	// onto a directory with files: nothing moves, both keep what they have
	full := filepath.Join(home, "full")
	os.MkdirAll(full, 0o755)
	os.WriteFile(filepath.Join(full, "g"), []byte("y"), 0o644)
	p = change("docs", "", full, "")
	has(filepath.Join(two, "f"), "x")
	has(filepath.Join(full, "g"), "y")
	has(cfg.StateFile(p), "")
	// another folder of the server: the directory stays, the record starts anew
	os.WriteFile(cfg.StateFile(p), []byte("record"), 0o600)
	q := change("media", "iso", full, "")
	has(cfg.StateFile(p), "")
	has(cfg.StateFile(q), "")
	has(filepath.Join(full, "g"), "y")
}
