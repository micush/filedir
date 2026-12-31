//go:build linux

package main

import (
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

// dialogs asks the person through the desktop's own dialog program: kdialog on KDE, zenity elsewhere.
type dialogs struct {
	kde  bool
	path string
}

const title = "filedir Sync"

func findDialogs() (*dialogs, error) {
	order := []string{"zenity", "kdialog"}
	if strings.Contains(strings.ToUpper(os.Getenv("XDG_CURRENT_DESKTOP")), "KDE") {
		order = []string{"kdialog", "zenity"}
	}
	for _, n := range order {
		if p, err := exec.LookPath(n); err == nil {
			return &dialogs{n == "kdialog", p}, nil
		}
	}
	return nil, errors.New("install kdialog (KDE) or zenity (GNOME)")
}

// plain keeps text from being read as markup by kdialog (zenity is told not to).
func (d *dialogs) plain(s string) string {
	if d.kde {
		s = strings.NewReplacer("<", "‹", ">", "›").Replace(s)
	}
	if strings.HasPrefix(s, "-") {
		s = " " + s
	}
	return s
}

// run gives what the dialog printed; false: cancelled, closed or "no".
func (d *dialogs) run(args ...string) (string, bool) {
	out, err := exec.Command(d.path, append([]string{"--title=" + title}, args...)...).Output()
	return strings.TrimRight(string(out), "\n"), err == nil
}

func (d *dialogs) input(label, def string) (string, bool) {
	if d.kde {
		return d.run("--inputbox", d.plain(label), d.plain(def))
	}
	return d.run("--entry", "--width=420", "--text="+markup(label), "--entry-text="+def)
}

func (d *dialogs) password(label string) (string, bool) {
	if d.kde {
		return d.run("--password", d.plain(label))
	}
	return d.run("--entry", "--hide-text", "--width=420", "--text="+markup(label))
}

func (d *dialogs) directory(start string) (string, bool) {
	// the window's title is all a folder chooser can say; the last one given counts
	const where = "--title=Folder on this computer to sync into"
	if d.kde {
		return d.run(where, "--getexistingdirectory", start)
	}
	return d.run(where, "--file-selection", "--directory", "--filename="+start+"/")
}

// choose returns the index of the option picked.
func (d *dialogs) choose(text string, options []string) (int, bool) {
	var args []string
	if d.kde {
		args = []string{"--menu", d.plain(text)}
	} else {
		args = []string{"--list", "--text=" + markup(text), "--column=n", "--column= ", "--hide-column=1", "--print-column=1", "--hide-header", "--width=420", "--height=520", "--"}
	}
	for i, o := range options {
		args = append(args, strconv.Itoa(i), d.plain(o))
	}
	out, ok := d.run(args...)
	n, err := strconv.Atoi(strings.TrimSpace(out))
	return n, ok && err == nil && n >= 0 && n < len(options)
}

// ask is a yes or no question where either answer does no harm.
func (d *dialogs) ask(text string) bool {
	if d.kde {
		_, ok := d.run("--yesno", d.plain(text))
		return ok
	}
	_, ok := d.run("--question", "--no-markup", "--width=460", "--text="+text)
	return ok
}

// confirm asks before something that cannot lightly be undone: no is the default.  kdialog's yes and no would
// make yes the default, so there it is a list with no first.
func (d *dialogs) confirm(text string) bool {
	if d.kde {
		n, ok := d.choose(fold(text, 64), []string{"No", "Yes, go on"})
		return ok && n == 1
	}
	_, ok := d.run("--question", "--no-markup", "--default-cancel", "--width=460", "--text="+text)
	return ok
}

// fold breaks long lines, which kdialog's list does not do by itself.
func fold(s string, width int) string {
	var out []string
	for _, line := range strings.Split(s, "\n") {
		cur := ""
		for _, w := range strings.Fields(line) {
			if cur != "" && len(cur)+1+len(w) > width {
				out, cur = append(out, cur), ""
			}
			if cur != "" {
				cur += " "
			}
			cur += w
		}
		out = append(out, cur)
	}
	return strings.Join(out, "\n")
}

func (d *dialogs) info(text string) {
	if d.kde {
		d.run("--msgbox", d.plain(text))
		return
	}
	d.run("--info", "--no-markup", "--width=460", "--text="+text)
}
