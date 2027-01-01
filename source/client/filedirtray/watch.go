//go:build linux

package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

// watcher says when something changed in the synced folders, so that it is sent at once.  The pass that follows is
// what finds out what changed; an event missed here is found by the next timed pass.
type watcher struct {
	f    *os.File
	mu   sync.Mutex
	poke chan struct{}
}

const watchMask = syscall.IN_CLOSE_WRITE | syscall.IN_CREATE | syscall.IN_DELETE | syscall.IN_MOVED_FROM | syscall.IN_MOVED_TO

func newWatcher() *watcher {
	w := &watcher{poke: make(chan struct{}, 1)}
	fd, err := syscall.InotifyInit1(syscall.IN_CLOEXEC | syscall.IN_NONBLOCK)
	if err != nil {
		return w // timed passes only
	}
	w.f = os.NewFile(uintptr(fd), "inotify")
	go w.read()
	return w
}

// add watches a folder and all below it.  Watching one twice does no harm.
func (w *watcher) add(root string) {
	if w.f == nil {
		return
	}
	rc, err := w.f.SyscallConn()
	if err != nil {
		return
	}
	filepath.WalkDir(root+"/", func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil
		}
		if d.Name() == ".filedir-sync" {
			return filepath.SkipDir
		}
		rc.Control(func(fd uintptr) { syscall.InotifyAddWatch(int(fd), p, watchMask|syscall.IN_ONLYDIR) })
		return nil
	})
}

func (w *watcher) read() {
	buf := make([]byte, 64<<10)
	for {
		n, err := w.f.Read(buf)
		if err != nil {
			return
		}
		for i := 0; i+syscall.SizeofInotifyEvent <= n; {
			ev := (*syscall.InotifyEvent)(unsafe.Pointer(&buf[i]))
			name := strings.TrimRight(string(buf[i+syscall.SizeofInotifyEvent:i+syscall.SizeofInotifyEvent+int(ev.Len)]), "\x00")
			i += syscall.SizeofInotifyEvent + int(ev.Len)
			if name == ".filedir-sync" {
				continue
			}
			select {
			case w.poke <- struct{}{}:
			default:
			}
		}
	}
}
