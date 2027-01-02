//go:build linux || windows || darwin

package window

import (
	"image"
	"image/color"
	"math"
	"strings"
)

// The controls are drawn anew for every event, and each says at once whether it was used.  Positions and sizes are in
// points: pixels at the desktop's normal scale.

// Theme is the colours.
type Theme struct {
	Back, Card, Line, Text, Dim, Accent, OnAccent, Hover, Field, Good, Warn, Bad color.RGBA
}

func rgb(v uint32) color.RGBA { return color.RGBA{byte(v >> 16), byte(v >> 8), byte(v), 255} }

var (
	Light = Theme{rgb(0xf3f4f6), rgb(0xffffff), rgb(0xdde1e7), rgb(0x1c2128), rgb(0x68707d), rgb(0x2b7dd8), rgb(0xffffff), rgb(0xeef1f5), rgb(0xffffff),
		rgb(0x22a06b), rgb(0xd9780d), rgb(0xd13b3b)}
	Dark = Theme{rgb(0x1b1e23), rgb(0x25292f), rgb(0x383e47), rgb(0xe8eaed), rgb(0x9aa1ab), rgb(0x3d8fe6), rgb(0xffffff), rgb(0x313640), rgb(0x1f2228),
		rgb(0x3cc288), rgb(0xf0a03c), rgb(0xf06565)}
)

// Rect is a place in points.
type Rect struct{ X, Y, W, H int }

// Style is how a button looks.
type Style int

const (
	Normal Style = iota
	Primary
	Danger
)

type edit struct {
	cursor int // in characters
	all    bool
}

// UI is what a frame draws with.
type UI struct {
	c     canvas
	T     Theme
	Scale float64
	W, H  int // of the window, in points

	mouse    image.Point // in pixels
	down     image.Point // where the button went down
	held     bool
	clicked  bool // the button came up in this frame
	right    bool // the right button was pressed
	menu     *popup
	picked   *picked // the line of a menu that was chosen, until its owner asks
	key      *Key
	paste    string
	wheel    int
	focus    string
	order    []string // what can take the focus, as drawn
	last     []string
	edits    map[string]*edit
	scroll   map[string]int
	again    bool // something changed: draw once more
	Copy     func(string)
	outer    image.Rectangle
	scrolled string
	drag     string // the scrolling part whose bar is held
	grab     int    // how far down the bar it was taken hold of, in pixels
}

func (u *UI) px(v int) int { return int(math.Round(float64(v) * u.Scale)) }

func (u *UI) rect(r Rect) image.Rectangle {
	return image.Rect(u.px(r.X), u.px(r.Y), u.px(r.X+r.W), u.px(r.Y+r.H))
}

func (u *UI) over(r image.Rectangle) bool { return u.mouse.In(r) && u.mouse.In(u.c.clip) }

// used marks that what is shown has changed.
func (u *UI) used() { u.again = true }

// hit: the button was pressed and let go on r.
func (u *UI) hit(r image.Rectangle) bool {
	if u.clicked && u.over(r) && u.down.In(r) {
		u.clicked = false
		u.used()
		return true
	}
	return false
}

// Focus puts the keyboard on a control; "" takes it away.
func (u *UI) Focus(id string) { u.focus = id; u.used() }

// press: the focused control was activated from the keyboard.
func (u *UI) press(id string) bool {
	if u.focus == id && u.key != nil && (u.key.Name == "Enter" || u.key.Rune == ' ') {
		u.key = nil
		u.used()
		return true
	}
	return false
}

func (u *UI) Fill(r Rect, col color.RGBA)           { u.c.fill(u.rect(r), col) }
func (u *UI) Round(r Rect, rad int, col color.RGBA) { u.c.round(u.rect(r), u.px(rad), col) }
func (u *UI) Border(r Rect, rad int, col color.RGBA) {
	u.c.border(u.rect(r), u.px(rad), max(1, u.Scale), col)
}
func (u *UI) Card(r Rect) { u.Round(r, 10, u.T.Card); u.Border(r, 10, u.T.Line) }
func (u *UI) Width(s string, size int, bold bool) int {
	return int(math.Ceil(float64(u.c.width(s, float64(size)*u.Scale, bold)) / u.Scale))
}

// Text writes s with its top left at (x, y).
func (u *UI) Text(x, y int, s string, size int, bold bool, col color.RGBA) {
	u.c.text(u.px(x), u.px(y), s, float64(size)*u.Scale, bold, col)
}

// Fit shortens s to w points, cutting its end, or its start if keepEnd (for paths).
func (u *UI) Fit(s string, w, size int, bold, keepEnd bool) string {
	if u.Width(s, size, bold) <= w {
		return s
	}
	r := []rune(s)
	for len(r) > 0 {
		if keepEnd {
			r = r[1:]
		} else {
			r = r[:len(r)-1]
		}
		out := string(r) + "…"
		if keepEnd {
			out = "…" + string(r)
		}
		if u.Width(out, size, bold) <= w {
			return out
		}
	}
	return "…"
}

// Paragraph writes s broken into lines of at most w points and gives the height it took.
func (u *UI) Paragraph(x, y, w int, s string, size int, col color.RGBA) int {
	line := size * 3 / 2
	n := 0
	for _, part := range strings.Split(s, "\n") {
		cur := ""
		for _, word := range strings.Fields(part) {
			next := strings.TrimPrefix(cur+" "+word, " ")
			if cur != "" && u.Width(next, size, false) > w {
				u.Text(x, y+n*line, cur, size, false, col)
				n++
				next = word
			}
			cur = next
		}
		u.Text(x, y+n*line, u.Fit(cur, w, size, false, false), size, false, col)
		n++
	}
	return n * line
}

// ButtonWidth is how wide a button with this label is.
func (u *UI) ButtonWidth(label string) int { return u.Width(label, 14, true) + 32 }

// Button draws a button and says whether it was used.
func (u *UI) Button(id string, r Rect, label string, style Style, enabled bool) bool {
	p := u.rect(r)
	back, fore, line := u.T.Card, u.T.Text, u.T.Line
	switch style {
	case Primary:
		back, fore, line = u.T.Accent, u.T.OnAccent, u.T.Accent
	case Danger:
		fore, line = u.T.Bad, u.T.Bad
	}
	if enabled {
		u.order = append(u.order, id)
		if u.over(p) {
			if style == Primary {
				back = mix(back, rgb(0), 0.12)
			} else {
				back = u.T.Hover
			}
		}
	} else {
		fore, line, back = mix(fore, u.T.Card, 0.55), mix(line, u.T.Card, 0.55), mix(back, u.T.Card, 0.55)
	}
	u.Round(r, 7, back)
	u.Border(r, 7, line)
	if u.focus == id && enabled {
		u.c.border(p.Inset(-u.px(3)), u.px(9), 2*u.Scale, mix(u.T.Accent, u.T.Back, 0.35))
	}
	u.Text(r.X+(r.W-u.Width(label, 14, true))/2, r.Y+(r.H-19)/2, label, 14, true, fore)
	return enabled && (u.hit(p) || u.press(id))
}

// Check is a box that is ticked or not; true: it was clicked.
func (u *UI) Check(id string, x, y int, label string, on bool) bool {
	r := Rect{x, y, 28 + u.Width(label, 14, false), 22}
	p := u.rect(r)
	u.order = append(u.order, id)
	box := Rect{x, y + 2, 18, 18}
	if on {
		u.Round(box, 5, u.T.Accent)
		u.c.stroke(u.px(box.X), u.px(box.Y), u.px(18), 2.2*u.Scale, u.T.OnAccent, [2]float64{24, 52}, [2]float64{43, 70}, [2]float64{77, 33})
	} else {
		u.Round(box, 5, u.T.Field)
		u.Border(box, 5, u.T.Dim)
	}
	if u.focus == id {
		u.c.border(u.rect(box).Inset(-u.px(3)), u.px(7), 2*u.Scale, mix(u.T.Accent, u.T.Back, 0.35))
	}
	u.Text(x+28, y+1, label, 14, false, u.T.Text)
	return u.hit(p) || u.press(id)
}

// Option is one row of a list to pick one from; true: it was picked.
func (u *UI) Option(id string, r Rect, label string, on bool) bool {
	p := u.rect(r)
	u.order = append(u.order, id)
	switch {
	case on:
		u.Round(r, 6, mix(u.T.Accent, u.T.Card, 0.82))
	case u.over(p):
		u.Round(r, 6, u.T.Hover)
	}
	if u.focus == id {
		u.Border(r, 6, u.T.Accent)
	}
	dot := Rect{r.X + 10, r.Y + (r.H-16)/2, 16, 16}
	u.Round(dot, 8, u.T.Field)
	if on {
		u.Round(dot, 8, u.T.Accent)
		u.Round(Rect{dot.X + 5, dot.Y + 5, 6, 6}, 3, u.T.OnAccent)
	} else {
		u.Border(dot, 8, u.T.Dim)
	}
	u.Text(r.X+36, r.Y+(r.H-19)/2, u.Fit(label, r.W-44, 14, false, true), 14, false, u.T.Text)
	return u.hit(p) || u.press(id)
}

// Field is a line of text to type into.  changed: the text is not what it was; entered: Enter was pressed in it.
func (u *UI) Field(id string, r Rect, value *string, hint string, secret bool) (changed, entered bool) {
	p := u.rect(r)
	u.order = append(u.order, id)
	text := []rune(*value)
	e := u.edits[id]
	if e == nil {
		e = &edit{cursor: len(text)}
		u.edits[id] = e
	}
	e.cursor = min(e.cursor, len(text))
	shown := func(t []rune) string {
		if secret {
			return strings.Repeat("•", len(t))
		}
		return string(t)
	}
	inner := r.W - 20
	// how far the text is moved left so that the cursor stays in sight
	offset := func() int {
		if u.focus != id {
			return 0
		}
		return max(0, u.Width(shown(text[:e.cursor]), 14, false)-inner+2)
	}
	if u.clicked && u.over(p) && u.down.In(p) {
		at := float64(u.mouse.X-p.Min.X)/u.Scale - 10 + float64(offset())
		u.clicked = false
		u.focus, e.all = id, false
		e.cursor = len(text)
		for i := range text {
			if float64(u.Width(shown(text[:i+1]), 14, false))-float64(u.Width(shown(text[i:i+1]), 14, false))/2 > at {
				e.cursor = i
				break
			}
		}
		u.used()
	}
	insert := func(s []rune) {
		if e.all {
			text, e.cursor, e.all = nil, 0, false
		}
		if len(text)+len(s) > 4096 {
			return
		}
		text = append(text[:e.cursor:e.cursor], append(append([]rune(nil), s...), text[e.cursor:]...)...)
		e.cursor += len(s)
		changed = true
	}
	if u.focus == id {
		if u.paste != "" {
			line, _, _ := strings.Cut(strings.TrimRight(u.paste, "\r\n"), "\n")
			insert([]rune(line))
			u.paste = ""
			u.used()
		}
		if k := u.key; k != nil && k.Name != "Tab" && k.Name != "Escape" {
			u.key = nil
			u.used()
			switch {
			case k.Name == "Enter":
				entered = true
			case k.Ctrl && (k.Rune == 'a' || k.Rune == 'A'):
				e.all = true
			case k.Ctrl && (k.Rune == 'c' || k.Rune == 'C'):
				if !secret && u.Copy != nil {
					u.Copy(string(text))
				}
			case k.Ctrl && (k.Rune == 'u' || k.Rune == 'U'):
				text, e.cursor, changed = nil, 0, true
			case k.Ctrl:
			case k.Name == "BackSpace" || k.Name == "Delete":
				switch {
				case e.all:
					text, e.cursor, e.all, changed = nil, 0, false, true
				case k.Name == "BackSpace" && e.cursor > 0:
					text = append(text[:e.cursor-1:e.cursor-1], text[e.cursor:]...)
					e.cursor--
					changed = true
				case k.Name == "Delete" && e.cursor < len(text):
					text = append(text[:e.cursor:e.cursor], text[e.cursor+1:]...)
					changed = true
				}
			case k.Name == "Left":
				e.cursor, e.all = max(0, e.cursor-1), false
			case k.Name == "Right":
				e.cursor, e.all = min(len(text), e.cursor+1), false
			case k.Name == "Home":
				e.cursor, e.all = 0, false
			case k.Name == "End":
				e.cursor, e.all = len(text), false
			case k.Rune != 0:
				insert([]rune{k.Rune})
			}
		}
	}
	if changed {
		*value = string(text)
	}
	u.Round(r, 7, u.T.Field)
	if u.focus == id {
		u.c.border(p, u.px(7), 2*u.Scale, u.T.Accent)
	} else {
		u.Border(r, 7, u.T.Line)
	}
	old := u.c.clip
	u.c.clip = old.Intersect(u.rect(Rect{r.X + 8, r.Y, r.W - 16, r.H}))
	x, y := r.X+10-offset(), r.Y+(r.H-19)/2
	if len(text) == 0 {
		u.Text(x, y, hint, 14, false, mix(u.T.Dim, u.T.Field, 0.3))
	}
	if u.focus == id && e.all && len(text) > 0 {
		u.Fill(Rect{x, y, u.Width(shown(text), 14, false), 19}, mix(u.T.Accent, u.T.Field, 0.65))
	}
	u.Text(x, y, shown(text), 14, false, u.T.Text)
	if u.focus == id {
		u.Fill(Rect{x + u.Width(shown(text[:e.cursor]), 14, false), y + 1, 1, 17}, u.T.Text)
	}
	u.c.clip = old
	return changed, entered
}

// Tabs draws the row of tabs across the window and returns the one chosen.
func (u *UI) Tabs(y int, names []string, current int) int {
	x := 20
	for i, n := range names {
		id := "tab " + n
		r := Rect{x, y, u.Width(n, 14, true) + 28, 36}
		p := u.rect(r)
		u.order = append(u.order, id)
		col := u.T.Dim
		if i == current {
			col = u.T.Accent
		} else if u.over(p) {
			col = u.T.Text
			u.Round(Rect{r.X, r.Y + 3, r.W, 28}, 6, u.T.Hover)
		}
		if u.focus == id {
			u.Border(Rect{r.X, r.Y + 3, r.W, 28}, 6, u.T.Accent)
		}
		u.Text(r.X+14, r.Y+7, n, 14, true, col)
		if i == current {
			u.Round(Rect{r.X + 8, r.Y + 33, r.W - 16, 3}, 1, u.T.Accent)
		}
		if u.hit(p) || u.press(id) {
			current = i
		}
		x += r.W + 4
	}
	u.Fill(Rect{0, y + 36, u.W, 1}, u.T.Line)
	return current
}

// Scroll starts a part that scrolls within r; draw from the returned y and give End the y reached.
func (u *UI) Scroll(id string, r Rect) (y int, end func(bottom int)) {
	old := u.c.clip
	u.c.clip = old.Intersect(u.rect(r))
	off := u.scroll[id]
	return r.Y - off, func(bottom int) {
		height := bottom + off - r.Y
		most := max(0, height-r.H)
		now := off
		// a list that cannot move further leaves the wheel to what is around it
		if u.wheel != 0 && u.over(u.rect(r)) && (u.wheel < 0 && now > 0 || u.wheel > 0 && now < most) {
			now += u.wheel * 48
			u.wheel = 0
		}
		if most > 0 {
			now = u.scrollBar(id, r, max(0, min(now, most)), most, height)
		}
		now = max(0, min(now, most))
		if now != u.scroll[id] {
			u.scroll[id] = now
			u.used()
		}
		if most > 0 {
			u.Round(thumb(r, now, most, height), 2, mix(u.T.Dim, u.T.Back, 0.4))
		}
		u.c.clip = old
	}
}

// thumb is where the bar of a scrolling part stands, when it has moved now of most and holds height.
func thumb(r Rect, now, most, height int) Rect {
	bar := max(24, r.H*r.H/height)
	return Rect{r.X + r.W - 7, r.Y + (r.H-bar)*now/most, 4, bar}
}

// scrollBar lets the mouse move a scrolling part by its bar: dragged, or a page at a time by a click above or below it.
// It is taken hold of over a strip wider than it is drawn.  What is returned is how far the part is then moved.
func (u *UI) scrollBar(id string, r Rect, now, most, height int) int {
	strip := u.rect(Rect{r.X + r.W - 12, r.Y, 12, r.H})
	track, at := u.rect(r), u.rect(thumb(r, now, most, height))
	taken := u.down.In(strip) && u.down.In(u.c.clip)
	if u.drag == "" && u.held && taken && u.down.Y >= at.Min.Y && u.down.Y < at.Max.Y {
		u.drag, u.grab = id, u.down.Y-at.Min.Y
	}
	switch {
	case u.drag == id:
		// (-1,-1): Linux and Windows say the mouse left the window; the bar stays until it is seen again
		if room := track.Dy() - at.Dy(); room > 0 && u.mouse != (image.Point{X: -1, Y: -1}) {
			top := max(0, min(u.mouse.Y-u.grab-track.Min.Y, room))
			now = (top*most + room/2) / room
		}
		if !u.held { // let go: that was no click on anything else
			u.drag, u.clicked = "", false
		}
	case u.clicked && taken && u.over(strip):
		page := max(48, r.H-48) // some of what was seen stays in sight
		switch {
		case u.mouse.Y < at.Min.Y:
			now -= page
		case u.mouse.Y >= at.Max.Y:
			now += page
		}
		u.clicked = false
	}
	return now
}

// Escape says whether Escape was pressed, and takes the key.
func (u *UI) Escape() bool {
	if u.key == nil || u.key.Name != "Escape" {
		return false
	}
	u.key = nil
	u.used()
	return true
}

// ScrollTop goes back to the start of a scrolling part.
func (u *UI) ScrollTop(id string) { delete(u.scroll, id) }

// Sign draws a round badge: "ok" a tick, "paused" two bars, "attention" an exclamation mark, "busy" two arrows,
// "folder" a folder.
func (u *UI) Sign(kind string, x, y, size int, col color.RGBA) {
	r := Rect{x, y, size, size}
	u.Round(r, size/2, mix(col, u.T.Card, 0.82))
	px, py, s := u.px(x), u.px(y), u.px(size)
	w := float64(s) * 0.075
	line := func(pts ...[2]float64) { u.c.stroke(px, py, s, w, col, pts...) }
	switch kind {
	case "ok":
		line([2]float64{28, 52}, [2]float64{43, 67}, [2]float64{73, 36})
	case "paused":
		line([2]float64{40, 33}, [2]float64{40, 67})
		line([2]float64{60, 33}, [2]float64{60, 67})
	case "attention":
		line([2]float64{50, 28}, [2]float64{50, 56})
		line([2]float64{50, 70}, [2]float64{50, 70.5})
	case "busy":
		arc := func(from float64) [][2]float64 {
			var p [][2]float64
			for i := 0; i < 13; i++ {
				a := (from + float64(i)*11) * math.Pi / 180
				p = append(p, [2]float64{50 + 21*math.Cos(a), 50 + 21*math.Sin(a)})
			}
			return p
		}
		line(arc(200)...)
		line(arc(20)...)
		line([2]float64{73, 34}, [2]float64{70, 45}, [2]float64{59, 42})
		line([2]float64{27, 66}, [2]float64{30, 55}, [2]float64{41, 58})
	case "folder":
		line([2]float64{26, 34}, [2]float64{42, 34}, [2]float64{49, 41}, [2]float64{74, 41}, [2]float64{74, 67}, [2]float64{26, 67}, [2]float64{26, 34})
	}
}

// Logo is the app's mark: a blue disc with a ring of two arrows.
func (u *UI) Logo(x, y, size int) {
	u.Round(Rect{x, y, size, size}, size/2, u.T.Accent)
	px, py, s := u.px(x), u.px(y), u.px(size)
	arc := func(from, to float64) {
		var p [][2]float64
		for i := 0; i < 17; i++ {
			a := (from + (to-from)*float64(i)/16) * math.Pi / 180
			p = append(p, [2]float64{50 + 25*math.Cos(a), 50 + 25*math.Sin(a)})
		}
		u.c.stroke(px, py, s, float64(s)*0.1, u.T.OnAccent, p...)
	}
	arc(200, 325)
	arc(20, 145)
	head := func(sign float64) {
		u.c.shape(image.Rect(px, py, px+s, py+s), u.T.OnAccent, func(ra *raster) {
			k := float64(s) / 100
			at := func(x, y float64) point { return point{(50 + sign*x) * k, (50 + sign*y) * k} }
			ra.polygon([]point{at(12, -11), at(36, -13), at(27, 9)})
		})
	}
	head(1)
	head(-1)
}

// mix is a with t of b in it.
func mix(a, b color.RGBA, t float64) color.RGBA {
	m := func(x, y byte) byte { return byte(float64(x)*(1-t) + float64(y)*t) }
	return color.RGBA{m(a.R, b.R), m(a.G, b.G), m(a.B, b.B), 255}
}

// Mix is a with t of b in it.
func Mix(a, b color.RGBA, t float64) color.RGBA { return mix(a, b, t) }

// Entry is a row of a list that leads somewhere: a folder to go into.
func (u *UI) Entry(id string, r Rect, label string) bool {
	p := u.rect(r)
	u.order = append(u.order, id)
	if u.over(p) {
		u.Round(r, 6, u.T.Hover)
	}
	if u.focus == id {
		u.Border(r, 6, u.T.Accent)
	}
	s := u.px(22)
	u.c.stroke(u.px(r.X+8), u.px(r.Y+(r.H-22)/2), s, 1.6*u.Scale, u.T.Accent,
		[2]float64{14, 28}, [2]float64{38, 28}, [2]float64{48, 38}, [2]float64{86, 38}, [2]float64{86, 76}, [2]float64{14, 76}, [2]float64{14, 28})
	u.Text(r.X+40, r.Y+(r.H-19)/2, u.Fit(label, r.W-48, 14, false, false), 14, false, u.T.Text)
	return u.hit(p) || u.press(id)
}
