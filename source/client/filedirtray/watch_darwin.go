package main

import (
	"encoding/binary"
	"hash/fnv"
	"io/fs"
	"path/filepath"
	"sync"
	"time"
)

// watcher says when something changed in the synced folders, so that it is sent at once.  macOS tells of changes only
// through a call back into the program, which this one cannot take, so the folders are looked over instead: every few
// seconds, and less often the longer a look takes.
type watcher struct {
	mu      sync.Mutex
	watched map[string]bool
	poke    chan struct{}
}

func newWatcher() *watcher {
	return &watcher{poke: make(chan struct{}, 1), watched: map[string]bool{}}
}

// add watches a folder and all below it.  Watching one twice does no harm.
func (w *watcher) add(root string) {
	root = filepath.Clean(root)
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.watched[root] {
		w.watched[root] = true
		go w.read(root)
	}
}

// look is a sum of what is in a folder: names, and for files their sizes and times.
func look(root string) uint64 {
	h := fnv.New64a()
	var n [16]byte
	filepath.WalkDir(root+"/", func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if e.IsDir() && e.Name() == ".filedir-sync" {
			return filepath.SkipDir
		}
		h.Write([]byte(path))
		if !e.IsDir() {
			if info, err := e.Info(); err == nil {
				binary.LittleEndian.PutUint64(n[:8], uint64(info.Size()))
				binary.LittleEndian.PutUint64(n[8:], uint64(info.ModTime().UnixNano()))
				h.Write(n[:])
			}
		}
		return nil
	})
	return h.Sum64()
}

func (w *watcher) read(root string) {
	last := look(root)
	for {
		wait := 3 * time.Second
		start := time.Now()
		now := look(root)
		if spent := time.Since(start) * 20; spent > wait {
			wait = spent
		}
		if now != last {
			last = now
			select {
			case w.poke <- struct{}{}:
			default:
			}
		}
		time.Sleep(wait)
	}
}
