package engine

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestMoveDirOtherDisk(t *testing.T) {
	renameTree = func(string, string) error { return errors.New("cross-device link") }
	defer func() { renameTree = os.Rename }()
	base := t.TempDir()
	from, to := filepath.Join(base, "a"), filepath.Join(base, "b")
	os.MkdirAll(filepath.Join(from, "d"), 0o755)
	f := filepath.Join(from, "d", "f")
	os.WriteFile(f, []byte("x"), 0o640)
	when := time.Unix(1700000000, 123456789)
	os.Chtimes(f, when, when)
	kept, err := MoveDir(from, to)
	if err != nil || !kept {
		t.Fatal(kept, err)
	}
	a, _ := os.Stat(f)
	b, err := os.Stat(filepath.Join(to, "d", "f"))
	if err != nil || !b.ModTime().Equal(a.ModTime()) || b.Mode() != a.Mode() {
		t.Fatal(err, b, a)
	}
	if _, err := MoveDir(from, to); err == nil {
		t.Fatal("moved onto files")
	}
}
