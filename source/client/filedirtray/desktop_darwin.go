package main

// The app's line to macOS.

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"filedir/client/cocoa"
)

const pathHint = "/Users/you/folder"

const (
	installNot    = "Not in Applications yet."
	installYes    = "FileDirector Sync is in Applications."
	installAdd    = "Add to Applications"
	installRemove = "Remove from Applications"
)

// shell is what the menu bar icon and the notifications hang on.
type shell struct{ icon *tray }

type session = *shell

func (a *app) prefersDark() (dark bool) {
	cocoa.Sync(func() {
		defaults := cocoa.Msg(cocoa.Class("NSUserDefaults"), "standardUserDefaults")
		dark = cocoa.GoString(cocoa.Msg(defaults, "stringForKey:", cocoa.String("AppleInterfaceStyle"))) == "Dark"
	})
	return dark
}

// tooWide: a whole disk is too much to sync.
func tooWide(dir string) bool { return dir == "/Volumes" || filepath.Dir(dir) == "/Volumes" }

// parent is the folder above dir; false: there is none.
func parent(dir string) (string, bool) { return filepath.Dir(dir), dir != "/" }

// drives: there is one tree here, other disks being under /Volumes.
func drives() []string { return nil }

// hidden: dot files, and what Finder is told not to show.
func hidden(e os.DirEntry) bool {
	if strings.HasPrefix(e.Name(), ".") {
		return true
	}
	info, err := e.Info()
	if err != nil {
		return false
	}
	const hiddenFlag = 0x8000 // UF_HIDDEN
	s, ok := info.Sys().(*syscall.Stat_t)
	return ok && s.Flags&hiddenFlag != 0
}

// open shows a folder in Finder.
func open(dir string) { go exec.Command("/usr/bin/open", dir).Run() }

// script runs AppleScript.  What is to be shown goes in as arguments, never as part of the script: some of it comes
// from the server.
func script(line string, args ...string) {
	exec.Command("/usr/bin/osascript", append([]string{"-e", "on run argv", "-e", line, "-e", "end run", "--"}, args...)...).Run()
}

// notify shows a notification.
func notify(_ *shell, summary, body string) {
	go script("display notification (item 1 of argv) with title (item 2 of argv)", body, summary)
}

// alert is for what has to be read even when there is no window and no menu bar icon.
func alert(text string) {
	script("display alert (item 1 of argv) message (item 2 of argv)", title, text)
}
