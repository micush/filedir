package engine

// What this computer leaves out of a folder, on the person's own say.  Nothing is deleted for it on either side: a
// name that is left out is neither sent nor fetched, and what was agreed about it is forgotten, so that it can be
// deleted here without that reaching the server, and is compared anew if it is let in again.

import (
	"errors"
	"path"
	"strings"
)

// Patterns splits what was typed, patterns with commas between them, into the patterns.
func Patterns(typed string) []string {
	var out []string
	for _, p := range strings.Split(typed, ",") {
		p = strings.TrimSpace(strings.ReplaceAll(p, "\\", "/"))
		dirOnly := strings.HasSuffix(p, "/")
		if p = strings.Trim(p, "/"); p == "" {
			continue
		}
		if dirOnly {
			p += "/"
		}
		out = append(out, p)
	}
	return out
}

// CheckPatterns says what is wrong with what was typed.
func CheckPatterns(typed string) error {
	for _, p := range Patterns(typed) {
		if _, err := path.Match(strings.TrimSuffix(p, "/"), ""); err != nil {
			return errors.New("not a pattern: " + p)
		}
	}
	return nil
}

// matches says whether a pattern covers name or a folder it is in.  A pattern is held against the last part of a name
// and against the whole of it from the top of the synced folder; one that ends in "/" covers folders only.  Capitals
// make no difference.
func matches(patterns []string, name string, dir bool) bool {
	if len(patterns) == 0 {
		return false
	}
	parts := strings.Split(strings.ToLower(name), "/")
	for i := range parts {
		isDir := dir || i < len(parts)-1
		full := strings.Join(parts[:i+1], "/")
		for _, p := range patterns {
			p = strings.ToLower(p)
			if strings.HasSuffix(p, "/") {
				if !isDir {
					continue
				}
				p = strings.TrimSuffix(p, "/")
			}
			if ok, _ := path.Match(p, full); ok {
				return true
			}
			if ok, _ := path.Match(p, parts[i]); ok {
				return true
			}
		}
	}
	return false
}
