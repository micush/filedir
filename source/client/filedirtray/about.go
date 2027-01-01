package main

// The About tab: which release this is, which the server is, and what it runs on.

import (
	"context"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"filedir/client/engine"
	"filedir/client/window"
)

// askVersion asks the server which release it is, each time the tab is opened: it may have been updated.
func (v *view) askVersion() {
	a := v.a
	go a.lookForUpdate(true)
	v.run("Asking the server…", func() func() {
		ctx, cancel := context.WithTimeout(a.ctx, 15*time.Second)
		defer cancel()
		a.cfg.Client().Folders(ctx) // what it says is kept; without an answer the last one stays
		return nil
	})
}

// about is what the tab lists.
func (v *view) about() [][2]string {
	a := v.a
	server := "Not signed in"
	address := ""
	if a.signedIn() {
		a.mu.Lock()
		address = strings.TrimPrefix(a.server, "https://")
		a.mu.Unlock()
		switch s := a.cfg.ServerVersion(); {
		case s == engine.OlderServer:
			server = "Older than 168"
		case s != "":
			server = s
		case v.busy != "":
			server = "Asking…"
		default:
			server = "No answer yet"
		}
	}
	built := runtime.Version()
	if strings.HasPrefix(built, "go1.20") {
		built += " (for older systems)"
	}
	processor := map[string]string{"amd64": "Intel/AMD 64-bit", "386": "Intel/AMD 32-bit", "arm64": "ARM 64-bit", "arm": "ARM 32-bit"}[runtime.GOARCH]
	if processor == "" {
		processor = runtime.GOARCH
	}
	rows := [][2]string{{"Client version", engine.Version}, {"Server version", server}}
	if address != "" {
		rows = append(rows, [2]string{"Server", address})
	}
	rows = append(rows, [2]string{"System", systemName()}, [2]string{"Processor", processor}, [2]string{"Built with", built})
	if p, err := os.Executable(); err == nil {
		rows = append(rows, [2]string{"Running from", p})
	}
	return rows
}

func (v *view) aboutTab(u *window.UI, y, w int) int {
	rows := v.about()
	h := 40 + len(rows)*30
	u.Card(window.Rect{X: 20, Y: y, W: w, H: h})
	for i, row := range rows {
		ry := y + 24 + i*30
		u.Text(40, ry, row[0], 14, false, u.T.Dim)
		// a long path is cut at the front, where it says least
		text := row[1]
		for r := []rune(text); len(r) > 1 && u.Width(text, 14, false) > w-170; {
			r = r[1:]
			text = "…" + string(r)
		}
		u.Text(170, ry, text, 14, false, u.T.Text)
	}
	y += h
	a := v.a
	version, busy := a.offered()
	if version == 0 {
		return y
	}
	a.mu.Lock()
	problem := a.updateProblem
	a.mu.Unlock()
	y += 12
	h = 68
	if problem != "" {
		h = 94
	}
	u.Card(window.Rect{X: 20, Y: y, W: w, H: h})
	label := "Update to v" + strconv.Itoa(version)
	if busy {
		label = "Updating…"
	}
	if u.Button("update", window.Rect{X: 40, Y: y + 17, W: u.ButtonWidth(label), H: 34}, label, window.Primary, !busy) {
		a.installUpdate()
	}
	if problem != "" {
		text := problem
		for r := []rune(text); len(r) > 1 && u.Width(text, 13, false) > w-40; {
			r = r[:len(r)-1]
			text = string(r) + "…"
		}
		u.Text(40, y+64, text, 13, false, u.T.Bad)
	}
	return y + h
}
