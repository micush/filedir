//go:build linux

package window

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

var le = binary.LittleEndian

// x11 is one connection to the X server.
type x11 struct {
	c net.Conn

	wmu sync.Mutex // one request at a time, and the sequence number with it
	seq uint16

	mu      sync.Mutex
	waiting map[uint16]chan []byte
	queue   [][]byte // events not taken yet
	err     error
	more    chan struct{} // something is in the queue, or the connection ended

	idBase, idMask, idNext uint32
	maxRequest             int // bytes
	root, visual           uint32
	depth                  byte
	minKey, maxKey         byte
}

func pad(n int) int { return (n + 3) &^ 3 }

// displayAddr reads a DISPLAY value: the socket to use and the display's number.
func displayAddr(d string) (network, addr, number string, err error) {
	i := strings.LastIndexByte(d, ':')
	if i < 0 {
		return "", "", "", errors.New("no desktop: DISPLAY is not set")
	}
	host := d[:i]
	number, _, _ = strings.Cut(d[i+1:], ".")
	n, err := strconv.Atoi(number)
	if err != nil {
		return "", "", "", fmt.Errorf("DISPLAY %q is not understood", d)
	}
	if host == "" || host == "unix" {
		return "unix", "/tmp/.X11-unix/X" + number, number, nil
	}
	return "tcp", net.JoinHostPort(host, strconv.Itoa(6000+n)), number, nil
}

// cookie finds the display's MIT-MAGIC-COOKIE-1 in the authority file.
func cookie(file, number string) []byte {
	f, err := os.Open(file)
	if err != nil {
		return nil
	}
	defer f.Close()
	r := bufio.NewReader(f)
	host, _ := os.Hostname()
	var other []byte
	str := func() (string, bool) {
		var n [2]byte
		if _, err := io.ReadFull(r, n[:]); err != nil {
			return "", false
		}
		b := make([]byte, binary.BigEndian.Uint16(n[:]))
		_, err := io.ReadFull(r, b)
		return string(b), err == nil
	}
	for {
		var fam [2]byte
		if _, err := io.ReadFull(r, fam[:]); err != nil {
			return other
		}
		addr, ok1 := str()
		num, ok2 := str()
		name, ok3 := str()
		data, ok4 := str()
		if !ok1 || !ok2 || !ok3 || !ok4 {
			return other
		}
		if name != "MIT-MAGIC-COOKIE-1" || num != "" && num != number {
			continue
		}
		if addr == host {
			return []byte(data)
		}
		other = []byte(data)
	}
}

func dialX() (*x11, error) {
	network, addr, number, err := displayAddr(os.Getenv("DISPLAY"))
	if err != nil {
		return nil, err
	}
	c, err := net.DialTimeout(network, addr, 5*time.Second)
	if err != nil && network == "unix" {
		c, err = net.DialTimeout(network, "@"+addr, 5*time.Second)
	}
	if err != nil {
		return nil, fmt.Errorf("cannot reach the desktop's display: %w", err)
	}
	file := os.Getenv("XAUTHORITY")
	if file == "" {
		home, _ := os.UserHomeDir()
		file = filepath.Join(home, ".Xauthority")
	}
	x := &x11{c: c, waiting: map[uint16]chan []byte{}, more: make(chan struct{}, 1)}
	c.SetDeadline(time.Now().Add(10 * time.Second))
	if err := x.setup(cookie(file, number)); err != nil {
		c.Close()
		return nil, err
	}
	c.SetDeadline(time.Time{})
	go x.read()
	return x, nil
}

func (x *x11) setup(auth []byte) error {
	name := ""
	if len(auth) > 0 {
		name = "MIT-MAGIC-COOKIE-1"
	}
	b := make([]byte, 12+pad(len(name))+pad(len(auth)))
	b[0] = 'l'
	le.PutUint16(b[2:], 11)
	le.PutUint16(b[6:], uint16(len(name)))
	le.PutUint16(b[8:], uint16(len(auth)))
	copy(b[12:], name)
	copy(b[12+pad(len(name)):], auth)
	if _, err := x.c.Write(b); err != nil {
		return err
	}
	head := make([]byte, 8)
	if _, err := io.ReadFull(x.c, head); err != nil {
		return err
	}
	body := make([]byte, int(le.Uint16(head[6:]))*4)
	if _, err := io.ReadFull(x.c, body); err != nil {
		return err
	}
	if head[0] != 1 {
		return fmt.Errorf("the display refused the connection: %s", strings.TrimRight(string(body[:min(int(head[1]), len(body))]), "\n\x00"))
	}
	if len(body) < 32 {
		return errors.New("the display's answer is cut short")
	}
	x.idBase, x.idMask = le.Uint32(body[4:]), le.Uint32(body[8:])
	vendor := int(le.Uint16(body[16:]))
	x.maxRequest = int(le.Uint16(body[18:])) * 4
	formats := int(body[21])
	if body[22] != 0 {
		return errors.New("a big-endian display is not supported")
	}
	x.minKey, x.maxKey = body[26], body[27]
	off := 32 + pad(vendor) + formats*8
	if len(body) < off+40 {
		return errors.New("the display has no screen")
	}
	s := body[off:]
	x.root, x.visual, x.depth = le.Uint32(s), le.Uint32(s[32:]), s[38]
	if x.depth != 24 && x.depth != 32 {
		return fmt.Errorf("a display with %d bit colour is not supported", x.depth)
	}
	return nil
}

func (x *x11) read() {
	r := bufio.NewReaderSize(x.c, 1<<16)
	for {
		b := make([]byte, 32)
		_, err := io.ReadFull(r, b)
		if err == nil && (b[0] == 1 || b[0]&0x7f == 35) { // a reply or a generic event may be longer
			if n := int(le.Uint32(b[4:])) * 4; n > 0 && n < 1<<24 {
				b = append(b, make([]byte, n)...)
				_, err = io.ReadFull(r, b[32:])
			}
		}
		x.mu.Lock()
		switch {
		case err != nil:
			x.err = err
			for _, ch := range x.waiting {
				close(ch)
			}
			x.waiting = map[uint16]chan []byte{}
		case b[0] == 0 || b[0] == 1:
			seq := le.Uint16(b[2:])
			if ch := x.waiting[seq]; ch != nil {
				delete(x.waiting, seq)
				if b[0] == 0 {
					close(ch)
				} else {
					ch <- b
				}
			}
		default:
			x.queue = append(x.queue, b)
		}
		x.mu.Unlock()
		select {
		case x.more <- struct{}{}:
		default:
		}
		if err != nil {
			return
		}
	}
}

// events takes what has arrived.
func (x *x11) events() ([][]byte, error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	q := x.queue
	x.queue = nil
	return q, x.err
}

// send writes a request: opcode, the byte beside it, and the rest, which is padded.
func (x *x11) send(op, data byte, body []byte, reply chan []byte) error {
	n := 4 + pad(len(body))
	b := make([]byte, n)
	b[0], b[1] = op, data
	le.PutUint16(b[2:], uint16(n/4))
	copy(b[4:], body)
	x.wmu.Lock()
	defer x.wmu.Unlock()
	x.seq++
	if reply != nil {
		x.mu.Lock()
		if x.err != nil {
			x.mu.Unlock()
			return x.err
		}
		x.waiting[x.seq] = reply
		x.mu.Unlock()
	}
	x.c.SetWriteDeadline(time.Now().Add(20 * time.Second))
	_, err := x.c.Write(b)
	return err
}

func (x *x11) ask(op, data byte, body []byte) ([]byte, error) {
	ch := make(chan []byte, 1)
	if err := x.send(op, data, body, ch); err != nil {
		return nil, err
	}
	select {
	case b, ok := <-ch:
		if !ok {
			return nil, errors.New("the display refused a request")
		}
		return b, nil
	case <-time.After(10 * time.Second):
		return nil, errors.New("the display does not answer")
	}
}

func (x *x11) newID() uint32 {
	x.idNext++
	return x.idBase | (x.idNext * (x.idMask & -x.idMask) & x.idMask)
}

// words lays out 32-bit values.
func words(v ...uint32) []byte {
	b := make([]byte, 0, len(v)*4)
	for _, w := range v {
		b = le.AppendUint32(b, w)
	}
	return b
}

func (x *x11) atom(name string) uint32 {
	b := make([]byte, 4+len(name))
	le.PutUint16(b, uint16(len(name)))
	copy(b[4:], name)
	r, err := x.ask(16, 0, b)
	if err != nil {
		return 0
	}
	return le.Uint32(r[8:])
}

func (x *x11) setProperty(win, prop, typ uint32, format byte, data []byte) error {
	b := words(win, prop, typ)
	b = append(b, format, 0, 0, 0)
	b = le.AppendUint32(b, uint32(len(data)/int(format/8)))
	return x.send(18, 0, append(b, data...), nil)
}

func (x *x11) property(win, prop uint32, remove bool) []byte {
	del := byte(0)
	if remove {
		del = 1
	}
	r, err := x.ask(20, del, words(win, prop, 0, 0, 1<<18))
	if err != nil || len(r) < 32 {
		return nil
	}
	n := int(le.Uint32(r[16:])) * int(r[1]) / 8
	return r[32:min(32+n, len(r))]
}

// put draws img at the window's top left.
func (x *x11) put(win, gc uint32, img *image.RGBA) error {
	w, h := img.Rect.Dx(), img.Rect.Dy()
	row := w * 4
	rows := max(1, (x.maxRequest-28)/row)
	buf := make([]byte, 20+row*min(rows, h))
	for y := 0; y < h; y += rows {
		n := min(rows, h-y)
		le.PutUint32(buf, win)
		le.PutUint32(buf[4:], gc)
		le.PutUint16(buf[8:], uint16(w))
		le.PutUint16(buf[10:], uint16(n))
		le.PutUint16(buf[14:], uint16(y))
		buf[17] = x.depth
		out := buf[20:]
		for i := range n {
			src := img.Pix[(y+i)*img.Stride:][:row]
			dst := out[i*row:][:row]
			for p := 0; p < row; p += 4 {
				dst[p], dst[p+1], dst[p+2], dst[p+3] = src[p+2], src[p+1], src[p], 0xff
			}
		}
		if err := x.send(72, 2, buf[:20+row*n], nil); err != nil {
			return err
		}
	}
	return nil
}
