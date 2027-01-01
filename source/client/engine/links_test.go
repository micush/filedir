//go:build unix

package engine

import (
	"os"
	"path/filepath"
	"testing"

	"filedir/client/slices"
)

func TestScanLinks(t *testing.T) {
	d := t.TempDir()
	root := filepath.Join(d, "root")
	for _, dir := range []string{"root/.filedir-sync", "root/sub", "other/deep"} {
		os.MkdirAll(filepath.Join(d, dir), 0o755)
	}
	for _, f := range []string{"root/a", "other/b", "other/deep/c", "file"} {
		os.WriteFile(filepath.Join(d, f), []byte(f), 0o644)
	}
	for name, to := range map[string]string{
		"root/dirlink": "other", "root/filelink": "file", "root/nowhere": "gone",
		"root/circle": "root", "root/above": ".", "root/twice": "other/deep", "other/back": "root",
		"rootlink": "root",
	} {
		if err := os.Symlink(filepath.Join(d, to), filepath.Join(d, name)); err != nil {
			t.Fatal(err)
		}
	}
	scan := func(local string, follow bool) (here, blind []string) {
		s := &Syncer{Pair: Pair{Local: local}, Follow: follow}
		w, err := s.newWalker()
		if err != nil {
			t.Fatal(err)
		}
		for f, ok := w.next(); ok; f, ok = w.next() {
			if f.why != "" {
				blind = append(blind, f.name)
			} else {
				here = append(here, f.name)
			}
		}
		slices.Sort(here)
		slices.Sort(blind)
		return here, blind
	}
	for _, local := range []string{root, filepath.Join(d, "rootlink")} {
		here, blind := scan(local, false)
		if !slices.Equal(here, []string{"a", "sub"}) || !slices.Equal(blind, []string{"above", "circle", "dirlink", "filelink", "nowhere", "twice"}) {
			t.Errorf("left alone: %v %v", here, blind)
		}
		here, blind = scan(local, true)
		if !slices.Equal(here, []string{"a", "dirlink", "dirlink/b", "dirlink/deep", "dirlink/deep/c", "filelink", "sub"}) ||
			!slices.Equal(blind, []string{"above", "circle", "dirlink/back", "nowhere", "twice"}) {
			t.Errorf("followed: %v %v", here, blind)
		}
	}
}

// The step by step following that Windows needs, tried here on symbolic links.
func TestResolveParts(t *testing.T) {
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Join(d, "real/sub"), 0o755)
	os.Symlink(filepath.Join(d, "real"), filepath.Join(d, "abs"))
	os.Symlink("abs", filepath.Join(d, "rel"))
	os.Symlink("loop", filepath.Join(d, "loop"))
	for _, p := range []string{"real/sub", "abs/sub", "rel/sub", "rel/sub/"} {
		got, err := resolveParts(filepath.Join(d, p))
		if err != nil || got != filepath.Join(d, "real/sub") {
			t.Errorf("%s: %q %v", p, got, err)
		}
	}
	for _, p := range []string{"loop", "gone/sub"} {
		if got, err := resolveParts(filepath.Join(d, p)); err == nil {
			t.Errorf("%s resolved to %q", p, got)
		}
	}
}

// A synced folder that cannot be walked is a failed pass, not an empty folder.
func TestScanNotAFolder(t *testing.T) {
	f := filepath.Join(t.TempDir(), "file")
	os.WriteFile(f, nil, 0o644)
	for _, p := range []string{f, f + "-gone"} {
		if _, err := (&Syncer{Pair: Pair{Local: p}}).newWalker(); err == nil {
			t.Errorf("%s was scanned", p)
		}
	}
}
