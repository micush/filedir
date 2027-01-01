//go:build linux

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
	exe = strings.TrimSuffix(strings.TrimSuffix(exe, " (deleted)"), ".old")
	list := []string{exe}
	a, e1 := os.Stat(exe)
	b, e2 := os.Stat(binPath())
	if e2 == nil && (e1 != nil || !os.SameFile(a, b)) {
		list = append(list, binPath())
	}
	return list
}

func apply(file, want string) error {
	if err := os.Chmod(file, 0o755); err != nil {
		return err
	}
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

// start becomes the new program: as the same process, so that a desktop that started this one does not end it.
func start(args []string) error {
	t := targets()
	if len(t) == 0 {
		return os.ErrNotExist
	}
	return syscall.Exec(t[0], append([]string{t[0]}, args...), os.Environ())
}

func hide(*exec.Cmd) {}
