package main

import (
	"bytes"
	"compress/gzip"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"filedir/client/engine"
)

// counted passes on an answer and counts what of it crosses the network.
type counted struct {
	http.ResponseWriter
	n *atomic.Int64
}

func (c counted) Write(p []byte) (int, error) {
	c.n.Add(int64(len(p)))
	return c.ResponseWriter.Write(p)
}

func (c counted) Flush() { c.ResponseWriter.(http.Flusher).Flush() }

// text is n bytes that compress well and differ with seed.
func text(n int, seed byte) string {
	r := rand.NewChaCha8([32]byte{seed})
	var b strings.Builder
	for b.Len() < n {
		b.WriteString("line ")
		b.WriteByte('a' + byte(r.Uint64()%26))
		b.WriteString(" of a log that says much the same over and over\n")
	}
	return b.String()[:n]
}

func noise(n int, seed byte) string {
	b := make([]byte, n)
	rand.NewChaCha8([32]byte{seed}).Read(b)
	return string(b)
}

func TestSyncClientCompression(t *testing.T) {
	e := newSiteEnv(t, true)
	u, _ := url.Parse(e.site.URL)
	line := &putLine{seen: map[string]int{}, cut: map[string]int64{},
		proxy: &httputil.ReverseProxy{Rewrite: func(p *httputil.ProxyRequest) { p.SetURL(u); p.Out.Host = p.In.Host }}}
	var down atomic.Int64
	var cutDown atomic.Int64
	front := httptest.NewTLSServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/sync/file" {
			line.ServeHTTP(rw, r)
			return
		}
		if n := cutDown.Swap(0); n > 0 {
			line.ServeHTTP(&cutWriter{rw, int(n)}, r)
			return
		}
		line.ServeHTTP(counted{rw, &down}, r)
	}))
	defer front.Close()
	// a computer for each step: what one learns of the line's speed must not decide the next
	join := func(name string) *computer {
		c := newComputer(t, front.URL, "pat", name, "", engine.TLSOptions{Insecure: true})
		c.sync()
		down.Store(0)
		line.reset()
		return c
	}
	same := func(c *computer, name, want string) {
		t.Helper()
		if got := c.read(name); got != want {
			t.Fatalf("%s: %d bytes, want %d", name, len(got), len(want))
		}
	}
	count := func(routes ...string) (n []int) {
		for _, r := range routes {
			n = append(n, line.count("/api/sync/upload/"+r))
		}
		return n
	}

	// what compresses goes compressed, what does not goes as it is
	a := join("one")
	small, packed := text(600_000, 1), noise(600_000, 2)
	a.write("z/small.log", small)
	a.write("z/photo.jpg", packed)
	a.sync()
	if got := count("zput", "put"); got[0] != 1 || got[1] != 1 {
		t.Fatalf("zput, put: %v", got)
	}
	if onServer(e, "z/small.log") != small || onServer(e, "z/photo.jpg") != packed {
		t.Fatal("not what was sent")
	}
	b := join("two")
	same(b, "z/small.log", small)
	same(b, "z/photo.jpg", packed)

	// a large file in pieces, and down again; each broken off partway
	a = join("three")
	large := text(12<<20, 3)
	a.write("large.log", large)
	line.cut["/api/sync/upload/zchunk"] = 300_000
	a.sync()
	if onServer(e, "large.log") != large {
		t.Fatal("the large file did not arrive")
	}
	if got := count("zchunk"); got[0] < 1 {
		t.Fatalf("zchunk: %v", got)
	}
	os.Remove(filepath.Join(b.s.Pair.Local, "large.log"))
	b = newComputer(t, front.URL, "pat", "four", "", engine.TLSOptions{Insecure: true})
	down.Store(0)
	line.reset()
	cutDown.Store(400_000)
	b.sync()
	same(b, "large.log", large)
	if n := line.count("/api/sync/file"); n < 2 {
		t.Fatalf("the download was not broken off: %d", n)
	}
	if n := down.Load(); n > 6<<20 {
		t.Fatalf("%d bytes crossed for a 12 MiB log and two small files", n)
	}

	// switched off
	a = join("five")
	client := engine.NewClient(front.URL, "", engine.TLSOptions{Insecure: true}, nil)
	client.SetCompress(false)
	if _, err := client.SignIn(t.Context(), "pat", "pw", "six"); err != nil {
		t.Fatal(err)
	}
	a.s.Client = client
	off := text(500_000, 4)
	a.write("off.log", off)
	down.Store(0)
	line.reset()
	a.sync()
	if got := count("zput", "put"); got[0] != 0 || got[1] != 1 {
		t.Fatalf("off, zput and put: %v", got)
	}
	os.Remove(filepath.Join(a.s.Pair.Local, "off.log"))
	os.Remove(a.s.StateFile)
	down.Store(0)
	a.sync()
	same(a, "off.log", off)
	if n := down.Load(); n < 500_000 {
		t.Fatalf("off, but only %d bytes crossed", n)
	}

	// a node that has not been updated answers "not found", and gets the file as it is
	a = join("seven")
	line.noZip = true
	old := text(700_000, 5)
	a.write("old.log", old)
	a.sync()
	if got := count("zput", "put"); got[0] != 1 || got[1] != 1 {
		t.Fatalf("not updated, zput and put: %v", got)
	}
	if onServer(e, "old.log") != old {
		t.Fatal("not what was sent")
	}

	// a compressed request that is no such thing
	line.noZip = false
	c := signIn(t, e, "pat")
	var z bytes.Buffer
	w := gzip.NewWriter(&z)
	w.Write([]byte("good"))
	w.Close()
	q := "/api/sync/upload/zput?folder=docs&path=gz.txt&base=&size=4&rev=" + revOf(t, "good")
	if r := c.do("POST", q, []byte("good")); r.code != 400 {
		t.Fatalf("not gzip: %d", r.code)
	}
	if r := c.do("POST", q, z.Bytes()); r.code != 200 || onServer(e, "gz.txt") != "good" {
		t.Fatalf("zput: %d %s", r.code, r.raw)
	}
}

// A limit is on what crosses the network: what compresses gets through it sooner.
func TestSyncClientLimitCompressed(t *testing.T) {
	e := newSiteEnv(t, true)
	c := newComputer(t, e.site.URL, "pat", "one", "", engine.TLSOptions{})
	cfg, err := engine.LoadConfig(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg.Server, cfg.Token = e.site.URL, c.s.Client.Token()
	if err := cfg.SetLimits(2, 2); err != nil {
		t.Fatal(err)
	}
	c.s.Client = cfg.Client()
	c.sync()
	c.write("paced.log", text(2_000_000, 7)) // eight seconds as it is
	start := time.Now()
	c.sync()
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("2 MB of log at 2 Mbps took %v", d)
	}
}
