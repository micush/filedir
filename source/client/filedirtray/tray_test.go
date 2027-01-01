//go:build linux

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filedir/client/engine"
)

func TestLeafName(t *testing.T) {
	for _, c := range [][3]string{{"/", "", "filedir"}, {"docs", "", "docs"}, {"/", "a/b", "b"}, {"docs", "..", "filedir"}} {
		if got := leafName(c[0], c[1]); got != c[2] {
			t.Errorf("%q %q: %q, want %q", c[0], c[1], got, c[2])
		}
	}
}

func TestUnfit(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cfg, err := engine.LoadConfig(filepath.Join(home, ".config", "filedir-sync"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.Pairs = []engine.Pair{{Folder: "docs", Local: filepath.Join(home, "docs")}}
	os.MkdirAll(filepath.Join(home, "docs"), 0o700)
	os.Symlink(filepath.Join(home, "docs"), filepath.Join(home, "link"))
	a := &app{cfg: cfg, pairs: cfg.Pairs, dir: filepath.Join(home, ".config", "filedir-sync")}
	for _, d := range []string{home, "/", filepath.Dir(home), filepath.Join(home, ".config"), filepath.Join(home, "docs", "in"), filepath.Join(home, "link"), "relative"} {
		if a.unfit(d) == "" {
			t.Errorf("%s was accepted", d)
		}
	}
	if why := a.unfit(filepath.Join(home, "other")); why != "" {
		t.Error(why)
	}
}

func TestDesktopEntries(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("PATH", "") // no menu caches to rebuild
	if err := install(); err != nil {
		t.Fatal(err)
	}
	if !installed() || !autostarts() {
		t.Fatal("not installed")
	}
	b, _ := os.ReadFile(autostartEntry())
	if !strings.Contains(string(b), `Exec="`+binPath()+`" --background`) {
		t.Fatal(string(b))
	}
	if got := execArg(`a $b "c" 50%`); got != `"a \\$b \\"c\\" 50%%"` {
		t.Fatal(got)
	}
	if err := setAutostart(false); err != nil || autostarts() {
		t.Fatal(err)
	}
	if err := uninstall(); err != nil || installed() {
		t.Fatal(err)
	}
}

func TestIcon(t *testing.T) {
	for _, state := range []string{"ok", "paused", "attention"} {
		p := icon(22, state)
		px := p[2].([]byte)
		if len(px) != 22*22*4 || px[0] != 0 || px[(11*22+11)*4] != 255 {
			t.Fatal(state)
		}
	}
}

// Browsing opens beside the folder in the field, and a chosen folder goes into the field.
func TestBrowseAndChoose(t *testing.T) {
	home := t.TempDir()
	os.Mkdir(filepath.Join(home, "sync"), 0o755)
	for _, dir := range []string{"sync", "not-made-yet", "no/such/place", ""} {
		if got := browseStart(filepath.Join(home, dir), home); got != home {
			t.Errorf("%q opens at %q", dir, got)
		}
	}
	f := &addForm{browsing: true}
	// a click selects, a second one soon after goes in, a late one does not
	now := time.Now()
	f.browse(home)
	if f.click("sync", now) || f.click("sync", now.Add(time.Second)) || f.sel != "sync" || f.at != home {
		t.Errorf("selected: %+v", f)
	}
	if !f.click("sync", now.Add(1200*time.Millisecond)) || f.at != filepath.Join(home, "sync") || f.sel != "" {
		t.Errorf("opened: %+v", f)
	}
	// ".." opens like any folder, and leads up
	if f.click("..", now) || !f.click("..", now.Add(time.Millisecond)) || f.at != home {
		t.Errorf("up: %+v", f)
	}
	f.choose(filepath.Join(home, "sync"))
	if f.browsing || !f.typed || f.path != filepath.Join(home, "sync") {
		t.Errorf("chosen: %+v", f)
	}
}
