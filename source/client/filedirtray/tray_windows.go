package main

// The icon in the notification area, its menu and its notifications.

import (
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

type notifyData struct {
	Size             uint32
	Wnd              uintptr
	ID, Flags        uint32
	Message          uint32
	Icon             uintptr
	Tip              [128]uint16
	State, StateMask uint32
	Info             [256]uint16
	Version          uint32
	InfoTitle        [64]uint16
	InfoFlags        uint32
	Guid             [16]byte
	BalloonIcon      uintptr
}

var (
	pNotifyIcon        = shell32.NewProc("Shell_NotifyIconW")
	pCreateMenu        = user32.NewProc("CreatePopupMenu")
	pAppendMenu        = user32.NewProc("AppendMenuW")
	pTrackMenu         = user32.NewProc("TrackPopupMenu")
	pDestroyMenu       = user32.NewProc("DestroyMenu")
	pGetCursorPos      = user32.NewProc("GetCursorPos")
	pSetForeground     = user32.NewProc("SetForegroundWindow")
	pPostMessage       = user32.NewProc("PostMessageW")
	pCreateIconIndirct = user32.NewProc("CreateIconIndirect")
	pDestroyIcon       = user32.NewProc("DestroyIcon")
	gdi32              = syscall.NewLazyDLL("gdi32.dll")
	pCreateBitmap      = gdi32.NewProc("CreateBitmap")
	pDeleteObject      = gdi32.NewProc("DeleteObject")
)

const (
	nimAdd, nimModify, nimDelete     = 0, 1, 2
	nifMessage, nifIcon, nifTip      = 1, 2, 4
	nifInfo                          = 0x10
	mfGrayed, mfChecked, mfSeparator = 0x1, 0x8, 0x800
)

type tray struct {
	c        *shell
	activate func()
	menu     func() []item

	mu    sync.Mutex
	state string
	tip   string
	icons map[string]uintptr
}

// put copies s into a fixed field, cut to fit.
func put(field []uint16, s string) {
	u, _ := syscall.UTF16FromString(strings.ReplaceAll(s, "\x00", " "))
	n := copy(field[:len(field)-1], u)
	field[n] = 0
}

// image is the icon for a state; t.mu is held.
func (t *tray) image(state string) uintptr {
	if h := t.icons[state]; h != 0 {
		return h
	}
	const size = 32
	argb := icon(size, state)[2].([]byte)
	px := make([]byte, len(argb))
	for i := 0; i < len(argb); i += 4 {
		px[i], px[i+1], px[i+2], px[i+3] = argb[i+3], argb[i+2], argb[i+1], argb[i]
	}
	mask := make([]byte, size*size/8)
	colour, _, _ := pCreateBitmap.Call(size, size, 1, 32, ref(&px[0]))
	m, _, _ := pCreateBitmap.Call(size, size, 1, 1, ref(&mask[0]))
	defer pDeleteObject.Call(colour)
	defer pDeleteObject.Call(m)
	info := struct {
		Icon         int32
		X, Y         uint32
		Mask, Colour uintptr
	}{Icon: 1, Mask: m, Colour: colour}
	h, _, _ := pCreateIconIndirct.Call(ref(&info))
	if t.icons == nil {
		t.icons = map[string]uintptr{}
	}
	t.icons[state] = h
	return h
}

// data describes the icon as it is to be; t.mu is held.
func (t *tray) data() *notifyData {
	d := &notifyData{Wnd: t.c.hwnd, ID: 1, Flags: nifMessage | nifIcon | nifTip, Message: wmTray, Icon: t.image(t.state)}
	d.Size = uint32(unsafe.Sizeof(*d))
	put(d.Tip[:], title+": "+t.tip)
	return d
}

func (t *tray) start() error {
	t.c.icon = t
	return nil
}

// register shows the icon; false: there is no notification area.
func (t *tray) register() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	d := t.data()
	if r, _, _ := pNotifyIcon.Call(nimModify, ref(d)); r != 0 {
		return true
	}
	r, _, _ := pNotifyIcon.Call(nimAdd, ref(d))
	return r != 0
}

func (t *tray) set(state, tip string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if state == t.state && tip == t.tip {
		return
	}
	t.state, t.tip = state, tip
	pNotifyIcon.Call(nimModify, ref(t.data()))
}

func (t *tray) remove() {
	t.mu.Lock()
	defer t.mu.Unlock()
	pNotifyIcon.Call(nimDelete, ref(t.data()))
}

// popup shows the menu at the pointer; it runs on the hidden window's thread.
func (t *tray) popup() {
	items := t.menu()
	m, _, _ := pCreateMenu.Call()
	if m == 0 {
		return
	}
	defer pDestroyMenu.Call(m)
	for _, i := range items {
		if i.sep {
			pAppendMenu.Call(m, mfSeparator, 0, 0)
			continue
		}
		flags := uintptr(0)
		if !i.enabled {
			flags |= mfGrayed
		}
		if i.check == 2 {
			flags |= mfChecked
		}
		pAppendMenu.Call(m, flags, uintptr(i.id), ref(utf(strings.ReplaceAll(i.label, "&", "&&"))))
	}
	var p struct{ X, Y int32 }
	pGetCursorPos.Call(ref(&p))
	pSetForeground.Call(t.c.hwnd) // or the menu stays when clicked away from
	const answer, rightButton = 0x100, 0x2
	id, _, _ := pTrackMenu.Call(m, answer|rightButton, uintptr(p.X), uintptr(p.Y), 0, t.c.hwnd, 0)
	pPostMessage.Call(t.c.hwnd, wmNull, 0, 0)
	for _, i := range items {
		if uintptr(i.id) == id && i.enabled && i.run != nil {
			go i.run()
		}
	}
}

// notify shows a notification.
func notify(s *shell, summary, body string) {
	if s == nil || s.icon == nil {
		return
	}
	t := s.icon
	t.mu.Lock()
	defer t.mu.Unlock()
	d := t.data()
	d.Flags, d.InfoFlags = nifInfo, 1
	put(d.InfoTitle[:], summary)
	put(d.Info[:], body)
	pNotifyIcon.Call(nimModify, ref(d))
}
