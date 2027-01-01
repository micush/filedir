package filesync

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// A scan that runs while files are renamed must not record a new name as deleted.
func TestScanDuringRenames(t *testing.T) {
	f := zipTestFolder(t)
	const n = 200
	for i := range n {
		for _, d := range []string{"a", "z"} { // names on both sides of where the walk may be
			os.MkdirAll(filepath.Join(f.root, d), 0o755)
		}
		os.WriteFile(filepath.Join(f.root, "z", fmt.Sprintf("f%d", i)), []byte(fmt.Sprint(i)), 0o644)
	}
	if _, err := f.Scan(); err != nil {
		t.Fatal(err)
	}
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
				f.Scan()
			}
		}
	}()
	for i := range n {
		if err := f.Rename(fmt.Sprintf("z/f%d", i), fmt.Sprintf("a/f%d", i)); err != nil {
			t.Fatal(err)
		}
		if e, ok := f.ix.get(fmt.Sprintf("a/f%d", i)); !ok || e.Deleted {
			t.Errorf("a/f%d was recorded as gone", i)
			break
		}
	}
	close(stop)
	<-done
	for _, e := range f.Entries() {
		if e.Deleted {
			continue
		}
		if _, err := os.Lstat(filepath.Join(f.root, filepath.FromSlash(e.Name))); err != nil {
			t.Fatalf("listed but not there: %s", e.Name)
		}
	}
	for i := range n {
		if e, ok := f.ix.get(fmt.Sprintf("a/f%d", i)); !ok || e.Deleted {
			t.Fatalf("a/f%d is not listed", i)
		}
	}
}
