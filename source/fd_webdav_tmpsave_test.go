package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A program saves by writing a temporary file and renaming it over the document.  The folder of the test ignores *.tmp.
func TestWebDAVSaveThroughIgnoredFile(t *testing.T) {
	e := newSiteEnv(t, true)
	url := "http://" + strings.TrimPrefix(e.site.URL, "http://") + "/dav/docs/"
	tmp := "/dav/docs/.wordcraft-save-1-0.tmp"
	want := func(what string, got, code int) {
		t.Helper()
		if got != code {
			t.Fatalf("%s: %d, want %d", what, got, code)
		}
	}
	code, _, _ := dav(t, e, "pat", "PUT", tmp, "new text")
	want("put temp", code, 201)
	code, _, _ = dav(t, e, "pat", "PROPFIND", tmp, "", "Depth", "0")
	want("stat temp", code, 207)
	code, b, _ := dav(t, e, "pat", "GET", tmp, "")
	if code != 200 || b != "new text" {
		t.Fatalf("get temp: %d %q", code, b)
	}
	if _, b, _ := dav(t, e, "pat", "PROPFIND", "/dav/docs/", "", "Depth", "1"); strings.Contains(b, ".tmp") {
		t.Fatalf("an ignored file is listed: %s", b)
	}
	code, _, _ = dav(t, e, "pat", "MOVE", tmp, "", "Destination", url+"a.txt")
	want("rename over the document", code, 204)
	if b, _ := os.ReadFile(filepath.Join(e.root, "a.txt")); string(b) != "new text" {
		t.Fatalf("document: %q", b)
	}
	if old, _ := filepath.Glob(filepath.Join(e.root, ".filedir", "trash", "*", "a.txt")); len(old) != 1 {
		t.Fatalf("the old document in the trash: %v", old)
	}
	code, _, _ = dav(t, e, "pat", "PUT", tmp, "x")
	want("put temp again", code, 201)
	code, _, _ = dav(t, e, "pat", "MOVE", tmp, "", "Destination", url+"a.txt", "Overwrite", "F")
	want("overwrite F", code, 412)
	code, _, _ = dav(t, e, "pat", "MOVE", tmp, "", "Destination", url+"sub")
	want("onto a folder", code, 405)
	code, _, _ = dav(t, e, "pat", "DELETE", tmp, "")
	want("delete temp", code, 204)

	// a synced file or folder cannot be given an ignored name, and no folder is made with one
	code, _, _ = dav(t, e, "pat", "MOVE", "/dav/docs/a.txt", "", "Destination", url+"a.tmp")
	want("synced file to an ignored name", code, 403)
	code, _, _ = dav(t, e, "pat", "MOVE", "/dav/docs/sub", "", "Destination", url+"sub.tmp")
	want("folder to an ignored name", code, 403)
	code, _, _ = dav(t, e, "pat", "MKCOL", "/dav/docs/.git", "")
	want("ignored folder", code, 403)
	// the folder's own data stays out of reach
	code, _, _ = dav(t, e, "pat", "PUT", "/dav/docs/.filedir/x.tmp", "x")
	if code < 400 {
		t.Fatalf("wrote into .filedir: %d", code)
	}
	// a person who may only look still cannot write
	code, _, _ = dav(t, e, "rita", "PUT", tmp, "x")
	want("read-only", code, 403)
}
