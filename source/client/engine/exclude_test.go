package engine

import (
	"strings"
	"testing"
)

func TestExcludePatterns(t *testing.T) {
	p := Patterns(` *.ISO, node_modules/ ,/work/old, ,`)
	if got := strings.Join(p, "|"); got != "*.ISO|node_modules/|work/old" {
		t.Fatal(got)
	}
	for name, want := range map[string]bool{"a.iso": true, "x/y/b.Iso": true, "a/node_modules/m/f": true, "work/old": true,
		"work/old/f": true, "x/work/old": false, "node_modules": false, "a.txt": false} {
		if matches(p, name, false) != want {
			t.Error(name, !want)
		}
	}
	if !matches(p, "node_modules", true) {
		t.Error("the folder itself")
	}
	if CheckPatterns("a[, b") == nil || CheckPatterns("a, b/") != nil {
		t.Error("check")
	}
}
