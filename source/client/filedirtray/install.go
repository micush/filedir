//go:build linux

package main

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const (
	program = "filedir-tray"
	appID   = "io.filedir.Sync"
)

func xdg(env, fallback string) string {
	if d := os.Getenv(env); filepath.IsAbs(d) {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, fallback)
}

func binPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "bin", program)
}
func menuEntry() string {
	return filepath.Join(xdg("XDG_DATA_HOME", ".local/share"), "applications", appID+".desktop")
}
func iconFile() string {
	return filepath.Join(xdg("XDG_DATA_HOME", ".local/share"), "icons", "hicolor", "scalable", "apps", "filedir-sync.svg")
}
func autostartEntry() string {
	return filepath.Join(xdg("XDG_CONFIG_HOME", ".config"), "autostart", appID+".desktop")
}

// execArg quotes a path for the Exec line of a desktop entry.
func execArg(s string) string {
	s = strings.NewReplacer(`\`, `\\\\`, `"`, `\\"`, "`", "\\\\`", "$", `\\$`, "%", "%%").Replace(s)
	return `"` + s + `"`
}

func entry(exe, args, extra string) string {
	if args != "" {
		args = " " + args
	}
	return "[Desktop Entry]\nType=Application\nName=FileDirector Sync\nComment=Keep folders the same as on a filedir server\n" +
		"Exec=" + execArg(exe) + args + "\nIcon=filedir-sync\nStartupWMClass=" + appID + "\nTerminal=false\nCategories=Network;FileTransfer;\n" + extra
}

const svg = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="-50 -50 100 100"><circle r="49" fill="#2b7dd8"/>` +
	`<g fill="none" stroke="#fff" stroke-width="11"><path d="M-24.2 -8.8A25.5 25.5 0 0 1 24.6 -6.6"/><path d="M24.2 8.8A25.5 25.5 0 0 1 -24.6 6.6"/></g>` +
	`<path fill="#fff" d="M14 -10H37L25.500 7ZM-14 10H-37L-25.500 -7Z"/></svg>`

func write(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path+".new", data, mode); err != nil {
		return err
	}
	return os.Rename(path+".new", path)
}

// installed: the program is where the menu entry expects it.
func installed() bool {
	_, e1 := os.Stat(menuEntry())
	_, e2 := os.Stat(binPath())
	return e1 == nil && e2 == nil
}

// install copies the program to ~/.local/bin and adds it to the applications and to what starts at login.
func install() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	dst := binPath()
	a, _ := os.Stat(exe)
	b, err := os.Stat(dst)
	if err != nil || !os.SameFile(a, b) {
		src, err := os.Open(exe)
		if err != nil {
			return err
		}
		data, err := io.ReadAll(src)
		src.Close()
		if err != nil {
			return err
		}
		if err := write(dst, data, 0o755); err != nil {
			return err
		}
	}
	if err := write(iconFile(), []byte(svg), 0o644); err != nil {
		return err
	}
	if err := write(menuEntry(), []byte(entry(dst, "", "")), 0o644); err != nil {
		return err
	}
	// so that KDE's and GNOME's menus see it at once; neither has to be there
	exec.Command("update-desktop-database", filepath.Dir(menuEntry())).Run()
	exec.Command("kbuildsycoca6").Run()
	return setAutostart(true)
}

func uninstall() error {
	var errs []error
	for _, p := range []string{autostartEntry(), menuEntry(), iconFile(), binPath()} {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func autostarts() bool {
	_, err := os.Stat(autostartEntry())
	return err == nil
}

func setAutostart(on bool) error {
	if !on {
		err := os.Remove(autostartEntry())
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	exe := binPath()
	if _, err := os.Stat(exe); err != nil {
		if exe, err = os.Executable(); err != nil {
			return err
		}
	}
	return write(autostartEntry(), []byte(entry(exe, "--background", "X-GNOME-Autostart-enabled=true\n")), 0o644)
}

// open shows a folder in the file manager.
func open(dir string) {
	cmd := exec.Command("xdg-open", dir)
	if cmd.Start() == nil {
		go cmd.Wait()
	}
}
