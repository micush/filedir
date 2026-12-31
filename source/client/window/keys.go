//go:build linux

package window

import "unicode"

// Key is a key that was pressed: a character, or one of the named keys.
type Key struct {
	Rune  rune
	Name  string
	Shift bool
	Ctrl  bool
}

var named = map[uint32]string{
	0xff08: "BackSpace", 0xff09: "Tab", 0xfe20: "Tab", 0xff0d: "Enter", 0xff8d: "Enter", 0xff1b: "Escape", 0xffff: "Delete", 0xff9f: "Delete",
	0xff50: "Home", 0xff51: "Left", 0xff52: "Up", 0xff53: "Right", 0xff54: "Down", 0xff55: "PageUp", 0xff56: "PageDown", 0xff57: "End",
}

func keyRune(sym uint32) rune {
	switch {
	case sym >= 0x20 && sym <= 0x7e, sym >= 0xa0 && sym <= 0xff:
		return rune(sym)
	case sym&0xff000000 == 0x01000000:
		return rune(sym & 0xffffff)
	case sym >= 0xffb0 && sym <= 0xffb9:
		return rune('0' + sym - 0xffb0)
	case sym >= 0xffaa && sym <= 0xffaf:
		return rune("*+,-./"[sym-0xffaa])
	case sym == 0xff80:
		return ' '
	case sym == 0x20ac:
		return '€'
	}
	return 0
}

// keyboard is the server's table of what each key code types.
type keyboard struct {
	min  int
	per  int
	syms []uint32
}

func (x *x11) keyboard() keyboard {
	k := keyboard{min: int(x.minKey)}
	r, err := x.ask(101, 0, []byte{x.minKey, x.maxKey - x.minKey + 1, 0, 0})
	if err != nil {
		return k
	}
	k.per = int(r[1])
	for i := 32; i+4 <= len(r); i += 4 {
		k.syms = append(k.syms, le.Uint32(r[i:]))
	}
	return k
}

// key reads a press: the code and the state of the modifiers and the layout.
func (k keyboard) key(code byte, state uint16) (Key, bool) {
	at := (int(code) - k.min) * k.per
	if k.per == 0 || at < 0 || at+k.per > len(k.syms) {
		return Key{}, false
	}
	row := k.syms[at : at+k.per]
	col := func(i int) uint32 {
		if i < len(row) {
			return row[i]
		}
		return 0
	}
	shift, lock, ctrl, num := state&1 != 0, state&2 != 0, state&4 != 0, state&0x10 != 0
	base := 0
	if group := state >> 13 & 3; group == 1 && col(2) != 0 {
		base = 2
	}
	if state&0x80 != 0 && col(4) != 0 { // AltGr
		base = 4
	}
	sym := col(base)
	switch {
	case num && col(base+1) >= 0xff80 && col(base+1) <= 0xffbd: // the number pad
		if !shift {
			sym = col(base + 1)
		}
	case shift && col(base+1) != 0:
		sym = col(base + 1)
	}
	out := Key{Shift: shift, Ctrl: ctrl, Name: named[sym]}
	if out.Name == "" {
		out.Rune = keyRune(sym)
		if out.Rune == 0 {
			return Key{}, false
		}
		// Caps Lock turns letters over, so that with Shift they are small again
		switch {
		case !lock || !unicode.IsLetter(out.Rune):
		case shift:
			out.Rune = unicode.ToLower(out.Rune)
		default:
			out.Rune = unicode.ToUpper(out.Rune)
		}
	}
	return out, true
}
