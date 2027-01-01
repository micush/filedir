package engine

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSpread(t *testing.T) {
	lo, hi := time.Hour, time.Duration(0)
	for i := 0; i < 2000; i++ {
		d := Spread(30 * time.Second)
		lo, hi = min(lo, d), max(hi, d)
	}
	if lo < 24*time.Second || hi > 36*time.Second || lo > 25*time.Second || hi < 35*time.Second || hi >= idle {
		t.Fatalf("%v to %v", lo, hi)
	}
}

// One connection serves pass after pass; one that has gone dead without a word is given up for a new one.
func TestConnectionKept(t *testing.T) {
	var opened atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		io.WriteString(rw, `{"ok":true,"data":{"folders":[]}}`)
	}))
	srv.EnableHTTP2 = true
	srv.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			opened.Add(1)
		}
	}
	srv.StartTLS()
	defer srv.Close()

	// between them: what can stop passing on what it holds, as a router that forgot a connection does
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	var mu sync.Mutex
	var dead []*atomic.Bool
	go func() {
		for {
			a, err := l.Accept()
			if err != nil {
				return
			}
			b, err := net.Dial("tcp", strings.TrimPrefix(srv.URL, "https://"))
			if err != nil {
				a.Close()
				continue
			}
			gone := new(atomic.Bool)
			mu.Lock()
			dead = append(dead, gone)
			mu.Unlock()
			pipe := func(to, from net.Conn) {
				buf := make([]byte, 4096)
				for {
					n, err := from.Read(buf)
					if !gone.Load() && n > 0 {
						to.Write(buf[:n])
					}
					if err != nil {
						to.Close()
						return
					}
				}
			}
			go pipe(a, b)
			go pipe(b, a)
		}
	}()

	dir := t.TempDir()
	cfg, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Server, cfg.Token, cfg.TLS = "https://"+l.Addr().String(), "x", TLSOptions{Insecure: true}
	ask := func() {
		t.Helper()
		c := cfg.Client()
		c.answer = time.Second
		c.sleep = func(context.Context, time.Duration) error { return nil }
		if _, _, err := c.Folders(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 5; i++ {
		ask()
	}
	if n := opened.Load(); n != 1 {
		t.Fatalf("%d connections for five passes", n)
	}
	mu.Lock()
	dead[0].Store(true)
	mu.Unlock()
	start := time.Now()
	ask()
	if n := opened.Load(); n != 2 || time.Since(start) > 10*time.Second {
		t.Fatalf("after it died: %d connections, %v", n, time.Since(start))
	}
	// as after a sleep: nothing was said for longer than a connection is kept
	cfg.kept.mu.Lock()
	cfg.kept.used = time.Now().Add(-time.Hour).Round(0)
	cfg.kept.mu.Unlock()
	ask()
	if n := opened.Load(); n != 3 {
		t.Fatalf("after a sleep: %d connections", n)
	}
}
