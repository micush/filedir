// filedir-tray on Windows is FileDirector Sync: an icon in the notification area with a menu, a window,
// notifications, and a start at login.  It uses the same engine and the same window drawing as on Linux.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"filedir/client/engine"
)

const title = "FileDirector Sync"

const usage = `FileDirectorSync.exe             open FileDirector Sync
FileDirectorSync.exe install     add it to the Start menu and start it at login
FileDirectorSync.exe uninstall   take that back (settings and files stay)
FileDirectorSync.exe quit        end the one that is running
`

var (
	pCreateMutex     = kernel32.NewProc("CreateMutexW")
	pCloseHandle     = kernel32.NewProc("CloseHandle")
	pFindWindow      = user32.NewProc("FindWindowW")
	pAllowForeground = user32.NewProc("AllowSetForegroundWindow")
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, program+":", err)
		alert(err.Error())
		os.Exit(1)
	}
	if restart != nil { // everything this one held has been let go
		restart()
	}
}

// claim takes the name only one running program holds; ok false: another has it.
func claim() (release func(), ok bool) {
	h, _, err := pCreateMutex.Call(0, 0, ref(utf(`Local\FileDirectorSync`)))
	if h == 0 {
		return func() {}, true
	}
	if err == syscall.ERROR_ALREADY_EXISTS {
		pCloseHandle.Call(h)
		return nil, false
	}
	return func() { pCloseHandle.Call(h) }, true
}

// tell sends the running program a message, waiting a moment if it is only just starting.
func tell(msg uintptr) bool {
	for n := 0; n < 20; n++ {
		if h, _, _ := pFindWindow.Call(ref(utf(trayClass)), 0); h != 0 {
			pAllowForeground.Call(^uintptr(0))
			pPostMessage.Call(h, msg, 0, 0)
			return true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return false
}

// stopRunning asks the running program to end and waits for it.
func stopRunning() (release func(), ok bool) {
	if release, ok = claim(); ok {
		return release, true
	}
	tell(wmQuit)
	for n := 0; n < 100; n++ {
		time.Sleep(100 * time.Millisecond)
		if release, ok = claim(); ok {
			return release, true
		}
	}
	return nil, false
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
	if err := fs.Parse(args); err != nil {
		return err
	}
	switch fs.Arg(0) {
	case "":
	case "version":
		fmt.Println(engine.Version)
		return nil
	case "install":
		return install()
	case "uninstall":
		release, ok := stopRunning()
		if ok {
			defer release()
		}
		return uninstall()
	case "quit":
		if release, ok := claim(); ok {
			release()
		} else {
			tell(wmQuit)
		}
		return nil
	default:
		return fmt.Errorf("unknown command %q\n\n%s", fs.Arg(0), usage)
	}

	// running a newer download replaces the installed program
	update := newer()
	var release func()
	var first bool
	if update {
		release, first = stopRunning()
	} else {
		release, first = claim()
	}
	if !first { // one at a time: a second start opens the first one's window
		if !*background && !tell(wmShow) {
			return fmt.Errorf("%s is running but does not answer", title)
		}
		return nil
	}
	defer release()
	if update {
		if err := copyProgram(binPath()); err != nil {
			alert("The installed copy could not be updated: " + err.Error())
		}
	}
	unlock, err := engine.Lock(*dir)
	if err != nil {
		return err
	}
	defer unlock()
	cfg, err := engine.LoadConfig(*dir)
	if err != nil {
		return err
	}
	secret := func(what string) *keyring { return &keyring{target: title + "/" + what + "/" + filepath.Clean(*dir)} }
	cfg.UseSecrets(secret("sign-in"))

	ctx, quit := signal.NotifyContext(context.Background(), os.Interrupt)
	defer quit()
	sh, err := newShell()
	if err != nil {
		return err
	}
	a := newApp(ctx, quit, sh, cfg, *dir)
	a.pw.store = secret("password")
	sh.show, sh.quit = a.show, quit
	state, line := a.status()
	a.tray.state, a.tray.tip = state, line
	if err := a.tray.start(); err != nil {
		return err
	}
	shown := a.tray.register()
	defer a.tray.remove()
	go a.loop()

	if !*background {
		a.show()
	} else if !shown {
		go func() {
			for n := 0; n < 30; n++ { // the taskbar may still be starting
				time.Sleep(2 * time.Second)
				if a.tray.register() {
					return
				}
			}
		}()
	}

	<-ctx.Done()
	resume := a.stopPass()
	resume()
	return nil
}
