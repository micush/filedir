package main

// Installing is for this account only: the app is copied to ~/Applications unless it is in an Applications folder
// already, and a LaunchAgent starts it at login.

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const (
	program = "filedir-sync"
	appID   = "io.filedir.Sync"
	appName = "FileDirector Sync.app"
	inside  = "Contents/MacOS/filedir-tray"
)

func home() string {
	d, _ := os.UserHomeDir()
	return d
}

// bundle is the .app this program runs from; "": it was started bare.
func bundle() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if b, ok := strings.CutSuffix(exe, "/"+inside); ok && strings.HasSuffix(b, ".app") {
		return b
	}
	return ""
}

func inApplications(b string) bool {
	d := filepath.Dir(b)
	return d == "/Applications" || d == filepath.Join(home(), "Applications")
}

func ownCopy() string { return filepath.Join(home(), "Applications", appName) }

// appPath is the installed app: the one running if it is in Applications, else the copy there is or would be.
func appPath() string {
	if b := bundle(); b != "" && inApplications(b) {
		return b
	}
	for _, p := range []string{ownCopy(), filepath.Join("/Applications", appName)} {
		if _, err := os.Stat(filepath.Join(p, inside)); err == nil {
			return p
		}
	}
	return ownCopy()
}

func agent() string { return filepath.Join(home(), "Library", "LaunchAgents", appID+".plist") }

// present: there is an app in place.
func present() bool {
	_, err := os.Stat(filepath.Join(appPath(), inside))
	return err == nil
}

// installed: the app is in place and starts at login.
func installed() bool { return present() && autostarts() }

// copyApp writes the running app over dst, each file complete before it takes the old one's place.
func copyApp(dst string) error {
	src := bundle()
	if src == "" {
		return errors.New("start FileDirector Sync from its app to add it")
	}
	if src == dst {
		return nil
	}
	return filepath.WalkDir(src, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		to := filepath.Join(dst, rel)
		if e.IsDir() {
			return os.MkdirAll(to, 0o755)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		mode := os.FileMode(0o644)
		if info, err := e.Info(); err == nil {
			mode = info.Mode().Perm()
		}
		if err := os.WriteFile(to+".new", data, mode); err != nil {
			return err
		}
		return os.Rename(to+".new", to)
	})
}

// newer: this app was started from elsewhere than where it is installed, and is not the same as that one.
func newer() bool {
	b := bundle()
	if b == "" || inApplications(b) || !present() {
		return false
	}
	x, e1 := os.ReadFile(filepath.Join(b, inside))
	y, e2 := os.ReadFile(filepath.Join(appPath(), inside))
	return e1 == nil && e2 == nil && !bytes.Equal(x, y)
}

func install() error {
	if !present() {
		if err := copyApp(ownCopy()); err != nil {
			return err
		}
	}
	return setAutostart(true)
}

func uninstall() error {
	err := setAutostart(false)
	if p := ownCopy(); present() && appPath() == p {
		err = errors.Join(err, os.RemoveAll(p))
	}
	return err
}

func autostarts() bool {
	_, err := os.Stat(agent())
	return err == nil
}

func setAutostart(on bool) error {
	if !on {
		err := os.Remove(agent())
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	exe := filepath.Join(appPath(), inside)
	if _, err := os.Stat(exe); err != nil {
		if exe, err = os.Executable(); err != nil {
			return err
		}
	}
	var path bytes.Buffer
	xml.EscapeText(&path, []byte(exe))
	plist := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>` + appID + `</string>
<key>ProgramArguments</key><array><string>` + path.String() + `</string><string>--background</string></array>
<key>RunAtLoad</key><true/>
<key>LimitLoadToSessionType</key><string>Aqua</string>
</dict></plist>
`
	if err := os.MkdirAll(filepath.Dir(agent()), 0o755); err != nil {
		return err
	}
	return os.WriteFile(agent(), []byte(plist), 0o644)
}
