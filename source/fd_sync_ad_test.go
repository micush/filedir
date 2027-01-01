package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"filedir/client/engine"
	"filedir/internal/core"
)

// An Active Directory account signs a sync client in without a service account: the sign-in then lasts hours, not
// months, because only the password can check the account again.
func TestSyncDirectoryNoServiceAccount(t *testing.T) {
	ldap := newFakeLDAP(t, true)
	e := newSiteEnv(t, true)
	pol := *e.ws.Policy.Load()
	pol.LDAPConfig = ldap.config()
	pol.LDAPBindDN, pol.LDAPBindPassword = "", ""
	if err := pol.Validate(); err != nil {
		t.Fatal(err)
	}
	e.ws.Policy.Store(&pol)
	ctx := context.Background()

	sign := func(user, pw string) (*engine.Client, bool, error) {
		c := engine.NewClient(e.site.URL, "", engine.TLSOptions{}, nil)
		ro, err := c.SignIn(ctx, user, pw, "pc")
		return c, ro, err
	}
	c, ro, err := sign("alice", "alicepw")
	if err != nil || ro || c.Recheck() != 4*time.Hour {
		t.Fatal(ro, c.Recheck(), err)
	}
	var claims struct {
		N, R bool
		E, I int64
	}
	body, _, _ := strings.Cut(c.Token(), ".")
	raw, _ := base64.RawURLEncoding.DecodeString(body)
	json.Unmarshal(raw, &claims)
	if !claims.N || claims.E-claims.I != 4*3600 {
		t.Fatalf("claims %s", raw)
	}
	if list, ro, err := c.Folders(ctx); err != nil || ro || len(list) != 2 || list[1].ID != "private" {
		t.Fatal(list, ro, err)
	}
	b, ro, err := sign("bob", "bobpw")
	if err != nil || !ro {
		t.Fatal(ro, err)
	}
	if _, ro, err := b.Folders(ctx); err != nil || !ro {
		t.Fatal("bob may write", err)
	}
	if _, _, err := sign("alice", "wrong"); !errors.Is(err, engine.ErrRefused) {
		t.Fatal(err)
	}
	// a local account stays signed in as before
	if p, _, err := sign("pat", "pw"); err != nil || p.Recheck() != 0 {
		t.Fatal(err)
	}
	// no directory any more: the sign-in is over
	off := pol
	off.LDAPConfig = core.LDAPConfig{}
	e.ws.Policy.Store(&off)
	d, _, err := sign("alice", "alicepw")
	if err == nil {
		t.Fatal("signed in without a directory", d)
	}
	// (the level is remembered for a minute: a new sign-in's token is not in that memory)
	old := c.Token()
	e.ws.EndSessionsFor("alice")
	if _, _, err := engine.NewClient(e.site.URL, old, engine.TLSOptions{}, nil).Folders(ctx); !errors.Is(err, engine.ErrSignIn) {
		t.Fatal(err)
	}
}
