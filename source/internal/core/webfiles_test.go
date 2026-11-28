package core

import (
	"regexp"
	"testing"
)

// The Files page is served by two sites, the management GUI and the files site, each with its own route table.  Every file call of the
// files site must be in the management GUI's table too, or the same page gets a 404 there (the zip download once did).
func TestBothSitesServeTheSameFileCalls(t *testing.T) {
	routes := func(file string) map[string]bool {
		b := readSource(t, file)
		out := map[string]bool{}
		for _, m := range regexp.MustCompile(`"(GET|POST|PUT|DELETE) (/api/files/[a-z/]*)"`).FindAllStringSubmatch(string(b), -1) {
			out[m[1]+" "+m[2]] = true
		}
		return out
	}
	admin, files := routes("web.go"), routes("webfiles.go")
	if len(files) < 10 || len(admin) < 10 {
		t.Fatalf("found %d and %d routes: the pattern no longer matches how they are written", len(files), len(admin))
	}
	for r := range files {
		if !admin[r] {
			t.Errorf("%s is served by the files site but not by the management GUI", r)
		}
	}
}
