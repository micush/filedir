package filesync

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func limited(t *testing.T, limit *int64) *Folder {
	dir := t.TempDir()
	f, err := Open(Config{ID: "q", Root: filepath.Join(dir, "root"), DBDir: filepath.Join(dir, "db"), Node: "n", Create: true,
		Quota: func() int64 { return *limit }, Reserved: []string{"private"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

func TestQuota(t *testing.T) {
	limit := int64(10)
	f := limited(t, &limit)
	write := func(name, s string) error { _, err := f.WriteFile(name, strings.NewReader(s)); return err }
	if err := write("a", "123456"); err != nil {
		t.Fatal(err)
	}
	if err := write("b", "12345"); !errors.Is(err, ErrQuota) {
		t.Fatalf("past the limit: %v", err)
	}
	if err := write("b", "1234"); err != nil { // exactly full
		t.Fatal(err)
	}
	if err := write("a", "654321"); err != nil { // replacing what is there counts once
		t.Fatal(err)
	}
	if got := f.Used(); got != 10 {
		t.Fatalf("used %d", got)
	}
	if _, err := f.Scan(); err != nil || f.Used() != 10 {
		t.Fatal("used after a scan", f.Used(), err)
	}
	if err := f.CheckRoomFor("c", 1); !errors.Is(err, ErrQuota) {
		t.Fatalf("no room: %v", err)
	}
	limit = 3 // lowered below what is there: nothing is deleted
	if _, _, err := f.OpenRead("a"); err != nil {
		t.Fatal(err)
	}
	if err := write("c", "1"); !errors.Is(err, ErrQuota) {
		t.Fatalf("over a lowered limit: %v", err)
	}
	limit = 10
	if err := f.Delete("a"); err != nil {
		t.Fatal(err)
	}
	if err := write("c", "123456"); err != nil {
		t.Fatalf("room after a delete: %v", err)
	}
	id := "0123456789abcdef"
	if _, err := f.ResumeAppend(id, 0, strings.NewReader("12")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ResumeFinish("d", id, 2); !errors.Is(err, ErrQuota) {
		t.Fatalf("an upload in parts: %v", err)
	}
}

func TestReservedName(t *testing.T) {
	limit := int64(0)
	f := limited(t, &limit)
	if _, err := f.WriteFile("ok/private/x", strings.NewReader("x")); err != nil {
		t.Fatal("deeper down it is an ordinary name:", err)
	}
	for _, err := range []error{
		f.Mkdir("private"),
		f.Mkdir("Private/x"),
		func() error { _, err := f.WriteFile("PRIVATE", strings.NewReader("x")); return err }(),
		f.Rename("ok", "private"),
	} {
		if !errors.Is(err, ErrBadName) {
			t.Errorf("want a refusal, got %v", err)
		}
	}
	if es, _ := os.ReadDir(f.root); len(es) != 2 { // ok and the marker
		t.Error("something was made:", es)
	}
}
