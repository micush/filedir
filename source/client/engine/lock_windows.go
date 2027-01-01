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
	p, err := syscall.UTF16PtrFromString(filepath.Join(dir, "lock"))
	if err != nil {
		return nil, err
	}
	h, err := syscall.CreateFile(p, syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_ALWAYS, syscall.FILE_ATTRIBUTE_NORMAL, 0) // shared with nobody
	if err != nil {
		return nil, errors.New("another filedir sync program is running")
	}
	return func() { syscall.CloseHandle(h) }, nil
}

// crossDevice: a rename failed because the two places are on different disks.
func crossDevice(err error) bool { return errors.Is(err, syscall.Errno(17)) } // ERROR_NOT_SAME_DEVICE
