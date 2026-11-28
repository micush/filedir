package main

import (
	"path/filepath"
	"testing"

	"filedir/internal/core"
)

func TestDefaultLocations(t *testing.T) {
	if core.ConfPath != "/var/lib/filedir/filedir.conf" || filepath.Dir(core.ConfPath) != defaultStateDir {
		t.Fatalf("the config lives in the state directory: %s vs %s", core.ConfPath, defaultStateDir)
	}
	if core.StatusSocket != "/run/filedir/filedir.sock" {
		t.Fatalf("socket: %s", core.StatusSocket)
	}
}
