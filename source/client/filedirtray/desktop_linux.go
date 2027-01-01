package main

import (
	"image/color"
	"os"
	"path/filepath"
	"strings"

	"filedir/client/dbus"
)

// session is the app's line to the desktop.
type session = *dbus.Conn

const pathHint = "/home/you/folder"

const (
	installNot    = "Not in your applications yet."
	installYes    = "FileDirector Sync is in your applications."
	installAdd    = "Add to applications"
	installRemove = "Remove from applications"
)

// tooWide: there is nothing wider than what is refused already.
func tooWide(string) bool { return false }

// prefersDark asks the desktop (KDE and GNOME both answer), and reads KDE's own settings if it does not.
func (a *app) prefersDark() bool {
	if a.bus != nil {
		out, err := a.bus.Call("org.freedesktop.portal.Desktop", "/org/freedesktop/portal/desktop", "org.freedesktop.portal.Settings", "Read", "ss",
			"org.freedesktop.appearance", "color-scheme")
		if err == nil && len(out) == 1 {
			value := out[0]
			for {
				inner, ok := value.(dbus.Variant)
				if !ok {
					break
				}
				value = inner.Value
			}
			if n, ok := value.(uint32); ok && n != 0 {
				return n == 1
			}
		}
	}
	b, err := os.ReadFile(filepath.Join(xdg("XDG_CONFIG_HOME", ".config"), "kdeglobals"))
	return err == nil && darkKDE(string(b))
}

// darkKDE: the window background of KDE's colour scheme is dark.
func darkKDE(globals string) bool {
	section := ""
	for _, line := range strings.Split(globals, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			section = line
		} else if v, ok := strings.CutPrefix(line, "BackgroundNormal="); ok && section == "[Colors:Window]" {
			var c color.RGBA
			parts := strings.Split(v, ",")
			if len(parts) < 3 {
				return false
			}
			c.R, c.G, c.B = byte(atoi(parts[0])), byte(atoi(parts[1])), byte(atoi(parts[2]))
			return int(c.R)*3+int(c.G)*6+int(c.B) < 1280
		}
	}
	return false
}

// parent is the folder above dir; false: there is none.
func parent(dir string) (string, bool) { return filepath.Dir(dir), dir != "/" }

// drives: there is one tree here, so no list of them.
func drives() []string { return nil }

func hidden(e os.DirEntry) bool { return strings.HasPrefix(e.Name(), ".") }
