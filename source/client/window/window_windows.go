package window

// The Windows window: user32 and gdi32 directly.  Everything that is drawn is drawn by this package, as on Linux;
// Windows only shows the picture and hands over what the mouse and the keyboard do.

import (
	"errors"
	"image"
	"math"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

// Window is one window on the desktop.  Its thread is the one goroutine that Open starts.
type Window struct {
	hwnd    uintptr
	o       Options
	u       *UI
	w, h    int // pixels
	pixels  []byte
	high    uint16 // the first half of a character outside the basic plane
	tracked bool
	live    bool // shown: frames may be drawn
	drawing bool
	pending atomic.Bool // a redraw is already asked for
	start   chan struct{}
	done    chan struct{}
}

var (
	user32 = syscall.NewLazyDLL("user32.dll")
	gdi32  = syscall.NewLazyDLL("gdi32.dll")
	kernel = syscall.NewLazyDLL("kernel32.dll")
	dwmapi = syscall.NewLazyDLL("dwmapi.dll")

	pRegisterClassEx   = user32.NewProc("RegisterClassExW")
	pCreateWindowEx    = user32.NewProc("CreateWindowExW")
	pDefWindowProc     = user32.NewProc("DefWindowProcW")
	pDestroyWindow     = user32.NewProc("DestroyWindow")
	pShowWindow        = user32.NewProc("ShowWindow")
	pSetForeground     = user32.NewProc("SetForegroundWindow")
	pGetMessage        = user32.NewProc("GetMessageW")
	pTranslateMessage  = user32.NewProc("TranslateMessage")
	pDispatchMessage   = user32.NewProc("DispatchMessageW")
	pPostMessage       = user32.NewProc("PostMessageW")
	pSendMessage       = user32.NewProc("SendMessageW")
	pPostQuitMessage   = user32.NewProc("PostQuitMessage")
	pBeginPaint        = user32.NewProc("BeginPaint")
	pEndPaint          = user32.NewProc("EndPaint")
	pInvalidateRect    = user32.NewProc("InvalidateRect")
	pGetClientRect     = user32.NewProc("GetClientRect")
	pSetWindowPos      = user32.NewProc("SetWindowPos")
	pSetCapture        = user32.NewProc("SetCapture")
	pReleaseCapture    = user32.NewProc("ReleaseCapture")
	pTrackMouseEvent   = user32.NewProc("TrackMouseEvent")
	pGetKeyState       = user32.NewProc("GetKeyState")
	pSetTimer          = user32.NewProc("SetTimer")
	pLoadCursor        = user32.NewProc("LoadCursorW")
	pOpenClipboard     = user32.NewProc("OpenClipboard")
	pCloseClipboard    = user32.NewProc("CloseClipboard")
	pEmptyClipboard    = user32.NewProc("EmptyClipboard")
	pGetClipboardData  = user32.NewProc("GetClipboardData")
	pSetClipboardData  = user32.NewProc("SetClipboardData")
	pGetDpiForSystem   = user32.NewProc("GetDpiForSystem")
	pSetDpiAwareness   = user32.NewProc("SetProcessDpiAwarenessContext")
	pAdjustWindowRect  = user32.NewProc("AdjustWindowRectEx")
	pCreateIconIndirct = user32.NewProc("CreateIconIndirect")
	pStretchDIBits     = gdi32.NewProc("StretchDIBits")
	pCreateBitmap      = gdi32.NewProc("CreateBitmap")
	pDeleteObject      = gdi32.NewProc("DeleteObject")
	pGlobalAlloc       = kernel.NewProc("GlobalAlloc")
	pGlobalLock        = kernel.NewProc("GlobalLock")
	pGlobalUnlock      = kernel.NewProc("GlobalUnlock")
	pGlobalSize        = kernel.NewProc("GlobalSize")
	pGlobalFree        = kernel.NewProc("GlobalFree")
	pGetModuleHandle   = kernel.NewProc("GetModuleHandleW")
	pDwmSetAttribute   = dwmapi.NewProc("DwmSetWindowAttribute")
)

const (
	wmDestroy    = 0x0002
	wmSize       = 0x0005
	wmPaint      = 0x000f
	wmClose      = 0x0010
	wmErase      = 0x0014
	wmMinMax     = 0x0024
	wmSetIcon    = 0x0080
	wmKeyDown    = 0x0100
	wmChar       = 0x0102
	wmTimer      = 0x0113
	wmMouseMove  = 0x0200
	wmLeftDown   = 0x0201
	wmLeftUp     = 0x0202
	wmRightUp    = 0x0205
	wmWheel      = 0x020a
	wmMouseLeave = 0x02a3
	wmDPI        = 0x02e0
	wmRedraw     = 0x8001
	wmRaise      = 0x8002

	overlapped = 0x00cf0000
)

type winRect struct{ Left, Top, Right, Bottom int32 }

var (
	windows  sync.Map // hwnd -> *Window
	creating *Window  // the one whose CreateWindowEx is running, guarded by opening
	opening  sync.Mutex
	register sync.Once
	proc     = syscall.NewCallback(wndProc)
	class    = syscall.StringToUTF16Ptr("FileDirectorSyncWindow")
)

// Sharp at the screen's own scale.  It has to be said before the program makes any window.
func init() {
	if pSetDpiAwareness.Find() == nil {
		pSetDpiAwareness.Call(^uintptr(1)) // system aware
	}
}

// at turns an address that Windows handed over into a pointer.
func at(a uintptr) unsafe.Pointer { return *(*unsafe.Pointer)(unsafe.Pointer(&a)) }

// Open makes a window.  Run has to be called for it to be shown and to answer.
func Open(o Options) (*Window, error) {
	regular, bold, err := findFonts(fontDirs())
	if err != nil {
		return nil, err
	}
	w := &Window{o: o, start: make(chan struct{}), done: make(chan struct{})}
	w.u = &UI{T: o.Theme, Scale: 1, edits: map[string]*edit{}, scroll: map[string]int{},
		c: canvas{regular: regular, bold: bold, glyphs: map[glyphKey]*glyph{}}}
	made := make(chan error, 1)
	go w.thread(made)
	if err := <-made; err != nil {
		return nil, err
	}
	return w, nil
}

func systemScale() float64 {
	if pGetDpiForSystem.Find() == nil {
		if dpi, _, _ := pGetDpiForSystem.Call(); dpi != 0 {
			return min(max(float64(dpi)/96, 1), 3)
		}
	}
	return 1
}

// outer is the size of a window whose inside is w by h pixels.
func outer(w, h int) (int, int) {
	r := winRect{0, 0, int32(w), int32(h)}
	pAdjustWindowRect.Call(uintptr(unsafe.Pointer(&r)), overlapped, 0, 0)
	return int(r.Right - r.Left), int(r.Bottom - r.Top)
}

func (w *Window) thread(made chan error) {
	runtime.LockOSThread() // a window belongs to the thread that made it
	defer close(w.done)
	instance, _, _ := pGetModuleHandle.Call(0)
	register.Do(func() {
		cursor, _, _ := pLoadCursor.Call(0, 32512) // the arrow
		wc := struct {
			Size, Style                        uint32
			WndProc                            uintptr
			ClsExtra, WndExtra                 int32
			Instance, Icon, Cursor, Background uintptr
			MenuName, ClassName                *uint16
			IconSm                             uintptr
		}{WndProc: proc, Instance: instance, Cursor: cursor, ClassName: class}
		wc.Size = uint32(unsafe.Sizeof(wc))
		pRegisterClassEx.Call(uintptr(unsafe.Pointer(&wc)))
	})
	w.u.Scale = systemScale()
	width, height := outer(w.u.px(w.o.Width), w.u.px(w.o.Height))
	const anywhere = 0x80000000
	opening.Lock()
	creating = w
	hwnd, _, err := pCreateWindowEx.Call(0, uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(w.o.Title))),
		overlapped, anywhere, anywhere, uintptr(width), uintptr(height), 0, 0, instance, 0)
	creating = nil
	opening.Unlock()
	if hwnd == 0 {
		made <- errors.New("cannot open a window: " + err.Error())
		return
	}
	w.hwnd = hwnd
	w.u.Copy = func(s string) { setClipboard(hwnd, s) }
	if icon := makeIcon(w.o.Icon); icon != 0 {
		pSendMessage.Call(hwnd, wmSetIcon, 0, icon)
		pSendMessage.Call(hwnd, wmSetIcon, 1, icon)
	}
	if w.o.Theme.Back.R < 128 && pDwmSetAttribute.Find() == nil { // a dark title bar to go with it
		on := int32(1)
		pDwmSetAttribute.Call(hwnd, 20, uintptr(unsafe.Pointer(&on)), 4)
	}
	made <- nil
	<-w.start
	w.live = true
	pShowWindow.Call(hwnd, 5)
	pSetForeground.Call(hwnd)
	// a slow tick redraws what the passing of time changes
	pSetTimer.Call(hwnd, 1, uintptr((5*time.Second)/time.Millisecond), 0)
	var msg struct {
		Hwnd           uintptr
		Message        uint32
		WParam, LParam uintptr
		Time           uint32
		X, Y           int32
		Private        uint32
	}
	for {
		r, _, _ := pGetMessage.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		pTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		pDispatchMessage.Call(uintptr(unsafe.Pointer(&msg)))
	}
	windows.Delete(hwnd)
}

// Run shows the window and returns when it is closed.
func (w *Window) Run() {
	close(w.start)
	<-w.done
}

// Invalidate asks for the window to be drawn again, from any goroutine.
func (w *Window) Invalidate() {
	if w.pending.CompareAndSwap(false, true) {
		pPostMessage.Call(w.hwnd, wmRedraw, 0, 0)
	}
}

// Raise brings the window to the front, from any goroutine.
func (w *Window) Raise() { pPostMessage.Call(w.hwnd, wmRaise, 0, 0) }

// Close ends Run, from any goroutine.
func (w *Window) Close() { pPostMessage.Call(w.hwnd, wmClose, 0, 0) }

// Done is closed once the window is gone.
func (w *Window) Done() <-chan struct{} { return w.done }

// draw gives the input to a frame and has the result shown.
func (w *Window) draw() {
	if !w.live || w.w <= 0 || w.h <= 0 {
		return
	}
	// a call made from inside a frame may deliver messages: the frame is not entered twice
	if w.drawing {
		w.Invalidate()
		return
	}
	w.drawing = true
	defer func() { w.drawing = false }()
	w.u.paint(w.o.Frame, w.w, w.h)
	pInvalidateRect.Call(w.hwnd, 0, 0)
}

func (w *Window) show() {
	var ps struct {
		DC              uintptr
		Erase           int32
		Paint           winRect
		Restore, Update int32
		Reserved        [32]byte
	}
	dc, _, _ := pBeginPaint.Call(w.hwnd, uintptr(unsafe.Pointer(&ps)))
	defer pEndPaint.Call(w.hwnd, uintptr(unsafe.Pointer(&ps)))
	img := w.u.c.img
	if dc == 0 || img == nil {
		return
	}
	width, height := img.Rect.Dx(), img.Rect.Dy()
	if len(w.pixels) != len(img.Pix) {
		w.pixels = make([]byte, len(img.Pix))
	}
	for i := 0; i+3 < len(img.Pix); i += 4 { // Windows wants blue first
		w.pixels[i], w.pixels[i+1], w.pixels[i+2], w.pixels[i+3] = img.Pix[i+2], img.Pix[i+1], img.Pix[i], 255
	}
	header := struct {
		Size                   uint32
		Width, Height          int32
		Planes, Bits           uint16
		Compression, SizeImage uint32
		XPels, YPels           int32
		ClrUsed, ClrImportant  uint32
	}{Width: int32(width), Height: -int32(height), Planes: 1, Bits: 32} // a negative height: the top row first
	header.Size = uint32(unsafe.Sizeof(header))
	pStretchDIBits.Call(dc, 0, 0, uintptr(width), uintptr(height), 0, 0, uintptr(width), uintptr(height),
		uintptr(unsafe.Pointer(&w.pixels[0])), uintptr(unsafe.Pointer(&header)), 0, 0x00cc0020)
}

func down(vk uintptr) bool {
	r, _, _ := pGetKeyState.Call(vk)
	return int16(r) < 0
}

var vkNames = map[uintptr]string{
	0x08: "BackSpace", 0x09: "Tab", 0x0d: "Enter", 0x1b: "Escape", 0x2e: "Delete", 0x24: "Home", 0x23: "End",
	0x25: "Left", 0x26: "Up", 0x27: "Right", 0x28: "Down", 0x21: "PageUp", 0x22: "PageDown",
}

func (w *Window) press(k Key) {
	w.u.key = &k
	w.draw()
}

func (w *Window) keyDown(vk uintptr) {
	shift, ctrl, alt := down(0x10), down(0x11), down(0x12)
	command := ctrl && !alt // Ctrl with Alt is AltGr, which types
	switch {
	case command && vk == 'V' || shift && vk == 0x2d:
		if s := clipboardText(w.hwnd); s != "" {
			w.u.paste = s
			w.draw()
		}
	case command && (vk == 'W' || vk == 'Q'):
		w.Close()
	case command && vk >= 'A' && vk <= 'Z':
		w.press(Key{Rune: rune(vk - 'A' + 'a'), Ctrl: true, Shift: shift})
	case vkNames[vk] != "":
		w.press(Key{Name: vkNames[vk], Ctrl: ctrl, Shift: shift})
	}
}

func (w *Window) char(c uint16) {
	r := rune(c)
	switch {
	case c >= 0xd800 && c < 0xdc00:
		w.high = c
		return
	case c >= 0xdc00 && c < 0xe000:
		r = 0x10000 + (rune(w.high)-0xd800)<<10 + (rune(c) - 0xdc00)
	}
	if r >= 32 && r != 127 { // control characters came as keys
		w.press(Key{Rune: r, Shift: down(0x10)})
	}
}

func pointOf(l uintptr) image.Point { return image.Pt(int(int16(l)), int(int16(l>>16))) }

func wndProc(hwnd, msg, wp, lp uintptr) uintptr {
	v, ok := windows.Load(hwnd)
	if !ok {
		if creating == nil {
			r, _, _ := pDefWindowProc.Call(hwnd, msg, wp, lp)
			return r
		}
		creating.hwnd = hwnd
		windows.Store(hwnd, creating)
		v = creating
	}
	w := v.(*Window)
	u := w.u
	switch msg {
	case wmPaint:
		if u.c.img == nil || u.c.img.Rect.Dx() != w.w || u.c.img.Rect.Dy() != w.h {
			w.draw()
		}
		w.show()
		return 0
	case wmErase:
		return 1
	case wmSize:
		nw, nh := int(uint16(lp)), int(uint16(lp>>16))
		if wp != 1 && nw > 0 && nh > 0 { // not minimised
			w.w, w.h = nw, nh
			w.draw()
		}
		return 0
	case wmMinMax:
		info := (*struct{ Reserved, MaxSize, MaxPosition, MinTrack, MaxTrack [2]int32 })(at(lp))
		width, height := outer(u.px(560), u.px(420))
		info.MinTrack = [2]int32{int32(width), int32(height)}
		return 0
	case wmMouseMove:
		u.mouse = pointOf(lp)
		if !w.tracked {
			t := struct {
				Size, Flags uint32
				Track       uintptr
				HoverTime   uint32
			}{Flags: 2, Track: hwnd}
			t.Size = uint32(unsafe.Sizeof(t))
			pTrackMouseEvent.Call(uintptr(unsafe.Pointer(&t)))
			w.tracked = true
		}
		w.draw()
		return 0
	case wmMouseLeave:
		u.mouse, w.tracked = image.Pt(-1, -1), false
		w.draw()
		return 0
	case wmLeftDown:
		pSetCapture.Call(hwnd)
		u.mouse = pointOf(lp)
		u.down, u.held = u.mouse, true
		return 0
	case wmLeftUp:
		pReleaseCapture.Call()
		u.mouse = pointOf(lp)
		u.clicked, u.held = u.held, false
		before := u.focus
		w.draw()
		if u.focus != before {
			w.draw()
		}
		return 0
	case wmRightUp:
		u.mouse = pointOf(lp)
		u.right = true
		w.draw()
		return 0
	case wmWheel:
		turned := int16(wp >> 16)
		u.wheel = int(math.Copysign(1, -float64(turned)))
		w.draw()
		return 0
	case wmKeyDown:
		w.keyDown(wp)
		return 0
	case wmChar:
		w.char(uint16(wp))
		return 0
	case wmTimer:
		w.draw()
		return 0
	case wmRedraw:
		w.pending.Store(false)
		w.draw()
		return 0
	case wmRaise:
		pShowWindow.Call(hwnd, 9) // restore
		pSetForeground.Call(hwnd)
		return 0
	case wmDPI:
		u.Scale = min(max(float64(uint16(wp))/96, 1), 3)
		r := (*winRect)(at(lp))
		pSetWindowPos.Call(hwnd, 0, uintptr(r.Left), uintptr(r.Top), uintptr(r.Right-r.Left), uintptr(r.Bottom-r.Top), 0x14)
		w.draw()
		return 0
	case wmClose:
		pDestroyWindow.Call(hwnd)
		return 0
	case wmDestroy:
		pPostQuitMessage.Call(0)
		return 0
	}
	r, _, _ := pDefWindowProc.Call(hwnd, msg, wp, lp)
	return r
}

// makeIcon turns width, height and ARGB pixels into an icon; 0: none.
func makeIcon(argb []uint32) uintptr {
	if len(argb) < 2 {
		return 0
	}
	width, height := int(argb[0]), int(argb[1])
	if width <= 0 || height <= 0 || len(argb) < 2+width*height {
		return 0
	}
	// 32 bits a pixel as Windows keeps them are the same numbers
	px := argb[2:]
	mask := make([]byte, (width+15)/16*2*height)
	colour, _, _ := pCreateBitmap.Call(uintptr(width), uintptr(height), 1, 32, uintptr(unsafe.Pointer(&px[0])))
	m, _, _ := pCreateBitmap.Call(uintptr(width), uintptr(height), 1, 1, uintptr(unsafe.Pointer(&mask[0])))
	defer pDeleteObject.Call(colour)
	defer pDeleteObject.Call(m)
	info := struct {
		Icon         int32
		X, Y         uint32
		Mask, Colour uintptr
	}{Icon: 1, Mask: m, Colour: colour}
	h, _, _ := pCreateIconIndirct.Call(uintptr(unsafe.Pointer(&info)))
	return h
}

const unicodeText = 13

func setClipboard(owner uintptr, s string) {
	u, err := syscall.UTF16FromString(s)
	if err != nil {
		return
	}
	if r, _, _ := pOpenClipboard.Call(owner); r == 0 {
		return
	}
	defer pCloseClipboard.Call()
	pEmptyClipboard.Call()
	h, _, _ := pGlobalAlloc.Call(2, uintptr(len(u)*2))
	if h == 0 {
		return
	}
	p, _, _ := pGlobalLock.Call(h)
	if p == 0 {
		pGlobalFree.Call(h)
		return
	}
	copy(unsafe.Slice((*uint16)(at(p)), len(u)), u)
	pGlobalUnlock.Call(h)
	if r, _, _ := pSetClipboardData.Call(unicodeText, h); r == 0 {
		pGlobalFree.Call(h)
	}
}

// clipboardText is the first line of what was copied.
func clipboardText(owner uintptr) string {
	if r, _, _ := pOpenClipboard.Call(owner); r == 0 {
		return ""
	}
	defer pCloseClipboard.Call()
	h, _, _ := pGetClipboardData.Call(unicodeText)
	if h == 0 {
		return ""
	}
	p, _, _ := pGlobalLock.Call(h)
	if p == 0 {
		return ""
	}
	defer pGlobalUnlock.Call(h)
	size, _, _ := pGlobalSize.Call(h)
	return syscall.UTF16ToString(unsafe.Slice((*uint16)(at(p)), size/2))
}
