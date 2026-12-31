package filesync

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// What the local calls write gets no index entry, and the ordinary calls (those a peer's changes use) still refuse it.
func TestLocalWriteStaysLocal(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, MetaDir), 0o700); err != nil {
		t.Fatal(err)
	}
	f, err := Open(Config{ID: "d", Root: root, DBDir: t.TempDir(), Node: "n1", Ignore: []string{"*.tmp"}})
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.LocalWriteFile("a.tmp", strings.NewReader("x")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Scan(); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.ix.get("a.tmp"); ok {
		t.Fatal("an ignored file is in the index")
	}
	if _, err := f.WriteFile("b.tmp", strings.NewReader("x")); err == nil {
		t.Fatal("WriteFile took an ignored name")
	}
	if err := f.RenameIgnored("a.tmp", "a.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Scan(); err != nil {
		t.Fatal(err)
	}
	if fi, ok := f.ix.get("a.txt"); !ok || fi.Deleted || fi.Size != 1 {
		t.Fatalf("the renamed file in the index: %v %v", fi, ok)
	}
}

type localPeer struct{ f *Folder }

func (p localPeer) Index(_ string, after int64) ([]FileInfo, int64, error) {
	l, max := p.f.ix.after(after)
	return l, max, nil
}

func (p localPeer) Block(_, name string, off int64, size int, h Hash) ([]byte, error) {
	return p.f.Block(name, off, size, h)
}

// A save through an ignored file reaches another node as a change of the document: no temporary file, no conflict copy.
func TestSaveThroughIgnoredFileReachesPeer(t *testing.T) {
	open := func(node NodeID) (*Folder, string) {
		root := t.TempDir()
		if err := os.Mkdir(filepath.Join(root, MetaDir), 0o700); err != nil {
			t.Fatal(err)
		}
		f, err := Open(Config{ID: "d", Root: root, DBDir: t.TempDir(), Node: node, Ignore: []string{"*.tmp"}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
		return f, root
	}
	a, _ := open("a")
	b, rootB := open("b")
	syncB := func() {
		t.Helper()
		if _, err := b.SyncFrom("a", localPeer{a}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := a.WriteFile("doc.txt", strings.NewReader("old")); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Scan(); err != nil {
		t.Fatal(err)
	}
	syncB()
	if _, err := a.LocalWriteFile("save.tmp", strings.NewReader("newer")); err != nil {
		t.Fatal(err)
	}
	if err := a.RenameIgnored("save.tmp", "doc.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Scan(); err != nil {
		t.Fatal(err)
	}
	syncB()
	if got, err := os.ReadFile(filepath.Join(rootB, "doc.txt")); err != nil || string(got) != "newer" {
		t.Fatalf("on the other node: %q %v", got, err)
	}
	ents, err := os.ReadDir(rootB)
	if err != nil || len(ents) != 2 { // the marker and the document
		t.Fatalf("on the other node: %v %v", ents, err)
	}
}
