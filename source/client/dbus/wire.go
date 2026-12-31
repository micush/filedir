//go:build linux

// Package dbus speaks as much of D-Bus as a desktop program needs: calls, signals and objects of its own on the
// session bus.  Standard library only.
package dbus

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"reflect"
	"sort"
	"strings"
)

// ObjectPath and Signature are the D-Bus types of those names.
type (
	ObjectPath string
	Signature  string
)

// Variant is a value that carries its type.
type Variant struct {
	Sig   Signature
	Value any
}

// V makes a variant of a string, bool, int32, uint32 or []string.
func V(v any) Variant {
	switch v.(type) {
	case string:
		return Variant{"s", v}
	case bool:
		return Variant{"b", v}
	case int32:
		return Variant{"i", v}
	case uint32:
		return Variant{"u", v}
	case []string:
		return Variant{"as", v}
	case ObjectPath:
		return Variant{"o", v}
	}
	panic(fmt.Sprintf("dbus: no variant for %T", v))
}

var errBad = errors.New("dbus: a message that does not add up")

const maxMessage = 16 << 20

// next cuts the first complete type off a signature.
func next(sig string) (one, rest string, err error) {
	if sig == "" {
		return "", "", errBad
	}
	switch sig[0] {
	case 'a':
		e, r, err := next(sig[1:])
		return "a" + e, r, err
	case '(', '{':
		depth := 0
		for i := 0; i < len(sig); i++ {
			switch sig[i] {
			case '(', '{':
				depth++
			case ')', '}':
				if depth--; depth == 0 {
					return sig[:i+1], sig[i+1:], nil
				}
			}
		}
		return "", "", errBad
	}
	return sig[:1], sig[1:], nil
}

func align(t byte) int {
	switch t {
	case 'y', 'g', 'v':
		return 1
	case 'n', 'q':
		return 2
	case 'x', 't', 'd', '(', '{':
		return 8
	}
	return 4
}

type encoder struct{ b []byte }

func (e *encoder) pad(n int) {
	for len(e.b)%n != 0 {
		e.b = append(e.b, 0)
	}
}

func (e *encoder) u32(v uint32) { e.pad(4); e.b = binary.LittleEndian.AppendUint32(e.b, v) }

// put writes v as the one type sig.
func (e *encoder) put(sig string, v any) error {
	bad := func() error { return fmt.Errorf("dbus: %T is not a %q", v, sig) }
	rv := reflect.ValueOf(v)
	switch sig[0] {
	case 'y':
		x, ok := v.(byte)
		if !ok {
			return bad()
		}
		e.b = append(e.b, x)
	case 'b':
		x, ok := v.(bool)
		if !ok {
			return bad()
		}
		if x {
			e.u32(1)
		} else {
			e.u32(0)
		}
	case 'i':
		x, ok := v.(int32)
		if !ok {
			return bad()
		}
		e.u32(uint32(x))
	case 'u':
		x, ok := v.(uint32)
		if !ok {
			return bad()
		}
		e.u32(x)
	case 'x', 't', 'd':
		var x uint64
		switch n := v.(type) {
		case int64:
			x = uint64(n)
		case uint64:
			x = n
		case float64:
			x = math.Float64bits(n)
		default:
			return bad()
		}
		e.pad(8)
		e.b = binary.LittleEndian.AppendUint64(e.b, x)
	case 's', 'o':
		if rv.Kind() != reflect.String {
			return bad()
		}
		s := rv.String()
		if strings.IndexByte(s, 0) >= 0 {
			return bad()
		}
		s = strings.ToValidUTF8(s, "\uFFFD") // a file name need not be text, and the bus drops who sends one that is not
		e.u32(uint32(len(s)))
		e.b = append(append(e.b, s...), 0)
	case 'g':
		if rv.Kind() != reflect.String || len(rv.String()) > 255 {
			return bad()
		}
		e.b = append(append(append(e.b, byte(len(rv.String()))), rv.String()...), 0)
	case 'v':
		x, ok := v.(Variant)
		if !ok {
			return bad()
		}
		if err := e.put("g", x.Sig); err != nil {
			return err
		}
		return e.put(string(x.Sig), x.Value)
	case '(':
		x, ok := v.([]any)
		if !ok {
			return bad()
		}
		e.pad(8)
		rest := sig[1 : len(sig)-1]
		for _, f := range x {
			one, r, err := next(rest)
			if err != nil {
				return err
			}
			if err := e.put(one, f); err != nil {
				return err
			}
			rest = r
		}
		if rest != "" {
			return bad()
		}
	case 'a':
		elem := sig[1:]
		e.u32(0)
		at := len(e.b) - 4
		e.pad(align(elem[0]))
		start := len(e.b)
		if elem[0] == '{' {
			if rv.Kind() != reflect.Map {
				return bad()
			}
			key, val, err := next(elem[1 : len(elem)-1])
			if err != nil {
				return err
			}
			keys := rv.MapKeys()
			sort.Slice(keys, func(i, j int) bool { return fmt.Sprint(keys[i]) < fmt.Sprint(keys[j]) })
			for _, k := range keys {
				e.pad(8)
				if err := e.put(key, k.Interface()); err != nil {
					return err
				}
				if err := e.put(val, rv.MapIndex(k).Interface()); err != nil {
					return err
				}
			}
		} else {
			if v != nil && rv.Kind() != reflect.Slice {
				return bad()
			}
			if b, ok := v.([]byte); ok && elem == "y" {
				e.b = append(e.b, b...)
			} else if v != nil {
				for i := range rv.Len() {
					if err := e.put(elem, rv.Index(i).Interface()); err != nil {
						return err
					}
				}
			}
		}
		binary.LittleEndian.PutUint32(e.b[at:], uint32(len(e.b)-start))
	default:
		return bad()
	}
	return nil
}

type decoder struct {
	b     []byte
	pos   int
	order binary.ByteOrder
	depth int
}

func (d *decoder) pad(n int) { d.pos = (d.pos + n - 1) / n * n }

func (d *decoder) take(n int) ([]byte, error) {
	if n < 0 || d.pos > len(d.b) || n > len(d.b)-d.pos {
		return nil, errBad
	}
	out := d.b[d.pos : d.pos+n]
	d.pos += n
	return out, nil
}

func (d *decoder) u32() (uint32, error) {
	d.pad(4)
	b, err := d.take(4)
	if err != nil {
		return 0, err
	}
	return d.order.Uint32(b), nil
}

// get reads one value of type sig: basic types as themselves, ay as []byte, other arrays and structs as []any, a
// dictionary as map[any]any.
func (d *decoder) get(sig string) (any, error) {
	if d.depth++; d.depth > 32 || sig == "" {
		return nil, errBad
	}
	defer func() { d.depth-- }()
	switch sig[0] {
	case 'y':
		b, err := d.take(1)
		if err != nil {
			return nil, err
		}
		return b[0], nil
	case 'b':
		v, err := d.u32()
		return v != 0, err
	case 'n', 'q':
		d.pad(2)
		b, err := d.take(2)
		if err != nil {
			return nil, err
		}
		if sig[0] == 'n' {
			return int16(d.order.Uint16(b)), nil
		}
		return d.order.Uint16(b), nil
	case 'i':
		v, err := d.u32()
		return int32(v), err
	case 'u', 'h':
		return d.u32()
	case 'x', 't', 'd':
		d.pad(8)
		b, err := d.take(8)
		if err != nil {
			return nil, err
		}
		v := d.order.Uint64(b)
		switch sig[0] {
		case 'x':
			return int64(v), nil
		case 'd':
			return math.Float64frombits(v), nil
		}
		return v, nil
	case 's', 'o', 'g':
		var n int
		if sig[0] == 'g' {
			b, err := d.take(1)
			if err != nil {
				return nil, err
			}
			n = int(b[0])
		} else {
			v, err := d.u32()
			if err != nil || v > maxMessage {
				return nil, errBad
			}
			n = int(v)
		}
		b, err := d.take(n + 1)
		if err != nil {
			return nil, err
		}
		s := string(b[:n])
		switch sig[0] {
		case 'o':
			return ObjectPath(s), nil
		case 'g':
			return Signature(s), nil
		}
		return s, nil
	case 'v':
		g, err := d.get("g")
		if err != nil {
			return nil, err
		}
		one, rest, err := next(string(g.(Signature)))
		if err != nil || rest != "" {
			return nil, errBad
		}
		v, err := d.get(one)
		return Variant{Signature(one), v}, err
	case '(':
		d.pad(8)
		var out []any
		for rest := sig[1 : len(sig)-1]; rest != ""; {
			one, r, err := next(rest)
			if err != nil {
				return nil, err
			}
			v, err := d.get(one)
			if err != nil {
				return nil, err
			}
			out, rest = append(out, v), r
		}
		return out, nil
	case 'a':
		n, err := d.u32()
		if err != nil || n > maxMessage {
			return nil, errBad
		}
		elem := sig[1:]
		if elem == "" {
			return nil, errBad
		}
		d.pad(align(elem[0]))
		if int(n) > len(d.b)-d.pos {
			return nil, errBad
		}
		end := d.pos + int(n)
		if elem == "y" {
			b, err := d.take(int(n))
			return append([]byte(nil), b...), err
		}
		if elem[0] == '{' {
			key, val, err := next(elem[1 : len(elem)-1])
			if err != nil || strings.ContainsAny(key[:1], "av({") {
				return nil, errBad
			}
			out := map[any]any{}
			for d.pos < end {
				d.pad(8)
				k, err := d.get(key)
				if err != nil {
					return nil, err
				}
				v, err := d.get(val)
				if err != nil {
					return nil, err
				}
				out[k] = v
			}
			return out, nil
		}
		out := []any{}
		for d.pos < end {
			was := d.pos
			v, err := d.get(elem)
			if err != nil || d.pos == was {
				return nil, errBad
			}
			out = append(out, v)
		}
		return out, nil
	}
	return nil, errBad
}

func (d *decoder) all(sig string) ([]any, error) {
	var out []any
	for sig != "" {
		one, rest, err := next(sig)
		if err != nil {
			return nil, err
		}
		v, err := d.get(one)
		if err != nil {
			return nil, err
		}
		out, sig = append(out, v), rest
	}
	return out, nil
}
