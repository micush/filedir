//go:build unix

package engine

import (
	"bytes"
	"testing"

	"filedir/filesync"
)

// The client and the server must name a file's content alike.
func TestRevAsServer(t *testing.T) {
	for _, n := range []int{0, 1, 128 << 10, 128<<10 + 1, 3 << 20, 33 << 20} {
		data := bytes.Repeat([]byte{7, 1, 9}, n/3+1)[:n]
		blocks, size, err := filesync.HashBlocks(bytes.NewReader(data), int64(n))
		if err != nil {
			t.Fatal(err)
		}
		got, m, err := revOfReader(bytes.NewReader(data), int64(n))
		if err != nil || m != size || got != filesync.Rev(size, blocks) {
			t.Fatalf("%d bytes: %d %s %v", n, m, got, err)
		}
	}
	for _, n := range []int64{0, 1 << 20, 32 << 20, 1 << 30, 1 << 40} {
		if blockSize(n) != filesync.BlockSize(n) {
			t.Fatalf("block size of %d", n)
		}
	}
}

func TestBadNames(t *testing.T) {
	for _, n := range []string{"", "..", "../x", "a/../../x", "/etc/passwd", "a//b", `a\b`, ".filedir-sync/marker", "a/.FILEDIR-SYNC/x"} {
		if badName(n) == "" {
			t.Errorf("accepted %q", n)
		}
	}
	if why := badName("a/b c.txt"); why != "" {
		t.Error(why)
	}
}

func TestJunkMatchesServer(t *testing.T) {
	for _, n := range []string{".DS_Store", "._x", ".Spotlight-V100", ".Trashes", ".fseventsd", ".TemporaryItems", ".apdisk", ".DocumentRevisions-V100", ".AppleDouble",
		"Thumbs.db", "DESKTOP.INI", ".directory", "~$x", ".~lock.x#", ".Trash-1000", "x", ".env", "a._b"} {
		if junk(n) != filesync.Junk(n) {
			t.Error(n)
		}
	}
}
