package engine

import "testing"

func TestServerURL(t *testing.T) {
	for in, want := range map[string]string{
		"files.lan":                      "https://files.lan",
		" https://files.lan:8443/ ":      "https://files.lan:8443",
		"https://files.lan/dav":          "https://files.lan",
		"files.lan/dav/":                 "https://files.lan",
		"https://files.lan/dav/docs/a b": "https://files.lan",
		"https://files.lan/#files":       "https://files.lan",
		"https://files.lan/?next=x":      "https://files.lan",
		"https://proxy.lan/filedir/":     "https://proxy.lan/filedir",
		"https://files.lan/david":        "https://files.lan/david",
		"http://files.lan":               "",
		"webdavs://files.lan/dav/":       "https://files.lan",
		"https://":                       "",
		"":                               "",
	} {
		got, err := ServerURL(in)
		if got != want || (err == nil) != (want != "") {
			t.Errorf("%q: %q, %v", in, got, err)
		}
	}
}
