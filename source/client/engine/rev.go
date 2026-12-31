// Package engine keeps folders on a person's computer the same as filedir folders, through the sync API
// (docs/SYNC-API.md).  It uses the standard library and nothing that is particular to one operating system.
package engine

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"io"
	"os"

	"filedir/filesync/blake3"
)

// The revision of a file, as the server makes it (filesync.Rev).  It is written out here because the server's package
// does not build on Windows; a test holds the two to each other.

const (
	revDir  = "dir"
	revNone = ""
)

func blockSize(size int64) int {
	bs := int64(128 << 10)
	if size >= 32<<20 {
		bs = 1 << 20
	}
	for size/bs > 2000 && bs < 16<<20 {
		bs *= 2
	}
	return int(bs)
}

func revOfReader(r io.Reader, size int64) (string, int64, error) {
	buf := make([]byte, blockSize(size))
	var sums []byte
	var total int64
	for {
		n, err := io.ReadFull(r, buf)
		if n > 0 {
			h := blake3.Sum256(buf[:n])
			sums = append(sums, h[:]...)
			total += int64(n)
		}
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			break
		}
		if err != nil {
			return "", total, err
		}
	}
	h := sha256.New()
	var n [8]byte
	binary.BigEndian.PutUint64(n[:], uint64(total))
	h.Write(n[:])
	h.Write(sums)
	return hex.EncodeToString(h.Sum(nil)), total, nil
}

func revOfFile(path string) (string, os.FileInfo, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", nil, err
	}
	rev, _, err := revOfReader(f, st.Size())
	return rev, st, err
}
