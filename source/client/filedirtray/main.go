//go:build linux

// filedir-tray is the sync client's face on a Linux desktop: an icon in the tray with a menu, dialogs, notifications,
// and a start at login.  KDE and GNOME.  It uses the same engine as filedir-sync, and needs no library: D-Bus is spoken
// directly, and the dialogs are the desktop's own (kdialog, zenity).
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

	"filedir/client/dbus"
	"filedir/client/engine"
)

const (
	appPath  = dbus.ObjectPath("/io/filedir/Sync")
	appIface = "io.filedir.Sync"
)

const usage = `filedir-tray                 open filedir Sync (the tray icon)
filedir-tray install         add it to the applications and start it at login
filedir-tray uninstall       take that back (settings and files stay)
filedir-tray quit            end the one that is running
`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, program+":", err)
		if d, derr := findDialogs(); derr == nil {
			d.info(err.Error())
		}
		os.Exit(1)
	}
}

func run(args []string) error {
	def, err := engine.DefaultDir()
	if err != nil {
		return err
	}
	fs := flag.NewFlagSet(program, flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	background := fs.Bool("background", false, "started at login: no windows")
	dir := fs.String("dir", def, "where the settings are")
	if err := fs.Parse(args); err != nil {
		return err
	}
	switch fs.Arg(0) {
	case "":
	case "install":
		return install()
	case "uninstall":
		return uninstall()
	case "quit":
	default:
		fs.Usage()
		return fmt.Errorf("unknown command %q", fs.Arg(0))
	}

	bus, err := dbus.SessionBus()
	if err != nil {
		return fmt.Errorf("no desktop session: %w", err)
	}
	defer bus.Close()
	// one at a time: a second start opens the first one's window
	first, err := bus.RequestName(appID)
	if err != nil {
		return err
	}
	if !first || fs.Arg(0) == "quit" {
		method := "Show"
		if fs.Arg(0) == "quit" {
			if first {
				return nil
			}
			method = "Quit"
		} else if *background {
			return nil
		}
		_, err := bus.Call(appID, appPath, appIface, method, "")
		return err
	}
	dlg, err := findDialogs()
	if err != nil {
		if *background {
			notify(bus, "filedir Sync cannot start", err.Error())
		}
		return err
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
	secret := func(application, label string) *keyring {
		return &keyring{c: bus, label: label, attrs: map[string]string{"application": application, "settings": filepath.Clean(*dir)}}
	}
	cfg.UseSecrets(secret(appID, "filedir sync sign-in"))

	ctx, quit := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer quit()
	a := newApp(ctx, quit, bus, cfg, *dir, dlg)
	// another application name: a search by the token's attributes must not find the password
	a.pw.store = secret(appID+".Password", "filedir sync password")
	bus.Export(appPath, dbus.Object{
		Introspect: `<interface name="io.filedir.Sync"><method name="Show"/><method name="Quit"/></interface>`,
		Methods: func(m *dbus.Message) (dbus.Reply, error) {
			switch m.Member {
			case "Show":
				go a.settings()
			case "Quit":
				time.AfterFunc(200*time.Millisecond, quit) // after the answer has gone
			default:
				return dbus.Reply{}, dbus.Unknown(m)
			}
			return dbus.Reply{}, nil
		},
	})
	state, line := a.status()
	a.tray.state, a.tray.tip = state, line
	if err := a.tray.start(); err != nil {
		return err
	}
	shown := a.tray.register()
	go a.loop()

	if !*background {
		go a.talk(func() {
			asked := filepath.Join(*dir, "asked-install")
			if _, err := os.Stat(asked); err != nil && !installed() && *dir == def {
				os.WriteFile(asked, nil, 0o600)
				if dlg.ask("Add filedir Sync to your applications and start it when you log in?") {
					if err := install(); err != nil {
						dlg.info(err.Error())
					}
				}
			}
			switch {
			case !a.signedIn():
				a.signIn()
			case !shown:
				dlg.info("filedir Sync is running. This desktop shows no tray icon; open filedir Sync from your applications to change settings.")
			}
		})()
	} else if !shown {
		go func() {
			time.Sleep(20 * time.Second) // the panel may still be starting
			if !a.tray.register() {
				a.once("no tray", "filedir Sync is running", "This desktop shows no tray icon. Open filedir Sync from your applications to change settings.")
			}
		}()
	}

	select {
	case <-ctx.Done():
	case <-bus.Done(): // logged out
		return nil
	}
	resume := a.stopPass()
	resume()
	return nil
}
