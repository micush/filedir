//go:build linux

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"filedir/client/engine"
)

func TestServerAddress(t *testing.T) {
	for in, want := range map[string]string{"files.lan": "https://files.lan", " https://files.lan:8443/ ": "https://files.lan:8443", "http://files.lan": "", "https://": "", "": ""} {
		got, err := serverAddress(in)
		if got != want || (err == nil) != (want != "") {
			t.Errorf("%q: %q, %v", in, got, err)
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
	a := &app{cfg: cfg, dir: filepath.Join(home, ".config", "filedir-sync")}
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

func TestFold(t *testing.T) {
	if got := fold("one two three\n\nfour", 7); got != "one two\nthree\n\nfour" {
		t.Fatalf("%q", got)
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
