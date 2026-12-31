//go:build linux

package dbus

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	typeCall   = 1
	typeReturn = 2
	typeError  = 3
	typeSignal = 4

	flagNoReply = 1
)

// Message is one message off the bus.
type Message struct {
	Type, Flags                                byte
	Serial, ReplySerial                        uint32
	Path                                       ObjectPath
	Interface, Member, ErrorName, Dest, Sender string
	Signature                                  Signature
	Body                                       []any
}

// Error is an error answer.
type Error struct{ Name, Message string }

func (e *Error) Error() string { return e.Name + ": " + e.Message }

// Reply is what a method of an object of ours answers.
type Reply struct {
	Sig  string
	Body []any
}

// Object serves calls to one path.  Properties returns the properties of an interface.
type Object struct {
	Methods    func(m *Message) (Reply, error)
	Properties func(iface string) map[string]Variant
	Introspect string // the XML of the interfaces
}

// Conn is a connection to the bus.
type Conn struct {
	c    net.Conn
	Name string // the unique name the bus gave

	wmu     sync.Mutex
	mu      sync.Mutex
	serial  uint32
	waiting map[uint32]chan *Message
	objects map[ObjectPath]Object
	signals []func(*Message)
	closed  chan struct{}
	once    sync.Once
}

// SessionBus connects to the bus of the desktop session.
func SessionBus() (*Conn, error) {
	addr := os.Getenv("DBUS_SESSION_BUS_ADDRESS")
	if addr == "" {
		if d := os.Getenv("XDG_RUNTIME_DIR"); d != "" {
			addr = "unix:path=" + d + "/bus"
		}
	}
	return Dial(addr)
}

// Dial connects to the bus at a D-Bus address.
func Dial(addr string) (*Conn, error) {
	var last error = errors.New("dbus: there is no session bus")
	for _, a := range strings.Split(addr, ";") {
		kind, rest, _ := strings.Cut(a, ":")
		if kind != "unix" {
			continue
		}
		var path string
		for _, kv := range strings.Split(rest, ",") {
			k, v, _ := strings.Cut(kv, "=")
			v, _ = url.PathUnescape(v)
			switch k {
			case "path":
				path = v
			case "abstract":
				path = "@" + v
			}
		}
		if path == "" {
			continue
		}
		c, err := net.DialTimeout("unix", path, 5*time.Second)
		if err != nil {
			last = err
			continue
		}
		return start(c)
	}
	return nil, last
}

func start(nc net.Conn) (*Conn, error) {
	nc.SetDeadline(time.Now().Add(10 * time.Second))
	r := bufio.NewReader(nc)
	uid := hex.EncodeToString([]byte(strconv.Itoa(os.Getuid())))
	if _, err := io.WriteString(nc, "\x00AUTH EXTERNAL "+uid+"\r\n"); err != nil {
		nc.Close()
		return nil, err
	}
	line, err := r.ReadString('\n')
	if err != nil || !strings.HasPrefix(line, "OK ") {
		nc.Close()
		return nil, fmt.Errorf("dbus: the bus did not accept this user: %q %v", line, err)
	}
	if _, err := io.WriteString(nc, "BEGIN\r\n"); err != nil {
		nc.Close()
		return nil, err
	}
	nc.SetDeadline(time.Time{})
	c := &Conn{c: nc, waiting: map[uint32]chan *Message{}, objects: map[ObjectPath]Object{}, closed: make(chan struct{})}
	go c.read(r)
	out, err := c.Call("org.freedesktop.DBus", "/org/freedesktop/DBus", "org.freedesktop.DBus", "Hello", "")
	if err != nil || len(out) != 1 {
		c.Close()
		return nil, fmt.Errorf("dbus: hello: %w", err)
	}
	c.Name, _ = out[0].(string)
	return c, nil
}

// Close ends the connection.
func (c *Conn) Close() {
	c.once.Do(func() { close(c.closed); c.c.Close() })
}

// Done is closed when the connection is gone.
func (c *Conn) Done() <-chan struct{} { return c.closed }

func readMessage(r io.Reader) (*Message, error) {
	head := make([]byte, 16)
	if _, err := io.ReadFull(r, head); err != nil {
		return nil, err
	}
	var order binary.ByteOrder = binary.LittleEndian
	if head[0] == 'B' {
		order = binary.BigEndian
	} else if head[0] != 'l' {
		return nil, errBad
	}
	bodyLen, fieldLen := order.Uint32(head[4:]), order.Uint32(head[12:])
	if bodyLen > maxMessage || fieldLen > maxMessage {
		return nil, errBad
	}
	pad := (8 - (16+int(fieldLen))%8) % 8
	rest := make([]byte, int(fieldLen)+pad+int(bodyLen))
	if _, err := io.ReadFull(r, rest); err != nil {
		return nil, err
	}
	all := append(head, rest...)
	m := &Message{Type: head[1], Flags: head[2], Serial: order.Uint32(head[8:])}
	d := &decoder{b: all[:16+int(fieldLen)], pos: 12, order: order}
	fields, err := d.get("a(yv)")
	if err != nil {
		return nil, err
	}
	for _, f := range fields.([]any) {
		p := f.([]any)
		v := p[1].(Variant).Value
		switch p[0].(byte) {
		case 1:
			m.Path, _ = v.(ObjectPath)
		case 2:
			m.Interface, _ = v.(string)
		case 3:
			m.Member, _ = v.(string)
		case 4:
			m.ErrorName, _ = v.(string)
		case 5:
			m.ReplySerial, _ = v.(uint32)
		case 6:
			m.Dest, _ = v.(string)
		case 7:
			m.Sender, _ = v.(string)
		case 8:
			m.Signature, _ = v.(Signature)
		}
	}
	body := &decoder{b: all[16+int(fieldLen)+pad:], order: order}
	if m.Body, err = body.all(string(m.Signature)); err != nil {
		return nil, err
	}
	return m, nil
}

func (c *Conn) read(r io.Reader) {
	defer c.Close()
	calls := make(chan *Message, 64)
	sigs := make(chan *Message, 256)
	// calls to our objects, and signals, are handled one at a time, apart from the reading: a handler may itself call
	go func() {
		for m := range calls {
			c.serve(m)
		}
	}()
	go func() {
		for m := range sigs {
			c.mu.Lock()
			fs := c.signals
			c.mu.Unlock()
			for _, f := range fs {
				f(m)
			}
		}
	}()
	defer close(calls)
	defer close(sigs)
	for {
		m, err := readMessage(r)
		if err != nil {
			return
		}
		switch m.Type {
		case typeReturn, typeError:
			c.mu.Lock()
			ch := c.waiting[m.ReplySerial]
			delete(c.waiting, m.ReplySerial)
			c.mu.Unlock()
			if ch != nil {
				ch <- m
			}
		case typeCall:
			select {
			case calls <- m:
			case <-c.closed:
				return
			}
		case typeSignal:
			select {
			case sigs <- m:
			default: // nothing here depends on every signal
			}
		}
	}
}

// send writes a message; m.Serial is set.
func (c *Conn) send(m *Message, sig string, body []any, reply chan *Message) error {
	var b encoder
	rest := sig
	for _, v := range body {
		one, r, err := next(rest)
		if err != nil {
			return err
		}
		if err := b.put(one, v); err != nil {
			return err
		}
		rest = r
	}
	if rest != "" {
		return fmt.Errorf("dbus: %q needs more values", sig)
	}
	fields := []any{}
	add := func(code byte, v Variant) { fields = append(fields, []any{code, v}) }
	if m.Path != "" {
		add(1, V(m.Path))
	}
	if m.Interface != "" {
		add(2, V(m.Interface))
	}
	if m.Member != "" {
		add(3, V(m.Member))
	}
	if m.ErrorName != "" {
		add(4, V(m.ErrorName))
	}
	if m.ReplySerial != 0 {
		add(5, V(m.ReplySerial))
	}
	if m.Dest != "" {
		add(6, V(m.Dest))
	}
	if sig != "" {
		add(8, Variant{"g", Signature(sig)})
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	c.mu.Lock()
	c.serial++
	m.Serial = c.serial
	if reply != nil {
		c.waiting[m.Serial] = reply
	}
	c.mu.Unlock()
	h := encoder{b: []byte{'l', m.Type, m.Flags, 1}}
	h.u32(uint32(len(b.b)))
	h.u32(m.Serial)
	if err := h.put("a(yv)", fields); err != nil {
		return err
	}
	h.pad(8)
	c.c.SetWriteDeadline(time.Now().Add(30 * time.Second))
	_, err := c.c.Write(append(h.b, b.b...))
	return err
}

// Call calls a method and waits for the answer.
func (c *Conn) Call(dest string, path ObjectPath, iface, member, sig string, args ...any) ([]any, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ch := make(chan *Message, 1)
	m := &Message{Type: typeCall, Path: path, Interface: iface, Member: member, Dest: dest}
	defer func() {
		c.mu.Lock()
		delete(c.waiting, m.Serial)
		c.mu.Unlock()
	}()
	if err := c.send(m, sig, args, ch); err != nil {
		return nil, err
	}
	select {
	case r := <-ch:
		if r.Type == typeError {
			e := &Error{Name: r.ErrorName}
			if len(r.Body) > 0 {
				e.Message, _ = r.Body[0].(string)
			}
			return nil, e
		}
		return r.Body, nil
	case <-c.closed:
		return nil, errors.New("dbus: the connection is closed")
	case <-ctx.Done():
		return nil, fmt.Errorf("dbus: %s.%s was not answered", iface, member)
	}
}

// Emit sends a signal.
func (c *Conn) Emit(path ObjectPath, iface, member, sig string, args ...any) error {
	return c.send(&Message{Type: typeSignal, Flags: flagNoReply, Path: path, Interface: iface, Member: member}, sig, args, nil)
}

// Export puts an object of ours at path.
func (c *Conn) Export(path ObjectPath, o Object) {
	c.mu.Lock()
	c.objects[path] = o
	c.mu.Unlock()
}

// Signals has f told of the signals that match the rule (as for AddMatch).
func (c *Conn) Signals(rule string, f func(*Message)) error {
	c.mu.Lock()
	c.signals = append(c.signals[:len(c.signals):len(c.signals)], f)
	c.mu.Unlock()
	_, err := c.Call("org.freedesktop.DBus", "/org/freedesktop/DBus", "org.freedesktop.DBus", "AddMatch", "s", rule)
	return err
}

// RequestName asks for a well-known name; false: someone else has it.
func (c *Conn) RequestName(name string) (bool, error) {
	const doNotQueue = uint32(4)
	out, err := c.Call("org.freedesktop.DBus", "/org/freedesktop/DBus", "org.freedesktop.DBus", "RequestName", "su", name, doNotQueue)
	if err != nil || len(out) != 1 {
		return false, err
	}
	return out[0] == uint32(1) || out[0] == uint32(4), nil
}

func (c *Conn) serve(m *Message) {
	r, err := c.answer(m)
	if m.Flags&flagNoReply != 0 {
		return
	}
	out := &Message{Type: typeReturn, Flags: flagNoReply, ReplySerial: m.Serial, Dest: m.Sender}
	if err != nil {
		out.Type, out.ErrorName = typeError, "org.freedesktop.DBus.Error.Failed"
		var e *Error
		if errors.As(err, &e) {
			out.ErrorName = e.Name
		}
		c.send(out, "s", []any{err.Error()}, nil)
		return
	}
	if err := c.send(out, r.Sig, r.Body, nil); err != nil {
		out.Type, out.ErrorName = typeError, "org.freedesktop.DBus.Error.Failed"
		c.send(out, "s", []any{err.Error()}, nil)
	}
}

// Unknown is the answer for a method an object does not have.
func Unknown(m *Message) error {
	return &Error{"org.freedesktop.DBus.Error.UnknownMethod", "no method " + m.Member}
}

func (c *Conn) answer(m *Message) (Reply, error) {
	if m.Interface == "org.freedesktop.DBus.Peer" && m.Member == "Ping" {
		return Reply{}, nil
	}
	c.mu.Lock()
	o, ok := c.objects[m.Path]
	var below []string
	prefix := strings.TrimSuffix(string(m.Path), "/") + "/"
	for p := range c.objects {
		if rest, found := strings.CutPrefix(string(p), prefix); found {
			first, _, _ := strings.Cut(rest, "/")
			below = append(below, first)
		}
	}
	c.mu.Unlock()
	if m.Interface == "org.freedesktop.DBus.Introspectable" && m.Member == "Introspect" {
		x := "<node>" + o.Introspect
		for _, b := range below {
			x += `<node name="` + b + `"/>`
		}
		return Reply{"s", []any{x + "</node>"}}, nil
	}
	if !ok {
		return Reply{}, &Error{"org.freedesktop.DBus.Error.UnknownObject", "no object " + string(m.Path)}
	}
	if m.Interface == "org.freedesktop.DBus.Properties" {
		var iface, name string
		if len(m.Body) > 0 {
			iface, _ = m.Body[0].(string)
		}
		if len(m.Body) > 1 {
			name, _ = m.Body[1].(string)
		}
		props := map[string]Variant{}
		if o.Properties != nil {
			props = o.Properties(iface)
		}
		switch m.Member {
		case "GetAll":
			return Reply{"a{sv}", []any{props}}, nil
		case "Get":
			if v, ok := props[name]; ok {
				return Reply{"v", []any{v}}, nil
			}
		}
		return Reply{}, &Error{"org.freedesktop.DBus.Error.UnknownProperty", "no property " + name}
	}
	if o.Methods == nil {
		return Reply{}, Unknown(m)
	}
	return o.Methods(m)
}
