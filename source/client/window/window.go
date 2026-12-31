//go:build linux

package window

import (
	"image"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Options describe a window.
type Options struct {
	Title, Class  string
	Width, Height int // in points
	Theme         Theme
	Icon          []uint32    // _NET_WM_ICON: width, height, ARGB pixels
	Frame         func(u *UI) // draws everything; called on the window's goroutine only
}

// Window is one window on the desktop.
type Window struct {
	x           *x11
	id, gc      uint32
	o           Options
	u           *UI
	w, h        int // pixels
	keys        keyboard
	wmDelete    uint32
	clipboard   uint32
	utf8        uint32
	target      uint32
	copied      string
	poke, raise chan struct{}
	quit, done  chan struct{}
}

// scale is the desktop's text scale: what Xft.dpi says, against the normal 96.
func scale(resources []byte) float64 {
	s := os.Getenv("FILEDIR_SCALE")
	if s == "" {
		for _, line := range strings.Split(string(resources), "\n") {
			if v, ok := strings.CutPrefix(line, "Xft.dpi:"); ok {
				if dpi, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
					s = strconv.FormatFloat(dpi/96, 'f', 3, 64)
				}
			}
		}
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) {
		return 1
	}
	return min(max(v, 1), 3)
}

const (
	atomAtom     = 4
	atomCardinal = 6
	atomString   = 31
	atomWMName   = 39
	atomHints    = 40 // WM_NORMAL_HINTS
	atomSizeHint = 41
	atomClass    = 67
	resourceRoot = 23 // RESOURCE_MANAGER
)

// Open shows a window.  Run has to be called for it to be drawn and to answer.
func Open(o Options) (*Window, error) {
	regular, bold, err := findFonts(fontDirs())
	if err != nil {
		return nil, err
	}
	x, err := dialX()
	if err != nil {
		return nil, err
	}
	u := &UI{T: o.Theme, Scale: scale(x.property(x.root, resourceRoot, false)), edits: map[string]*edit{}, scroll: map[string]int{},
		c: canvas{regular: regular, bold: bold, glyphs: map[glyphKey]*glyph{}}}
	win := &Window{x: x, o: o, u: u, w: u.px(o.Width), h: u.px(o.Height), poke: make(chan struct{}, 1), raise: make(chan struct{}, 1),
		quit: make(chan struct{}, 1), done: make(chan struct{})}
	win.id, win.gc = x.newID(), x.newID()
	back := uint32(o.Theme.Back.R)<<16 | uint32(o.Theme.Back.G)<<8 | uint32(o.Theme.Back.B)
	// keys, buttons, moving, leaving, exposure, and changes of size
	const events = 1 | 4 | 8 | 0x20 | 0x40 | 0x8000 | 0x20000
	b := words(win.id, x.root)
	for _, v := range []uint16{0, 0, uint16(win.w), uint16(win.h), 0, 1} {
		b = le.AppendUint16(b, v)
	}
	b = append(b, words(x.visual, 0x2|0x10|0x800, back, 1, events)...)
	if err := x.send(1, x.depth, b, nil); err != nil {
		x.c.Close()
		return nil, err
	}
	x.send(55, 0, words(win.gc, win.id, 0), nil)
	win.utf8, win.clipboard, win.target = x.atom("UTF8_STRING"), x.atom("CLIPBOARD"), x.atom("FILEDIR_PASTE")
	win.wmDelete = x.atom("WM_DELETE_WINDOW")
	x.setProperty(win.id, atomWMName, atomString, 8, []byte(o.Title))
	x.setProperty(win.id, x.atom("_NET_WM_NAME"), win.utf8, 8, []byte(o.Title))
	x.setProperty(win.id, atomClass, atomString, 8, []byte(o.Class+"\x00"+o.Class+"\x00"))
	x.setProperty(win.id, x.atom("WM_PROTOCOLS"), atomAtom, 32, words(win.wmDelete))
	x.setProperty(win.id, x.atom("_NET_WM_PID"), atomCardinal, 32, words(uint32(os.Getpid())))
	if len(o.Icon) > 0 {
		x.setProperty(win.id, x.atom("_NET_WM_ICON"), atomCardinal, 32, words(o.Icon...))
	}
	hints := make([]uint32, 18)
	hints[0] = 16 // a smallest size
	hints[5], hints[6] = uint32(u.px(560)), uint32(u.px(420))
	x.setProperty(win.id, atomHints, atomSizeHint, 32, words(hints...))
	x.send(8, 0, words(win.id), nil)
	win.keys = x.keyboard()
	return win, nil
}

// Invalidate asks for the window to be drawn again, from any goroutine.
func (w *Window) Invalidate() { signal(w.poke) }

// Raise brings the window to the front, from any goroutine.
func (w *Window) Raise() { signal(w.raise) }

// Close ends Run, from any goroutine.
func (w *Window) Close() { signal(w.quit) }

// Done is closed once the window is gone.
func (w *Window) Done() <-chan struct{} { return w.done }

func signal(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}

// frame draws once with the input there is.
func (w *Window) frame() {
	u := w.u
	if u.c.img == nil || u.c.img.Rect.Dx() != w.w || u.c.img.Rect.Dy() != w.h {
		u.c.img = image.NewRGBA(image.Rect(0, 0, w.w, w.h))
	}
	u.c.clip = u.c.img.Rect
	u.W, u.H = int(float64(w.w)/u.Scale), int(float64(w.h)/u.Scale)
	u.c.fill(u.c.img.Rect, u.T.Back)
	u.last, u.order = u.order, u.order[:0]
	w.o.Frame(u)
}

// draw gives the input to a frame, draws again while that changes things, and shows the result.
func (w *Window) draw() error {
	u := w.u
	if k := u.key; k != nil && k.Name == "Tab" && len(u.order) > 0 {
		i := slices.Index(u.order, u.focus)
		if k.Shift {
			i = (max(i, 0) - 1 + len(u.order)) % len(u.order)
		} else {
			i = (i + 1) % len(u.order)
		}
		u.focus, u.key = u.order[i], nil
		delete(u.edits, u.focus) // the cursor goes to the end
	}
	for range 4 {
		u.again = false
		w.frame()
		// what nobody took is gone
		u.clicked, u.key, u.paste, u.wheel = false, nil, "", 0
		if !u.again {
			break
		}
	}
	return w.x.put(w.id, w.gc, u.c.img)
}

// Run draws and handles the window until it is closed.
func (w *Window) Run() {
	defer close(w.done)
	defer w.x.c.Close()
	u := w.u
	u.Copy = func(s string) {
		w.copied = s
		w.x.send(22, 0, words(w.id, w.clipboard, 0), nil) // the clipboard is ours
	}
	// a slow tick redraws what the passing of time changes
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-w.quit:
			w.x.send(4, 0, words(w.id), nil)
			return
		case <-w.raise:
			w.x.send(8, 0, words(w.id), nil)
			active := []byte{33, 32, 0, 0}
			active = append(active, words(w.id, w.x.atom("_NET_ACTIVE_WINDOW"), 2, 0, 0, 0, 0)...)
			w.x.send(25, 0, append(words(w.x.root, 0x180000), active...), nil)
			w.x.send(12, 0, words(w.id, 0x40, 0), nil) // on top
		case <-w.poke:
			if w.draw() != nil {
				return
			}
		case <-tick.C:
			if w.draw() != nil {
				return
			}
		case <-w.x.more:
			events, err := w.x.events()
			dirty := false
			for i, e := range events {
				switch e[0] & 0x7f {
				case 12: // exposed
					dirty = dirty || le.Uint16(e[16:]) == 0
				case 22: // size
					nw, nh := int(le.Uint16(e[20:])), int(le.Uint16(e[22:]))
					if nw != w.w || nh != w.h {
						w.w, w.h, dirty = max(nw, 1), max(nh, 1), true
					}
				case 6: // moved: only the last of a run matters
					u.mouse = image.Pt(int(int16(le.Uint16(e[24:]))), int(int16(le.Uint16(e[26:]))))
					if i+1 == len(events) || events[i+1][0]&0x7f != 6 {
						dirty = true
					}
				case 8: // left
					u.mouse, dirty = image.Pt(-1, -1), true
				case 4, 5:
					u.mouse = image.Pt(int(int16(le.Uint16(e[24:]))), int(int16(le.Uint16(e[26:]))))
					press := e[0]&0x7f == 4
					switch e[1] {
					case 1:
						if press {
							u.down, u.held = u.mouse, true
							continue
						}
						u.clicked, u.held = u.held, false
						before := u.focus
						if err := w.draw(); err != nil {
							return
						}
						if u.focus != before {
							dirty = true
						}
					case 2:
						if press {
							w.x.send(24, 0, words(w.id, 1, w.utf8, w.target, 0), nil) // the selection
						}
					case 4, 5:
						if press {
							u.wheel = 1
							if e[1] == 4 {
								u.wheel = -1
							}
							if w.draw() != nil {
								return
							}
						}
					}
				case 2: // a key
					k, ok := w.keys.key(e[1], le.Uint16(e[28:]))
					if !ok {
						continue
					}
					if k.Ctrl && (k.Rune == 'v' || k.Rune == 'V') || k.Shift && k.Name == "Insert" {
						w.x.send(24, 0, words(w.id, w.clipboard, w.utf8, w.target, 0), nil)
						continue
					}
					if k.Ctrl && (k.Rune == 'w' || k.Rune == 'q') {
						w.Close()
						continue
					}
					u.key = &k
					if w.draw() != nil {
						return
					}
				case 31: // what was asked of the selection is here
					if le.Uint32(e[20:]) != 0 {
						u.paste = string(w.x.property(w.id, w.target, true))
						if w.draw() != nil {
							return
						}
					}
				case 30: // somebody wants what we copied
					w.answer(e)
				case 33:
					if le.Uint32(e[12:]) == w.wmDelete {
						w.Close()
					}
				case 34: // the layout changed
					w.keys = w.x.keyboard()
				case 17:
					return
				}
			}
			if dirty && w.draw() != nil {
				return
			}
			if err != nil {
				return
			}
		}
	}
}

// answer hands the copied text to whoever pastes it.
func (w *Window) answer(e []byte) {
	requestor, selection, target, property := le.Uint32(e[12:]), le.Uint32(e[16:]), le.Uint32(e[20:]), le.Uint32(e[24:])
	if property == 0 {
		property = target
	}
	if target == w.utf8 || target == atomString {
		w.x.setProperty(requestor, property, target, 8, []byte(w.copied))
	} else {
		property = 0
	}
	reply := append([]byte{31, 0, 0, 0}, words(le.Uint32(e[4:]), requestor, selection, target, property, 0, 0)...)
	w.x.send(25, 0, append(words(requestor, 0), reply...), nil)
}
