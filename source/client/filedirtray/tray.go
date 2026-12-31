//go:build linux

package main

import (
	"fmt"
	"os"
	"strings"
	"sync"

	"filedir/client/dbus"
)

// The icon is a StatusNotifierItem and its menu a com.canonical.dbusmenu: KDE shows both itself, GNOME with the
// AppIndicator extension.

const (
	sniIface   = "org.kde.StatusNotifierItem"
	sniPath    = dbus.ObjectPath("/StatusNotifierItem")
	menuPath   = dbus.ObjectPath("/MenuBar")
	menuIface  = "com.canonical.dbusmenu"
	watcherBus = "org.kde.StatusNotifierWatcher"
)

// item is one line of the menu.
type item struct {
	id      int32
	label   string
	sep     bool
	enabled bool
	check   int // 0: no box, 1: clear, 2: ticked
	run     func()
}

type tray struct {
	c        *dbus.Conn
	name     string
	activate func()
	menu     func() []item

	mu    sync.Mutex
	state string
	tip   string
	rev   uint32
}

func (t *tray) start() error {
	t.name = fmt.Sprintf("org.kde.StatusNotifierItem-%d-1", os.Getpid())
	t.c.Export(sniPath, dbus.Object{Methods: t.sniCall, Properties: t.sniProps, Introspect: sniXML})
	t.c.Export(menuPath, dbus.Object{Methods: t.menuCall, Properties: menuProps, Introspect: menuXML})
	if _, err := t.c.RequestName(t.name); err != nil {
		return err
	}
	// a panel that restarts has forgotten its icons
	return t.c.Signals("type='signal',sender='org.freedesktop.DBus',member='NameOwnerChanged',arg0='"+watcherBus+"'", func(m *dbus.Message) {
		if m.Member == "NameOwnerChanged" && len(m.Body) == 3 && m.Body[0] == watcherBus && m.Body[2] != "" {
			t.register()
		}
	})
}

// register shows the icon; false: this desktop has no place for it.
func (t *tray) register() bool {
	_, err := t.c.Call(watcherBus, "/StatusNotifierWatcher", watcherBus, "RegisterStatusNotifierItem", "s", t.name)
	return err == nil
}

// set changes what the icon shows and tells the panel to read the menu again.
func (t *tray) set(state, tip string) {
	t.mu.Lock()
	icon, text := state != t.state, tip != t.tip
	t.state, t.tip = state, tip
	t.rev++
	rev := t.rev
	t.mu.Unlock()
	if icon {
		t.c.Emit(sniPath, sniIface, "NewIcon", "")
		t.c.Emit(sniPath, sniIface, "NewStatus", "s", status(state))
	}
	if text {
		t.c.Emit(sniPath, sniIface, "NewToolTip", "")
	}
	t.c.Emit(menuPath, menuIface, "LayoutUpdated", "ui", rev, int32(0))
}

func status(state string) string {
	if state == "attention" {
		return "NeedsAttention"
	}
	return "Active"
}

func (t *tray) sniProps(iface string) map[string]dbus.Variant {
	if iface != sniIface && iface != "" {
		return nil
	}
	t.mu.Lock()
	state, tip := t.state, t.tip
	t.mu.Unlock()
	pix := func(s string) dbus.Variant {
		return dbus.Variant{Sig: "a(iiay)", Value: []any{icon(22, s), icon(32, s), icon(48, s)}}
	}
	none := dbus.Variant{Sig: "a(iiay)", Value: []any{}}
	return map[string]dbus.Variant{
		"Category": dbus.V("ApplicationStatus"), "Id": dbus.V("filedir-sync"), "Title": dbus.V(title),
		"Status": dbus.V(status(state)), "WindowId": {Sig: "i", Value: int32(0)}, "ItemIsMenu": dbus.V(false),
		"IconName": dbus.V(""), "IconThemePath": dbus.V(""), "IconPixmap": pix(state),
		"OverlayIconName": dbus.V(""), "OverlayIconPixmap": none,
		"AttentionIconName": dbus.V(""), "AttentionIconPixmap": pix("attention"), "AttentionMovieName": dbus.V(""),
		"Menu":    dbus.V(menuPath),
		"ToolTip": {Sig: "(sa(iiay)ss)", Value: []any{"", []any{}, title, markup(tip)}},
	}
}

// markup: tool tips and notification bodies are read as a little HTML.
func markup(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

func (t *tray) sniCall(m *dbus.Message) (dbus.Reply, error) {
	switch m.Member {
	case "Activate", "SecondaryActivate":
		go t.activate()
	case "ContextMenu", "Scroll", "ProvideXdgActivationToken":
	default:
		return dbus.Reply{}, dbus.Unknown(m)
	}
	return dbus.Reply{}, nil
}

func menuProps(string) map[string]dbus.Variant {
	return map[string]dbus.Variant{"Version": {Sig: "u", Value: uint32(3)}, "TextDirection": dbus.V("ltr"), "Status": dbus.V("normal"), "IconThemePath": dbus.V([]string{})}
}

func (i item) props() map[string]dbus.Variant {
	if i.sep {
		return map[string]dbus.Variant{"type": dbus.V("separator")}
	}
	p := map[string]dbus.Variant{"label": dbus.V(strings.ReplaceAll(i.label, "_", "__")), "enabled": dbus.V(i.enabled)}
	if i.check > 0 {
		p["toggle-type"], p["toggle-state"] = dbus.V("checkmark"), dbus.V(int32(i.check-1))
	}
	return p
}

func (t *tray) menuCall(m *dbus.Message) (dbus.Reply, error) {
	items := t.menu()
	find := func(id int32) (item, bool) {
		for _, i := range items {
			if i.id == id {
				return i, true
			}
		}
		return item{}, false
	}
	click := func(id any, event any) {
		if n, ok := id.(int32); ok && event == "clicked" {
			if i, ok := find(n); ok && i.enabled && i.run != nil {
				go i.run()
			}
		}
	}
	arg := func(n int) any {
		if n < len(m.Body) {
			return m.Body[n]
		}
		return nil
	}
	switch m.Member {
	case "GetLayout":
		parent, _ := arg(0).(int32)
		t.mu.Lock()
		rev := t.rev
		t.mu.Unlock()
		kids := []any{}
		props := map[string]dbus.Variant{}
		if parent == 0 {
			props["children-display"] = dbus.V("submenu")
			for _, i := range items {
				kids = append(kids, dbus.Variant{Sig: "(ia{sv}av)", Value: []any{i.id, i.props(), []any{}}})
			}
		} else if i, ok := find(parent); ok {
			props = i.props()
		}
		return dbus.Reply{Sig: "u(ia{sv}av)", Body: []any{rev, []any{parent, props, kids}}}, nil
	case "GetGroupProperties":
		ids, _ := arg(0).([]any)
		out := []any{}
		for _, i := range items {
			want := len(ids) == 0
			for _, id := range ids {
				want = want || id == i.id
			}
			if want {
				out = append(out, []any{i.id, i.props()})
			}
		}
		return dbus.Reply{Sig: "a(ia{sv})", Body: []any{out}}, nil
	case "GetProperty":
		id, _ := arg(0).(int32)
		name, _ := arg(1).(string)
		if i, ok := find(id); ok {
			if v, ok := i.props()[name]; ok {
				return dbus.Reply{Sig: "v", Body: []any{v}}, nil
			}
		}
		return dbus.Reply{}, &dbus.Error{Name: "org.freedesktop.DBus.Error.InvalidArgs", Message: "no such property"}
	case "Event":
		click(arg(0), arg(1))
		return dbus.Reply{}, nil
	case "EventGroup":
		events, _ := arg(0).([]any)
		for _, e := range events {
			if f, ok := e.([]any); ok && len(f) == 4 {
				click(f[0], f[1])
			}
		}
		return dbus.Reply{Sig: "ai", Body: []any{[]int32{}}}, nil
	case "AboutToShow":
		return dbus.Reply{Sig: "b", Body: []any{false}}, nil
	case "AboutToShowGroup":
		return dbus.Reply{Sig: "aiai", Body: []any{[]int32{}, []int32{}}}, nil
	}
	return dbus.Reply{}, dbus.Unknown(m)
}

// notify shows a notification of the desktop.
func notify(c *dbus.Conn, summary, body string) {
	c.Call("org.freedesktop.Notifications", "/org/freedesktop/Notifications", "org.freedesktop.Notifications", "Notify", "susssasa{sv}i",
		title, uint32(0), "filedir-sync", summary, markup(body), []string{}, map[string]dbus.Variant{}, int32(-1))
}

const sniXML = `<interface name="org.kde.StatusNotifierItem"><method name="Activate"><arg type="i" direction="in"/><arg type="i" direction="in"/></method>` +
	`<method name="SecondaryActivate"><arg type="i" direction="in"/><arg type="i" direction="in"/></method><method name="ContextMenu"><arg type="i" direction="in"/><arg type="i" direction="in"/></method>` +
	`<method name="Scroll"><arg type="i" direction="in"/><arg type="s" direction="in"/></method><signal name="NewIcon"/><signal name="NewToolTip"/><signal name="NewStatus"><arg type="s"/></signal>` +
	`<property name="Category" type="s" access="read"/><property name="Id" type="s" access="read"/><property name="Title" type="s" access="read"/><property name="Status" type="s" access="read"/>` +
	`<property name="IconName" type="s" access="read"/><property name="IconPixmap" type="a(iiay)" access="read"/><property name="ToolTip" type="(sa(iiay)ss)" access="read"/>` +
	`<property name="ItemIsMenu" type="b" access="read"/><property name="Menu" type="o" access="read"/></interface>`

const menuXML = `<interface name="com.canonical.dbusmenu"><method name="GetLayout"><arg type="i" direction="in"/><arg type="i" direction="in"/><arg type="as" direction="in"/><arg type="u" direction="out"/><arg type="(ia{sv}av)" direction="out"/></method>` +
	`<method name="GetGroupProperties"><arg type="ai" direction="in"/><arg type="as" direction="in"/><arg type="a(ia{sv})" direction="out"/></method><method name="Event"><arg type="i" direction="in"/><arg type="s" direction="in"/><arg type="v" direction="in"/><arg type="u" direction="in"/></method>` +
	`<method name="AboutToShow"><arg type="i" direction="in"/><arg type="b" direction="out"/></method><signal name="LayoutUpdated"><arg type="u"/><arg type="i"/></signal><property name="Version" type="u" access="read"/><property name="Status" type="s" access="read"/></interface>`
