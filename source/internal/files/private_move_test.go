package files

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// On another disk the folders are copied, times and all, and the originals are kept.
func TestMovePrivateAcrossDisks(t *testing.T) {
	dir := t.TempDir()
	from, to := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	f := filepath.Join(from, "local-pat", "sub", "f")
	os.MkdirAll(filepath.Dir(f), 0o700)
	os.WriteFile(f, []byte("mine"), 0o640)
	when := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	os.Chtimes(f, when, when)
	renameDir = func(string, string) error { return errors.New("another disk") }
	defer func() { renameDir = os.Rename }()
	if err := movePrivateDirs(from, to); err != nil {
		t.Fatal(err)
	}
	got := filepath.Join(to, "local-pat", "sub", "f")
	if b, err := os.ReadFile(got); err != nil || string(b) != "mine" {
		t.Fatalf("%v %q", err, b)
	}
	if st, _ := os.Stat(got); !st.ModTime().Equal(when) || st.Mode().Perm() != 0o640 {
		t.Fatalf("%v %v", st.ModTime(), st.Mode())
	}
	if _, err := os.Stat(filepath.Join(from, "local-pat~moved", "sub", "f")); err != nil {
		t.Fatal("the original is gone")
	}
	if err := movePrivateDirs(to, filepath.Join(to, "in")); err == nil {
		t.Fatal("moved into itself")
	}
}
