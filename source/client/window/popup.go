//go:build linux || windows || darwin

package window

import "image"

// A right-click menu, drawn over the window.

// MenuItem is one line of a right-click menu.
type MenuItem struct {
	Label            string
	Danger, Disabled bool
}

type popup struct {
	id    string
	at    image.Point // in pixels
	items []MenuItem
	on    int  // the line the keyboard is on; -1: none
	seen  bool // what it belongs to was drawn this frame
}

type picked struct {
	id string
	i  int
}

// Menu gives r a right-click menu, also opened by Enter or space when r has the keyboard, and says which line was chosen;
// -1: none.
func (u *UI) Menu(id string, r Rect, items []MenuItem) int {
	p := u.rect(r)
	u.order = append(u.order, id)
	key := u.press(id)
	if u.menu == nil && (u.right && u.over(p) || key) {
		at := u.mouse
		if key {
			at = image.Pt(p.Min.X+u.px(80), p.Min.Y+u.px(20))
		}
		u.menu = &popup{id: id, at: at, on: -1}
		if key {
			u.menu.on = 0
		}
		u.right = false
		u.used()
	}
	if u.menu != nil && u.menu.id == id {
		u.menu.items, u.menu.seen = items, true
	}
	if u.focus == id {
		u.Border(r, 10, u.T.Accent)
	}
	if u.picked != nil && u.picked.id == id {
		i := u.picked.i
		u.picked = nil
		if i < len(items) && !items[i].Disabled {
			return i
		}
	}
	return -1
}

// withMenu draws a frame with the menu, if one is open, over it: while it is, the input is the menu's alone.
func (u *UI) withMenu(draw func(*UI)) {
	if u.menu != nil && (u.right || u.wheel != 0) {
		u.menu = nil // a right-click elsewhere opens that one's
		u.used()
	}
	if u.menu == nil {
		draw(u)
		if u.menu != nil {
			u.drawMenu(false, nil)
		}
		return
	}
	mouse, clicked, key := u.mouse, u.clicked, u.key
	u.menu.seen = false
	u.mouse, u.clicked, u.key = image.Pt(-1, -1), false, nil
	draw(u)
	u.mouse = mouse
	if !u.menu.seen {
		u.menu = nil
		u.used()
		return
	}
	u.drawMenu(clicked, key)
}

func (u *UI) drawMenu(clicked bool, key *Key) {
	m := u.menu
	const row = 32
	w := 140
	for _, it := range m.items {
		w = max(w, u.Width(it.Label, 14, false)+40)
	}
	h := len(m.items)*row + 8
	x := max(4, min(int(float64(m.at.X)/u.Scale), u.W-w-4))
	y := max(4, min(int(float64(m.at.Y)/u.Scale), u.H-h-4))
	u.c.clip = u.c.img.Rect
	r := Rect{x, y, w, h}
	u.Round(r, 8, u.T.Card)
	u.Border(r, 8, u.T.Line)

	if key != nil {
		step := 0
		switch {
		case key.Name == "Down" || key.Name == "Tab" && !key.Shift:
			step = 1
		case key.Name == "Up" || key.Name == "Tab":
			step = -1
		case key.Name == "Escape":
			u.menu = nil
			u.used()
			return
		}
		if step != 0 && len(m.items) > 0 {
			if m.on < 0 && step < 0 {
				m.on = 0
			}
			m.on = (m.on + step + len(m.items)) % len(m.items)
			u.used()
		}
	}
	choose := -1
	if key != nil && (key.Name == "Enter" || key.Rune == ' ') {
		choose = m.on
	}
	for i, it := range m.items {
		ir := Rect{x + 4, y + 4 + i*row, w - 8, row}
		p := u.rect(ir)
		if !it.Disabled && (u.mouse.In(p) || i == m.on) {
			u.Round(ir, 6, u.T.Hover)
		}
		col := u.T.Text
		if it.Danger {
			col = u.T.Bad
		}
		if it.Disabled {
			col = mix(col, u.T.Card, 0.55)
		}
		u.Text(ir.X+12, ir.Y+(row-19)/2, it.Label, 14, false, col)
		if clicked && u.mouse.In(p) {
			choose = i
		}
	}
	switch {
	case choose >= 0 && choose < len(m.items) && !m.items[choose].Disabled:
		u.picked, u.menu = &picked{m.id, choose}, nil
		u.used()
	case clicked && !u.mouse.In(u.rect(r)):
		u.menu = nil
		u.used()
	}
}
