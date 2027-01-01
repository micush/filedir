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
		h, b, err := s.scan()
		if err != nil {
			t.Fatal(err)
		}
		for n := range h {
			here = append(here, n)
		}
		slices.Sort(here)
		return here, sortedKeys(b)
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
