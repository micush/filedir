package main

import (
	"context"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"filedir/client/engine"
)

// putLine counts the requests that reach the server, can be a server without the one-request upload, and can break
// off what is sent partway.
type putLine struct {
	proxy *httputil.ReverseProxy
	mu    sync.Mutex
	seen  map[string]int
	old   bool
	noZip bool
	cut   map[string]int64 // path: the next request there loses everything after this many bytes
}

type breaking struct {
	r    io.Reader
	left int64
}

func (b *breaking) Read(p []byte) (int, error) {
	if b.left <= 0 {
		return 0, io.ErrUnexpectedEOF
	}
	if int64(len(p)) > b.left {
		p = p[:b.left]
	}
	n, err := b.r.Read(p)
	b.left -= int64(n)
	return n, err
}

func (l *putLine) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	l.mu.Lock()
	l.seen[r.URL.Path]++
	old := l.old
	noZip := l.noZip
	n, cut := l.cut[r.URL.Path]
	delete(l.cut, r.URL.Path)
	l.mu.Unlock()
	if old && r.URL.Path == "/api/sync/upload/put" || noZip && strings.Contains(r.URL.Path, "/upload/z") {
		http.NotFound(rw, r)
		return
	}
	if cut {
		r.Body = io.NopCloser(&breaking{r.Body, n})
		l.proxy.ServeHTTP(httptest.NewRecorder(), r)
		panic(http.ErrAbortHandler)
	}
	l.proxy.ServeHTTP(rw, r)
}

func (l *putLine) count(path string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.seen[path]
}

func (l *putLine) reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.seen = map[string]int{}
}

func TestSyncClientRoundTrips(t *testing.T) {
	e := newSiteEnv(t, true)
	u, _ := url.Parse(e.site.URL)
	line := &putLine{seen: map[string]int{}, cut: map[string]int64{},
		proxy: &httputil.ReverseProxy{Rewrite: func(p *httputil.ProxyRequest) { p.SetURL(u); p.Out.Host = p.In.Host }}}
	front := httptest.NewTLSServer(line)
	defer front.Close()
	a := newComputer(t, front.URL, "pat", "one", "", engine.TLSOptions{Insecure: true})
	a.s.Parallel = 8
	a.sync()

	random := func(n int, seed byte) string {
		b := make([]byte, n)
		rand.NewChaCha8([32]byte{seed}).Read(b)
		return string(b)
	}
	same := func(name, want string) {
		t.Helper()
		if got := onServer(e, name); got != want {
			t.Fatalf("%s: %d bytes on the server, want %d", name, len(got), len(want))
		}
	}

	// a small file is one request, an empty one too; a large one goes in pieces
	line.reset()
	small, large := random(700_000, 1), random(20<<20, 2)
	a.write("small", small)
	a.write("none", "")
	a.write("large", large)
	a.sync()
	same("small", small)
	same("none", "")
	same("large", large)
	if p, b, c := line.count("/api/sync/upload/put"), line.count("/api/sync/upload/begin"), line.count("/api/sync/upload/chunk"); p != 2 || b != 1 || c != 3 {
		t.Fatalf("put %d, begin %d, chunks %d", p, b, c)
	}

	// over a file that is there
	small = random(500_000, 3)
	a.write("small", small)
	a.sync()
	same("small", small)

	// broken off partway: the rest is sent from where it stopped
	line.reset()
	broken := random(900_000, 4)
	a.write("broken", broken)
	line.cut["/api/sync/upload/put"] = 600_000
	a.sync()
	same("broken", broken)
	if p, b := line.count("/api/sync/upload/put"), line.count("/api/sync/upload/begin"); p != 1 || b != 1 {
		t.Fatalf("after a break: put %d, begin %d", p, b)
	}
	half := random(12<<20, 5)
	a.write("half", half)
	line.cut["/api/sync/upload/chunk"] = 5 << 20
	a.sync()
	same("half", half)

	// many folders at once, made and then removed, parents before children and the other way round
	for i := range 6 {
		for j := range 4 {
			a.write(fmt.Sprintf("tree/%d/%d/deeper/f", i, j), strings.Repeat("z", i+j+1))
		}
	}
	a.sync()
	same("tree/5/3/deeper/f", strings.Repeat("z", 9))
	if err := os.RemoveAll(filepath.Join(a.s.Pair.Local, "tree")); err != nil {
		t.Fatal(err)
	}
	if r := a.sync(); len(r.Skipped) != 0 {
		t.Fatalf("skipped: %v", r.Skipped)
	}
	if _, err := os.Stat(filepath.Join(e.root, "tree")); !os.IsNotExist(err) {
		t.Fatal("the folders stayed on the server")
	}

	// a server that cannot take a file in one request gets it in pieces
	line.old = true
	line.reset()
	b := engine.NewClient(front.URL, "", engine.TLSOptions{Insecure: true}, nil)
	if _, err := b.SignIn(context.Background(), "pat", "pw", "two"); err != nil {
		t.Fatal(err)
	}
	a.s.Client = b
	for i := range 5 {
		a.write(fmt.Sprintf("older/%d", i), "text")
	}
	a.s.Parallel = 1
	a.sync()
	same("older/4", "text")
	if p, g := line.count("/api/sync/upload/put"), line.count("/api/sync/upload/begin"); p != 1 || g != 5 {
		t.Fatalf("older server: put %d, begin %d", p, g)
	}
}
