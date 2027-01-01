package engine

// A pass that finds nothing to do costs as much as one that does: the whole record of what was synced is read, every
// name is listed and compared, and the record is written again.  With tens of thousands of files that is hundreds of
// megabytes of memory every half minute.  So after a pass, a little is kept: where the server's list of changes stood
// and a sum over what is on this computer.  While neither moves, the next pass ends there.

import (
	"context"
	"encoding/binary"
	"hash/fnv"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// Quiet is what one folder's last whole pass left behind.  The zero value knows nothing.  It is kept by whoever makes
// one Syncer after another, and is not for two passes at once.
type Quiet struct {
	key     string // what the pass was made with: anything else here, and it says nothing
	cursor  string
	sum     uint64
	at      time.Time // when the whole pass was made
	skipped []string  // what it could not sync

	Took time.Duration // how long it last took to look the folder over
}

// A whole pass is made now and then whatever the sums say, and sooner if something was left over that may work now.
const (
	wholeEvery   = time.Hour
	skippedEvery = 5 * time.Minute
)

// sum is over what a pass would see here: names, and for files their sizes, times and modes.  ok false: it cannot be
// told by this, and a whole pass is due.
func (s *Syncer) sum() (sum uint64, ok bool) {
	h := fnv.New64a()
	var n [24]byte
	ok = true
	root := s.Pair.Local + string(filepath.Separator)
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, werr error) error {
		rel := filepath.ToSlash(strings.TrimPrefix(p, root))
		if p == root || rel == "" {
			return werr
		}
		rel = path.Clean(rel)
		if s.leftOut(rel, d != nil && d.IsDir()) {
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		h.Write([]byte(rel))
		h.Write([]byte{0})
		if werr != nil { // could not be read: it counts as that
			h.Write([]byte(werr.Error()))
			return nil
		}
		info, err := d.Info()
		if err != nil {
			ok = false
			return nil
		}
		if s.Follow && isLink(p, info.Mode()) {
			ok = false // what it leads to is not walked here
		}
		binary.LittleEndian.PutUint32(n[0:], uint32(info.Mode()))
		if !d.IsDir() {
			binary.LittleEndian.PutUint64(n[8:], uint64(info.Size()))
			binary.LittleEndian.PutUint64(n[16:], uint64(info.ModTime().UnixNano()))
			h.Write(n[:])
		} else {
			h.Write(n[:4])
		}
		return nil
	})
	return h.Sum64(), ok && err == nil
}

// key is everything besides the files that decides what a pass does.
func (s *Syncer) key(marker []byte, ro bool) string {
	var b strings.Builder
	for _, part := range append([]string{s.Client.Server, s.Pair.Folder, s.Pair.Sub, s.Pair.Local, s.Pair.Exclude, string(marker)}, s.ignore...) {
		b.WriteString(part)
		b.WriteByte(0)
	}
	if ro {
		b.WriteString("ro")
	}
	if s.Follow {
		b.WriteString("follow")
	}
	binary.Write(&b, binary.LittleEndian, s.maxSize)
	return b.String()
}

// nothingNew says whether the last whole pass still stands.  sum is what is here now, and key what a pass would be
// made with.
func (s *Syncer) nothingNew(ctx context.Context, key string, sum uint64) (bool, error) {
	q := s.Quiet
	every := wholeEvery
	if len(q.skipped) > 0 {
		every = skippedEvery
	}
	// by the clock on the wall, which goes on while a computer sleeps
	if q.key != key || q.sum != sum || time.Now().Round(0).Sub(q.at) >= every {
		return false, nil
	}
	if _, err := os.Stat(s.StateFile); err != nil {
		return false, nil
	}
	p, err := s.Client.changes(ctx, s.Pair.Folder, s.Pair.Sub, q.cursor)
	if err != nil {
		return false, err
	}
	if p.Reset || p.More || len(p.Entries) > 0 {
		return false, nil
	}
	q.cursor = p.Cursor
	return true, nil
}

// ServerMoved asks the server only, without looking at the folder here, whether there is anything new since the last
// whole pass.  A very large folder is looked over seldom, and what others change in it should not wait for that.
func (s *Syncer) ServerMoved(ctx context.Context) bool {
	if s.Quiet == nil || s.Quiet.cursor == "" {
		return false
	}
	p, err := s.Client.changes(ctx, s.Pair.Folder, s.Pair.Sub, s.Quiet.cursor)
	return err == nil && (p.Reset || p.More || len(p.Entries) > 0)
}

// Same says whether q is still what o was: no whole pass was made in between.
func (q Quiet) Same(o Quiet) bool { return q.at.Equal(o.at) }
