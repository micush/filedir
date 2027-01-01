//go:build darwin

package main

import (
	"archive/zip"
	"errors"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
)

// started is the app this program ran from before any update.
var started = strings.TrimSuffix(bundle(), ".old")

// targets are the apps an update replaces: the one running, and the installed one if that is another.
func targets() []string {
	if started == "" {
		return nil
	}
	list := []string{started}
	if p := appPath(); present() && p != started {
		list = append(list, p)
	}
	return list
}

// unzip writes the app in the zip at file into dir.  Nothing is written outside the app.
func unzip(file, dir string) error {
	z, err := zip.OpenReader(file)
	if err != nil {
		return err
	}
	defer z.Close()
	var total int64
	for _, f := range z.File {
		name := path.Clean(f.Name)
		if name != appName && !strings.HasPrefix(name, appName+"/") || !f.Mode().IsRegular() && !f.Mode().IsDir() {
			return errors.New("the zip holds something other than " + appName)
		}
		to := filepath.Join(dir, filepath.FromSlash(name))
		if f.Mode().IsDir() {
			if err := os.MkdirAll(to, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return err
		}
		in, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, f.Mode().Perm())
		if err != nil {
			in.Close()
			return err
		}
		n, err := io.Copy(out, io.LimitReader(in, 1<<29-total))
		total += n
		in.Close()
		if err = errors.Join(err, out.Close()); err != nil {
			return err
		}
	}
	return nil
}

func apply(file, want string) error {
	list := targets()
	if len(list) == 0 {
		return errors.New("start FileDirector Sync from its app to update it")
	}
	for _, t := range list {
		// beside the app, so that it can be moved into place in one step
		tmp, err := os.MkdirTemp(filepath.Dir(t), ".filedir-update-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(tmp)
		if err := unzip(file, tmp); err != nil {
			return err
		}
		app := filepath.Join(tmp, appName)
		if err := check(filepath.Join(app, inside), want); err != nil {
			return err
		}
		if err := swap(app, t); err != nil {
			return err
		}
	}
	return nil
}

// start asks macOS to open the new app, as a program of its own.
func start(args []string) error {
	return exec.Command("/usr/bin/open", append([]string{"-n", "-a", started, "--args"}, args...)...).Run()
}

func hide(*exec.Cmd) {}
