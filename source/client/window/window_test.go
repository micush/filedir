//go:build linux

package window

import (
	"encoding/binary"
	"image"
	"os"
	"path/filepath"
	"testing"
)

func fonts(t *testing.T) *UI {
	t.Helper()
	regular, bold, err := findFonts(fontDirs())
	if err != nil {
		t.Skip(err)
	}
	u := &UI{T: Light, Scale: 1, edits: map[string]*edit{}, scroll: map[string]int{}, c: canvas{regular: regular, bold: bold, glyphs: map[glyphKey]*glyph{}}}
	u.c.img = image.NewRGBA(image.Rect(0, 0, 400, 300))
	u.c.clip = u.c.img.Rect
	return u
}

func TestText(t *testing.T) {
	u := fonts(t)
	for _, r := range "Aé@g%" { // é is made of other glyphs in most fonts
		g := u.c.glyph(r, 20, false)
		ink := 0
		for _, v := range g.mask {
			ink += int(v)
		}
		if ink == 0 || g.advance <= 0 {
			t.Errorf("%c draws nothing", r)
		}
	}
	if u.c.glyph(' ', 20, true).advance <= 0 || u.Width("ii", 14, false) >= u.Width("WW", 14, false) {
		t.Error("widths")
	}
	if got := u.Fit("/home/pat/a/very/long/path/indeed", 80, 14, false, true); u.Width(got, 14, false) > 80 || got[len(got)-6:] != "indeed" {
		t.Errorf("fit %q", got)
	}
}

// A font file that is cut short must be refused or drawn as nothing, not crash the program.
func TestBrokenFont(t *testing.T) {
	var path string
	for _, d := range fontDirs() {
		filepath.Walk(d, func(p string, i os.FileInfo, err error) error {
			if path == "" && err == nil && filepath.Ext(p) == ".ttf" {
				path = p
			}
			return nil
		})
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Skip(err)
	}
	for _, n := range []int{4, 40, len(data) / 4, len(data) / 2, len(data) - 100} {
		if f, err := parseFont(data[:n]); err == nil {
			for _, r := range "Ag1" {
				f.outline(f.index(r), 0)
				f.advance(f.index(r))
			}
		}
	}
}

func TestButtonAndField(t *testing.T) {
	u := fonts(t)
	r := Rect{10, 10, 100, 30}
	u.mouse, u.down, u.clicked = image.Pt(20, 20), image.Pt(20, 20), true
	if !u.Button("b", r, "Go", Primary, true) {
		t.Fatal("not clicked")
	}
	u.clicked, u.down = true, image.Pt(300, 200) // pressed elsewhere, let go on the button
	if u.Button("b", r, "Go", Primary, true) {
		t.Fatal("clicked")
	}
	u.clicked = false
	value := "ac"
	u.Focus("f")
	for _, k := range []Key{{Name: "Left"}, {Rune: 'b'}, {Name: "End"}, {Rune: 'd'}, {Name: "BackSpace"}, {Name: "Home"}, {Name: "Delete"}} {
		u.key = &k
		u.Field("f", r, &value, "", false)
	}
	if value != "bc" {
		t.Fatalf("%q", value)
	}
	u.paste = "x\ny"
	u.Field("f", r, &value, "", false)
	u.key = &Key{Name: "Enter"}
	if _, entered := u.Field("f", r, &value, "", false); !entered || value != "xbc" {
		t.Fatalf("%q %v", value, entered)
	}
}

func TestKeys(t *testing.T) {
	// two columns of a first layout, two of a second, two behind AltGr
	k := keyboard{min: 8, per: 6, syms: []uint32{'a', 'A', 0x010003b1, 0x01000391, 0x01000105, 0x01000104}}
	for state, want := range map[uint16]rune{0: 'a', 1: 'A', 2: 'A', 3: 'a', 1 << 13: 'α', 0x80: 'ą'} {
		if got, ok := k.key(8, state); !ok || got.Rune != want {
			t.Errorf("state %#x: %q, want %q", state, got.Rune, want)
		}
	}
	if _, ok := k.key(200, 0); ok {
		t.Error("a key that is not there")
	}
}

func TestDisplay(t *testing.T) {
	if n, a, num, err := displayAddr(":1.0"); n != "unix" || a != "/tmp/.X11-unix/X1" || num != "1" || err != nil {
		t.Error(n, a, num, err)
	}
	if _, _, _, err := displayAddr(""); err == nil {
		t.Error("no display")
	}
	entry := func(addr, num string, data byte) []byte {
		b := binary.BigEndian.AppendUint16(nil, 256)
		for _, s := range []string{addr, num, "MIT-MAGIC-COOKIE-1", string([]byte{data})} {
			b = append(binary.BigEndian.AppendUint16(b, uint16(len(s))), s...)
		}
		return b
	}
	host, _ := os.Hostname()
	file := filepath.Join(t.TempDir(), "auth")
	os.WriteFile(file, append(append(entry("elsewhere", "1", 1), entry(host, "2", 2)...), entry(host, "1", 3)...), 0o600)
	if got := cookie(file, "1"); len(got) != 1 || got[0] != 3 {
		t.Error(got)
	}
}

// A scrolling part is moved by dragging its bar, and a page at a time by clicking above or below it.
func TestScrollBar(t *testing.T) {
	u := fonts(t)
	r := Rect{0, 0, 200, 200}
	draw := func(u *UI) {
		_, end := u.Scroll("list", r)
		end(r.Y - u.scroll["list"] + 1000) // 1000 of content in 200: the bar is 40 long, and 160 is left to move it in
	}
	show := func() { u.paint(draw, 400, 300) }
	at := func(x, y int) { u.mouse = image.Pt(x, y) }
	press := func(x, y int) { at(x, y); u.down, u.held = u.mouse, true; show() }
	release := func() { u.held, u.clicked = false, true; show() }
	want := func(what string, n int) {
		t.Helper()
		if u.scroll["list"] != n {
			t.Fatalf("%s: at %d, want %d", what, u.scroll["list"], n)
		}
	}

	press(192, 10) // on the bar, a little left of what is drawn
	at(192, 90)    // half of the way
	show()
	want("dragged", 400)
	at(20, 1000) // off to the side and past the end: still held
	show()
	want("past the end", 800)
	at(195, -50)
	show()
	want("past the start", 0)
	at(-1, -1) // the mouse left the window
	show()
	want("left the window", 0)
	at(192, 90)
	show()
	at(-1, -1)
	show()
	want("left the window while dragging", 400)
	at(192, 10)
	show()
	release()
	at(195, 100)
	show()
	want("let go", 0)

	press(195, 150) // below the bar
	want("pressed only", 0)
	release()
	want("page down", 152)
	press(195, 5) // above it
	release()
	want("page up", 0)

	press(100, 100) // in the list, not on the bar
	at(100, 180)
	show()
	release()
	want("a drag elsewhere", 0)
}
