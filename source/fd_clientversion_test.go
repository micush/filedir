package main

import (
	"context"
	"os"
	"strings"
	"testing"

	"filedir/client/engine"
)

// The client's release number is source/VERSION's, and it learns the server's.
func TestSyncClientVersion(t *testing.T) {
	b, err := os.ReadFile("VERSION")
	if err != nil {
		t.Fatal(err)
	}
	if want := strings.TrimSpace(string(b)); engine.Version != want {
		t.Fatalf("client/engine/version.go says %s, VERSION says %s: change both", engine.Version, want)
	}
	e := newSiteEnv(t, true)
	c := newComputer(t, e.site.URL, "pat", "one", "", engine.TLSOptions{})
	cfg, err := engine.LoadConfig(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg.Server, cfg.Token = e.site.URL, c.s.Client.Token()
	if v := cfg.ServerVersion(); v != "" {
		t.Fatalf("before asking: %q", v)
	}
	if _, _, err := cfg.Client().Folders(context.Background()); err != nil {
		t.Fatal(err)
	}
	if v := cfg.ServerVersion(); v == "" || v == engine.OlderServer {
		t.Fatalf("the server's release: %q", v)
	}
	cfg.Server = "https://elsewhere.invalid"
	if v := cfg.ServerVersion(); v != "" {
		t.Fatalf("another server's release: %q", v)
	}
}
