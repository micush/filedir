//go:build linux

package window

import (
	"image"
	"testing"
)

func TestMenu(t *testing.T) {
	u := fonts(t)
	got, under := -1, 0
	items := []MenuItem{{Label: "Open"}, {Label: "Edit"}, {Label: "Delete", Disabled: true}}
	draw := func(u *UI) {
		if u.Button("b", Rect{10, 40, 200, 30}, "under", Normal, true) {
			under++
		}
		if i := u.Menu("card", Rect{0, 0, 400, 100}, items); i >= 0 {
			got = i
		}
	}
	frame := func() { u.paint(draw, 600, 400) }
	click := func(x, y int) {
		u.mouse, u.down, u.clicked = image.Pt(x, y), image.Pt(x, y), true
		frame()
	}
	right := func(x, y int) { u.mouse, u.right = image.Pt(x, y), true; frame() }
	key := func(name string) { u.key = &Key{Name: name}; frame() }

	frame()
	right(20, 20)
	if u.menu == nil {
		t.Fatal("did not open")
	}
	click(40, 20+4+32+10) // the second line, over the button underneath
	if got != 1 || under != 0 || u.menu != nil {
		t.Fatal(got, under, u.menu)
	}
	got = -1
	right(20, 20)
	click(40, 20+4+64+10) // a line that cannot be chosen
	if got != -1 || u.menu == nil {
		t.Fatal(got, u.menu)
	}
	click(500, 300)
	if u.menu != nil || under != 0 {
		t.Fatal("did not close")
	}
	right(500, 300)
	if u.menu != nil {
		t.Fatal("opened off the card")
	}
	right(20, 20)
	key("Down")
	key("Enter")
	if got != 0 {
		t.Fatal(got)
	}
	right(20, 20)
	key("Escape")
	if u.menu != nil {
		t.Fatal("Escape")
	}
}
