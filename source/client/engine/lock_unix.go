//go:build !windows

package engine

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

// Lock makes this process the only one that syncs with the settings in dir.
func Lock(dir string) (release func(), err error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, errors.New("another filedir sync program is running")
	}
	return func() { f.Close() }, nil
}

// crossDevice: a rename failed because the two places are on different disks.
func crossDevice(err error) bool { return errors.Is(err, syscall.EXDEV) }
