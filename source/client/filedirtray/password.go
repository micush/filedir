//go:build linux || windows || darwin

package main

import (
	"context"
	"errors"
	"os"
	"sync"
	"time"

	"filedir/client/engine"
)

// A server with no directory service account can only check an account when it is given the password, so it ends
// such a sign-in after some hours.  The password is then kept in the desktop's keyring and the app signs in again by
// itself.  It is never written to a file: without a keyring it lasts as long as the app runs.

const (
	refusals = 3         // this many in a row, and the password is dropped
	between  = time.Hour // so far apart that they cannot lock the account out
)

type password struct {
	store engine.SecretStore

	mu      sync.Mutex
	memory  string
	refused int
	last    time.Time
}

func (p *password) keep(s string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.memory, p.refused = s, 0
	if p.store != nil {
		p.store.Set(s)
	}
}

func (p *password) drop() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.memory, p.refused = "", 0
	if p.store != nil {
		p.store.Delete()
	}
}

func (p *password) get() string {
	if p.memory == "" && p.store != nil {
		if s, ok := p.store.Get(); ok {
			p.memory = s
		}
	}
	return p.memory
}

// pending: there is a password to try again with.
func (p *password) pending() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.memory != ""
}

// signInAgain uses the kept password; false: there is none, it is not time, or it did not work.
func (a *app) signInAgain() bool {
	p := &a.pw
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.refused > 0 && time.Since(p.last) < between {
		return false
	}
	secret := p.get()
	if secret == "" || a.cfg.Server == "" {
		return false
	}
	client := engine.NewClient(a.cfg.Server, "", a.cfg.TLS, nil)
	host, _ := os.Hostname()
	ctx, cancel := context.WithTimeout(a.ctx, time.Minute)
	defer cancel()
	_, err := client.SignIn(ctx, a.cfg.User, secret, host)
	switch {
	case errors.Is(err, engine.ErrRefused):
		p.refused, p.last = p.refused+1, time.Now()
		a.cfg.Forget()
		if p.refused >= refusals {
			p.memory = ""
			if p.store != nil {
				p.store.Delete()
			}
		}
		a.once("signin", "Sign in again", "filedir no longer accepts your password. Open FileDirector Sync.")
		return false
	case err != nil:
		return false // the network, or the server is busy: the next pass tries again
	}
	p.refused = 0
	a.cfg.Update(func() { a.cfg.Token = client.Token() })
	a.forget("signin")
	return true
}
