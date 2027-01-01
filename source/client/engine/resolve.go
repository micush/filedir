package engine

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Windows has two kinds of link to a folder: the symbolic link, and the junction, which is the one a person can make
// without being an administrator.  Go does not call a junction a link (from 1.23 on), does not walk into one and does
// not resolve one, so both are looked after here.

// isLink reports whether what is at p, with mode m as Lstat saw it, leads somewhere else.
func isLink(p string, m fs.FileMode) bool {
	if m&fs.ModeSymlink != 0 {
		return true
	}
	if runtime.GOOS != "windows" || m&fs.ModeIrregular == 0 {
		return false
	}
	_, err := os.Readlink(p)
	return err == nil // a junction; other irregular files cannot be read as a link
}

// Resolve is the path with every link on the way followed.
func Resolve(p string) (string, error) {
	if runtime.GOOS != "windows" {
		return filepath.EvalSymlinks(p)
	}
	return resolveParts(p)
}

// resolveParts follows p one step at a time, and starts again from wherever a link leads.
func resolveParts(p string) (string, error) {
	p, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	const sep = string(filepath.Separator)
	for hops := 0; hops < 64; hops++ {
		volume := filepath.VolumeName(p)
		at, rest := volume+sep, strings.Trim(p[len(volume):], sep)
		again := false
		for rest != "" && !again {
			part, after, _ := strings.Cut(rest, sep)
			next := filepath.Join(at, part)
			info, err := os.Lstat(next)
			if err != nil {
				return "", err
			}
			if isLink(next, info.Mode()) {
				to, err := os.Readlink(next)
				// a disk mounted on a folder is read through the folder
				if err == nil && !strings.HasPrefix(to, `\\?\Volume{`) {
					switch {
					case filepath.IsAbs(to):
					case strings.HasPrefix(to, sep):
						to = volume + to
					default:
						to = filepath.Join(at, to)
					}
					p, again = filepath.Join(to, after), true
					continue
				}
			}
			at, rest = next, after
		}
		if !again {
			return at, nil
		}
	}
	return "", errors.New("too many links: " + p)
}
