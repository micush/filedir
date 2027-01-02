//go:build linux || windows || darwin

package window

import (
	"image"

	"filedir/client/slices"
)

// Options describe a window.
type Options struct {
	Title, Class  string
	Width, Height int // in points
	Theme         Theme
	Icon          []uint32    // _NET_WM_ICON: width, height, ARGB pixels
	Frame         func(u *UI) // draws everything; called on the window's goroutine only
}

// frame draws once with the input there is.
func (u *UI) frame(draw func(*UI), w, h int) {
	if u.c.img == nil || u.c.img.Rect.Dx() != w || u.c.img.Rect.Dy() != h {
		u.c.img = image.NewRGBA(image.Rect(0, 0, w, h))
	}
	u.c.clip = u.c.img.Rect
	u.W, u.H = int(float64(w)/u.Scale), int(float64(h)/u.Scale)
	u.c.fill(u.c.img.Rect, u.T.Back)
	u.last, u.order = u.order, u.order[:0]
	u.withMenu(draw)
}

// paint gives the input to a frame and draws again while that changes things.
func (u *UI) paint(draw func(*UI), w, h int) {
	if k := u.key; u.menu == nil && k != nil && k.Name == "Tab" && len(u.order) > 0 {
		i := slices.Index(u.order, u.focus)
		if k.Shift {
			i = (max(i, 0) - 1 + len(u.order)) % len(u.order)
		} else {
			i = (i + 1) % len(u.order)
		}
		u.focus, u.key = u.order[i], nil
		delete(u.edits, u.focus) // the cursor goes to the end
	}
	for n := 0; n < 4; n++ {
		u.again = false
		u.frame(draw, w, h)
		// what nobody took is gone
		if !u.held {
			u.drag = "" // its part is no longer drawn, or it would have let go itself
		}
		u.clicked, u.right, u.key, u.paste, u.wheel = false, false, nil, "", 0
		if !u.again {
			break
		}
	}
}

func signal(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}
