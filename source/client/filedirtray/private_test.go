//go:build linux

package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"filedir/client/engine"
)

// The private folder is added by itself, only where nothing is, only for its owner, and stays away once removed.
func TestPrivateFolderSetUp(t *testing.T) {
	var owner atomic.Value
	owner.Store("local-pat")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		list := `{"id":"docs"}`
		if o := owner.Load().(string); o != "" {
			list += `,{"id":"private","private":true,"owner":"` + o + `","used":1,"limit":10737418240}`
		}
		w.Write([]byte(`{"ok":true,"data":{"folders":[` + list + `]}}`))
	}))
	defer srv.Close()
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".config", "filedir-sync")
	cfg, err := engine.LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Server, cfg.Token = srv.URL, "t"
	a := &app{ctx: context.Background(), cfg: cfg, dir: dir, told: map[string]bool{"private local-pat": true, "private local-alice": true}}
	look := func() { a.lookPrivate(a.ctx) }
	want := filepath.Join(home, "private")

	look()
	if len(cfg.Pairs) != 1 || cfg.Pairs[0] != (engine.Pair{Folder: "private", Local: want, Owner: "local-pat"}) || len(a.active()) != 1 {
		t.Fatalf("%+v", cfg.Pairs)
	}
	look()
	if len(cfg.Pairs) != 1 {
		t.Fatalf("added twice: %+v", cfg.Pairs)
	}
	// another person signs in: pat's is left alone, and theirs does not go into its place
	owner.Store("local-alice")
	look()
	if len(cfg.Pairs) != 1 || len(a.active()) != 0 || a.private.blocked != want {
		t.Fatalf("%+v %+v", cfg.Pairs, a.private)
	}
	if err := a.declinePrivate(); err != nil {
		t.Fatal(err)
	}
	look()
	if a.private.blocked != "" {
		t.Fatal("asked again")
	}
	// pat is back, and so is the folder; removed, it stays removed
	owner.Store("local-pat")
	look()
	if len(a.active()) != 1 {
		t.Fatalf("%+v", a.active())
	}
	if err := a.removeFolder(a.active()[0]); err != nil {
		t.Fatal(err)
	}
	look()
	if len(cfg.Pairs) != 0 {
		t.Fatalf("came back: %+v", cfg.Pairs)
	}
	// a directory with anything in it is not taken over
	owner.Store("local-carol")
	a.told["private local-carol"] = true
	os.WriteFile(filepath.Join(want, ".keep"), nil, 0o600)
	look()
	if len(cfg.Pairs) != 0 || a.private.blocked != want {
		t.Fatalf("%+v %+v", cfg.Pairs, a.private)
	}
	// none on the server (switched off, or read-only): nothing happens
	owner.Store("")
	look()
	if len(cfg.Pairs) != 0 || a.private.blocked != "" {
		t.Fatalf("%+v %+v", cfg.Pairs, a.private)
	}
	// one added by hand before it had an owner becomes the account's
	cfg.Pairs = []engine.Pair{{Folder: "private", Local: filepath.Join(home, "old")}}
	owner.Store("local-pat")
	look()
	if cfg.Pairs[0].Owner != "local-pat" {
		t.Fatalf("%+v", cfg.Pairs)
	}
}

func TestSpaceUsed(t *testing.T) {
	for _, c := range []struct {
		used, limit int64
		want        string
	}{{0, 10 << 30, "0 of 10 GB"}, {1, 10 << 30, "under 0.1 of 10 GB"}, {96 << 30 / 10, 10 << 30, "9.6 of 10 GB"}} {
		if got := spaceUsed(c.used, c.limit); got != c.want {
			t.Errorf("%q, want %q", got, c.want)
		}
	}
}
