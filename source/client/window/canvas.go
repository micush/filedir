//go:build linux || windows || darwin

package window

import (
	"image"
	"image/color"
	"math"
)

// canvas is what is drawn on: an image, a clip, and the fonts.
type canvas struct {
	img     *image.RGBA
	clip    image.Rectangle
	regular []*face
	bold    *face
	glyphs  map[glyphKey]*glyph
}

type glyphKey struct {
	r    rune
	size float64
	bold bool
}

type glyph struct {
	mask    []byte
	x, y    int // of the mask's corner from the pen on the baseline
	w, h    int
	advance float64
}

// raster collects the coverage of closed outlines.
type raster struct {
	w, h int
	a    []float64
}

func newRaster(w, h int) *raster { return &raster{w, h, make([]float64, (w+2)*h)} }

// line adds one edge; x is kept within the raster.
func (r *raster) line(p0, p1 point) {
	p0.x, p1.x = min(max(p0.x, 0), float64(r.w)), min(max(p1.x, 0), float64(r.w))
	if math.Abs(p0.y-p1.y) < 1e-9 {
		return
	}
	dir := 1.0
	if p0.y > p1.y {
		dir, p0, p1 = -1, p1, p0
	}
	dxdy := (p1.x - p0.x) / (p1.y - p0.y)
	x := p0.x
	if p0.y < 0 {
		x -= p0.y * dxdy
	}
	for y := max(0, int(p0.y)); y < min(r.h, int(math.Ceil(p1.y))); y++ {
		row := r.a[y*(r.w+2):]
		dy := min(float64(y+1), p1.y) - max(float64(y), p0.y)
		next := x + dxdy*dy
		d := dy * dir
		x0, x1 := min(x, next), max(x, next)
		x0f := math.Floor(x0)
		i0, i1 := int(x0f), int(math.Ceil(x1))
		i0 = max(i0, 0)
		if i1 <= i0+1 {
			mid := 0.5*(x+next) - x0f
			row[i0] += d - d*mid
			row[i0+1] += d * mid
		} else {
			s := 1 / (x1 - x0)
			f0 := x0 - x0f
			a0 := 0.5 * s * (1 - f0) * (1 - f0)
			f1 := x1 - float64(i1) + 1
			am := 0.5 * s * f1 * f1
			row[i0] += d * a0
			if i1 == i0+2 {
				row[i0+1] += d * (1 - a0 - am)
			} else {
				a1 := s * (1.5 - f0)
				row[i0+1] += d * (a1 - a0)
				for i := i0 + 2; i < i1-1; i++ {
					row[i] += d * s
				}
				a2 := a1 + float64(i1-i0-3)*s
				row[i1-1] += d * (1 - a2 - am)
			}
			row[i1] += d * am
		}
		x = next
	}
}

func (r *raster) polygon(p []point) {
	for i := range p {
		r.line(p[i], p[(i+1)%len(p)])
	}
}

func (r *raster) mask() []byte {
	m := make([]byte, r.w*r.h)
	for y := 0; y < r.h; y++ {
		sum := 0.0
		for x := 0; x < r.w; x++ {
			sum += r.a[y*(r.w+2)+x]
			m[y*r.w+x] = byte(min(math.Abs(sum), 1)*255 + 0.5)
		}
	}
	return m
}

// blend lays col over the image through mask, placed at (x, y).
func (c *canvas) blend(x, y, w, h int, mask []byte, col color.RGBA) {
	r := image.Rect(x, y, x+w, y+h).Intersect(c.clip).Intersect(c.img.Rect)
	for py := r.Min.Y; py < r.Max.Y; py++ {
		row := c.img.Pix[py*c.img.Stride:]
		for px := r.Min.X; px < r.Max.X; px++ {
			a := uint32(col.A)
			if mask != nil {
				a = a * uint32(mask[(py-y)*w+px-x]) / 255
			}
			if a == 0 {
				continue
			}
			p := row[px*4:]
			p[0] = byte((uint32(col.R)*a + uint32(p[0])*(255-a)) / 255)
			p[1] = byte((uint32(col.G)*a + uint32(p[1])*(255-a)) / 255)
			p[2] = byte((uint32(col.B)*a + uint32(p[2])*(255-a)) / 255)
			p[3] = 255
		}
	}
}

func (c *canvas) fill(r image.Rectangle, col color.RGBA) {
	c.blend(r.Min.X, r.Min.Y, r.Dx(), r.Dy(), nil, col)
}

// rounded traces a rectangle with round corners, one way round or the other.
func rounded(x0, y0, x1, y1, rad float64, reverse bool) []point {
	rad = max(0, min(rad, min(x1-x0, y1-y0)/2))
	var p []point
	corner := func(cx, cy, from float64) {
		for i := 0; i < 9; i++ {
			a := (from + float64(i)*90/8) * math.Pi / 180
			p = append(p, point{cx + rad*math.Cos(a), cy + rad*math.Sin(a)})
		}
	}
	corner(x1-rad, y0+rad, -90)
	corner(x1-rad, y1-rad, 0)
	corner(x0+rad, y1-rad, 90)
	corner(x0+rad, y0+rad, 180)
	if reverse {
		for i, j := 0, len(p)-1; i < j; i, j = i+1, j-1 {
			p[i], p[j] = p[j], p[i]
		}
	}
	return p
}

// shape draws the outlines that add is given, within r.
func (c *canvas) shape(r image.Rectangle, col color.RGBA, add func(*raster)) {
	if r.Empty() || !r.Overlaps(c.clip) {
		return
	}
	ra := newRaster(r.Dx(), r.Dy())
	add(ra)
	c.blend(r.Min.X, r.Min.Y, r.Dx(), r.Dy(), ra.mask(), col)
}

func (c *canvas) round(r image.Rectangle, rad int, col color.RGBA) {
	c.shape(r, col, func(ra *raster) {
		ra.polygon(rounded(0, 0, float64(r.Dx()), float64(r.Dy()), float64(rad), false))
	})
}

// border is the outline of a rounded rectangle, width pixels wide, inside r.
func (c *canvas) border(r image.Rectangle, rad int, width float64, col color.RGBA) {
	c.shape(r, col, func(ra *raster) {
		w, h := float64(r.Dx()), float64(r.Dy())
		ra.polygon(rounded(0, 0, w, h, float64(rad), false))
		ra.polygon(rounded(width, width, w-width, h-width, float64(rad)-width, true))
	})
}

// stroke draws connected straight lines with round ends, in a square of pixels at (x, y) whose side is size;
// the points are in hundredths of it.
func (c *canvas) stroke(x, y, size int, width float64, col color.RGBA, pts ...[2]float64) {
	r := image.Rect(x, y, x+size, y+size)
	k := float64(size) / 100
	c.shape(r, col, func(ra *raster) {
		h := width / 2
		dot := func(p point) { ra.polygon(rounded(p.x-h, p.y-h, p.x+h, p.y+h, h, false)) }
		for i := 1; i < len(pts); i++ {
			a, b := point{pts[i-1][0] * k, pts[i-1][1] * k}, point{pts[i][0] * k, pts[i][1] * k}
			dx, dy := b.x-a.x, b.y-a.y
			n := math.Hypot(dx, dy)
			if n == 0 {
				continue
			}
			ox, oy := -dy/n*h, dx/n*h
			// wound the same way as the round ends, so that they add and do not cut holes
			ra.polygon([]point{{a.x - ox, a.y - oy}, {b.x - ox, b.y - oy}, {b.x + ox, b.y + oy}, {a.x + ox, a.y + oy}})
			dot(a)
			dot(b)
		}
	})
}

func (c *canvas) face(r rune, bold bool) (*face, int, bool) {
	if bold && c.bold != nil {
		if g := c.bold.index(r); g != 0 {
			return c.bold, g, false
		}
	}
	for _, f := range c.regular {
		if g := f.index(r); g != 0 {
			return f, g, bold
		}
	}
	return c.regular[0], 0, bold
}

// glyph renders one character at size pixels to the em.
func (c *canvas) glyph(r rune, size float64, bold bool) *glyph {
	key := glyphKey{r, size, bold}
	if g := c.glyphs[key]; g != nil {
		return g
	}
	f, index, thicken := c.face(r, bold)
	scale := size / f.em
	extra := 0.0
	if thicken {
		extra = size / 24
	}
	g := &glyph{advance: f.advance(index)*scale + extra}
	contours := f.outline(index, 0)
	if len(contours) > 0 {
		x0, y0, x1, y1 := math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
		for _, co := range contours {
			for _, p := range co {
				x0, x1 = min(x0, p.x*scale), max(x1, p.x*scale)
				y0, y1 = min(y0, -p.y*scale), max(y1, -p.y*scale)
			}
		}
		g.x, g.y = int(math.Floor(x0)), int(math.Floor(y0))
		g.w, g.h = int(math.Ceil(x1+extra))-g.x+1, int(math.Ceil(y1))-g.y+1
		if g.w > 0 && g.h > 0 && g.w < 1000 && g.h < 1000 {
			draw := func(shift float64) []byte {
				ra := newRaster(g.w, g.h)
				for _, co := range contours {
					ra.polygon(flatten(co, func(p point) point { return point{p.x*scale - float64(g.x) + shift, -p.y*scale - float64(g.y)} }))
				}
				return ra.mask()
			}
			g.mask = draw(0)
			if thicken {
				for i, v := range draw(extra) {
					g.mask[i] = max(g.mask[i], v)
				}
			}
		}
	}
	c.glyphs[key] = g
	return g
}

// flatten turns a TrueType contour, with its quadratic curves, into straight edges.
func flatten(co []glyphPoint, at func(point) point) []point {
	n := len(co)
	if n < 2 {
		return nil
	}
	mid := func(a, b point) point { return point{(a.x + b.x) / 2, (a.y + b.y) / 2} }
	start := 0
	for start < n && !co[start].on {
		start++
	}
	var pen point
	if start == n {
		start, pen = 0, mid(at(co[n-1].point), at(co[0].point))
	} else {
		pen = at(co[start].point)
		start++
	}
	out := []point{pen}
	var ctrl *point
	curve := func(c, to point) {
		for i := 1; i <= 8; i++ {
			t := float64(i) / 8
			u := 1 - t
			out = append(out, point{u*u*pen.x + 2*u*t*c.x + t*t*to.x, u*u*pen.y + 2*u*t*c.y + t*t*to.y})
		}
		pen = to
	}
	for i := 0; i < n; i++ {
		q := co[(start+i)%n]
		p := at(q.point)
		switch {
		case q.on && ctrl != nil:
			curve(*ctrl, p)
			ctrl = nil
		case q.on:
			out, pen = append(out, p), p
		default:
			if ctrl != nil {
				curve(*ctrl, mid(*ctrl, p))
			}
			c := p
			ctrl = &c
		}
	}
	if ctrl != nil {
		curve(*ctrl, out[0])
	}
	return out
}

func (c *canvas) width(s string, size float64, bold bool) int {
	w := 0.0
	for _, r := range s {
		w += c.glyph(r, size, bold).advance
	}
	return int(math.Ceil(w))
}

// text writes s with its top left at (x, y); a line is about 1.35 times size high.
func (c *canvas) text(x, y int, s string, size float64, bold bool, col color.RGBA) {
	f := c.regular[0]
	base := y + int(math.Round(size*1.35/2+size*(f.ascent-f.descent)/f.em/2))
	pen := float64(x)
	for _, r := range s {
		g := c.glyph(r, size, bold)
		if g.mask != nil {
			c.blend(int(math.Round(pen))+g.x, base+g.y, g.w, g.h, g.mask, col)
		}
		pen += g.advance
	}
}
