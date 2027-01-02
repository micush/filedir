package main

// Changing a folder's definition.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"filedir/client/engine"
)

// moving says whether the change of old takes its files along: the same folder of the server, another directory here that
// has nothing in it.
func moving(old engine.Pair, id, sub, dir string) bool {
	return id == old.Folder && sub == old.Sub && dir != old.Local && !hasFiles(dir) && engine.Synced(old.Local)
}

// changeFolder gives a folder a new definition.  Nothing is deleted on either side.  With the same folder of the server, a
// new directory here that is empty gets the files moved to it; anything else starts the comparison anew, which sends and
// fetches what differs.
func (a *app) changeFolder(old engine.Pair, id, sub, dir, exclude string) error {
	dir = filepath.Clean(dir)
	if why := a.unfitBut(dir, &old); why != "" {
		return errors.New(why)
	}
	if err := engine.CheckPatterns(exclude); err != nil {
		return err
	}
	pair := engine.Pair{Folder: id, Sub: sub, Local: dir, Exclude: strings.Join(engine.Patterns(exclude), ", ")}
	if id == engine.PrivateID {
		ctx, cancel := context.WithTimeout(a.ctx, 30*time.Second)
		defer cancel()
		list, _, err := a.cfg.Client().Folders(ctx)
		if err != nil {
			return err
		}
		if f, ok := engine.Private(list); ok {
			pair.Owner = f.Owner
		}
		for _, p := range a.active() {
			if p != old && p.Folder == id && p.Owner == pair.Owner && p.Sub == sub {
				return errors.New("Your private folder is already synced to " + p.Local + ".")
			}
		}
	}
	if pair == old {
		return nil
	}
	same := id == old.Folder && sub == old.Sub && pair.Owner == old.Owner

	resume := a.stopPass()
	defer a.refresh()
	defer resume()
	note := "Changed " + dir
	switch {
	case same && dir == old.Local: // only what is left out
	case same && moving(old, id, sub, dir):
		if within(real(dir), real(old.Local)) || within(real(old.Local), real(dir)) {
			return errors.New("A folder cannot be moved into itself.")
		}
		kept, err := engine.MoveDir(old.Local, dir)
		if err != nil {
			return fmt.Errorf("not moved: %w", err)
		}
		if err := engine.MoveState(a.cfg.StateFile(old), a.cfg.StateFile(pair)); err != nil {
			engine.ForgetState(a.cfg.StateFile(pair)) // compared anew
		}
		note = "Moved " + old.Local + " to " + dir
		if kept { // another disk
			note = "Copied " + old.Local + " to " + dir + "; the old one is kept"
		}
	default:
		if err := engine.Setup(dir); err != nil {
			return err
		}
		engine.ForgetState(a.cfg.StateFile(old))
		engine.ForgetState(a.cfg.StateFile(pair))
	}

	// a private folder that is no longer synced is not added back by itself
	a.mu.Lock()
	owner := a.private.owner
	a.mu.Unlock()
	if old.Folder == engine.PrivateID && id != engine.PrivateID && owner != "" && old.Owner == owner {
		if err := a.cfg.Decline(owner, true); err != nil {
			return fmt.Errorf("the settings cannot be saved: %w", err)
		}
	}
	if pair.Owner != "" {
		if err := a.cfg.Decline(pair.Owner, false); err != nil {
			return fmt.Errorf("the settings cannot be saved: %w", err)
		}
	}
	err := a.cfg.Update(func() {
		list := append([]engine.Pair(nil), a.cfg.Pairs...)
		for i := range list {
			if list[i] == old {
				list[i] = pair
			}
		}
		a.cfg.Pairs = list
	})
	a.mu.Lock()
	a.pairs = append([]engine.Pair(nil), a.cfg.Pairs...)
	a.trouble = ""
	if pair.Folder == engine.PrivateID {
		a.private.blocked = ""
	}
	a.mu.Unlock()
	if err != nil {
		return fmt.Errorf("the settings cannot be saved: %w", err)
	}
	a.note(note)
	a.poke()
	return nil
}

// editNote is what the form says a change will do, and whether it sends files the person should know of.
func editNote(old engine.Pair, id, sub, dir string) (note string, sends bool) {
	target := id != old.Folder || sub != old.Sub
	switch {
	case !target && dir == old.Local:
		return "", false
	case !target && moving(old, id, sub, dir):
		return "The files move there. " + old.Local + " goes away.", false
	case hasFiles(dir):
		to := id
		if sub != "" {
			to += " › " + sub
		}
		return "The files in it are sent to " + to + ". Nothing is deleted.", true
	case dir != old.Local:
		if _, err := os.Stat(old.Local); err == nil {
			return old.Local + " stays as it is.", false
		}
	}
	return "", false
}
