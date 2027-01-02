package main

import (
	"os"
	"regexp"
	"testing"
)

// Every address the Files page asks for is there on the files site too.  One that is not answers with plain text, which the page
// can only show as "request failed", as emptying the trash did.
func TestFilesSiteHasEveryFilesRoute(t *testing.T) {
	page, err := os.ReadFile("webui/app/files.js")
	if err != nil {
		t.Fatal(err)
	}
	mux, err := os.ReadFile("internal/web/webfiles.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range regexp.MustCompile(`/api/files/[a-z/_0-9]*`).FindAllString(string(page), -1) {
		if !regexp.MustCompile(`[" ]` + regexp.QuoteMeta(path) + `"`).Match(mux) {
			t.Errorf("%s is not served on the files site", path)
		}
	}
}
