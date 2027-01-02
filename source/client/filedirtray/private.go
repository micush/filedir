//go:build linux || windows || darwin

package main

// The account's private folder is synced without being asked for, to "private" in the home folder.  Each such pair
// says whose it is, and is left alone while anyone else is signed in.

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"filedir/client/engine"
	"filedir/client/slices"
)

// privacy is what is known of the private folder of the account signed in.
type privacy struct {
	known       bool // the server has answered since the sign-in
	owner       string
	used, limit int64
	blocked     string // the directory it would have gone to, when that could not be used
}

// mine says whether a pair is to be synced now: a private folder only for its owner.  Until the server has answered
// that is not known here, and the engine sees to it.
func (p privacy) mine(pair engine.Pair) bool {
	return pair.Folder != engine.PrivateID || pair.Owner == "" || !p.known || pair.Owner == p.owner
}

// active is the pairs that are synced now.
func (a *app) active() []engine.Pair {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := []engine.Pair{}
	for _, p := range a.pairs {
		if a.private.mine(p) {
			out = append(out, p)
		}
	}
	return out
}

func privateDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, engine.PrivateID)
}

// lookPrivate asks the server about the account's private folder and sets it up here if it is new.  The caller holds
// passing.
func (a *app) lookPrivate(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	list, _, err := a.cfg.Client().Folders(ctx)
	if err != nil {
		return // the passes say what is wrong
	}
	f, ok := engine.Private(list)
	now := privacy{known: true, owner: f.Owner, used: f.Used, limit: f.Limit}
	set := func() {
		a.mu.Lock()
		a.private = now
		a.pairs = append([]engine.Pair(nil), a.cfg.Pairs...)
		a.mu.Unlock()
	}
	if !ok {
		set()
		return
	}
	if a.cfg.Adopt(f.Owner) {
		a.cfg.Save()
	}
	set()
	if a.cfg.Declined(f.Owner) {
		return
	}
	for _, p := range a.cfg.Pairs {
		if p.Folder == engine.PrivateID && p.Owner == f.Owner {
			return
		}
	}
	dir := privateDir()
	if dir == "" {
		return
	}
	// a folder that holds something is not taken over: it may be anything, or another person's
	if a.unfit(dir) != "" || hasFiles(dir) || engine.Setup(dir) != nil {
		now.blocked = dir
		set()
		a.once("private "+f.Owner, "Private folder not synced", dir+" is in use. Choose another folder.")
		return
	}
	pair := engine.Pair{Folder: engine.PrivateID, Local: dir, Owner: f.Owner}
	if err := a.cfg.Update(func() { a.cfg.Pairs = append(slices.Clone(a.cfg.Pairs), pair) }); err != nil {
		a.once("private save", "Private folder", "The settings cannot be saved: "+err.Error())
	}
	set()
	a.note("Added your private folder, " + dir)
}

// declinePrivate stops offering the private folder that had nowhere to go.
func (a *app) declinePrivate() error {
	a.mu.Lock()
	owner := a.private.owner
	a.private.blocked = ""
	a.mu.Unlock()
	if owner == "" {
		return nil
	}
	return a.cfg.Decline(owner, true)
}

// spaceUsed is "9.6 of 10 GB".
func spaceUsed(used, limit int64) string {
	gb := func(n int64) string {
		s := strconv.FormatFloat(float64(n)/(1<<30), 'f', 1, 64)
		if len(s) > 2 && s[len(s)-2:] == ".0" {
			s = s[:len(s)-2]
		}
		return s
	}
	if used > 0 && used < 1<<30/10 {
		return "under 0.1 of " + gb(limit) + " GB"
	}
	return gb(used) + " of " + gb(limit) + " GB"
}

func fullLine(n int) string {
	if n == 1 {
		return "Full: 1 file not uploaded"
	}
	return "Full: " + itoa(n) + " files not uploaded"
}
