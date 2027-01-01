//go:build linux

package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/png"
	"os"
	"testing"
)

// The macOS app's icon file is made from the same drawing as the tray icon: ICNS=path go test -run TestICNS.
func TestICNS(t *testing.T) {
	path := os.Getenv("ICNS")
	if path == "" {
		t.Skip("set ICNS to write the macOS icon")
	}
	var body bytes.Buffer
	for _, s := range []struct {
		name string
		size int
	}{{"ic07", 128}, {"ic08", 256}, {"ic09", 512}} {
		argb := icon(s.size, "ok")[2].([]byte)
		img := image.NewNRGBA(image.Rect(0, 0, s.size, s.size))
		for i := 0; i < len(argb); i += 4 {
			img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = argb[i+1], argb[i+2], argb[i+3], argb[i]
		}
		var p bytes.Buffer
		if err := png.Encode(&p, img); err != nil {
			t.Fatal(err)
		}
		body.WriteString(s.name)
		binary.Write(&body, binary.BigEndian, uint32(p.Len()+8))
		body.Write(p.Bytes())
	}
	var out bytes.Buffer
	out.WriteString("icns")
	binary.Write(&out, binary.BigEndian, uint32(body.Len()+8))
	out.Write(body.Bytes())
	if err := os.WriteFile(path, out.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}
