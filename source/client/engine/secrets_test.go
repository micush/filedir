package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type ring struct {
	v      string
	closed bool
}

func (r *ring) Get() (string, bool) { return r.v, !r.closed && r.v != "" }
func (r *ring) Set(t string) bool {
	if r.closed {
		return false
	}
	r.v = t
	return true
}
func (r *ring) Delete() { r.v = "" }

func TestTokenInKeyring(t *testing.T) {
	dir := t.TempDir()
	file := func() string {
		b, err := os.ReadFile(filepath.Join(dir, "config.json"))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	k := &ring{}
	c, _ := LoadConfig(dir)
	c.UseSecrets(k)
	if err := c.Update(func() { c.Token = "s3cret" }); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(file(), "s3cret") || k.v != "s3cret" || c.Token != "s3cret" {
		t.Fatal(file(), k.v)
	}
	// the keyring is not open yet at login: nothing may be lost
	k.closed = true
	c, _ = LoadConfig(dir)
	c.UseSecrets(k)
	if c.SignIn() != "" {
		t.Fatal("a token from a closed keyring")
	}
	if err := c.Save(); err != nil || k.v != "s3cret" || !c.InKeyring {
		t.Fatal(err, k.v, c.InKeyring)
	}
	k.closed = false
	if c.SignIn() != "s3cret" {
		t.Fatal("not found once open")
	}
	if err := c.Forget(); err != nil || k.v != "" || c.InKeyring {
		t.Fatal(err, k.v)
	}
	// no keyring: the file has it
	k.closed = true
	if err := c.Update(func() { c.Token = "other" }); err != nil || !strings.Contains(file(), "other") {
		t.Fatal(err, file())
	}
}
