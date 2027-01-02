package window

// The macOS window: an NSWindow whose one view shows the picture this package draws.  AppKit only shows it and hands
// over what the mouse and the keyboard do.  Everything here that touches AppKit runs on the program's first thread.

import (
	"errors"
	"image"
	"math"
	"sync/atomic"
	"time"

	"filedir/client/cocoa"
)

// Window is one window on the desktop.
type Window struct {
	o                  Options
	u                  *UI
	win, view, layer   cocoa.ID
	w, h               int // pixels
	scale              float64
	live, drawing, off bool
	last               time.Time
	turned             float64     // what a trackpad has moved that is not yet a step
	pending            atomic.Bool // a redraw is already asked for
	done               chan struct{}
}

var (
	windows = map[cocoa.ID]*Window{} // touched on the first thread only
	hooked  bool
)

const (
	leftDown, leftUp, moved, dragged, keyDown, scroll = 1, 2, 5, 6, 10, 22
	rightDown                                         = 3

	shiftKey, controlKey, optionKey, commandKey = 1 << 17, 1 << 18, 1 << 19, 1 << 20
)

// Open makes a window.  Run has to be called for it to be shown and to answer.
func Open(o Options) (*Window, error) {
	regular, bold, err := findFonts(fontDirs())
	if err != nil {
		return nil, err
	}
	w := &Window{o: o, done: make(chan struct{}), scale: 1}
	w.u = &UI{T: o.Theme, Scale: 1, edits: map[string]*edit{}, scroll: map[string]int{},
		c: canvas{regular: regular, bold: bold, glyphs: map[glyphKey]*glyph{}}}
	w.u.Copy = setClipboard
	cocoa.Sync(func() {
		cocoa.App()
		hook()
		err = w.make()
	})
	if err != nil {
		return nil, err
	}
	return w, nil
}

func (w *Window) make() error {
	const titled, closable, miniaturizable, resizable, buffered = 1, 2, 4, 8, 2
	r := cocoa.Rect{W: float64(w.o.Width), H: float64(w.o.Height)}
	win := cocoa.Msg(cocoa.Class("NSWindow"), "alloc")
	win = cocoa.MsgRect(win, "initWithContentRect:styleMask:backing:defer:", r, titled|closable|miniaturizable|resizable, buffered, 0)
	if win == 0 {
		return errors.New("cannot open a window")
	}
	w.win = win
	cocoa.Msg(win, "setReleasedWhenClosed:", 0) // it is released here, once it is seen to be closed
	cocoa.Msg(win, "setTitle:", cocoa.String(w.o.Title))
	cocoa.Msg(win, "setAcceptsMouseMovedEvents:", 1)
	cocoa.MsgF(win, "setContentMinSize:", nil, 560, 420)
	if w.o.Theme.Back.R < 128 { // a dark title bar to go with it, where there is one
		if dark := cocoa.Msg(cocoa.Class("NSAppearance"), "appearanceNamed:", cocoa.String("NSAppearanceNameDarkAqua")); dark != 0 {
			cocoa.Msg(win, "setAppearance:", dark)
		}
	}
	w.view = cocoa.MsgRect(cocoa.Msg(cocoa.Class("NSView"), "alloc"), "initWithFrame:", r)
	w.layer = cocoa.Msg(cocoa.Class("CALayer"), "layer")
	// the layer first, then wanting one: the layer is then ours, and AppKit does not draw over it
	cocoa.Msg(w.view, "setLayer:", w.layer)
	cocoa.Msg(w.view, "setWantsLayer:", 1)
	cocoa.Msg(win, "setContentView:", w.view)
	cocoa.Msg(w.view, "release")
	cocoa.Msg(win, "center")
	return nil
}

// Run shows the window and returns when it is closed.
func (w *Window) Run() {
	cocoa.Do(func() {
		if w.off {
			return
		}
		windows[w.win] = w
		w.live = true
		cocoa.Quick(1)
		w.resize()
		w.draw()
		w.front()
	})
	<-w.done
}

func (w *Window) front() {
	cocoa.Msg(cocoa.App(), "activateIgnoringOtherApps:", 1)
	cocoa.Msg(w.win, "makeKeyAndOrderFront:", 0)
}

// Invalidate asks for the window to be drawn again, from any goroutine.
func (w *Window) Invalidate() {
	if w.pending.CompareAndSwap(false, true) {
		cocoa.Do(func() {
			w.pending.Store(false)
			w.draw()
		})
	}
}

// Raise brings the window to the front, from any goroutine.
func (w *Window) Raise() {
	cocoa.Do(func() {
		if w.live {
			w.front()
		}
	})
}

// Close ends Run, from any goroutine.
func (w *Window) Close() { cocoa.Do(w.end) }

// Done is closed once the window is gone.
func (w *Window) Done() <-chan struct{} { return w.done }

func (w *Window) end() {
	if w.off {
		return
	}
	w.off = true
	if w.live {
		w.live = false
		cocoa.Quick(-1)
	}
	delete(windows, w.win)
	cocoa.Msg(w.win, "orderOut:", 0)
	cocoa.Msg(w.win, "release")
	close(w.done)
}

// resize takes the view's size and the screen's scale; true: either changed.
func (w *Window) resize() bool {
	f := cocoa.GetRect(w.view, "frame")
	scale := min(max(cocoa.MsgFloat(w.win, "backingScaleFactor"), 1), 3)
	pw, ph := int(math.Round(f.W*scale)), int(math.Round(f.H*scale))
	if pw == w.w && ph == w.h && scale == w.scale {
		return false
	}
	w.w, w.h, w.scale, w.u.Scale = pw, ph, scale, scale
	return true
}

// draw gives the input to a frame and shows the result.
func (w *Window) draw() {
	if !w.live || w.drawing || w.w <= 0 || w.h <= 0 {
		return
	}
	w.drawing = true
	defer func() { w.drawing = false }()
	w.u.paint(w.o.Frame, w.w, w.h)
	w.last = time.Now()
	img := w.u.c.img
	picture := cocoa.Image(img.Pix, img.Rect.Dx(), img.Rect.Dy())
	if picture == 0 {
		return
	}
	defer cocoa.ReleaseImage(picture)
	transaction := cocoa.Class("CATransaction")
	cocoa.Msg(transaction, "begin")
	cocoa.Msg(transaction, "setDisableActions:", 1) // no fading from one picture to the next
	cocoa.MsgF(w.layer, "setContentsScale:", nil, w.scale)
	cocoa.Msg(w.layer, "setContents:", picture)
	cocoa.Msg(transaction, "commit")
}

// hook is set up once: the events of these windows, and what is looked at on every turn.
func hook() {
	if hooked {
		return
	}
	hooked = true
	cocoa.Handle(event)
	cocoa.Each(func() {
		for _, w := range windows {
			gone := !cocoa.MsgBool(w.win, "isVisible") && !cocoa.MsgBool(w.win, "isMiniaturized") && !cocoa.MsgBool(cocoa.App(), "isHidden")
			switch {
			case gone: // its close button
				w.end()
			case w.resize() || time.Since(w.last) > 5*time.Second: // a slow tick redraws what the passing of time changes
				w.draw()
			}
		}
	})
}

// point is where the mouse is, in pixels from the top left of the view.
func (w *Window) point(e cocoa.ID) image.Point {
	_, p := cocoa.MsgF(e, "locationInWindow", nil)
	return image.Pt(int(p[0]*w.scale), w.h-int(p[1]*w.scale))
}

func event(e cocoa.ID) bool {
	w := windows[cocoa.Msg(e, "window")]
	if w == nil || !w.live {
		return false
	}
	u := w.u
	switch cocoa.Msg(e, "type") {
	case moved, dragged:
		u.mouse = w.point(e)
		w.draw()
	case leftDown:
		at := w.point(e)
		if at.Y >= 0 && at.Y < w.h && at.X >= 0 && at.X < w.w { // not the title bar or the edges
			if cocoa.Msg(e, "modifierFlags")&controlKey != 0 { // Control-click is a right-click
				u.mouse, u.right = at, true
				w.draw()
				break
			}
			u.mouse, u.down, u.held = at, at, true
		}
	case rightDown:
		at := w.point(e)
		if at.Y >= 0 && at.Y < w.h && at.X >= 0 && at.X < w.w {
			u.mouse, u.right = at, true
			w.draw()
		}
	case leftUp:
		if u.held {
			u.mouse = w.point(e)
			u.clicked, u.held = true, false
			before := u.focus
			w.draw()
			if u.focus != before {
				w.draw()
			}
		}
	case scroll:
		d := cocoa.MsgFloat(e, "scrollingDeltaY")
		if cocoa.MsgBool(e, "hasPreciseScrollingDeltas") { // a trackpad: many small moves make one step
			w.turned += d
			if math.Abs(w.turned) < 16 {
				return false
			}
			d, w.turned = w.turned, 0
		}
		if d != 0 {
			u.wheel = int(math.Copysign(1, -d))
			w.draw()
		}
	case keyDown:
		w.key(e)
		return true // passed on, AppKit would sound the alert for a key it has no use for
	}
	return false // AppKit moves, sizes, focuses and closes the window
}

var keyNames = map[uintptr]string{
	36: "Enter", 76: "Enter", 48: "Tab", 51: "BackSpace", 53: "Escape", 117: "Delete", 115: "Home", 119: "End",
	123: "Left", 124: "Right", 125: "Down", 126: "Up", 116: "PageUp", 121: "PageDown",
}

func (w *Window) press(k Key) {
	w.u.key = &k
	w.draw()
}

func (w *Window) key(e cocoa.ID) {
	mods := cocoa.Msg(e, "modifierFlags")
	shift, command := mods&shiftKey != 0, mods&(commandKey|controlKey) != 0 && mods&optionKey == 0
	name := keyNames[cocoa.Msg(e, "keyCode")&0xffff]
	switch {
	case name != "":
		w.press(Key{Name: name, Ctrl: command, Shift: shift})
	case command:
		for _, r := range cocoa.GoString(cocoa.Msg(e, "charactersIgnoringModifiers")) {
			switch r {
			case 'v', 'V':
				if s := clipboardText(); s != "" {
					w.u.paste = s
					w.draw()
				}
			case 'w', 'W', 'q', 'Q':
				w.end()
			case 'm', 'M':
				cocoa.Msg(w.win, "miniaturize:", 0)
			default:
				w.press(Key{Rune: r, Ctrl: true, Shift: shift})
			}
			break
		}
	default:
		for _, r := range cocoa.GoString(cocoa.Msg(e, "characters")) {
			// control characters came as keys; the private area is what the function keys send
			if r >= 32 && r != 127 && !(r >= 0xf700 && r <= 0xf8ff) {
				w.press(Key{Rune: r, Shift: shift})
			}
		}
	}
}

const textType = "public.utf8-plain-text"

func setClipboard(s string) {
	cocoa.Sync(func() {
		board := cocoa.Msg(cocoa.Class("NSPasteboard"), "generalPasteboard")
		cocoa.Msg(board, "clearContents")
		cocoa.Msg(board, "setString:forType:", cocoa.String(s), cocoa.String(textType))
	})
}

func clipboardText() (s string) {
	cocoa.Sync(func() {
		board := cocoa.Msg(cocoa.Class("NSPasteboard"), "generalPasteboard")
		s = cocoa.GoString(cocoa.Msg(board, "stringForType:", cocoa.String(textType)))
	})
	return s
}
