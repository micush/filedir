//go:build linux

package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"filedir/client/engine"
)

type memStore struct{ v string }

func (m *memStore) Get() (string, bool) { return m.v, m.v != "" }
func (m *memStore) Set(s string) bool   { m.v = s; return true }
func (m *memStore) Delete()             { m.v = "" }

func TestSignInAgain(t *testing.T) {
	asked, refuse := 0, false
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		asked++
		b, _ := io.ReadAll(r.Body)
		if refuse || !strings.Contains(string(b), `"password":"right"`) {
			rw.WriteHeader(http.StatusUnauthorized)
			return
		}
		rw.Write([]byte(`{"data":{"token":"fresh","recheck_seconds":14400}}`))
	}))
	defer srv.Close()
	cfg, _ := engine.LoadConfig(t.TempDir())
	cfg.Server, cfg.User = srv.URL, "mcc"
	store := &memStore{}
	a := &app{ctx: context.Background(), cfg: cfg, told: map[string]bool{"signin": true}}
	a.pw.store = store

	if a.signInAgain() || asked != 0 {
		t.Fatal("signed in with no password")
	}
	a.pw.keep("right")
	if store.v != "right" || !a.signInAgain() || cfg.SignIn() != "fresh" {
		t.Fatal("did not sign in", store.v, cfg.SignIn())
	}
	// after a restart it comes from the keyring
	a.pw = password{store: store}
	if !a.signInAgain() {
		t.Fatal("not from the keyring")
	}
	// refused: once an hour, and dropped after the third, so that the account is not locked out
	refuse = true
	a.told["signin"] = true // no notification: there is no bus here
	before := asked
	for range 10 {
		a.signInAgain()
	}
	if asked != before+1 || store.v == "" || cfg.SignIn() != "" {
		t.Fatal("asked", asked-before, store.v)
	}
	for range 2 {
		a.pw.last = time.Now().Add(-2 * time.Hour)
		a.told["signin"] = true
		a.signInAgain()
	}
	a.pw.last = time.Now().Add(-2 * time.Hour)
	a.signInAgain()
	if asked != before+3 || store.v != "" {
		t.Fatal("asked", asked-before, store.v)
	}
}
