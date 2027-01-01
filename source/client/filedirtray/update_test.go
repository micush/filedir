//go:build linux

package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// The new program says which release it is before it takes the old one's place.
func TestUpdateCheckAndSwap(t *testing.T) {
	dir := t.TempDir()
	prog := filepath.Join(dir, "new")
	os.WriteFile(prog, []byte("#!/bin/sh\necho 170\n"), 0o755)
	if err := check(prog, "170"); err != nil {
		t.Fatal(err)
	}
	if err := check(prog, "171"); !errors.Is(err, errWrongBuild) {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "broken"), []byte("not a program"), 0o755)
	if err := check(filepath.Join(dir, "broken"), "170"); err == nil || errors.Is(err, errWrongBuild) {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "app")
	os.WriteFile(dst, []byte("old"), 0o755)
	if err := swap(filepath.Join(dir, "nothing"), dst); err == nil {
		t.Fatal("swapped in nothing")
	}
	if b, _ := os.ReadFile(dst); string(b) != "old" {
		t.Fatalf("the old one did not come back: %q", b)
	}
	if err := copyFile(prog, dst+".new"); err != nil {
		t.Fatal(err)
	}
	if err := swap(dst+".new", dst); err != nil {
		t.Fatal(err)
	}
	if err := check(dst, "170"); err != nil {
		t.Fatal(err)
	}
}
