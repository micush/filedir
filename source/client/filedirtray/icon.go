//go:build linux || windows || darwin

package main

// The tray icon is drawn here, so that the program is one file: a disc with a ring of two arrows, blue when all is
// well, grey when paused, orange when the person is needed.

import "math"

func icon(size int, state string) []any {
	col := [3]byte{0x2b, 0x7d, 0xd8}
	switch state {
	case "paused":
		col = [3]byte{0x8a, 0x8a, 0x8a}
	case "attention":
		col = [3]byte{0xe8, 0x7a, 0x0c}
	}
	px := make([]byte, size*size*4) // ARGB, most significant byte first
	mid := float64(size) / 2
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			var disc, ink float64
			const n = 4 // samples a side, for smooth edges
			for sy := 0; sy < n; sy++ {
				for sx := 0; sx < n; sx++ {
					dx := (float64(x) + (float64(sx)+0.5)/n - mid) / mid
					dy := (float64(y) + (float64(sy)+0.5)/n - mid) / mid
					r, a := math.Hypot(dx, dy), math.Atan2(dy, dx)*180/math.Pi
					if r <= 0.98 {
						disc++
					}
					gap := a > -20 && a < 40 || a > 160 || a < -140
					if r > 0.40 && r < 0.62 && !gap || arrow(dx, dy) || arrow(-dx, -dy) {
						ink++
					}
				}
			}
			if disc == 0 {
				continue
			}
			i, k := (y*size+x)*4, ink/disc
			px[i] = byte(disc / (n * n) * 255)
			for c := 0; c < 3; c++ {
				px[i+1+c] = byte(float64(col[c])*(1-k) + 255*k)
			}
		}
	}
	return []any{int32(size), int32(size), px}
}

// arrow is the head at the right end of the upper half of the ring, pointing down.
func arrow(x, y float64) bool {
	return y >= -0.22 && y <= 0.14 && math.Abs(x-0.50) <= (0.14-y)*0.75
}
