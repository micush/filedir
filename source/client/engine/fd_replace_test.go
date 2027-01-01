package engine

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// The record is written anew while the old one is being read.  Windows does not replace a file that is open, so it must
// have been closed by then.  Elsewhere the replacing would work all the same, so the open files are looked at.
func TestRecordClosedBeforeReplaced(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		t.Skip("no list of open files; Windows checks this itself")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(dir, "state.json")
	replaced := 0
	defer func() { replace = os.Rename }()
	replace = func(from, to string) error {
		replaced++
		open, _ := filepath.Glob("/proc/self/fd/*")
		for _, fd := range open {
			if p, err := os.Readlink(fd); err == nil && p == to {
				t.Errorf("replacement %d: %s is still open", replaced, filepath.Base(to))
			}
		}
		return os.Rename(from, to)
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, `{"data":{"entries":[{"path":"new","dir":true,"rev":"dir"}],"cursor":"2"}}`)
	}))
	defer ts.Close()

	if err := writeStore(state, "id", "1", &listed{[]rec{{name: "a", known: true, there: revDir}}}, nil); err != nil {
		t.Fatal(err)
	}
	// what a pass that stopped had agreed
	if err := appendJournal(state, "id", []rec{{name: "b", known: true, there: revDir}}); err != nil {
		t.Fatal(err)
	}
	s := &Syncer{Client: NewClient(ts.URL, "token", TLSOptions{}, nil), Pair: Pair{Folder: "docs"}, StateFile: state, id: "id"}
	if err := s.fetchRemote(context.Background()); err != nil {
		t.Fatal(err)
	}
	st, err := openStore(state, "id")
	if err != nil || st == nil {
		t.Fatalf("%v %+v", err, st)
	}
	defer st.close()
	if replaced != 3 || st.all != 3 {
		t.Fatalf("%d replacements, %d records", replaced, st.all)
	}
}
