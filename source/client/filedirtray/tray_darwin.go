package main

// The icon in the menu bar and its menu.

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"filedir/client/cocoa"
)

type tray struct {
	c        *shell
	activate func()
	menu     func() []item

	mu    sync.Mutex
	state string
	tip   string

	// the rest belongs to the first thread
	status, chosen cocoa.ID // the status item, and the list each chosen menu item is put in
	images         map[string]cocoa.ID
	items          []item
	shown, drawn   string
	looked         time.Time
}

// image is the icon for a state.
func (t *tray) image(state string) cocoa.ID {
	if img := t.images[state]; img != 0 {
		return img
	}
	const size = 36 // shown at half that, sharp on a Retina screen
	argb := icon(size, state)[2].([]byte)
	px := make([]byte, len(argb))
	for i := 0; i < len(argb); i += 4 {
		a := int(argb[i])
		px[i], px[i+1], px[i+2], px[i+3] = byte(int(argb[i+1])*a/255), byte(int(argb[i+2])*a/255), byte(int(argb[i+3])*a/255), argb[i]
	}
	picture := cocoa.Image(px, size, size)
	defer cocoa.ReleaseImage(picture)
	img, _ := cocoa.MsgF(cocoa.Msg(cocoa.Class("NSImage"), "alloc"), "initWithCGImage:size:", []uintptr{picture}, size/2, size/2)
	if t.images == nil {
		t.images = map[string]cocoa.ID{}
	}
	t.images[state] = img
	return img
}

// Without a method of our own for AppKit to call, each menu item is given a list as its target and "add" as its
// action: choosing one puts it in the list, which is looked at on every turn of the loop.
func (t *tray) start() error {
	cocoa.Sync(func() {
		cocoa.App()
		bar := cocoa.Msg(cocoa.Class("NSStatusBar"), "systemStatusBar")
		const square = -2
		item, _ := cocoa.MsgF(bar, "statusItemWithLength:", nil, square)
		t.status = cocoa.Msg(item, "retain")
		t.chosen = cocoa.New("NSMutableArray")
		t.refresh()
		cocoa.Each(t.turn)
	})
	return nil
}

func (t *tray) register() bool { return t.status != 0 }

func (t *tray) set(state, tip string) {
	t.mu.Lock()
	t.state, t.tip = state, tip
	t.mu.Unlock()
}

func (t *tray) remove() {
	cocoa.Sync(func() {
		cocoa.Msg(cocoa.Msg(cocoa.Class("NSStatusBar"), "systemStatusBar"), "removeStatusItem:", t.status)
		t.status = 0
	})
}

// turn runs what was chosen and keeps the icon and the menu up to date.
func (t *tray) turn() {
	if n := cocoa.Msg(t.chosen, "count"); n > 0 {
		for i := uintptr(0); i < n; i++ {
			id := int32(cocoa.Msg(cocoa.Msg(t.chosen, "objectAtIndex:", i), "tag"))
			for _, it := range t.items {
				if it.id == id && it.enabled && it.run != nil {
					go it.run()
				}
			}
		}
		cocoa.Msg(t.chosen, "removeAllObjects")
		t.looked = time.Time{}
	}
	t.mu.Lock()
	changed := t.state+"\x00"+t.tip != t.drawn
	t.mu.Unlock()
	if changed || time.Since(t.looked) > time.Second {
		t.refresh()
	}
}

func (t *tray) refresh() {
	if t.status == 0 {
		return
	}
	t.looked = time.Now()
	t.mu.Lock()
	state, tip := t.state, t.tip
	t.mu.Unlock()
	button := cocoa.Msg(t.status, "button")
	if now := state + "\x00" + tip; now != t.drawn {
		t.drawn = now
		cocoa.Msg(button, "setImage:", t.image(state))
		cocoa.Msg(button, "setToolTip:", cocoa.String(title+": "+tip))
	}
	items := t.menu()
	var sig strings.Builder
	for _, i := range items {
		fmt.Fprint(&sig, i.id, i.label, i.sep, i.enabled, i.check, "\x00")
	}
	t.items = items
	if sig.String() == t.shown {
		return // a menu that is open is not swapped for nothing
	}
	t.shown = sig.String()
	menu := cocoa.New("NSMenu")
	defer cocoa.Msg(menu, "release")
	cocoa.Msg(menu, "setAutoenablesItems:", 0)
	for _, i := range items {
		if i.sep {
			cocoa.Msg(menu, "addItem:", cocoa.Msg(cocoa.Class("NSMenuItem"), "separatorItem"))
			continue
		}
		m := cocoa.Msg(cocoa.Msg(cocoa.Class("NSMenuItem"), "alloc"), "initWithTitle:action:keyEquivalent:",
			cocoa.String(i.label), cocoa.Sel("addObject:"), cocoa.String(""))
		cocoa.Msg(m, "setTarget:", t.chosen)
		cocoa.Msg(m, "setTag:", uintptr(i.id))
		on, enabled := uintptr(0), uintptr(0)
		if i.check == 2 {
			on = 1
		}
		if i.enabled {
			enabled = 1
		}
		cocoa.Msg(m, "setState:", on)
		cocoa.Msg(m, "setEnabled:", enabled)
		cocoa.Msg(menu, "addItem:", m)
		cocoa.Msg(m, "release")
	}
	cocoa.Msg(t.status, "setMenu:", menu)
}
