//go:build linux || windows || darwin

package main

// The window: five tabs.  It is drawn anew for every click and key by client/window.  Everything that may take a
// while (the network, a pass that has to end first) runs beside it and writes its outcome back under view.mu.

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"filedir/client/engine"
	"filedir/client/slices"
	"filedir/client/window"
)

const (
	tabStatus = iota
	tabFolders
	tabAccount
	tabSettings
	tabAbout
)

type view struct {
	browser  bool               // the sign-in under way is through the browser
	cancel   context.CancelFunc // gives that up
	rates    [2]string          // the speed limits as typed: up, down
	ratesSet bool
	a        *app
	mu       sync.Mutex

	tab   int
	shown int // the tab of the frame before

	// signing in
	server, user, secret string
	trust                *certificate
	insecure             bool
	busy                 string // what is being done, "": nothing
	problem              string // why the last thing did not work

	add     *addForm
	confirm string // the thing whose button asks "really?"
}

// excludeHint shows in an empty field what to type there.
const excludeHint = "*.iso, node_modules/"

type addForm struct {
	folders []string
	folder  int          // -1: not picked
	want    string       // the folder to pick when the list comes
	wantSub string       // and what of it
	edit    *engine.Pair // the folder being changed; nil: one is being added
	subs    []string
	finding bool // the folders inside are being listed
	sub     int  // 0: all of it
	path    string
	exclude string // patterns this computer leaves out
	typed   bool   // the person changed the path: it is left alone
	loading bool
	problem string

	browsing bool
	sel      string    // the folder clicked once in the browser
	selAt    time.Time // and when: a second click soon after opens it
	at       string
	list     []string
	newName  string
}

func newView(a *app) *view {
	v := &view{a: a, server: a.cfg.Server, user: a.cfg.User}
	if a.cfg.SignIn() == "" {
		v.tab = tabAccount
	}
	return v
}

// run does f beside the window, showing what meanwhile.  It is called with view.mu held; f is not, and what it
// returns is run with it held again.
func (v *view) run(what string, f func() func()) {
	if v.busy != "" {
		return
	}
	v.busy, v.problem = what, ""
	go func() {
		done := f()
		v.mu.Lock()
		v.busy = ""
		if done != nil {
			done()
		}
		v.mu.Unlock()
		v.a.refresh()
	}()
}

func (v *view) frame(u *window.UI) {
	v.mu.Lock()
	defer v.mu.Unlock()
	a := v.a
	in := a.signedIn()
	a.mu.Lock()
	user, server := a.user, a.server
	a.mu.Unlock()

	u.Logo(20, 16, 40)
	u.Text(72, 15, "FileDirector Sync", 19, true, u.T.Text)
	who := "Not signed in"
	if in {
		who = user + " on " + strings.TrimPrefix(server, "https://")
	}
	u.Text(72, 40, u.Fit(who, u.W-92, 13, false, false), 13, false, u.T.Dim)

	v.tab = u.Tabs(66, []string{"Status", "Folders", "Account", "Settings", "About"}, v.tab)
	if v.tab != v.shown {
		v.shown, v.confirm, v.problem = v.tab, "", ""
		u.Focus("")
		u.ScrollTop("page")
		if v.add != nil {
			v.add.browsing = false
		}
		if v.tab == tabAbout && in {
			v.askVersion()
		}
	}
	y, end := u.Scroll("page", window.Rect{X: 0, Y: 103, W: u.W, H: u.H - 103})
	y += 16
	w := u.W - 40
	switch v.tab {
	case tabStatus:
		y = v.statusTab(u, y, w)
	case tabFolders:
		y = v.foldersTab(u, y, w)
	case tabAccount:
		y = v.accountTab(u, y, w)
	case tabSettings:
		y = v.settingsTab(u, y, w)
	case tabAbout:
		y = v.aboutTab(u, y, w)
	}
	end(y + 16)
}

// empty is a card that says there is nothing to see here yet, with the way on.
func (v *view) empty(u *window.UI, y, w int, text, button string, tab int) int {
	u.Card(window.Rect{X: 20, Y: y, W: w, H: 110})
	u.Text(40, y+22, text, 15, false, u.T.Text)
	if u.Button("go "+button, window.Rect{X: 40, Y: y + 58, W: u.ButtonWidth(button), H: 34}, button, window.Primary, true) {
		v.tab = tab
	}
	return y + 122
}

// failed shows why the last thing did not work.
func (v *view) failed(u *window.UI, x, y, w int, problem string) int {
	if problem == "" {
		return y
	}
	return y + u.Paragraph(x, y, w, problem, 14, u.T.Bad) + 8
}

func (v *view) statusTab(u *window.UI, y, w int) int {
	a := v.a
	state, line := a.status()
	in := a.signedIn()
	a.mu.Lock()
	paused, syncing, recent := a.paused, a.syncing, slices.Clone(a.recent)
	current := a.current
	a.mu.Unlock()
	pairs := len(a.active())

	kind, col := "ok", u.T.Good
	switch {
	case state == "attention":
		kind, col = "attention", u.T.Warn
	case state == "paused":
		kind, col = "paused", u.T.Dim
	case syncing:
		kind, col = "busy", u.T.Accent
	}
	u.Card(window.Rect{X: 20, Y: y, W: w, H: 152})
	u.Sign(kind, 40, y+20, 56, col)
	u.Text(114, y+24, u.Fit(line, w-114, 20, true, false), 20, true, u.T.Text)
	sub := "1 folder"
	if pairs != 1 {
		sub = itoa(pairs) + " folders"
	}
	u.Text(114, y+54, sub+" kept in step", 14, false, u.T.Dim)
	if syncing && current.Name != "" {
		lead := current.Doing + " "
		if current.Total > 1 {
			lead = itoa(current.N) + " of " + itoa(current.Total) + " · " + lead
		}
		more := ""
		if current.Also > 0 {
			more = " (+" + itoa(current.Also) + " more)"
		}
		// a long path loses its start, so that the file's own name stays
		u.Text(114, y+76, lead+u.Fit(current.Name, w-114-u.Width(lead, 13, false)-u.Width(more, 13, false), 13, false, true)+more, 13, false, u.T.Text)
	}
	by := y + 100
	switch {
	case !in:
		if u.Button("signin", window.Rect{X: 40, Y: by, W: u.ButtonWidth("Sign in"), H: 34}, "Sign in", window.Primary, true) {
			v.tab = tabAccount
		}
	case pairs == 0:
		if u.Button("first", window.Rect{X: 40, Y: by, W: u.ButtonWidth("Add a folder"), H: 34}, "Add a folder", window.Primary, true) {
			v.tab = tabFolders
			v.startAdd()
		}
	default:
		bw := u.ButtonWidth("Sync now")
		if u.Button("now", window.Rect{X: 40, Y: by, W: bw, H: 34}, "Sync now", window.Primary, !paused && !syncing) {
			a.poke()
		}
		label := "Pause"
		if paused {
			label = "Resume"
		}
		if u.Button("pause", window.Rect{X: 50 + bw, Y: by, W: u.ButtonWidth("Resume"), H: 34}, label, window.Normal, true) {
			go a.togglePause()
		}
	}
	y += 164

	rows := max(len(recent), 1)
	u.Card(window.Rect{X: 20, Y: y, W: w, H: 48 + rows*26})
	u.Text(40, y+14, "Recent activity", 14, true, u.T.Text)
	if len(recent) == 0 {
		u.Text(40, y+42, "Nothing yet", 13, false, u.T.Dim)
	}
	for i, e := range recent {
		ry := y + 42 + i*26
		u.Text(40, ry, e.at.Format("15:04"), 13, false, u.T.Dim)
		u.Text(92, ry, u.Fit(e.text, w-92, 13, false, false), 13, false, u.T.Text)
	}
	return y + 48 + rows*26
}

func (v *view) foldersTab(u *window.UI, y, w int) int {
	a := v.a
	if !a.signedIn() {
		return v.empty(u, y, w, "Sign in to choose folders to sync.", "Sign in", tabAccount)
	}
	if v.add != nil {
		return v.addCard(u, y, w)
	}
	a.mu.Lock()
	pairs, private, full := slices.Clone(a.pairs), a.private, a.full
	a.mu.Unlock()
	y = v.failed(u, 20, y, w, v.problem)
	if u.Button("add", window.Rect{X: 20, Y: y, W: u.ButtonWidth("Add a folder"), H: 34}, "Add a folder", window.Primary, v.busy == "") {
		v.startAdd()
		return y + 46
	}
	y += 46
	if private.blocked != "" {
		u.Card(window.Rect{X: 20, Y: y, W: w, H: 112})
		u.Text(40, y+14, "private: not synced", 16, true, u.T.Text)
		u.Text(40, y+40, u.Fit(private.blocked+" is in use.", w-40, 13, false, true), 13, false, u.T.Warn)
		cw := u.ButtonWidth("Choose folder")
		if u.Button("choose private", window.Rect{X: 40, Y: y + 66, W: cw, H: 34}, "Choose folder", window.Primary, v.busy == "") {
			v.startAdd()
			v.add.want, v.add.typed = engine.PrivateID, true
		}
		if u.Button("no private", window.Rect{X: 48 + cw, Y: y + 66, W: u.ButtonWidth("Don't sync"), H: 34}, "Don't sync", window.Normal, v.busy == "") {
			v.fail(a.declinePrivate())
		}
		y += 124
	}
	for _, p := range pairs {
		p := p // Go 1.20 has one p for the whole loop
		key := "remove " + p.Local
		asking := v.confirm == key
		more := 0 // the line that says what is left out
		if p.Exclude != "" {
			more = 22
		}
		h := 96 + more
		if asking {
			h += 40
		}
		card := window.Rect{X: 20, Y: y, W: w, H: h}
		u.Card(card)
		u.Sign("folder", 36, y+24, 44, u.T.Accent)
		// another account's private folder can only be removed
		others := p.Folder == engine.PrivateID && p.Owner != "" && private.known && private.owner != p.Owner
		switch u.Menu("folder "+p.Local, card, []window.MenuItem{{Label: "Open"}, {Label: "Edit", Disabled: others || v.busy != ""}, {Label: "Delete", Danger: true, Disabled: v.busy != ""}}) {
		case 0:
			open(p.Local)
		case 1:
			v.startEdit(p)
		case 2:
			v.confirm = key
		}
		if p.Exclude != "" {
			u.Text(94, y+83, u.Fit("Leave out: "+p.Exclude, w-90, 13, false, false), 13, false, u.T.Dim)
		}
		room := w - 90
		u.Text(94, y+14, u.Fit(filepath.Base(p.Local), room, 16, true, false), 16, true, u.T.Text)
		u.Text(94, y+40, u.Fit(p.Local, room, 13, false, true), 13, false, u.T.Dim)
		from, colour := "Server: "+p.Folder, u.T.Dim
		if p.Sub != "" {
			from += " › " + p.Sub
		}
		if p.Folder == engine.PrivateID && p.Owner != "" && private.known {
			switch {
			case private.owner == "":
				from, colour = "Off on the server. Not synced.", u.T.Warn
			case private.owner != p.Owner:
				from, colour = "Another account's. Not synced.", u.T.Warn
			case full > 0:
				from, colour = fullLine(full), u.T.Bad
			default:
				from += " · " + spaceUsed(private.used, private.limit)
			}
		}
		u.Text(94, y+61, u.Fit(from, room, 13, false, false), 13, false, colour)
		if asking {
			ay := y + 86 + more
			u.Text(94, ay+8, "Stop syncing? No files are deleted.", 13, false, u.T.Text)
			sw, kw := u.ButtonWidth("Stop syncing"), u.ButtonWidth("Keep")
			if u.Button("yes "+key, window.Rect{X: 20 + w - kw - sw - 24, Y: ay, W: sw, H: 32}, "Stop syncing", window.Primary, v.busy == "") {
				v.confirm = ""
				v.run("Removing…", func() func() {
					err := a.removeFolder(p)
					return func() { v.fail(err) }
				})
			}
			if u.Button("no "+key, window.Rect{X: 20 + w - kw - 16, Y: ay, W: kw, H: 32}, "Keep", window.Normal, true) {
				v.confirm = ""
			}
		}
		y += h + 12
	}
	if len(pairs) == 0 {
		u.Text(20, y+4, "No folders yet.", 14, false, u.T.Dim)
		y += 30
	}
	return y
}

func (v *view) fail(err error) {
	if err != nil {
		v.problem = err.Error()
	}
}

func (v *view) startAdd() {
	f := &addForm{folder: -1, loading: true}
	v.add, v.problem = f, ""
	a := v.a
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, time.Minute)
		defer cancel()
		list, err := a.serverFolders(ctx)
		v.mu.Lock()
		f.loading, f.folders = false, list
		switch {
		case err != nil:
			f.problem = "Cannot list the folders: " + err.Error()
		case len(list) == 0:
			f.problem = "The server has no folders for this account."
		case f.want != "" && slices.Index(list, f.want) >= 0:
			v.pickFolder(f, slices.Index(list, f.want))
		case len(list) == 1:
			v.pickFolder(f, 0)
		}
		v.mu.Unlock()
		a.redraw()
	}()
}

// startEdit opens the form on a folder as it is.  It is called with view.mu held.
func (v *view) startEdit(p engine.Pair) {
	v.startAdd()
	f := v.add
	f.edit, f.want, f.wantSub = &p, p.Folder, p.Sub
	f.path, f.exclude, f.typed = p.Local, p.Exclude, true
}

// pickFolder is called with view.mu held.
func (v *view) pickFolder(f *addForm, i int) {
	f.folder, f.sub, f.subs, f.problem, f.finding = i, 0, nil, "", true
	v.suggest(f)
	a, id := v.a, f.folders[i]
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, time.Minute)
		defer cancel()
		subs, err := a.cfg.Client().Subfolders(ctx, id)
		v.mu.Lock()
		if f.folder == i {
			f.subs, f.finding = subs, false
			if f.edit != nil && id == f.edit.Folder && f.wantSub != "" {
				if slices.Index(f.subs, f.wantSub) < 0 {
					f.subs = append(f.subs, f.wantSub) // gone from the server, and still what is set
				}
				f.sub, f.wantSub = slices.Index(f.subs, f.wantSub)+1, ""
			}
			if err != nil {
				f.problem = "Cannot list the folders: " + err.Error()
			}
		}
		v.mu.Unlock()
		a.redraw()
	}()
}

// suggest puts a folder of the right name in the home folder, unless the person has said where.
func (v *view) suggest(f *addForm) {
	if f.typed || f.folder < 0 {
		return
	}
	sub := ""
	if f.sub > 0 {
		sub = f.subs[f.sub-1]
	}
	home, _ := os.UserHomeDir()
	f.path = filepath.Join(home, leafName(f.folders[f.folder], sub))
}

// expand reads ~ as the home folder.
func expand(p string) string {
	p = strings.TrimSpace(p)
	if rest, ok := strings.CutPrefix(p, "~"); ok && (rest == "" || rest[0] == '/' || rest[0] == filepath.Separator) {
		home, _ := os.UserHomeDir()
		p = home + rest
	}
	return p
}

// baseName is the last part of a path, or all of a drive.
func baseName(dir string) string {
	if p, ok := parent(dir); ok && p != "" {
		return filepath.Base(dir)
	}
	return dir
}

// countFiles is how many things in dir are not folders, the hidden ones too: they are synced as well.
func countFiles(dir string) (n int) {
	list, _ := os.ReadDir(dir)
	for _, e := range list {
		if !e.IsDir() {
			n++
		}
	}
	return n
}

// parseMbps reads a speed limit as typed; empty: none.
func parseMbps(s string) (int, bool) {
	if s = strings.TrimSpace(s); s == "" {
		return 0, true
	}
	n, err := strconv.Atoi(s)
	return n, err == nil && n >= 0 && n <= 100000
}

func mbps(n int) string {
	if n == 0 {
		return ""
	}
	return itoa(n)
}

// click takes a click on a folder of the browser and says whether it went into it: the first selects, a second
// soon after opens.
func (f *addForm) click(name string, now time.Time) (opened bool) {
	if f.sel == name && now.Sub(f.selAt) < 500*time.Millisecond {
		to := filepath.Join(f.at, name)
		if name == ".." {
			to, _ = parent(f.at)
		}
		f.browse(to)
		return true
	}
	f.sel, f.selAt = name, now
	return false
}

// choose puts dir in the form's field and leaves the browser.
func (f *addForm) choose(dir string) {
	f.path, f.typed, f.browsing, f.problem = dir, true, false, ""
}

// browseStart is where the browser opens for the path in the field: beside it, so that it is there to be clicked, and
// not inside it.
func browseStart(dir, home string) string {
	if dir == home {
		return home
	}
	start := filepath.Dir(dir)
	for start != filepath.Dir(start) {
		if info, err := os.Stat(start); err == nil && info.IsDir() {
			break
		}
		start = filepath.Dir(start)
	}
	return start
}

// folders lists the directories in dir that a person would choose among.
func folders(dir string) []string {
	if dir == "" {
		return drives()
	}
	list, _ := os.ReadDir(dir)
	var out []string
	for _, e := range list {
		if e.IsDir() && !hidden(e) {
			out = append(out, e.Name())
		}
	}
	slices.Sort(out)
	return out
}

func (f *addForm) browse(dir string) {
	f.browsing, f.at, f.list, f.newName, f.sel = true, dir, folders(dir), "", ""
}

// options draws a list to pick from that scrolls on its own when it is long.
func options(u *window.UI, id string, x, y, w int, names []string, chosen int) (height, picked int) {
	const row, most = 32, 5
	height = min(max(len(names), 1), most)*row + 8
	u.Border(window.Rect{X: x, Y: y, W: w, H: height}, 8, u.T.Line)
	picked = -1
	top, end := u.Scroll(id, window.Rect{X: x, Y: y + 4, W: w, H: height - 8})
	for i, n := range names {
		ry := top + i*row
		if ry < y-row || ry > y+height { // out of sight, and so not to be had with Tab either
			continue
		}
		if u.Option(id+" "+itoa(i), window.Rect{X: x + 4, Y: ry, W: w - 16, H: row - 2}, n, i == chosen) {
			picked = i
		}
	}
	end(top + len(names)*row)
	return height, picked
}

func (v *view) addCard(u *window.UI, y, w int) int {
	f, a := v.add, v.a
	x, iw := 40, w-40
	if f.browsing {
		return v.browseCard(u, y, w)
	}
	top := y
	// the card is drawn first, behind: its height is that of the frame before, which the next frame makes right
	u.Card(window.Rect{X: 20, Y: top, W: w, H: v.cardHeight(u, f, iw)})
	y += 16
	title := "Add a folder"
	if f.edit != nil {
		title = "Change folder"
	}
	u.Text(x, y, title, 17, true, u.T.Text)
	y += 36
	u.Text(x, y, "Folder on the server", 14, true, u.T.Text)
	y += 24
	if f.loading {
		u.Text(x, y, "Asking the server…", 13, false, u.T.Dim)
		y += 28
	} else if len(f.folders) > 0 {
		h, i := options(u, "server", x, y, iw, f.folders, f.folder)
		if i >= 0 && i != f.folder {
			v.pickFolder(f, i)
		}
		y += h + 14
	}
	if f.finding || len(f.subs) > 0 {
		u.Text(x, y, "What of it", 14, true, u.T.Text)
		if f.finding {
			u.Text(x+u.Width("What of it", 14, true)+10, y, "Looking for folders…", 13, false, u.T.Dim)
		}
		y += 24
		h, i := options(u, "sub", x, y, iw, append([]string{"All of it"}, f.subs...), f.sub)
		if i >= 0 {
			f.sub = i
			v.suggest(f)
		}
		y += h + 14
	}
	ready := f.folder >= 0
	dir := filepath.Clean(expand(f.path))
	why, full := "", false
	if ready {
		u.Text(x, y, "Folder on this computer", 14, true, u.T.Text)
		y += 24
		bw := u.ButtonWidth("Browse")
		if changed, _ := u.Field("path", window.Rect{X: x, Y: y, W: iw - bw - 8, H: 34}, &f.path, pathHint, false); changed {
			f.typed = true
		}
		if u.Button("browse", window.Rect{X: x + iw - bw, Y: y, W: bw, H: 34}, "Browse", window.Normal, true) {
			home, _ := os.UserHomeDir()
			f.browse(browseStart(dir, home))
			u.ScrollTop("browse")
		}
		y += 44
		var note string
		if why = a.unfitBut(dir, f.edit); why != "" {
			y += u.Paragraph(x, y, iw, why, 13, u.T.Bad) + 6
		} else {
			note, full = f.says(dir)
			if note != "" {
				colour := u.T.Dim
				if full {
					colour = u.T.Warn
				}
				y += u.Paragraph(x, y, iw, note, 13, colour) + 6
			}
		}
		u.Text(x, y, "Leave out", 14, true, u.T.Text)
		y += 24
		u.Field("exclude", window.Rect{X: x, Y: y, W: iw, H: 34}, &f.exclude, excludeHint, false)
		y += 44
	}
	y = v.failed(u, x, y, iw, f.problem)
	label := "Start syncing"
	if full {
		label = "Sync, and send these files"
	}
	if f.edit != nil {
		label = "Save"
		if full {
			label = "Save, and send these files"
		}
	}
	lw := u.ButtonWidth(label)
	if u.Button("start", window.Rect{X: x, Y: y, W: lw, H: 34}, label, window.Primary, ready && why == "" && v.busy == "") {
		id, sub := f.folders[f.folder], ""
		if f.sub > 0 {
			sub = f.subs[f.sub-1]
		}
		exclude, edit, what := f.exclude, f.edit, "Adding…"
		if edit != nil {
			what = "Saving…"
		}
		v.run(what, func() func() {
			var err error
			if edit != nil {
				err = a.changeFolder(*edit, id, sub, dir, exclude)
			} else {
				err = a.addFolder(id, sub, dir, exclude)
			}
			return func() {
				if err != nil {
					f.problem = err.Error()
				} else if v.add == f {
					v.add = nil
					if edit == nil {
						v.tab = tabStatus
					}
				}
			}
		})
	}
	if u.Button("cancel", window.Rect{X: x + lw + 8, Y: y, W: u.ButtonWidth("Cancel"), H: 34}, "Cancel", window.Normal, true) {
		v.add = nil
	}
	return y + 50
}

// says is the line under the directory, and whether it is a warning that files there will be sent.
func (f *addForm) says(dir string) (string, bool) {
	if f.edit == nil {
		if hasFiles(dir) {
			return "This folder already has files. They will be sent to the server, and the server's files will come here.", true
		}
		return "", false
	}
	sub := ""
	if f.sub > 0 && f.sub <= len(f.subs) {
		sub = f.subs[f.sub-1]
	}
	return editNote(*f.edit, f.folders[f.folder], sub, dir)
}

// cardHeight is the height the add form takes.
func (v *view) cardHeight(u *window.UI, f *addForm, iw int) int {
	list := func(n int) int { return min(max(n, 1), 5)*32 + 8 + 14 }
	h := 16 + 36 + 24
	switch {
	case f.loading:
		h += 28
	case len(f.folders) > 0:
		h += list(len(f.folders))
	}
	if f.finding || len(f.subs) > 0 {
		h += 24 + list(len(f.subs)+1)
	}
	if f.folder >= 0 {
		h += 24 + 44 + 24 + 44 // the directory, and what is left out
		dir := filepath.Clean(expand(f.path))
		text := v.a.unfitBut(dir, f.edit)
		if text == "" {
			text, _ = f.says(dir)
		}
		if text != "" {
			h += 26
			if u.Width(text, 13, false) > iw {
				h += 20
			}
		}
	}
	if f.problem != "" {
		h += 30
	}
	return h + 50
}

func (v *view) browseCard(u *window.UI, y, w int) int {
	f := v.add
	x, iw := 40, w-40
	// as in any file dialog, ".." at the top leads up
	list := f.list
	_, upper := parent(f.at)
	if upper {
		list = append([]string{".."}, f.list...)
	}
	rows := len(list)
	// what pressing the button would do, said before it is pressed
	home, _ := os.UserHomeDir()
	use, why := f.at, ""
	label := "Use “" + u.Fit(baseName(f.at), iw/3, 14, true, false) + "”"
	if f.sel != "" && f.sel != ".." {
		use = filepath.Join(f.at, f.sel)
		label = "Use “" + u.Fit(f.sel, iw/3, 14, true, false) + "”"
	} else if within(real(home), real(f.at)) { // the home folder itself cannot be synced: a folder in it
		sub := ""
		if f.sub > 0 {
			sub = f.subs[f.sub-1]
		}
		name := leafName(f.folders[f.folder], sub)
		use = filepath.Join(f.at, name)
		label = "Use a new folder “" + u.Fit(name, iw/3, 14, true, false) + "” here"
	}
	why = v.a.unfit(use)
	if use == "" {
		label = "Use this folder"
	}
	note := ""
	if len(f.list) == 0 {
		switch n := countFiles(f.at); n {
		case 0:
			note = "This folder is empty."
		case 1:
			note = "1 file here, and no folders."
		default:
			note = itoa(n) + " files here, and no folders."
		}
	}
	noteH := 0
	if note != "" {
		noteH = 32
	}
	// the list scrolls by itself, so that the buttons under it stay in sight
	rest := 16 + 36 + 26 + 14 + 44 + 34 + 16
	if why != "" {
		rest += 40
	}
	listH := min(max(rows, 1)*32+noteH, max(3*32, u.H-103-32-rest))
	height := rest + listH
	u.Card(window.Rect{X: 20, Y: y, W: w, H: height})
	y += 16
	u.Text(x, y, "Choose a folder on this computer", 17, true, u.T.Text)
	if hint := "Double-click opens a folder"; rows > 0 && u.Width("Choose a folder on this computer", 17, true)+u.Width(hint, 13, false)+16 < iw {
		u.Text(x+iw-u.Width(hint, 13, false), y+4, hint, 13, false, u.T.Dim)
	}
	y += 36
	where := f.at
	if where == "" {
		where = "This computer"
	}
	u.Text(x, y, u.Fit(where, iw, 13, false, true), 13, false, u.T.Dim)
	y += 26
	// a click selects a folder, a second one soon after goes into it
	top, end := u.Scroll("browse", window.Rect{X: x - 8, Y: y, W: iw + 16, H: listH})
	for i, n := range list {
		ry := top + i*32
		if ry < y-32 || ry > y+listH { // out of sight, and so not to be had with Tab either
			continue
		}
		row := window.Rect{X: x - 8, Y: ry, W: iw + 6, H: 30}
		if n == f.sel {
			u.Round(row, 6, u.T.Hover)
			u.Border(row, 6, u.T.Accent)
		}
		if u.Entry("dir "+itoa(i), row, n) {
			if f.click(n, time.Now()) {
				u.ScrollTop("browse")
			}
			break
		}
	}
	if note != "" {
		u.Text(x, top+rows*32+6, note, 13, false, u.T.Dim)
	}
	end(top + rows*32 + noteH)
	y += listH
	y += 14
	nw := u.ButtonWidth("Make folder")
	_, entered := u.Field("new", window.Rect{X: x, Y: y, W: iw - nw - 8, H: 34}, &f.newName, "Name of a new folder", false)
	name := strings.TrimSpace(f.newName)
	if u.Button("mkdir", window.Rect{X: x + iw - nw, Y: y, W: nw, H: 34}, "Make folder", window.Normal, name != "" && f.at != "") || entered && name != "" && f.at != "" {
		if !filepath.IsLocal(name) || strings.ContainsAny(name, `/\`) {
			f.problem = "A folder's name has no slashes."
		} else if err := os.Mkdir(filepath.Join(f.at, name), 0o755); err != nil {
			f.problem = err.Error()
		} else {
			f.choose(filepath.Join(f.at, name))
			u.ScrollTop("page")
		}
	}
	y += 44
	if why != "" {
		y += u.Paragraph(x, y, iw, why, 13, u.T.Warn) + 8
	}
	if u.Button("use", window.Rect{X: x, Y: y, W: u.ButtonWidth(label), H: 34}, label, window.Primary, why == "") {
		f.choose(use)
		u.ScrollTop("page")
	}
	// Escape leaves without choosing, as leaving the tab does
	if u.Escape() {
		f.browsing, f.problem = false, ""
		u.ScrollTop("page")
	}
	y += 50
	return v.failed(u, x, y, iw, f.problem)
}

func (v *view) accountTab(u *window.UI, y, w int) int {
	a := v.a
	x, iw := 40, min(w-40, 460)
	if a.signedIn() {
		a.mu.Lock()
		user, server, tls := a.user, a.server, a.tls
		a.mu.Unlock()
		check, col := "Checked", u.T.Good
		switch {
		case tls.Insecure:
			check, col = "Not checked: not safe", u.T.Bad
		case tls.Pin != "":
			check, col = "The one you accepted", u.T.Good
		}
		u.Card(window.Rect{X: 20, Y: y, W: w, H: 178})
		for i, row := range [][2]string{{"Server", server}, {"User name", user}, {"Certificate", check}} {
			ry := y + 20 + i*30
			u.Text(x, ry, row[0], 14, false, u.T.Dim)
			c := u.T.Text
			if i == 2 {
				c = col
			}
			u.Text(x+110, ry, u.Fit(row[1], w-150, 14, false, false), 14, false, c)
		}
		label := "Sign out"
		asking := v.confirm == "signout"
		if asking {
			label = "Yes, sign out"
		}
		bw := u.ButtonWidth("Yes, sign out")
		if u.Button("signout", window.Rect{X: x, Y: y + 122, W: bw, H: 34}, label, window.Danger, v.busy == "") {
			if asking {
				v.confirm = ""
				v.run("Signing out…", func() func() {
					err := a.signOut()
					return func() { v.fail(err) }
				})
			} else {
				v.confirm = "signout"
			}
		}
		if asking {
			u.Text(x+bw+12, y+130, "Syncing stops. Files stay.", 13, false, u.T.Dim)
		}
		return v.failed(u, 20, y+190, w, v.problem)
	}

	height := 308
	if v.busy != "" && v.browser {
		height += 18 // what to do in the browser
	}
	if v.trust != nil {
		height += 156
	}
	if v.problem != "" {
		height += 26
		if u.Width(v.problem, 14, false) > iw {
			height += 22
		}
	}
	u.Card(window.Rect{X: 20, Y: y, W: w, H: height})
	y += 16
	u.Text(x, y, "Sign in", 17, true, u.T.Text)
	y += 34
	enter := false
	for _, f := range []struct {
		id, label, hint string
		value           *string
		secret          bool
	}{{"server", "Server address", "files.example.com", &v.server, false}, {"user", "User name", "", &v.user, false}, {"secret", "Password", "", &v.secret, true}} {
		// an e-mail address is a single sign-on account: there is no password to type
		if f.secret && sso(v.user) {
			u.Text(x, y, "Opens your browser to sign in.", 13, false, u.T.Text)
			y += 64
			continue
		}
		u.Text(x, y, f.label, 13, false, u.T.Dim)
		changed, entered := u.Field(f.id, window.Rect{X: x, Y: y + 20, W: iw, H: 34}, f.value, f.hint, f.secret)
		if changed && f.id == "server" {
			v.trust, v.insecure = nil, false
		}
		enter = enter || entered
		y += 64
	}
	accept := false
	if t := v.trust; t != nil {
		head := "This computer does not know this server's certificate."
		if t.changed {
			head = "This server's certificate has CHANGED. Ask who runs it."
		}
		u.Text(x, y, u.Fit(head, w-40, 14, true, false), 14, true, u.T.Warn)
		pin := t.pin
		u.Text(x, y+24, "SHA-256: "+pin[:min(32, len(pin))], 13, false, u.T.Text)
		u.Text(x, y+42, pin[min(32, len(pin)):], 13, false, u.T.Text)
		if u.Check("insecure", x, y+68, "Never check certificates (not safe)", v.insecure) {
			v.insecure = !v.insecure
		}
		if v.insecure {
			u.Text(x, y+94, "Anyone in the path could read your password.", 13, false, u.T.Bad)
		}
		accept = u.Button("trust", window.Rect{X: x, Y: y + 116, W: u.ButtonWidth("Trust and sign in"), H: 34}, "Trust and sign in", window.Primary, v.busy == "")
		y += 156
	}
	y = v.failed(u, x, y, iw, v.problem)
	label := "Sign in"
	if v.busy != "" {
		label = v.busy
	}
	// while the browser is waited for, the button gives up
	waiting := v.busy != "" && v.browser
	style := window.Primary
	if waiting {
		label, style = "Cancel", window.Normal
	}
	click := (v.trust == nil || waiting) && u.Button("submit", window.Rect{X: x, Y: y + 4, W: max(u.ButtonWidth(label), 110), H: 34}, label, style, v.busy == "" || waiting)
	if waiting {
		u.Text(x, y+46, "Finish signing in in your browser.", 13, false, u.T.Dim)
	}
	switch {
	case click && waiting:
		v.cancel()
	case (click || enter) && v.busy == "":
		v.browser = sso(v.user)
		v.submit(false)
	case accept:
		v.submit(true)
	}
	return y + 70
}

// sso says whether the user name is that of a single sign-on account.
func sso(user string) bool { return strings.ContainsRune(user, '@') }

// submit signs in with what is in the fields; accept: the certificate shown is trusted.
func (v *view) submit(accept bool) {
	a := v.a
	server, err := engine.ServerURL(v.server)
	user, secret := strings.TrimSpace(v.user), v.secret
	switch {
	case err != nil:
		v.problem = err.Error()
		return
	case !v.browser && (user == "" || secret == ""):
		v.problem = "Enter your user name and password."
		return
	}
	v.server = server
	var opt *engine.TLSOptions
	if t := v.trust; t != nil {
		if !accept {
			return // the certificate is asked about first
		}
		o := engine.TLSOptions{Pin: t.pin}
		if v.insecure {
			o = engine.TLSOptions{Insecure: true}
		}
		opt = &o
	}
	browser, what := v.browser, "Signing in…"
	limit := time.Minute
	if browser {
		limit = 5 * time.Minute
	}
	// made here, so that Cancel has it at once
	ctx, cancel := context.WithTimeout(a.ctx, limit)
	v.cancel = cancel
	v.run(what, func() func() {
		defer cancel()
		if opt == nil {
			c, err := a.checkServer(ctx, server)
			if err != nil {
				return func() { v.fail(err) }
			}
			if c.pin != "" {
				return func() { v.trust = &c }
			}
			opt = &c.opt
		}
		var readOnly bool
		var err error
		if browser {
			readOnly, err = a.signInBrowser(ctx, server, *opt)
		} else {
			readOnly, err = a.signIn(ctx, server, user, secret, *opt)
		}
		if errors.Is(err, engine.ErrNoSSO) {
			err = errors.New("This server has no single sign-on.")
		}
		return func() {
			if !a.signedIn() {
				v.fail(err)
				return
			}
			v.secret, v.trust, v.insecure = "", nil, false
			v.fail(err)
			if readOnly {
				a.note("This account can only read: changes made here are not sent")
			}
			a.mu.Lock()
			none := len(a.pairs) == 0
			a.mu.Unlock()
			v.tab = tabStatus
			if none {
				v.tab = tabFolders
				v.startAdd()
			}
		}
	})
}

func (v *view) settingsTab(u *window.UI, y, w int) int {
	a := v.a
	x := 40
	u.Card(window.Rect{X: 20, Y: y, W: w, H: 170})
	u.Text(x, y+16, "Desktop", 15, true, u.T.Text)
	if u.Check("autostart", x, y+48, "Start at login", autostarts()) {
		v.fail(setAutostart(!autostarts()))
	}
	have := installed()
	text, button := installNot, installAdd
	if have {
		text, button = installYes, installRemove
	}
	u.Text(x, y+86, text, 14, false, u.T.Dim)
	if u.Button("install", window.Rect{X: x, Y: y + 114, W: u.ButtonWidth(button), H: 34}, button, window.Normal, true) {
		if have {
			v.fail(uninstall())
		} else {
			v.fail(install())
		}
	}
	y = v.failed(u, 20, y+182, w, v.problem)
	n := a.cfg.Transfers()
	if !v.ratesSet {
		up, down := a.cfg.Limits()
		v.rates, v.ratesSet = [2]string{mbps(up), mbps(down)}, true
	}
	up, upOK := parseMbps(v.rates[0])
	down, downOK := parseMbps(v.rates[1])
	h := 252
	if !upOK || !downOK {
		h += 22
	}
	u.Card(window.Rect{X: 20, Y: y, W: w, H: h})
	u.Text(x, y+16, "Syncing", 15, true, u.T.Text)
	u.Text(x, y+56, "Files at once", 14, false, u.T.Text)
	bx := x + u.Width("Files at once", 14, false) + 16
	if u.Button("fewer", window.Rect{X: bx, Y: y + 48, W: 34, H: 34}, "−", window.Normal, n > 1) {
		v.fail(a.cfg.Update(func() { a.cfg.Parallel = n - 1 }))
	}
	num := itoa(n)
	u.Text(bx+34+(40-u.Width(num, 15, true))/2, y+55, num, 15, true, u.T.Text)
	if u.Button("more", window.Rect{X: bx + 74, Y: y + 48, W: 34, H: 34}, "+", window.Normal, n < engine.MostParallel) {
		v.fail(a.cfg.Update(func() { a.cfg.Parallel = n + 1 }))
	}
	for i, label := range []string{"Upload limit", "Download limit"} {
		ry := y + 94 + i*42
		u.Text(x, ry+8, label, 14, false, u.T.Text)
		if changed, _ := u.Field("rate "+itoa(i), window.Rect{X: x + 130, Y: ry, W: 90, H: 34}, &v.rates[i], "none", false); changed {
			up, upOK = parseMbps(v.rates[0])
			down, downOK = parseMbps(v.rates[1])
			// what is not a number changes nothing
			oldUp, oldDown := a.cfg.Limits()
			if !upOK {
				up = oldUp
			}
			if !downOK {
				down = oldDown
			}
			v.fail(a.cfg.SetLimits(up, down))
		}
		u.Text(x+230, ry+8, "Mbps", 14, false, u.T.Dim)
	}
	follow := a.cfg.Follows()
	if u.Check("links", x, y+h-72, "Follow symbolic links", follow) {
		v.fail(a.cfg.Update(func() { a.cfg.FollowLinks = !follow }))
		a.poke()
	}
	zip := a.cfg.Compresses()
	if u.Check("compress", x, y+h-40, "Compress transfers", zip) {
		v.fail(a.cfg.SetCompress(!zip))
	}
	if !upOK || !downOK {
		u.Text(x, y+178, "Whole numbers only.", 13, false, u.T.Bad)
	}
	y += h + 12
	u.Card(window.Rect{X: 20, Y: y, W: w, H: 116})
	u.Text(x, y+16, "Quit", 15, true, u.T.Text)
	u.Text(x, y+42, "Closing the window keeps syncing. Quit stops it.", 14, false, u.T.Dim)
	if u.Button("quit", window.Rect{X: x, Y: y + 68, W: u.ButtonWidth("Quit FileDirector Sync"), H: 34}, "Quit FileDirector Sync", window.Normal, true) {
		a.quit()
	}
	return y + 116
}

// show opens the window, or brings it to the front.
func (a *app) show() {
	a.winMu.Lock()
	defer a.winMu.Unlock()
	if a.win != nil {
		a.win.Raise()
		return
	}
	px := icon(64, "ok")[2].([]byte)
	mark := []uint32{64, 64}
	for i := 0; i < len(px); i += 4 {
		mark = append(mark, binary.BigEndian.Uint32(px[i:]))
	}
	theme := window.Light
	if a.prefersDark() {
		theme = window.Dark
	}
	win, err := window.Open(window.Options{Title: "FileDirector Sync", Class: appID, Width: 720, Height: 600, Theme: theme, Icon: mark, Frame: a.view.frame})
	if err != nil {
		notify(a.bus, "FileDirector Sync cannot open its window", err.Error())
		fmt.Fprintln(os.Stderr, program+":", err)
		return
	}
	a.win = win
	go func() {
		win.Run()
		a.winMu.Lock()
		if a.win == win {
			a.win = nil
		}
		a.winMu.Unlock()
	}()
}

func (a *app) redraw() {
	a.winMu.Lock()
	defer a.winMu.Unlock()
	if a.win != nil {
		a.win.Invalidate()
	}
}

func itoa(n int) string { return strconv.Itoa(n) }

func atoi(s string) int {
	n, _ := strconv.Atoi(strings.TrimSpace(s))
	return n
}
