//go:build linux

package window

import (
	"encoding/binary"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

var be = binary.BigEndian

// face is a TrueType font, read as far as drawing text needs: which glyph a character is, how wide, and its outline.
// The hinting and the variations are left alone; a variable font shows its default, the regular weight.
type face struct {
	glyf, loca, hmtx, cmap []byte
	em                     float64
	ascent, descent        float64
	longLoca               bool
	metrics, glyphs        int
}

var errFont = errors.New("not a TrueType font")

func parseFont(data []byte) (f *face, err error) {
	defer func() {
		if recover() != nil { // a font that is cut short or wrong
			f, err = nil, errFont
		}
	}()
	start := 0
	if string(data[:4]) == "ttcf" {
		start = int(be.Uint32(data[12:]))
	}
	if v := be.Uint32(data[start:]); v != 0x00010000 && v != 0x74727565 {
		return nil, errFont
	}
	tables := map[string][]byte{}
	for i := range int(be.Uint16(data[start+4:])) {
		e := data[start+12+i*16:]
		off, n := int(be.Uint32(e[8:])), int(be.Uint32(e[12:]))
		tables[string(e[:4])] = data[off : off+n]
	}
	head, hhea, maxp := tables["head"], tables["hhea"], tables["maxp"]
	f = &face{glyf: tables["glyf"], loca: tables["loca"], hmtx: tables["hmtx"]}
	f.em = float64(be.Uint16(head[18:]))
	f.longLoca = be.Uint16(head[50:]) != 0
	f.ascent = float64(int16(be.Uint16(hhea[4:])))
	f.descent = -float64(int16(be.Uint16(hhea[6:])))
	f.metrics = int(be.Uint16(hhea[34:]))
	f.glyphs = int(be.Uint16(maxp[4:]))
	cmap := tables["cmap"]
	best := 0
	for i := range int(be.Uint16(cmap[2:])) {
		e := cmap[4+i*8:]
		sub := cmap[be.Uint32(e[4:]):]
		platform, format := be.Uint16(e), int(be.Uint16(sub))
		if (platform == 0 || platform == 3) && (format == 4 || format == 12) && format > best {
			best, f.cmap = format, sub
		}
	}
	if f.glyf == nil || f.loca == nil || f.cmap == nil || f.em == 0 || f.metrics == 0 {
		return nil, errFont
	}
	return f, nil
}

// index is the glyph for r; 0: the font has none.
func (f *face) index(r rune) (g int) {
	defer func() {
		if recover() != nil {
			g = 0
		}
	}()
	c := f.cmap
	if be.Uint16(c) == 12 {
		for i := range int(be.Uint32(c[12:])) {
			e := c[16+i*12:]
			if lo, hi := rune(be.Uint32(e)), rune(be.Uint32(e[4:])); r >= lo && r <= hi {
				return int(be.Uint32(e[8:])) + int(r-lo)
			}
		}
		return 0
	}
	if r > 0xffff {
		return 0
	}
	n := int(be.Uint16(c[6:]))
	ends, starts := 14, 16+n
	deltas, offsets := 16+n*2, 16+n*3
	for i := 0; i < n; i += 2 {
		if uint16(r) > be.Uint16(c[ends+i:]) {
			continue
		}
		lo := be.Uint16(c[starts+i:])
		if uint16(r) < lo {
			return 0
		}
		delta, off := be.Uint16(c[deltas+i:]), int(be.Uint16(c[offsets+i:]))
		if off == 0 {
			return int(uint16(r) + delta)
		}
		id := be.Uint16(c[offsets+i+off+int(uint16(r)-lo)*2:])
		if id == 0 {
			return 0
		}
		return int(id + delta)
	}
	return 0
}

func (f *face) advance(g int) float64 {
	i := min(g, f.metrics-1)
	if i*4+2 > len(f.hmtx) {
		return 0
	}
	return float64(be.Uint16(f.hmtx[i*4:]))
}

type point struct{ x, y float64 }

type glyphPoint struct {
	point
	on bool
}

// outline gives the contours of glyph g in font units, y upwards.
func (f *face) outline(g, depth int) (out [][]glyphPoint) {
	defer func() {
		if recover() != nil {
			out = nil
		}
	}()
	if g < 0 || g >= f.glyphs || depth > 6 {
		return nil
	}
	var from, to int
	if f.longLoca {
		from, to = int(be.Uint32(f.loca[g*4:])), int(be.Uint32(f.loca[g*4+4:]))
	} else {
		from, to = int(be.Uint16(f.loca[g*2:]))*2, int(be.Uint16(f.loca[g*2+2:]))*2
	}
	if to <= from {
		return nil // a space
	}
	d := f.glyf[from:to]
	i16 := func(i int) float64 { return float64(int16(be.Uint16(d[i:]))) }
	contours := int(int16(be.Uint16(d)))
	if contours < 0 { // made of other glyphs
		for p := 10; ; {
			flags, part := be.Uint16(d[p:]), int(be.Uint16(d[p+2:]))
			p += 4
			var dx, dy float64
			if flags&1 != 0 {
				dx, dy = i16(p), i16(p+2)
				p += 4
			} else {
				dx, dy = float64(int8(d[p])), float64(int8(d[p+1]))
				p += 2
			}
			if flags&2 == 0 {
				dx, dy = 0, 0 // placed by matching points, which text fonts hardly do
			}
			a, b, c, e := 1.0, 0.0, 0.0, 1.0
			frac := func() float64 { v := i16(p) / 16384; p += 2; return v }
			switch {
			case flags&0x08 != 0:
				a = frac()
				e = a
			case flags&0x40 != 0:
				a = frac()
				e = frac()
			case flags&0x80 != 0:
				a = frac()
				b = frac()
				c = frac()
				e = frac()
			}
			for _, co := range f.outline(part, depth+1) {
				moved := make([]glyphPoint, len(co))
				for i, q := range co {
					moved[i] = glyphPoint{point{a*q.x + c*q.y + dx, b*q.x + e*q.y + dy}, q.on}
				}
				out = append(out, moved)
			}
			if flags&0x20 == 0 {
				return out
			}
		}
	}
	ends := make([]int, contours)
	for i := range ends {
		ends[i] = int(be.Uint16(d[10+i*2:]))
	}
	if contours == 0 {
		return nil
	}
	n := ends[contours-1] + 1
	p := 10 + contours*2
	p += 2 + int(be.Uint16(d[p:])) // hinting
	flags := make([]byte, 0, n)
	for len(flags) < n {
		v := d[p]
		p++
		flags = append(flags, v)
		if v&8 != 0 {
			for r := d[p]; r > 0; r-- {
				flags = append(flags, v)
			}
			p++
		}
	}
	coords := func(short, same byte) []float64 {
		v, at := make([]float64, n), 0.0
		for i := range n {
			switch {
			case flags[i]&short != 0:
				delta := float64(d[p])
				p++
				if flags[i]&same == 0 {
					delta = -delta
				}
				at += delta
			case flags[i]&same == 0:
				at += i16(p)
				p += 2
			}
			v[i] = at
		}
		return v
	}
	xs := coords(2, 16)
	ys := coords(4, 32)
	first := 0
	for _, end := range ends {
		var co []glyphPoint
		for i := first; i <= end; i++ {
			co = append(co, glyphPoint{point{xs[i], ys[i]}, flags[i]&1 != 0})
		}
		out = append(out, co)
		first = end + 1
	}
	return out
}

// fontDirs are where a desktop keeps its fonts.
func fontDirs() []string {
	home, _ := os.UserHomeDir()
	return []string{"/usr/share/fonts", "/usr/local/share/fonts", filepath.Join(home, ".local/share/fonts"), filepath.Join(home, ".fonts")}
}

var (
	regularNames = []string{"notosans-regular.ttf", "notosans[wght].ttf", "notosans[wdth,wght].ttf", "adwaitasans-regular.ttf", "inter-regular.ttf",
		"dejavusans.ttf", "liberationsans-regular.ttf", "ubuntu-r.ttf", "ubuntu[wdth,wght].ttf", "cantarell-regular.ttf", "freesans.ttf"}
	boldNames = []string{"notosans-bold.ttf", "dejavusans-bold.ttf", "liberationsans-bold.ttf", "ubuntu-b.ttf", "cantarell-bold.ttf", "freesansbold.ttf", "inter-bold.ttf"}
)

// findFonts picks the regular faces, the first for the text and the rest for characters it lacks, and a bold one,
// which may be nil.
func findFonts(dirs []string) (regular []*face, bold *face, err error) {
	found := map[string]string{}
	var others []string
	for _, d := range dirs {
		filepath.WalkDir(d, func(path string, e fs.DirEntry, err error) error {
			if err == nil && !e.IsDir() {
				name := strings.ToLower(e.Name())
				if _, ok := found[name]; !ok {
					found[name] = path
				}
				if strings.HasSuffix(name, ".ttf") && len(others) < 40 {
					others = append(others, path)
				}
			}
			return nil
		})
	}
	load := func(path string) *face {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		f, err := parseFont(data)
		if err != nil {
			return nil
		}
		return f
	}
	for _, n := range regularNames {
		if p := found[n]; p != "" && len(regular) < 3 {
			if f := load(p); f != nil {
				regular = append(regular, f)
			}
		}
	}
	for _, p := range others {
		if len(regular) > 0 {
			break
		}
		if f := load(p); f != nil && f.index('a') != 0 {
			regular = append(regular, f)
		}
	}
	if len(regular) == 0 {
		return nil, nil, errors.New("no TrueType font found: install one, such as DejaVu Sans or Noto Sans")
	}
	// the bold of the same family as the text, or none: the regular is then thickened
	first := ""
	for _, n := range regularNames {
		if found[n] != "" {
			first = n
			break
		}
	}
	family, _, _ := strings.Cut(strings.TrimSuffix(first, ".ttf"), "-")
	for _, n := range boldNames {
		if p := found[n]; p != "" && family != "" && strings.HasPrefix(n, family) {
			bold = load(p)
			break
		}
	}
	return regular, bold, nil
}
