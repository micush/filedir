package main

import (
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

// watcher says when something changed in the synced folders, so that it is sent at once.  The pass that follows is
// what finds out what changed; an event missed here is found by the next timed pass.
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
	if w.watched[root] {
		return
	}
	p, err := syscall.UTF16PtrFromString(root)
	if err != nil {
		return
	}
	const list = 1
	h, err := syscall.CreateFile(p, list, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE, nil,
		syscall.OPEN_EXISTING, syscall.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return // timed passes only
	}
	w.watched[root] = true
	go w.read(root, h)
}

func (w *watcher) read(root string, h syscall.Handle) {
	defer func() {
		syscall.CloseHandle(h)
		w.mu.Lock()
		delete(w.watched, root) // the next add tries again
		w.mu.Unlock()
	}()
	buf := make([]uint32, 16<<10) // aligned, as the records need
	const what = syscall.FILE_NOTIFY_CHANGE_FILE_NAME | syscall.FILE_NOTIFY_CHANGE_DIR_NAME | syscall.FILE_NOTIFY_CHANGE_SIZE |
		syscall.FILE_NOTIFY_CHANGE_LAST_WRITE
	base := (*byte)(unsafe.Pointer(&buf[0]))
	for {
		var n uint32
		if err := syscall.ReadDirectoryChanges(h, base, uint32(len(buf)*4), true, what, &n, nil, 0); err != nil {
			return
		}
		ours := n == 0 // too much to tell: something changed
		for at := uint32(0); n > 0; {
			ev := (*syscall.FileNotifyInformation)(unsafe.Add(unsafe.Pointer(base), at))
			name := syscall.UTF16ToString(unsafe.Slice(&ev.FileName, ev.FileNameLength/2))
			first, _, _ := strings.Cut(name, `\`)
			if !strings.EqualFold(first, ".filedir-sync") {
				ours = true
			}
			if ev.NextEntryOffset == 0 {
				break
			}
			at += ev.NextEntryOffset
		}
		if ours {
			select {
			case w.poke <- struct{}{}:
			default:
			}
		}
	}
}
