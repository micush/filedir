//go:build windows

package main

import (
	"os"
	"os/exec"
	"strings"
	"syscall"
)

// targets are the programs an update replaces: the one running, and the installed one if that is another.
func targets() []string {
	exe, err := os.Executable()
	if err != nil {
		return nil
	}
	exe = strings.TrimSuffix(exe, ".old")
	list := []string{exe}
	a, e1 := os.Stat(exe)
	b, e2 := os.Stat(binPath())
	if e2 == nil && (e1 != nil || !os.SameFile(a, b)) {
		list = append(list, binPath())
	}
	return list
}

func apply(file, want string) error {
	if err := check(file, want); err != nil {
		return err
	}
	for _, t := range targets() {
		if err := copyFile(file, t+".new"); err != nil {
			return err
		}
		if err := swap(t+".new", t); err != nil {
			return err
		}
	}
	return nil
}

// started is the path of this program as it was before any update moved it aside.
var started, _ = os.Executable()

func start(args []string) error { return exec.Command(started, args...).Start() }

// hide keeps a console from showing for a program run to ask it something.
func hide(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true} }
