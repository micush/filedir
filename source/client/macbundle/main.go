// macbundle puts the macOS sync client into a zipped .app that runs on both kinds of Mac.  It runs on any system.
//
//	macbundle -amd64 bin -arm64 bin -icns icon.icns -version 163 -min 10.13 -o FileDirectorSync-mac.zip
package main

import (
	"archive/zip"
	"bytes"
	"debug/macho"
	"encoding/binary"
	"flag"
	"fmt"
	"os"
	"time"
)

// universal joins programs for different processors into one file: a short table, then each program, on a page edge.
func universal(programs ...[]byte) ([]byte, error) {
	const align = 14
	head := &bytes.Buffer{}
	binary.Write(head, binary.BigEndian, []uint32{0xcafebabe, uint32(len(programs))})
	var body []byte
	for _, p := range programs {
		f, err := macho.NewFile(bytes.NewReader(p))
		if err != nil {
			return nil, fmt.Errorf("not a macOS program: %w", err)
		}
		for len(body)%(1<<align) != 0 {
			body = append(body, 0)
		}
		binary.Write(head, binary.BigEndian, []uint32{uint32(f.Cpu), f.SubCpu, uint32(1<<align + len(body)), uint32(len(p)), align})
		body = append(body, p...)
	}
	out := make([]byte, 1<<align)
	copy(out, head.Bytes())
	return append(out, body...), nil
}

func plist(version, min string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleName</key><string>FileDirector Sync</string>
<key>CFBundleDisplayName</key><string>FileDirector Sync</string>
<key>CFBundleIdentifier</key><string>io.filedir.Sync</string>
<key>CFBundleExecutable</key><string>filedir-tray</string>
<key>CFBundleIconFile</key><string>icon</string>
<key>CFBundlePackageType</key><string>APPL</string>
<key>CFBundleShortVersionString</key><string>` + version + `</string>
<key>CFBundleVersion</key><string>` + version + `</string>
<key>LSMinimumSystemVersion</key><string>` + min + `</string>
<key>LSUIElement</key><true/>
<key>NSHighResolutionCapable</key><true/>
<key>NSLocalNetworkUsageDescription</key><string>To reach your filedir server.</string>
</dict></plist>
`
}

func run() error {
	amd64 := flag.String("amd64", "", "the program for Intel")
	arm64 := flag.String("arm64", "", "the program for Apple silicon")
	icns := flag.String("icns", "", "the icon file")
	version := flag.String("version", "", "the version number")
	min := flag.String("min", "", "the oldest macOS it runs on")
	out := flag.String("o", "", "the zip to write")
	flag.Parse()
	var files [][]byte
	for _, p := range []string{*amd64, *arm64, *icns} {
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		files = append(files, b)
	}
	program, err := universal(files[0], files[1])
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	const root = "FileDirector Sync.app/Contents/"
	for _, f := range []struct {
		name string
		mode os.FileMode
		data []byte
	}{
		{"Info.plist", 0o644, []byte(plist(*version, *min))},
		{"MacOS/filedir-tray", 0o755, program},
		{"Resources/icon.icns", 0o644, files[2]},
	} {
		h := &zip.FileHeader{Name: root + f.name, Method: zip.Deflate, Modified: time.Now()}
		h.SetMode(f.mode)
		w, err := z.CreateHeader(h)
		if err != nil {
			return err
		}
		if _, err := w.Write(f.data); err != nil {
			return err
		}
	}
	if err := z.Close(); err != nil {
		return err
	}
	return os.WriteFile(*out, buf.Bytes(), 0o644)
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "macbundle:", err)
		os.Exit(1)
	}
}
