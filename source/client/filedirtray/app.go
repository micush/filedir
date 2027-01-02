//go:build linux || windows || darwin

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	"filedir/client/engine"
	"filedir/client/slices"
	"filedir/client/window"
)

const every = 30 * time.Second

type app struct {
	ctx   context.Context
	quit  context.CancelFunc
	bus   session
	cfg   *engine.Config
	dir   string
	tray  *tray
	watch *watcher
	pw    password
	now   chan struct{} // sync without waiting

	winMu sync.Mutex
	win   *window.Window // nil: no window is open
	view  *view

	passing sync.Mutex // held during a pass

	mu      sync.Mutex
	cancel  context.CancelFunc // of the pass that runs
	pairs   []engine.Pair      // a copy of cfg.Pairs
	user    string             // and of cfg.User
	server  string             // and of cfg.Server
	tls     engine.TLSOptions  // and of cfg.TLS
	recent  []happening        // what happened lately, the newest first
	paused  bool
	syncing bool
	current engine.Progress // the file the pass is on; empty: none
	trouble string          // what is wrong, shown in the menu
	told    map[string]bool // said once already
	private privacy
	full    int // files that did not fit into the private folder

	quiet map[engine.Pair]*engine.Quiet // what each folder's last whole pass left; used under passing

	update        *engine.Update // a newer build on the server; nil: none
	updating      bool
	updateProblem string    // why the last update did not work
	looked        time.Time // when the server was last asked for one
}

func newApp(ctx context.Context, quit context.CancelFunc, bus session, cfg *engine.Config, dir string) *app {
	a := &app{ctx: ctx, quit: quit, bus: bus, cfg: cfg, dir: dir, watch: newWatcher(), now: make(chan struct{}, 1),
		pairs: append([]engine.Pair(nil), cfg.Pairs...), user: cfg.User, server: cfg.Server, tls: cfg.TLS, told: map[string]bool{}}
	_, err := os.Stat(filepath.Join(dir, "paused"))
	a.paused = err == nil
	a.view = newView(a)
	a.tray = &tray{c: bus, activate: a.show, menu: a.menu}
	return a
}

func (a *app) signedIn() bool { return a.cfg.SignIn() != "" }

func (a *app) status() (state, line string) {
	in := a.signedIn()
	a.mu.Lock()
	defer a.mu.Unlock()
	switch {
	case a.updating:
		return "ok", "Updating…"
	case !in:
		return "attention", "Not signed in"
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
	if a.tray != nil { // none in some tests
		a.tray.set(state, line)
	}
	a.redraw()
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
		a.note(summary + ": " + body)
	}
}

func (a *app) forget(key string) {
	a.mu.Lock()
	delete(a.told, key)
	a.mu.Unlock()
}

// loop syncs now and then, when something changes here, and when asked.
func (a *app) loop() {
	tidy()
	t := time.NewTimer(0)
	var due time.Time // when the folders are next looked over, if nothing asks for it sooner
	for {
		asked := false
		select {
		case <-a.ctx.Done():
			return
		case <-t.C:
			// between looks at a very large folder the server is still asked at the usual pace
			if left := time.Until(due); left > time.Second && !a.serverMoved() {
				t.Reset(min(engine.Spread(every), left))
				continue
			}
		case <-a.now:
			asked = true
		case <-a.watch.poke:
			select { // let a program finish what it is writing
			case <-a.ctx.Done():
				return
			case <-time.After(2 * time.Second):
			}
		}
		go a.lookForUpdate(false)
		a.pass(asked)
		var took time.Duration
		for _, q := range a.quiet {
			took += q.Took
		}
		wait := engine.Wait(every, took) // spread, so that not all clients ask at once
		due = time.Now().Add(wait)
		t.Reset(min(engine.Spread(every), wait))
	}
}

// serverMoved reports whether the server has something new for any folder.  Only loop calls it, as it does pass, so
// a.quiet needs no lock; and no lock is held while the server is asked, so that nothing in the window waits for it.
func (a *app) serverMoved() bool {
	a.mu.Lock()
	paused := a.paused
	a.mu.Unlock()
	pairs := a.active()
	if paused || a.cfg.SignIn() == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(a.ctx, 30*time.Second)
	defer cancel()
	client := a.cfg.Client()
	for _, p := range pairs {
		if (&engine.Syncer{Client: client, Pair: p, Quiet: a.quiet[p]}).ServerMoved(ctx) {
			return true
		}
	}
	return false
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
	paused := a.paused
	a.mu.Unlock()
	if token != "" && !paused {
		a.lookPrivate(a.ctx)
	}
	pairs := a.active()
	a.mu.Lock()
	if a.paused || token == "" || len(pairs) == 0 {
		a.full, a.trouble = 0, ""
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
	if asked || a.quiet == nil { // "Sync now" looks at everything
		a.quiet = map[engine.Pair]*engine.Quiet{}
	}
	whole := false
	host, _ := os.Hostname()
	trouble := ""
	full := 0
	for _, p := range pairs {
		q := a.quiet[p]
		if q == nil {
			q = &engine.Quiet{}
			a.quiet[p] = q
		}
		before := *q
		// on Linux watching means walking every folder, so it is done when there may be new ones, not at every look
		fresh := before.Same(engine.Quiet{})
		if fresh {
			a.watch.add(p.Local)
		}
		s := &engine.Syncer{Client: client, Pair: p, StateFile: a.cfg.StateFile(p), Name: host, Progress: a.progress, Parallel: a.cfg.Transfers(), Follow: a.cfg.Follows(), Quiet: q}
		res, err := s.Run(ctx)
		if errors.Is(err, engine.ErrSignIn) && a.signInAgain() {
			a.report(p, res)
			client = a.cfg.Client()
			s = &engine.Syncer{Client: client, Pair: p, StateFile: a.cfg.StateFile(p), Name: host, Progress: a.progress, Parallel: a.cfg.Transfers(), Follow: a.cfg.Follows(), Quiet: q}
			res, err = s.Run(ctx)
		}
		a.progress(engine.Progress{})
		changed := !q.Same(before)
		whole = whole || changed
		if fresh || changed {
			a.watch.add(p.Local) // for the folders that came
		}
		a.report(p, res)
		full += engine.Full(res)
		if ctx.Err() != nil {
			break
		}
		where := p.Local
		switch {
		case err == nil:
			a.forget("gone " + where)
			a.forget("trouble " + where)
			a.forget("signin")
		case errors.Is(err, engine.ErrNotYours): // the account changed under us: the next pass leaves it out
		case errors.Is(err, engine.ErrNoFolder):
			trouble = filepath.Base(where) + ": the folder is not there"
			a.once("gone "+where, "Folder not found", where+" is not there. Nothing was done.")
		case errors.Is(err, engine.ErrSignIn) && a.pw.pending():
			trouble = "Signing in again did not work yet" // no network, or refused: signInAgain says which
		case errors.Is(err, engine.ErrSignIn):
			a.cfg.Forget()
			a.once("signin", "Sign in again", "filedir no longer accepts this sign-in. Open FileDirector Sync.")
		default:
			trouble = filepath.Base(where) + ": " + err.Error()
			fmt.Fprintln(os.Stderr, where+":", err)
			a.once("trouble "+where, "Syncing "+filepath.Base(where)+" failed", err.Error())
		}
		if errors.Is(err, engine.ErrSignIn) {
			break
		}
	}
	if whole {
		debug.FreeOSMemory() // what a whole pass used goes back to the system now, not in a while
	}
	a.mu.Lock()
	a.syncing, a.cancel = false, nil
	if ctx.Err() == nil {
		a.full = full
		if full == 0 {
			delete(a.told, "full")
		}
		if trouble == "" && full > 0 {
			trouble = "private: " + strings.ToLower(fullLine(full))
		}
		a.trouble = shorten(trouble, 90)
	}
	a.mu.Unlock()
	if full > 0 && ctx.Err() == nil {
		a.once("full", "Private folder is full", fullLine(full))
	}
	a.refresh()
}

// progress keeps the file the pass is on, for the window.
func (a *app) progress(p engine.Progress) {
	a.mu.Lock()
	a.current = p
	a.mu.Unlock()
	a.redraw()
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
		a.note("Changed on both sides, your version kept as " + n)
	}
	if what := summary(r); what != "" {
		a.note(filepath.Base(p.Local) + ": " + what)
	}
	fresh := []string{}
	a.mu.Lock()
	for _, n := range engine.OtherSkipped(r) { // a full folder is said once, not file by file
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
		a.note("Not synced: " + body)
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
	idShow
	idQuit
	idUpdate
	idOpen = 1000
)

func (a *app) menu() []item {
	_, line := a.status()
	in := a.signedIn()
	pairs := a.active()
	a.mu.Lock()
	paused, syncing := a.paused, a.syncing
	a.mu.Unlock()
	items := []item{{id: idStatus, label: line}, {id: idSep1, sep: true}}
	if v, busy := a.offered(); v > 0 {
		items = append(items, item{id: idUpdate, label: "Update to v" + strconv.Itoa(v), enabled: !busy, run: a.installUpdate})
	}
	for i, p := range pairs {
		p := p // Go 1.20 has one p for the whole loop
		items = append(items, item{id: idOpen + int32(i), label: "Open " + p.Local, enabled: true, run: func() { open(p.Local) }})
	}
	check := 1
	if paused {
		check = 2
	}
	return append(items,
		item{id: idNow, label: "Sync now", enabled: in && !paused && !syncing && len(pairs) > 0, run: a.poke},
		item{id: idPause, label: "Pause syncing", enabled: true, check: check, run: a.togglePause},
		item{id: idSep2, sep: true},
		item{id: idShow, label: "Open FileDirector Sync", enabled: true, run: a.show},
		item{id: idQuit, label: "Quit", enabled: true, run: a.quit})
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

// certificate is what has to be settled about a server's certificate before a password goes there.
type certificate struct {
	opt     engine.TLSOptions
	pin     string // not empty: the person has to accept this one
	changed bool   // it is not the one accepted before
}

func (a *app) checkServer(ctx context.Context, server string) (certificate, error) {
	a.mu.Lock()
	known, accepted := a.server, a.tls
	a.mu.Unlock()
	if server == known && accepted.Insecure {
		return certificate{opt: accepted}, nil
	}
	pin, trusted, err := engine.ServerCert(ctx, server)
	switch {
	case err != nil:
		return certificate{}, fmt.Errorf("cannot reach %s: %w", server, err)
	case trusted:
		return certificate{}, nil
	case server == known && accepted.Pin == pin:
		return certificate{opt: accepted}, nil
	}
	return certificate{pin: pin, changed: server == known && accepted.Pin != ""}, nil
}

// signIn signs in to server.  Folders set up for another server are no longer synced; their files stay.
func (a *app) signIn(ctx context.Context, server, user, secret string, opt engine.TLSOptions) (readOnly bool, err error) {
	client := engine.NewClient(server, "", opt, nil)
	host, _ := os.Hostname()
	if readOnly, err = client.SignIn(ctx, user, secret, host); err != nil {
		return false, err
	}
	return readOnly, a.signedInAs(client, server, user, secret, opt)
}

// signInBrowser is signIn with a single sign-on account, through the web browser.
func (a *app) signInBrowser(ctx context.Context, server string, opt engine.TLSOptions) (readOnly bool, err error) {
	client := engine.NewClient(server, "", opt, nil)
	host, _ := os.Hostname()
	user, readOnly, err := client.SignInBrowser(ctx, host, openBrowser)
	if err != nil {
		return false, err
	}
	return readOnly, a.signedInAs(client, server, user, "", opt)
}

// openBrowser is a variable so that tests can stand in for the person.
var openBrowser = engine.OpenBrowser

// signedInAs keeps a sign-in that client has just made.
func (a *app) signedInAs(client *engine.Client, server, user, secret string, opt engine.TLSOptions) (err error) {
	resume := a.stopPass()
	defer a.refresh()
	defer a.poke()
	defer resume()
	a.forgetUpdate()
	err = a.cfg.Update(func() {
		if a.cfg.Server != "" && server != a.cfg.Server {
			for _, p := range a.cfg.Pairs {
				engine.ForgetState(a.cfg.StateFile(p))
			}
			a.cfg.Pairs = nil
		}
		a.cfg.Server, a.cfg.User, a.cfg.TLS, a.cfg.Token = server, user, opt, client.Token()
	})
	a.mu.Lock()
	a.private, a.full = privacy{}, 0 // another account may have signed in
	delete(a.told, "private save")
	a.pairs = append([]engine.Pair(nil), a.cfg.Pairs...)
	a.user, a.server, a.tls = user, server, opt
	a.trouble = ""
	delete(a.told, "signin")
	a.mu.Unlock()
	if client.Recheck() > 0 {
		a.pw.keep(secret)
	} else {
		a.pw.drop()
	}
	if err != nil {
		return fmt.Errorf("the settings cannot be saved: %w", err)
	}
	a.note("Signed in as " + user)
	return nil
}

func (a *app) signOut() error {
	a.forgetUpdate()
	resume := a.stopPass()
	defer a.refresh()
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
	a.mu.Lock()
	a.private, a.full = privacy{}, 0
	a.mu.Unlock()
	a.note("Signed out")
	if err != nil {
		return fmt.Errorf("signed out on this computer, but the server could not be told: %w", err)
	}
	return nil
}

func within(a, b string) bool {
	rel, err := filepath.Rel(b, a)
	return err == nil && (rel == "." || filepath.IsLocal(rel))
}

// real follows links, so that two names of one directory count as one.
func real(p string) string {
	if r, err := engine.Resolve(p); err == nil {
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
	case within(real(home), d) || tooWide(d):
		return "Choose a folder inside your home folder, not all of it or anything above it."
	case within(d, real(a.dir)) || within(real(a.dir), d):
		return "That folder holds the settings of FileDirector Sync."
	}
	a.mu.Lock()
	pairs := slices.Clone(a.pairs)
	a.mu.Unlock()
	for _, p := range pairs {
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
	if name = filepath.Base(name); name == "/" || name == string(filepath.Separator) || name == "." || name == ".." {
		return "filedir"
	}
	return name
}

// serverFolders lists what the server offers this account.
func (a *app) serverFolders(ctx context.Context) ([]string, error) {
	list, _, err := a.cfg.Client().Folders(ctx)
	if errors.Is(err, engine.ErrSignIn) && a.signInAgain() {
		list, _, err = a.cfg.Client().Folders(ctx)
	}
	names := []string{}
	for _, f := range list {
		names = append(names, f.ID)
	}
	return names, err
}

// addFolder starts syncing dir with a folder of the server, or with one folder inside it.
func (a *app) addFolder(id, sub, dir, exclude string) error {
	dir = filepath.Clean(dir)
	if why := a.unfit(dir); why != "" {
		return errors.New(why)
	}
	if err := engine.CheckPatterns(exclude); err != nil {
		return err
	}
	if err := engine.Setup(dir); err != nil {
		return err
	}
	pair := engine.Pair{Folder: id, Sub: sub, Local: dir, Exclude: strings.Join(engine.Patterns(exclude), ", ")}
	if id == engine.PrivateID {
		ctx, cancel := context.WithTimeout(a.ctx, 30*time.Second)
		defer cancel()
		list, _, err := a.cfg.Client().Folders(ctx)
		if err != nil {
			return err
		}
		if f, ok := engine.Private(list); ok {
			pair.Owner = f.Owner
			for _, p := range a.active() {
				if p.Folder == id && p.Owner == f.Owner && p.Sub == sub {
					return errors.New("Your private folder is already synced to " + p.Local + ".")
				}
			}
			if err := a.cfg.Decline(f.Owner, false); err != nil {
				return fmt.Errorf("the settings cannot be saved: %w", err)
			}
		}
	}
	resume := a.stopPass()
	err := a.cfg.Update(func() { a.cfg.Pairs = append(a.cfg.Pairs, pair) })
	a.mu.Lock()
	if id == engine.PrivateID {
		a.private.blocked = ""
	}
	a.pairs = append([]engine.Pair(nil), a.cfg.Pairs...)
	a.mu.Unlock()
	resume()
	if err != nil {
		return fmt.Errorf("the settings cannot be saved: %w", err)
	}
	a.note("Added " + dir)
	a.poke()
	return nil
}

// setExclude changes what this computer leaves out of a synced folder.
func (a *app) setExclude(p engine.Pair, exclude string) error {
	if err := engine.CheckPatterns(exclude); err != nil {
		return err
	}
	resume := a.stopPass()
	err := a.cfg.Update(func() {
		list := slices.Clone(a.cfg.Pairs)
		for i := range list {
			if list[i] == p {
				list[i].Exclude = strings.Join(engine.Patterns(exclude), ", ")
			}
		}
		a.cfg.Pairs = list
	})
	a.mu.Lock()
	a.pairs = append([]engine.Pair(nil), a.cfg.Pairs...)
	a.trouble = ""
	a.mu.Unlock()
	resume()
	if err != nil {
		return fmt.Errorf("the settings cannot be saved: %w", err)
	}
	a.poke()
	return nil
}

// removeFolder stops syncing a folder; its files stay, here and on the server.
func (a *app) removeFolder(p engine.Pair) error {
	resume := a.stopPass()
	defer a.refresh()
	defer resume()
	engine.ForgetState(a.cfg.StateFile(p))
	a.mu.Lock()
	own := p.Folder == engine.PrivateID && p.Owner != "" && p.Owner == a.private.owner
	a.mu.Unlock()
	if own { // removed stays removed
		if err := a.cfg.Decline(p.Owner, true); err != nil {
			return fmt.Errorf("the settings cannot be saved: %w", err)
		}
	}
	err := a.cfg.Update(func() {
		a.cfg.Pairs = slices.DeleteFunc(slices.Clone(a.cfg.Pairs), func(q engine.Pair) bool { return q == p })
	})
	a.mu.Lock()
	a.pairs = append([]engine.Pair(nil), a.cfg.Pairs...)
	a.trouble = ""
	a.mu.Unlock()
	a.note("Stopped syncing " + p.Local)
	if err != nil {
		return fmt.Errorf("the settings cannot be saved: %w", err)
	}
	return nil
}

type happening struct {
	at   time.Time
	text string
}

// note keeps what happened for the window to show.
func (a *app) note(text string) {
	a.mu.Lock()
	a.recent = append([]happening{{time.Now(), text}}, a.recent...)
	if len(a.recent) > 50 {
		a.recent = a.recent[:50]
	}
	a.mu.Unlock()
	a.redraw()
}

// summary says what a pass moved; "": nothing.
func summary(r engine.Result) string {
	var parts []string
	for _, c := range []struct {
		n    int
		what string
	}{{r.Down, "received"}, {r.Up, "sent"}, {r.Renamed, "renamed"}, {r.DeletedHere, "deleted here"}, {r.DeletedThere, "deleted on the server"}} {
		if c.n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", c.n, c.what))
		}
	}
	return strings.Join(parts, ", ")
}
