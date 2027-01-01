package main

// The app's line to Windows: a hidden window of its own, which the tray icon and the notifications hang on, and which
// a second start finds to say "show yourself".

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

const pathHint = `C:\Users\you\folder`

const (
	installNot    = "Not in the Start menu yet."
	installYes    = "FileDirector Sync is in the Start menu."
	installAdd    = "Add to Start menu"
	installRemove = "Remove from Start menu"
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	shell32  = syscall.NewLazyDLL("shell32.dll")
	advapi32 = syscall.NewLazyDLL("advapi32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")

	pRegGetValue     = advapi32.NewProc("RegGetValueW")
	pShellExecute    = shell32.NewProc("ShellExecuteW")
	pGetLogicalDrive = kernel32.NewProc("GetLogicalDrives")
	pMessageBox      = user32.NewProc("MessageBoxW")
)

func utf(s string) *uint16 {
	p, err := syscall.UTF16PtrFromString(s)
	if err != nil {
		p, _ = syscall.UTF16PtrFromString("")
	}
	return p
}

func ref[T any](p *T) uintptr { return uintptr(unsafe.Pointer(p)) }

// at turns an address that Windows handed over into a pointer.
func at(a uintptr) unsafe.Pointer { return *(*unsafe.Pointer)(unsafe.Pointer(&a)) }

const currentUser = uintptr(0x80000001)

// darkTheme: apps are to be dark.
func darkTheme() bool {
	var v, size uint32 = 1, 4
	r, _, _ := pRegGetValue.Call(currentUser, ref(utf(`Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`)), ref(utf("AppsUseLightTheme")),
		0x10, 0, ref(&v), ref(&size))
	return r == 0 && v == 0
}

func (a *app) prefersDark() bool { return darkTheme() }

// tooWide: a whole drive is too much to sync.
func tooWide(dir string) bool { return dir == filepath.VolumeName(dir)+`\` }

// parent is the folder above dir; above a drive is the list of drives, "".
func parent(dir string) (string, bool) {
	if dir == "" {
		return "", false
	}
	if p := filepath.Dir(dir); p != dir {
		return p, true
	}
	return "", true
}

func drives() []string {
	mask, _, _ := pGetLogicalDrive.Call()
	var out []string
	for i := 0; i < 26; i++ {
		if mask&(1<<i) != 0 {
			out = append(out, string(rune('A'+i))+`:\`)
		}
	}
	return out
}

// hidden: Windows' own folders, and the old names it keeps as links to them.
func hidden(e os.DirEntry) bool {
	if strings.HasPrefix(e.Name(), ".") || strings.HasPrefix(e.Name(), "$") {
		return true
	}
	info, err := e.Info()
	if err != nil {
		return false
	}
	d, ok := info.Sys().(*syscall.Win32FileAttributeData)
	return ok && d.FileAttributes&(syscall.FILE_ATTRIBUTE_HIDDEN|syscall.FILE_ATTRIBUTE_SYSTEM) != 0
}

// open shows a folder in Explorer.
func open(dir string) {
	go pShellExecute.Call(0, ref(utf("open")), ref(utf(dir)), 0, 0, 1) // not on a window's thread: it may wait
}

// alert is for what has to be read even when there is no window and no tray.
func alert(text string) {
	pMessageBox.Call(0, ref(utf(text)), ref(utf(title)), 0x30)
}

// shell is the hidden window and what hangs on it.
type shell struct {
	hwnd uintptr
	icon *tray
	show func()
	quit func()
}

type session = *shell

const (
	trayClass = "FileDirectorSyncTray"
	wmClose   = 0x0010
	wmEnd     = 0x0016 // the person is logging off
	wmNull    = 0
	wmTray    = 0x8000 + 20
	wmShow    = 0x8000 + 21
	wmQuit    = 0x8000 + 22
	wmLUp     = 0x0202
	wmRUp     = 0x0205
	balloon   = 0x0405 // its notification was clicked
)

var (
	pRegisterClassEx  = user32.NewProc("RegisterClassExW")
	pCreateWindowEx   = user32.NewProc("CreateWindowExW")
	pDefWindowProc    = user32.NewProc("DefWindowProcW")
	pGetMessage       = user32.NewProc("GetMessageW")
	pTranslateMessage = user32.NewProc("TranslateMessage")
	pDispatchMessage  = user32.NewProc("DispatchMessageW")
	pRegisterMessage  = user32.NewProc("RegisterWindowMessageW")
	pGetModuleHandle  = kernel32.NewProc("GetModuleHandleW")

	theShell     *shell // one a process
	taskbarBack  uintptr
	shellProcPtr = syscall.NewCallback(shellProc)
)

func shellProc(hwnd, msg, wp, lp uintptr) uintptr {
	s := theShell
	if s != nil {
		switch {
		case msg == wmTray && s.icon != nil:
			switch lp & 0xffff {
			case wmLUp, balloon:
				go s.icon.activate()
			case wmRUp:
				s.icon.popup()
			}
			return 0
		case msg == wmShow && s.show != nil:
			go s.show()
			return 0
		case (msg == wmQuit || msg == wmClose || msg == wmEnd && wp != 0) && s.quit != nil:
			s.quit()
			return 0
		case taskbarBack != 0 && msg == taskbarBack && s.icon != nil: // Explorer restarted and forgot the icon
			s.icon.register()
		}
	}
	r, _, _ := pDefWindowProc.Call(hwnd, msg, wp, lp)
	return r
}

// newShell makes the hidden window and runs it on a thread of its own.
func newShell() (*shell, error) {
	s := &shell{}
	theShell = s
	made := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		instance, _, _ := pGetModuleHandle.Call(0)
		wc := struct {
			Size, Style                        uint32
			WndProc                            uintptr
			ClsExtra, WndExtra                 int32
			Instance, Icon, Cursor, Background uintptr
			MenuName, ClassName                *uint16
			IconSm                             uintptr
		}{WndProc: shellProcPtr, Instance: instance, ClassName: utf(trayClass)}
		wc.Size = uint32(unsafe.Sizeof(wc))
		pRegisterClassEx.Call(ref(&wc))
		taskbarBack, _, _ = pRegisterMessage.Call(ref(utf("TaskbarCreated")))
		hwnd, _, err := pCreateWindowEx.Call(0, ref(utf(trayClass)), ref(utf(title)), 0, 0, 0, 0, 0, 0, 0, instance, 0)
		if hwnd == 0 {
			made <- errors.New("no desktop: " + err.Error())
			return
		}
		s.hwnd = hwnd
		made <- nil
		var msg struct {
			Hwnd           uintptr
			Message        uint32
			WParam, LParam uintptr
			Time           uint32
			X, Y           int32
			Private        uint32
		}
		for {
			r, _, _ := pGetMessage.Call(ref(&msg), 0, 0, 0)
			if int32(r) <= 0 {
				return
			}
			pTranslateMessage.Call(ref(&msg))
			pDispatchMessage.Call(ref(&msg))
		}
	}()
	return s, <-made
}
