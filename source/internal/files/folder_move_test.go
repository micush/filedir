package files

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"filedir/filesync"
)

func TestMoveFolderOtherDisk(t *testing.T) {
	renameDir = func(string, string) error { return errors.New("cross-device link") }
	defer func() { renameDir = os.Rename }()
	base := t.TempDir()
	from, to := filepath.Join(base, "a"), filepath.Join(base, "b")
	os.MkdirAll(filepath.Join(from, filesync.MetaDir), 0o700)
	os.WriteFile(filepath.Join(from, "f"), []byte("x"), 0o644)
	// what a cut-off copy left is done again
	os.MkdirAll(to, 0o755)
	os.WriteFile(filepath.Join(to, copyingNote), nil, 0o600)
	os.WriteFile(filepath.Join(to, "f"), []byte("half"), 0o644)
	keep, err := moveFolder(from, to)
	if err != nil || !keep {
		t.Fatal(keep, err)
	}
	for _, p := range []string{filepath.Join(to, "f"), filepath.Join(from+"~moved", "f")} {
		if b, err := os.ReadFile(p); err != nil || string(b) != "x" {
			t.Fatalf("%s: %q %v", p, b, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(to, copyingNote)); err == nil {
		t.Fatal("note left")
	}
	if _, err := moveFolder(to, filepath.Join(to, "in")); err == nil {
		t.Fatal("moved inside itself")
	}
	if keep, err := moveFolder(filepath.Join(base, "gone"), filepath.Join(base, "new")); keep || err != nil {
		t.Fatal(keep, err)
	}
}
