// filedir-tray on macOS is FileDirector Sync: an icon in the menu bar with a menu, a window, notifications, and a
// start at login.  It uses the same engine and the same window drawing as on Linux and Windows.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"filedir/client/cocoa"
	"filedir/client/engine"
)

const title = "FileDirector Sync"

const usage = `filedir-tray                 open FileDirector Sync (the menu bar icon)
filedir-tray install         add it to Applications and start it at login
filedir-tray uninstall       take that back (settings and files stay)
filedir-tray quit            end the one that is running
`

func main() {
	logTo()
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, program+":", err)
		alert(err.Error())
		os.Exit(1)
	}
	if restart != nil { // everything this one held has been let go
		restart()
	}
}

// logTo keeps what is written to the error output, a crash included, where it can be read: an app started by a
// double click has nowhere else for it.
func logTo() {
	if info, err := os.Stderr.Stat(); err == nil && info.Mode()&os.ModeCharDevice != 0 {
		if null, err := os.Stat(os.DevNull); err != nil || !os.SameFile(info, null) {
			return // a terminal
		}
	}
	path := filepath.Join(home(), "Library", "Logs", "FileDirectorSync.log")
	mode := os.O_CREATE | os.O_WRONLY | os.O_APPEND
	if old, err := os.Stat(path); err == nil && old.Size() > 1<<20 {
		mode |= os.O_TRUNC
	}
	f, err := os.OpenFile(path, mode, 0o600)
	if err != nil {
		return
	}
	syscall.Dup2(int(f.Fd()), 2)
	fmt.Fprintf(os.Stderr, "--- %s start\n", time.Now().Format(time.RFC3339))
}

// tell sends the running program a signal; false: none is known.
func tell(dir string, sig syscall.Signal) bool {
	b, err := os.ReadFile(filepath.Join(dir, "pid"))
	if err != nil {
		return false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	return err == nil && pid > 1 && syscall.Kill(pid, sig) == nil
}

func run(args []string) error {
	def, err := engine.DefaultDir()
	if err != nil {
		return err
	}
	fs := flag.NewFlagSet(program, flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	background := fs.Bool("background", false, "started at login: no window")
	dir := fs.String("dir", def, "where the settings are")
	// Finder on older systems adds an argument of its own
	var own []string
	for _, a := range args {
		if !strings.HasPrefix(a, "-psn_") {
			own = append(own, a)
		}
	}
	if err := fs.Parse(own); err != nil {
		return err
	}
	switch fs.Arg(0) {
	case "":
	case "version":
		fmt.Println(engine.Version)
		return nil
	case "install":
		return install()
	case "uninstall", "quit":
		// a held lock says one is running
		if unlock, err := engine.Lock(*dir); err != nil {
			tell(*dir, syscall.SIGTERM)
		} else {
			unlock()
		}
		if fs.Arg(0) == "uninstall" {
			return uninstall()
		}
		return nil
	default:
		return fmt.Errorf("unknown command %q\n\n%s", fs.Arg(0), usage)
	}

	// running a newer download replaces the installed app
	update := newer()
	unlock, err := engine.Lock(*dir)
	if err != nil && update && tell(*dir, syscall.SIGTERM) {
		for i := 0; i < 100 && err != nil; i++ {
			time.Sleep(100 * time.Millisecond)
			unlock, err = engine.Lock(*dir)
		}
	}
	if err != nil { // one at a time: a second start opens the first one's window
		if !*background && tell(*dir, syscall.SIGUSR1) {
			return nil
		}
		return err
	}
	defer unlock()
	if update {
		if err := copyApp(appPath()); err != nil {
			alert("The installed copy could not be updated: " + err.Error())
		}
	}
	show := make(chan os.Signal, 1)
	signal.Notify(show, syscall.SIGUSR1)
	pid := filepath.Join(*dir, "pid")
	if err := os.WriteFile(pid, []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
		return err
	}
	defer os.Remove(pid)
	cfg, err := engine.LoadConfig(*dir)
	if err != nil {
		return err
	}
	secret := func(what string) *keyring { return &keyring{account: what + " " + filepath.Clean(*dir)} }
	cfg.UseSecrets(secret("sign-in"))

	ctx, quit := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer quit()
	cocoa.App()
	sh := &shell{}
	a := newApp(ctx, quit, sh, cfg, *dir)
	a.pw.store = secret("password")
	sh.icon = a.tray
	state, line := a.status()
	a.tray.state, a.tray.tip = state, line
	if err := a.tray.start(); err != nil {
		return err
	}
	defer a.tray.remove()
	go a.loop()
	go func() {
		for range show {
			a.show()
		}
	}()
	// opening the app again from Finder does not start a second one: it makes this one the front one
	active := false
	cocoa.Each(func() {
		now := cocoa.MsgBool(cocoa.App(), "isActive")
		if now && !active {
			go a.show()
		}
		active = now
	})
	if !*background {
		a.show()
		active = true
	}

	cocoa.Loop(ctx.Done())
	resume := a.stopPass()
	resume()
	return nil
}
