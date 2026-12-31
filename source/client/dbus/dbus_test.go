//go:build linux

package dbus

import (
	"bufio"
	"encoding/binary"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"time"
)

// bus starts a private message bus, the real one.
func bus(t *testing.T) string {
	t.Helper()
	path, err := exec.LookPath("dbus-daemon")
	if err != nil {
		t.Skip("no dbus-daemon here")
	}
	cmd := exec.Command(path, "--session", "--nofork", "--print-address", "--address=unix:tmpdir="+t.TempDir())
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	addr, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(addr)
}

func TestValues(t *testing.T) {
	sig := "ybiuxsoasaya{sv}(is)a(iiay)v"
	in := []any{byte(7), true, int32(-3), uint32(9), int64(-1 << 40), "hé", ObjectPath("/a/b"), []string{"x", ""}, []byte{1, 2},
		map[string]Variant{"k": V("v"), "n": V(int32(2))}, []any{int32(1), "one"}, []any{[]any{int32(1), int32(1), []byte{9, 9, 9, 9}}},
		Variant{"(ia{sv}av)", []any{int32(0), map[string]Variant{}, []any{V(true)}}}}
	var e encoder
	rest := sig
	for _, v := range in {
		one, r, err := next(rest)
		if err != nil {
			t.Fatal(err)
		}
		if err := e.put(one, v); err != nil {
			t.Fatal(one, err)
		}
		rest = r
	}
	d := &decoder{b: e.b, order: binary.LittleEndian}
	out, err := d.all(sig)
	if err != nil {
		t.Fatal(err)
	}
	if d.pos != len(e.b) || len(out) != len(in) || out[4] != int64(-1<<40) || out[5] != "hé" || !reflect.DeepEqual(out[8], []byte{1, 2}) {
		t.Fatalf("%#v", out)
	}
	if m := out[9].(map[any]any); m["k"].(Variant).Value != "v" {
		t.Fatal(m)
	}
	// cut anywhere, it is an error and not a crash
	for i := range len(e.b) {
		(&decoder{b: e.b[:i], order: binary.LittleEndian}).all(sig)
	}
	var bad encoder
	if err := bad.put("s", 5); err == nil {
		t.Fatal("a number went as a string")
	}
}

func TestCalls(t *testing.T) {
	addr := bus(t)
	a, err := Dial(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := Dial(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	a.Export("/x/y", Object{
		Methods: func(m *Message) (Reply, error) {
			if m.Member != "Echo" {
				return Reply{}, Unknown(m)
			}
			return Reply{string(m.Signature), m.Body}, nil
		},
		Properties: func(string) map[string]Variant { return map[string]Variant{"Name": V("n")} },
	})
	if ok, err := a.RequestName("io.filedir.Test"); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if ok, err := b.RequestName("io.filedir.Test"); err != nil || ok {
		t.Fatal("two own one name", ok, err)
	}
	out, err := b.Call("io.filedir.Test", "/x/y", "io.filedir.Test", "Echo", "sai", "a & b", []int32{1, 2})
	if err != nil || out[0] != "a & b" || len(out[1].([]any)) != 2 {
		t.Fatal(out, err)
	}
	if _, err := b.Call("io.filedir.Test", "/x/y", "io.filedir.Test", "Nope", ""); err == nil || !strings.Contains(err.Error(), "UnknownMethod") {
		t.Fatal(err)
	}
	out, err = b.Call("io.filedir.Test", "/x/y", "org.freedesktop.DBus.Properties", "Get", "ss", "i", "Name")
	if err != nil || out[0].(Variant).Value != "n" {
		t.Fatal(out, err)
	}
	out, err = b.Call("io.filedir.Test", "/", "org.freedesktop.DBus.Introspectable", "Introspect", "")
	if err != nil || !strings.Contains(out[0].(string), `<node name="x"/>`) {
		t.Fatal(out, err)
	}
	got := make(chan string, 1)
	if err := b.Signals("type='signal',interface='io.filedir.Test'", func(m *Message) {
		if m.Member == "Hello" {
			got <- m.Body[0].(string)
		}
	}); err != nil {
		t.Fatal(err)
	}
	if err := a.Emit("/x/y", "io.filedir.Test", "Hello", "s", "there"); err != nil {
		t.Fatal(err)
	}
	select {
	case s := <-got:
		if s != "there" {
			t.Fatal(s)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no signal")
	}
	// another program reads it too
	if p, err := exec.LookPath("dbus-send"); err == nil {
		cmd := exec.Command(p, "--bus="+addr, "--print-reply", "--dest=io.filedir.Test", "/x/y", "io.filedir.Test.Echo", "string:hi", "int32:5")
		text, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(text), `"hi"`) || !strings.Contains(string(text), "int32 5") {
			t.Fatal(string(text), err)
		}
	}
}
