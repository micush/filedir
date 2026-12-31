package engine

import (
	"errors"
	"net/url"
	"strings"
)

// ServerURL makes what a person typed into the address of the files site.  The addresses they have at hand are of
// other things on it, the WebDAV mount (/dav/) or a page open in a browser, so those parts are dropped: a sign-in
// sent to /dav is turned away like a wrong password.
func ServerURL(s string) (string, error) {
	s = strings.TrimSpace(s)
	if rest, ok := strings.CutPrefix(s, "webdavs://"); ok {
		s = "https://" + rest
	}
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return "", errors.New("the server address starts with https://")
	}
	path := strings.TrimRight(u.EscapedPath(), "/")
	if path == "/dav" || strings.HasPrefix(path, "/dav/") {
		path = ""
	}
	return "https://" + u.Host + path, nil
}
