//go:build linux

package main

import (
	"sync"
	"time"

	"filedir/client/dbus"
)

// keyring keeps the token with the Secret Service (GNOME Keyring, KWallet).  It asks for the plain transfer of the
// secret, which stays on this session's bus.
type keyring struct {
	c     *dbus.Conn
	attrs map[string]string

	mu      sync.Mutex
	refused time.Time // when its dialog was last dismissed
}

const (
	ssName = "org.freedesktop.secrets"
	ssPath = dbus.ObjectPath("/org/freedesktop/secrets")
	ssSvc  = "org.freedesktop.Secret.Service"
	ssItem = "org.freedesktop.Secret.Item"
	ssColl = "org.freedesktop.Secret.Collection"
)

func (k *keyring) session() (dbus.ObjectPath, bool) {
	out, err := k.c.Call(ssName, ssPath, ssSvc, "OpenSession", "sv", "plain", dbus.V(""))
	if err != nil || len(out) != 2 {
		return "", false
	}
	p, ok := out[1].(dbus.ObjectPath)
	return p, ok
}

// prompt shows the keyring's own dialog and waits for the person.
func (k *keyring) prompt(p dbus.ObjectPath) bool {
	if p == "/" || p == "" {
		return true
	}
	k.mu.Lock()
	recent := time.Since(k.refused) < time.Hour // the token is asked for every half minute; the person is not
	k.mu.Unlock()
	if recent {
		return false
	}
	ok := k.show(p)
	if !ok {
		k.mu.Lock()
		k.refused = time.Now()
		k.mu.Unlock()
	}
	return ok
}

func (k *keyring) show(p dbus.ObjectPath) bool {
	done := make(chan bool, 1)
	rule := "type='signal',interface='org.freedesktop.Secret.Prompt',member='Completed',path='" + string(p) + "'"
	err := k.c.Signals(rule, func(m *dbus.Message) {
		if m.Path == p && m.Member == "Completed" && len(m.Body) > 0 {
			dismissed, _ := m.Body[0].(bool)
			select {
			case done <- !dismissed:
			default:
			}
		}
	})
	if err != nil {
		return false
	}
	if _, err := k.c.Call(ssName, p, "org.freedesktop.Secret.Prompt", "Prompt", "s", ""); err != nil {
		return false
	}
	select {
	case ok := <-done:
		return ok
	case <-time.After(2 * time.Minute):
		return false
	}
}

func (k *keyring) unlock(objects []any) bool {
	paths := []dbus.ObjectPath{}
	for _, o := range objects {
		if p, ok := o.(dbus.ObjectPath); ok {
			paths = append(paths, p)
		}
	}
	out, err := k.c.Call(ssName, ssPath, ssSvc, "Unlock", "ao", paths)
	if err != nil || len(out) != 2 {
		return false
	}
	p, _ := out[1].(dbus.ObjectPath)
	return k.prompt(p)
}

func (k *keyring) items() []any {
	out, err := k.c.Call(ssName, ssPath, ssSvc, "SearchItems", "a{ss}", k.attrs)
	if err != nil || len(out) != 2 {
		return nil
	}
	open, _ := out[0].([]any)
	locked, _ := out[1].([]any)
	if len(open) == 0 && len(locked) > 0 && k.unlock(locked) {
		return locked
	}
	return open
}

func (k *keyring) Get() (string, bool) {
	s, ok := k.session()
	items := k.items()
	if !ok || len(items) == 0 {
		return "", false
	}
	p, _ := items[0].(dbus.ObjectPath)
	out, err := k.c.Call(ssName, p, ssItem, "GetSecret", "o", s)
	if err != nil || len(out) != 1 {
		return "", false
	}
	sec, _ := out[0].([]any)
	if len(sec) != 4 {
		return "", false
	}
	v, ok := sec[2].([]byte)
	return string(v), ok
}

func (k *keyring) Set(token string) bool {
	if have, ok := k.Get(); ok && have == token {
		return true
	}
	s, ok := k.session()
	if !ok {
		return false
	}
	coll := dbus.ObjectPath("/org/freedesktop/secrets/aliases/default")
	if !k.unlock([]any{coll}) {
		return false
	}
	props := map[string]dbus.Variant{
		ssItem + ".Label":      dbus.V("filedir sync sign-in"),
		ssItem + ".Attributes": {Sig: "a{ss}", Value: k.attrs},
	}
	out, err := k.c.Call(ssName, coll, ssColl, "CreateItem", "a{sv}(oayays)b", props, []any{s, []byte{}, []byte(token), "text/plain"}, true)
	if err != nil || len(out) != 2 {
		return false
	}
	p, _ := out[1].(dbus.ObjectPath)
	if !k.prompt(p) {
		return false
	}
	got, ok := k.Get()
	return ok && got == token // only then may the file forget it
}

func (k *keyring) Delete() {
	for _, it := range k.items() {
		p, _ := it.(dbus.ObjectPath)
		if out, err := k.c.Call(ssName, p, ssItem, "Delete", ""); err == nil && len(out) == 1 {
			pr, _ := out[0].(dbus.ObjectPath)
			k.prompt(pr)
		}
	}
}
