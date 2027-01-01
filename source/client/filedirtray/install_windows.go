package main

// Installing is for this account only and needs no administrator: the program is copied under AppData, with a Start
// menu entry, an entry under Installed apps, and a start at login.

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"
)

const (
	program  = "filedir-sync"
	appID    = "io.filedir.Sync"
	exeName  = "FileDirectorSync.exe"
	runKey   = `Software\Microsoft\Windows\CurrentVersion\Run`
	appsKey  = `Software\Microsoft\Windows\CurrentVersion\Uninstall\FileDirectorSync`
	runValue = "FileDirector Sync"
)

var (
	ole32           = syscall.NewLazyDLL("ole32.dll")
	pCoInitialize   = ole32.NewProc("CoInitializeEx")
	pCoUninitialize = ole32.NewProc("CoUninitialize")
	pCoCreate       = ole32.NewProc("CoCreateInstance")
	pRegSetKeyValue = advapi32.NewProc("RegSetKeyValueW")
	pRegDeleteValue = advapi32.NewProc("RegDeleteKeyValueW")
	pRegDeleteTree  = advapi32.NewProc("RegDeleteTreeW")
)

func appDir() string {
	d := os.Getenv("LOCALAPPDATA")
	if d == "" {
		home, _ := os.UserHomeDir()
		d = filepath.Join(home, "AppData", "Local")
	}
	return filepath.Join(d, "Programs", "FileDirector Sync")
}

func binPath() string { return filepath.Join(appDir(), exeName) }

func menuEntry() string {
	d, _ := os.UserConfigDir()
	return filepath.Join(d, "Microsoft", "Windows", "Start Menu", "Programs", "FileDirector Sync.lnk")
}

func installed() bool {
	_, e1 := os.Stat(menuEntry())
	_, e2 := os.Stat(binPath())
	return e1 == nil && e2 == nil
}

func setString(key, name, value string) error {
	u, err := syscall.UTF16FromString(value)
	if err != nil {
		return err
	}
	if r, _, _ := pRegSetKeyValue.Call(currentUser, ref(utf(key)), ref(utf(name)), 1, ref(&u[0]), uintptr(len(u)*2)); r != 0 {
		return fmt.Errorf("the registry refused: %w", syscall.Errno(r))
	}
	return nil
}

// copyProgram puts the running program at dst.  A program that runs cannot be written over, but can be moved aside.
func copyProgram(dst string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	a, _ := os.Stat(exe)
	if b, err := os.Stat(dst); err == nil && os.SameFile(a, b) {
		return nil
	}
	data, err := os.ReadFile(exe)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(dst+".new", data, 0o755); err != nil {
		return err
	}
	os.Remove(dst + ".old")
	if err := os.Rename(dst, dst+".old"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Rename(dst+".new", dst); err != nil {
		return err
	}
	os.Remove(dst + ".old") // stays while it runs
	return nil
}

// newer: this program was started from elsewhere than where it is installed, and is not the same as that one.
func newer() bool {
	exe, err := os.Executable()
	if err != nil || !installed() {
		return false
	}
	a, e1 := os.Stat(exe)
	b, e2 := os.Stat(binPath())
	if e1 != nil || e2 != nil || os.SameFile(a, b) {
		return false
	}
	x, e1 := os.ReadFile(exe)
	y, e2 := os.ReadFile(binPath())
	return e1 == nil && e2 == nil && !bytes.Equal(x, y)
}

// ico is the program's icon as a file, for the shortcut.
func ico() []byte {
	const size = 64
	argb := icon(size, "ok")[2].([]byte)
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	for i := 0; i < len(argb); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = argb[i+1], argb[i+2], argb[i+3], argb[i]
	}
	var body bytes.Buffer
	png.Encode(&body, img)
	var out bytes.Buffer
	binary.Write(&out, binary.LittleEndian, []uint16{0, 1, 1})
	out.Write([]byte{size, size, 0, 0})
	binary.Write(&out, binary.LittleEndian, []uint16{1, 32})
	binary.Write(&out, binary.LittleEndian, []uint32{uint32(body.Len()), 22})
	out.Write(body.Bytes())
	return out.Bytes()
}

type guid struct {
	a    uint32
	b, c uint16
	d    [8]byte
}

var (
	std          = [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}
	clsShellLink = guid{0x00021401, 0, 0, std}
	iidShellLink = guid{0x000214f9, 0, 0, std}
	iidFile      = guid{0x0000010b, 0, 0, std}
)

// method calls the n-th function of a COM object.
func method(obj uintptr, n int, args ...uintptr) error {
	table := *(*uintptr)(at(obj))
	fn := *(*uintptr)(at(table + uintptr(n)*unsafe.Sizeof(table)))
	r, _, _ := syscall.SyscallN(fn, append([]uintptr{obj}, args...)...)
	if int32(r) < 0 {
		return fmt.Errorf("error %#x", uint32(r))
	}
	return nil
}

// shortcut writes a .lnk file.
func shortcut(path, target, iconPath string) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if r, _, _ := pCoInitialize.Call(0, 2); int32(r) >= 0 {
		defer pCoUninitialize.Call()
	}
	var link uintptr
	if r, _, _ := pCoCreate.Call(ref(&clsShellLink), 0, 1, ref(&iidShellLink), ref(&link)); int32(r) < 0 || link == 0 {
		return fmt.Errorf("cannot make a shortcut: error %#x", uint32(r))
	}
	defer method(link, 2)
	const setDescription, setIcon, setPath, query, save = 7, 17, 20, 0, 6
	if err := method(link, setPath, ref(utf(target))); err != nil {
		return err
	}
	method(link, setDescription, ref(utf("Keep folders the same as on a filedir server")))
	method(link, setIcon, ref(utf(iconPath)), 0)
	var file uintptr
	if err := method(link, query, ref(&iidFile), ref(&file)); err != nil {
		return err
	}
	defer method(file, 2)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return method(file, save, ref(utf(path)), 1)
}

// install copies the program under AppData and adds it to the Start menu and to what starts at login.
func install() error {
	dst := binPath()
	if err := copyProgram(dst); err != nil {
		return err
	}
	iconPath := filepath.Join(appDir(), "icon.ico")
	if err := os.WriteFile(iconPath, ico(), 0o644); err != nil {
		return err
	}
	if err := shortcut(menuEntry(), dst, iconPath); err != nil {
		return err
	}
	for name, value := range map[string]string{"DisplayName": title, "DisplayIcon": iconPath, "Publisher": "filedir",
		"InstallLocation": appDir(), "UninstallString": `"` + dst + `" uninstall`} {
		if err := setString(appsKey, name, value); err != nil {
			return err
		}
	}
	return setAutostart(true)
}

func uninstall() error {
	var errs []error
	if err := setAutostart(false); err != nil {
		errs = append(errs, err)
	}
	pRegDeleteTree.Call(currentUser, ref(utf(appsKey)))
	for _, p := range []string{menuEntry(), filepath.Join(appDir(), "icon.ico")} {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	// a running program cannot delete itself: its file stays until removed by hand
	os.Remove(binPath())
	os.Remove(appDir())
	return errors.Join(errs...)
}

func autostarts() bool {
	var size uint32
	r, _, _ := pRegGetValue.Call(currentUser, ref(utf(runKey)), ref(utf(runValue)), 0x2, 0, 0, ref(&size))
	return r == 0
}

func setAutostart(on bool) error {
	if !on {
		r, _, _ := pRegDeleteValue.Call(currentUser, ref(utf(runKey)), ref(utf(runValue)))
		if r != 0 && syscall.Errno(r) != syscall.ERROR_FILE_NOT_FOUND {
			return syscall.Errno(r)
		}
		return nil
	}
	exe := binPath()
	if _, err := os.Stat(exe); err != nil {
		if exe, err = os.Executable(); err != nil {
			return err
		}
	}
	return setString(runKey, runValue, `"`+exe+`" --background`)
}
