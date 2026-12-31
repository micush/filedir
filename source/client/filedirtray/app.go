//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"filedir/client/dbus"
	"filedir/client/engine"
)

const every = 30 * time.Second

type app struct {
	ctx   context.Context
	quit  context.CancelFunc
	bus   *dbus.Conn
	cfg   *engine.Config
	dir   string
	dlg   *dialogs
	tray  *tray
	watch *watcher
	pw    password
	now   chan struct{} // sync without waiting

	talking sync.Mutex // one dialog at a time
	passing sync.Mutex // held during a pass

	mu      sync.Mutex
	cancel  context.CancelFunc // of the pass that runs
	pairs   []engine.Pair      // a copy of cfg.Pairs
	user    string             // and of cfg.User
	paused  bool
	syncing bool
	trouble string               // what is wrong, shown in the menu
	blocked map[engine.Pair]bool // stopped for deleting most of the files
	allow   map[engine.Pair]bool // may delete them, once
	told    map[string]bool      // said once already
}

func newApp(ctx context.Context, quit context.CancelFunc, bus *dbus.Conn, cfg *engine.Config, dir string, dlg *dialogs) *app {
	a := &app{ctx: ctx, quit: quit, bus: bus, cfg: cfg, dir: dir, dlg: dlg, watch: newWatcher(), now: make(chan struct{}, 1),
		pairs: append([]engine.Pair(nil), cfg.Pairs...), user: cfg.User, blocked: map[engine.Pair]bool{}, allow: map[engine.Pair]bool{}, told: map[string]bool{}}
	_, err := os.Stat(filepath.Join(dir, "paused"))
	a.paused = err == nil
	a.tray = &tray{c: bus, activate: a.settings, menu: a.menu}
	return a
}

func (a *app) signedIn() bool { return a.cfg.SignIn() != "" }

func (a *app) status() (state, line string) {
	in := a.signedIn()
	a.mu.Lock()
	defer a.mu.Unlock()
	switch {
	case !in:
		return "attention", "Not signed in"
	case len(a.blocked) > 0:
		return "attention", "Stopped: many files were deleted"
	case a.paused:
		return "paused", "Paused"
	case a.trouble != "":
		return "attention", a.trouble
	case len(a.pairs) == 0:
		return "ok", "No folders yet"
	case a.syncing:
		return "ok", "Syncing…"
	}
	return "ok", "Up to date"
}

func (a *app) refresh() {
	state, line := a.status()
	a.tray.set(state, line)
}

func (a *app) poke() {
	select {
	case a.now <- struct{}{}:
	default:
	}
}

// once says something if it has not been said since it was last forgotten.
func (a *app) once(key, summary, body string) {
	a.mu.Lock()
	said := a.told[key]
	a.told[key] = true
	a.mu.Unlock()
	if !said {
		notify(a.bus, summary, body)
	}
}

func (a *app) forget(key string) {
	a.mu.Lock()
	delete(a.told, key)
	a.mu.Unlock()
}

// loop syncs now and then, when something changes here, and when asked.
func (a *app) loop() {
	t := time.NewTimer(0)
	for {
		asked := false
		select {
		case <-a.ctx.Done():
			return
		case <-t.C:
		case <-a.now:
			asked = true
		case <-a.watch.poke:
			select { // let a program finish what it is writing
			case <-a.ctx.Done():
				return
			case <-time.After(2 * time.Second):
			}
		}
		a.pass(asked)
		t.Reset(every)
	}
}

func (a *app) pass(asked bool) {
	a.passing.Lock()
	defer a.passing.Unlock()
	token := a.cfg.SignIn()
	a.mu.Lock()
	idle := a.paused || len(a.pairs) == 0
	a.mu.Unlock()
	if token == "" && !idle && a.signInAgain() {
		token = a.cfg.SignIn()
	}
	a.mu.Lock()
	pairs := append([]engine.Pair(nil), a.pairs...)
	if a.paused || token == "" || len(pairs) == 0 {
		a.mu.Unlock()
		a.refresh()
		return
	}
	ctx, cancel := context.WithCancel(a.ctx)
	a.cancel, a.syncing = cancel, true
	a.mu.Unlock()
	defer cancel()
	if asked {
		a.refresh()
	}
	// a pass with nothing to do is over before anyone needs to hear of it
	slow := time.AfterFunc(time.Second, a.refresh)
	defer slow.Stop()

	client := a.cfg.Client()
	host, _ := os.Hostname()
	trouble := ""
	for _, p := range pairs {
		a.watch.add(p.Local)
		a.mu.Lock()
		allow := a.allow[p]
		a.mu.Unlock()
		s := &engine.Syncer{Client: client, Pair: p, StateFile: a.cfg.StateFile(p), AllowDeletes: allow, Name: host}
		res, err := s.Run(ctx)
		if errors.Is(err, engine.ErrSignIn) && a.signInAgain() {
			a.report(p, res)
			client = a.cfg.Client()
			s = &engine.Syncer{Client: client, Pair: p, StateFile: a.cfg.StateFile(p), AllowDeletes: allow, Name: host}
			res, err = s.Run(ctx)
		}
		a.watch.add(p.Local) // for the folders that came
		a.report(p, res)
		if ctx.Err() != nil {
			break
		}
		where := p.Local
		a.mu.Lock()
		delete(a.allow, p)
		delete(a.blocked, p) // putting the files back ends it too
		if errors.Is(err, engine.ErrMassDelete) {
			a.blocked[p] = true
		}
		a.mu.Unlock()
		switch {
		case err == nil:
			a.forget("mass " + where)
			a.forget("gone " + where)
			a.forget("trouble " + where)
			a.forget("signin")
		case errors.Is(err, engine.ErrMassDelete):
			a.once("mass "+where, "Syncing stopped for "+filepath.Base(where),
				"Most of its files were deleted, here or on the server. Nothing was done. Open filedir Sync to go on.")
		case errors.Is(err, engine.ErrNoFolder):
			trouble = filepath.Base(where) + ": the folder is not there"
			a.once("gone "+where, "Folder not found", where+" is not there. Nothing was done.")
		case errors.Is(err, engine.ErrSignIn) && a.pw.pending():
			trouble = "Signing in again did not work yet" // no network, or refused: signInAgain says which
		case errors.Is(err, engine.ErrSignIn):
			a.cfg.Forget()
			a.once("signin", "Sign in again", "filedir no longer accepts this sign-in. Open filedir Sync.")
		default:
			trouble = filepath.Base(where) + ": " + err.Error()
			fmt.Fprintln(os.Stderr, where+":", err)
			a.once("trouble "+where, "Syncing "+filepath.Base(where)+" failed", err.Error())
		}
		if errors.Is(err, engine.ErrSignIn) {
			break
		}
	}
	a.mu.Lock()
	a.syncing, a.cancel = false, nil
	if ctx.Err() == nil {
		a.trouble = shorten(trouble, 90)
	}
	a.mu.Unlock()
	a.refresh()
}

func shorten(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

func (a *app) report(p engine.Pair, r engine.Result) {
	for _, n := range r.Conflicts {
		notify(a.bus, "Changed on both sides", "Your version was kept as "+n+" in "+p.Local)
	}
	fresh := []string{}
	a.mu.Lock()
	for _, n := range r.Skipped {
		if !a.told["skip "+p.Local+" "+n] {
			a.told["skip "+p.Local+" "+n] = true
			fresh = append(fresh, n)
		}
	}
	a.mu.Unlock()
	if len(fresh) > 0 {
		body := fresh[0]
		if len(fresh) > 1 {
			body += fmt.Sprintf(" (and %d more)", len(fresh)-1)
		}
		notify(a.bus, "Not synced", body)
	}
}

// stopPass ends the pass that runs and keeps the next from starting until the returned function is called.
func (a *app) stopPass() (resume func()) {
	a.mu.Lock()
	if a.cancel != nil {
		a.cancel()
	}
	a.mu.Unlock()
	a.passing.Lock()
	return a.passing.Unlock
}

const (
	idStatus = iota + 1
	idSep1
	idNow
	idPause
	idSep2
	idAdd
	idRemove
	idSep3
	idAccount
	idLogin
	idQuit
	idOpen  = 1000
	idAllow = 2000
)

func (a *app) menu() []item {
	_, line := a.status()
	in := a.signedIn()
	a.mu.Lock()
	pairs, paused, syncing, user := a.pairs, a.paused, a.syncing, a.user
	var blocked []engine.Pair
	for _, p := range pairs {
		if a.blocked[p] {
			blocked = append(blocked, p)
		}
	}
	a.mu.Unlock()
	items := []item{{id: idStatus, label: line}}
	for i, p := range blocked {
		items = append(items, item{id: idAllow + int32(i), label: "Delete those files in " + filepath.Base(p.Local) + "…", enabled: true, run: a.talk(func() { a.allowDeletes(p) })})
	}
	items = append(items, item{id: idSep1, sep: true})
	for i, p := range pairs {
		items = append(items, item{id: idOpen + int32(i), label: "Open " + p.Local, enabled: true, run: func() { open(p.Local) }})
	}
	check := func(on bool) int {
		if on {
			return 2
		}
		return 1
	}
	items = append(items,
		item{id: idNow, label: "Sync now", enabled: in && !paused && !syncing && len(pairs) > 0, run: a.poke},
		item{id: idPause, label: "Pause syncing", enabled: true, check: check(paused), run: a.togglePause},
		item{id: idSep2, sep: true},
		item{id: idAdd, label: "Add a folder…", enabled: in, run: a.talk(a.addFolder)},
		item{id: idRemove, label: "Stop syncing a folder…", enabled: len(pairs) > 0, run: a.talk(a.removeFolder)},
		item{id: idSep3, sep: true})
	if in {
		items = append(items, item{id: idAccount, label: "Sign out " + user, enabled: true, run: a.talk(a.signOut)})
	} else {
		items = append(items, item{id: idAccount, label: "Sign in…", enabled: true, run: a.talk(a.signIn)})
	}
	return append(items,
		item{id: idLogin, label: "Start at login", enabled: true, check: check(autostarts()), run: a.toggleAutostart},
		item{id: idQuit, label: "Quit", enabled: true, run: a.quit})
}

// talk makes f a menu action that runs only if no other dialog is open.
func (a *app) talk(f func()) func() {
	return func() {
		if !a.talking.TryLock() {
			return
		}
		defer a.talking.Unlock()
		f()
		a.refresh()
	}
}

// settings is the menu as a window, for desktops without a tray and for a click on the icon.
func (a *app) settings() {
	if !a.talking.TryLock() {
		return
	}
	var run func()
	var labels []string
	var runs []func()
	for _, i := range a.menu() {
		if i.sep || !i.enabled || i.run == nil {
			continue
		}
		l := i.label
		if i.check == 2 {
			l += " (on)"
		} else if i.check == 1 {
			l += " (off)"
		}
		labels, runs = append(labels, l), append(runs, i.run)
	}
	_, line := a.status()
	if n, ok := a.dlg.choose(line, labels); ok {
		run = runs[n]
	}
	a.talking.Unlock() // the action takes it again
	if run != nil {
		run()
	}
}

func (a *app) togglePause() {
	a.mu.Lock()
	a.paused = !a.paused
	paused := a.paused
	if paused && a.cancel != nil {
		a.cancel()
	}
	a.mu.Unlock()
	mark := filepath.Join(a.dir, "paused")
	if paused {
		os.WriteFile(mark, nil, 0o600)
	} else {
		os.Remove(mark)
		a.poke()
	}
	a.refresh()
}

func (a *app) toggleAutostart() {
	if err := setAutostart(!autostarts()); err != nil {
		a.dlg.info(err.Error())
	}
	a.refresh()
}

func (a *app) allowDeletes(p engine.Pair) {
	if !a.dlg.confirm("Most of the files in " + p.Local + " were deleted, on this computer or on the server.\n\nGo on and delete them on the other side too? Files removed from this computer are kept for 30 days in " + filepath.Join(p.Local, ".filedir-sync", "trash") + ".") {
		return
	}
	a.mu.Lock()
	a.allow[p] = true
	a.mu.Unlock()
	a.poke()
}

// trust settles how the server's certificate is checked; false: the person backed out.
func (a *app) trust(server string) (engine.TLSOptions, bool) {
	var opt engine.TLSOptions
	if server == a.cfg.Server && a.cfg.TLS.Insecure {
		return a.cfg.TLS, true
	}
	pin, trusted, err := engine.ServerCert(a.ctx, server)
	switch {
	case err != nil:
		a.dlg.info("Cannot reach " + server + "\n\n" + err.Error())
		return opt, false
	case trusted:
		return opt, true
	case server == a.cfg.Server && a.cfg.TLS.Pin == pin:
		return a.cfg.TLS, true
	}
	text := "This computer does not know who signed the certificate of " + server + ".\nSHA-256: " + wrap(pin) + "\nCompare it with the one filedir shows."
	if server == a.cfg.Server && a.cfg.TLS.Pin != "" {
		text = "The certificate of " + server + " has CHANGED.\nSHA-256: " + wrap(pin) + "\nAsk whoever runs the server before you go on."
	}
	n, ok := a.dlg.choose(text, []string{"Cancel", "Trust this certificate", "Never check certificates (not safe)"})
	switch {
	case ok && n == 1:
		opt.Pin = pin
		return opt, true
	case ok && n == 2:
		opt.Insecure = true
		return opt, a.dlg.confirm("Without the check, whoever can intercept the connection can read your password and your files.\n\nGo on without it?")
	}
	return opt, false
}

// wrap breaks a fingerprint so that it fits a dialog.
func wrap(s string) string {
	if len(s) > 48 {
		return s[:48] + "\n" + s[48:]
	}
	return s
}

func (a *app) signIn() {
	def := a.cfg.Server
	if def == "" {
		def = "https://"
	}
	typed, ok := a.dlg.input("Server address", def)
	if !ok {
		return
	}
	server, err := engine.ServerURL(typed)
	if err != nil {
		a.dlg.info(err.Error())
		return
	}
	other := a.cfg.Server != "" && server != a.cfg.Server && len(a.cfg.Pairs) > 0
	if other && !a.dlg.confirm("Folders of "+a.cfg.Server+" are set up. Stop syncing them and use "+server+"? The files on this computer stay.") {
		return
	}
	opt, ok := a.trust(server)
	if !ok {
		return
	}
	user := a.cfg.User
	for {
		if user, ok = a.dlg.input("User name", user); !ok {
			return
		}
		secret, ok := a.dlg.password("Password of " + user)
		if !ok {
			return
		}
		client := engine.NewClient(server, "", opt, nil)
		host, _ := os.Hostname()
		readOnly, err := client.SignIn(a.ctx, user, secret, host)
		if err != nil {
			a.dlg.info("Not signed in: " + err.Error())
			continue
		}
		resume := a.stopPass()
		err = a.cfg.Update(func() {
			if other {
				for _, p := range a.cfg.Pairs {
					os.Remove(a.cfg.StateFile(p))
				}
				a.cfg.Pairs = nil
			}
			a.cfg.Server, a.cfg.User, a.cfg.TLS, a.cfg.Token = server, user, opt, client.Token()
		})
		a.mu.Lock()
		a.pairs = append([]engine.Pair(nil), a.cfg.Pairs...)
		a.user = user
		a.trouble = ""
		delete(a.told, "signin")
		a.mu.Unlock()
		if client.Recheck() > 0 {
			a.pw.keep(secret)
		} else {
			a.pw.drop()
		}
		resume()
		if err != nil {
			a.dlg.info("The settings cannot be saved: " + err.Error())
			return
		}
		if readOnly {
			a.dlg.info("Signed in. This account can only read: changes made here are not sent.")
		}
		a.poke()
		a.refresh()
		if len(a.cfg.Pairs) == 0 {
			a.addFolder()
		}
		return
	}
}

func (a *app) signOut() {
	if !a.dlg.confirm("Sign out? Syncing stops until you sign in again. The files on this computer stay.") {
		return
	}
	resume := a.stopPass()
	defer resume()
	ctx, cancel := context.WithTimeout(a.ctx, 15*time.Second)
	defer cancel()
	a.pw.drop()
	err := a.cfg.Client().SignOut(ctx)
	if errors.Is(err, engine.ErrSignIn) {
		err = nil // it had run out already
	}
	if ferr := a.cfg.Forget(); ferr != nil {
		err = ferr
	}
	if err != nil {
		a.dlg.info("Signed out on this computer. The server could not be told: " + err.Error())
	}
}

func within(a, b string) bool {
	rel, err := filepath.Rel(b, a)
	return err == nil && (rel == "." || filepath.IsLocal(rel))
}

// real follows links, so that two names of one directory count as one.
func real(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return filepath.Clean(p)
}

// unfit says why a directory cannot be synced.
func (a *app) unfit(dir string) string {
	home, _ := os.UserHomeDir()
	d := real(dir)
	switch {
	case !filepath.IsAbs(dir):
		return "Choose a folder."
	case within(real(home), d):
		return "Choose a folder inside your home folder, not all of it or anything above it."
	case within(d, real(a.dir)) || within(real(a.dir), d):
		return "That folder holds the settings of filedir Sync."
	}
	for _, p := range a.cfg.Pairs {
		if other := real(p.Local); within(d, other) || within(other, d) {
			return p.Local + " is already synced; folders cannot overlap."
		}
	}
	return ""
}

func hasFiles(dir string) bool {
	list, _ := os.ReadDir(dir)
	for _, e := range list {
		if e.Name() != ".filedir-sync" {
			return true
		}
	}
	return false
}

// leafName names the folder made on this computer for a folder of the server, or a part of one.  A server's folder
// may be called "/", which names nothing here.
func leafName(id, sub string) string {
	name := id
	if sub != "" {
		name = sub
	}
	if name = filepath.Base(name); name == "/" || name == "." || name == ".." {
		return "filedir"
	}
	return name
}

func (a *app) addFolder() {
	ctx, cancel := context.WithTimeout(a.ctx, time.Minute)
	defer cancel()
	list, _, err := a.cfg.Client().Folders(ctx)
	if errors.Is(err, engine.ErrSignIn) && a.signInAgain() {
		list, _, err = a.cfg.Client().Folders(ctx)
	}
	if err != nil {
		a.dlg.info("Cannot list the folders: " + err.Error())
		return
	}
	if len(list) == 0 {
		a.dlg.info("The server has no folders for this account.")
		return
	}
	names := []string{}
	for _, f := range list {
		names = append(names, f.ID)
	}
	n, ok := a.dlg.choose("Which folder of the server?", names)
	if !ok {
		return
	}
	id := names[n]
	inside, err := a.cfg.Client().Subfolders(ctx, id)
	if err != nil {
		a.dlg.info("Cannot list the folders: " + err.Error())
		return
	}
	sub := ""
	if len(inside) > 0 {
		n, ok := a.dlg.choose("What of the server's folder should be synced?", append([]string{"All of it"}, inside...))
		if !ok {
			return
		}
		if n > 0 {
			sub = inside[n-1]
		}
	}
	home, _ := os.UserHomeDir()
	dir, ok := a.dlg.directory(home)
	if !ok {
		return
	}
	dir = filepath.Clean(dir)
	leaf := leafName(id, sub)
	if d := real(dir); within(real(home), d) {
		dir = filepath.Join(dir, leaf) // the home folder was chosen: a folder in it
	}
	if hasFiles(dir) {
		text := dir + " already has files.\n\nSync into a folder \"" + leaf + "\" inside it, or this folder itself? Its own files would then go to the server."
		n, ok := a.dlg.choose(fold(text, 64), []string{"The folder \"" + leaf + "\" inside it", "This folder itself"})
		if !ok {
			return
		}
		if n == 0 {
			dir = filepath.Join(dir, leaf)
			if hasFiles(dir) && !a.dlg.confirm(dir+" has files too. They go to the server and the server's files come here. Go on?") {
				return
			}
		}
	}
	if why := a.unfit(dir); why != "" {
		a.dlg.info(why)
		return
	}
	if err := engine.Setup(dir); err != nil {
		a.dlg.info(err.Error())
		return
	}
	pair := engine.Pair{Folder: id, Sub: sub, Local: dir}
	resume := a.stopPass()
	err = a.cfg.Update(func() { a.cfg.Pairs = append(a.cfg.Pairs, pair) })
	a.mu.Lock()
	a.pairs = append([]engine.Pair(nil), a.cfg.Pairs...)
	a.mu.Unlock()
	resume()
	if err != nil {
		a.dlg.info("The settings cannot be saved: " + err.Error())
		return
	}
	a.poke()
}

func (a *app) removeFolder() {
	names := []string{}
	for _, p := range a.cfg.Pairs {
		names = append(names, p.Local)
	}
	n, ok := a.dlg.choose("Stop syncing which folder?", names)
	if !ok {
		return
	}
	p := a.cfg.Pairs[n]
	if !a.dlg.confirm("Stop syncing " + p.Local + "? Nothing is deleted, here or on the server.") {
		return
	}
	resume := a.stopPass()
	defer resume()
	os.Remove(a.cfg.StateFile(p))
	err := a.cfg.Update(func() { a.cfg.Pairs = append(a.cfg.Pairs[:n:n], a.cfg.Pairs[n+1:]...) })
	a.mu.Lock()
	a.pairs = append([]engine.Pair(nil), a.cfg.Pairs...)
	delete(a.blocked, p)
	a.trouble = ""
	a.mu.Unlock()
	if err != nil {
		a.dlg.info("The settings cannot be saved: " + err.Error())
	}
}
