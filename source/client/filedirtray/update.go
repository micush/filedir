//go:build linux || windows || darwin

package main

// Updating: a newer build of this client in the server's FileDirector_Clients folder is offered, and installed when
// asked.  The new program is run once, to say which release it is, before it takes the old one's place.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"filedir/client/engine"
)

const lookEvery = 4 * time.Hour

// restart starts the new program once this one has let go of everything; nil: nothing was updated.
var restart func()

// lookForUpdate asks the server for a newer build: now, or only if it has not been asked for a while.
func (a *app) lookForUpdate(now bool) {
	if !a.signedIn() {
		return
	}
	a.mu.Lock()
	if a.updating || !now && time.Since(a.looked) < lookEvery {
		a.mu.Unlock()
		return
	}
	a.looked = time.Now()
	a.mu.Unlock()
	have, err := strconv.Atoi(engine.Version)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(a.ctx, time.Minute)
	defer cancel()
	u, err := a.cfg.Client().FindUpdate(ctx, engine.BuildKind(), have)
	if err != nil { // no answer: soon again, and what is known stays
		a.mu.Lock()
		a.looked = time.Now().Add(5*time.Minute - lookEvery)
		a.mu.Unlock()
		return
	}
	if u != nil && a.cfg.Bad(u.ID()) {
		u = nil
	}
	a.mu.Lock()
	a.update = u
	a.mu.Unlock()
	if u != nil {
		a.once("update "+u.ID(), "FileDirector Sync v"+strconv.Itoa(u.Version)+" is available", "Update from the menu or the About tab.")
	}
	a.refresh()
}

func (a *app) forgetUpdate() {
	a.mu.Lock()
	a.update, a.updateProblem, a.looked = nil, "", time.Time{}
	a.mu.Unlock()
}

// offered is the release there is to update to, 0: none, and whether that is under way.
func (a *app) offered() (version int, busy bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.update == nil {
		return 0, false
	}
	return a.update.Version, a.updating
}

// installUpdate fetches the build that is offered, puts it in place and starts it.  It returns at once.
func (a *app) installUpdate() {
	a.mu.Lock()
	u := a.update
	if u == nil || a.updating {
		a.mu.Unlock()
		return
	}
	a.updating, a.updateProblem = true, ""
	a.mu.Unlock()
	go func() {
		a.refresh()
		err := a.replace(u)
		if err == nil {
			a.quit()
			return
		}
		wrong := errors.Is(err, errWrongBuild)
		if wrong {
			a.cfg.Update(func() { a.cfg.BadBuild = u.ID() })
		}
		a.mu.Lock()
		a.updating, a.updateProblem = false, err.Error()
		a.mu.Unlock()
		notify(a.bus, "FileDirector Sync was not updated", err.Error())
		a.note("Not updated: " + err.Error())
		a.refresh()
	}()
}

var errWrongBuild = errors.New("that build is not the release its name says")

// replace downloads u and swaps it in.  On success restart is set.
func (a *app) replace(u *engine.Update) error {
	work := filepath.Join(a.dir, "update")
	os.RemoveAll(work)
	if err := os.MkdirAll(work, 0o700); err != nil {
		return err
	}
	defer os.RemoveAll(work)
	file := filepath.Join(work, engine.BuildName(u.Version, engine.BuildKind()))
	ctx, cancel := context.WithTimeout(a.ctx, time.Hour)
	defer cancel()
	if err := a.cfg.Client().FetchUpdate(ctx, u, file); err != nil {
		return fmt.Errorf("the download failed: %w", err)
	}
	if err := apply(file, strconv.Itoa(u.Version)); err != nil {
		return err
	}
	a.winMu.Lock()
	background := a.win == nil
	a.winMu.Unlock()
	args := []string{"-dir", a.dir}
	if background {
		args = append(args, "--background")
	}
	restart = func() {
		if err := start(args); err != nil {
			alertRestart(err)
		}
	}
	return nil
}

// check runs the program at exe, which has to say that it is the release want.
func check(exe, want string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "version")
	hide(cmd)
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("the new program does not run here: %w", err)
	}
	if got := strings.TrimSpace(string(out)); got != want {
		return fmt.Errorf("%w: v%s, not v%s", errWrongBuild, got, want)
	}
	return nil
}

// copyFile writes src to dst, which is not there yet.
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	os.Remove(dst)
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o755)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if err == nil {
		err = out.Sync()
	}
	return errors.Join(err, out.Close())
}

// swap puts what is at from in the place of dst.  The old one is moved aside first, which a running program allows,
// and comes back if the new one cannot take its place.
func swap(from, dst string) error {
	old := dst + ".old"
	os.RemoveAll(old)
	if err := os.Rename(dst, old); err != nil {
		return err
	}
	if err := os.Rename(from, dst); err != nil {
		os.Rename(old, dst)
		return err
	}
	os.RemoveAll(old) // on Windows it stays while it runs: tidy takes it later
	return nil
}

// tidy removes what an update left behind.
func tidy() {
	for _, t := range targets() {
		os.RemoveAll(t + ".old")
		os.RemoveAll(t + ".new")
	}
}

func alertRestart(err error) {
	fmt.Fprintln(os.Stderr, program+": updated, but not started again:", err)
}
