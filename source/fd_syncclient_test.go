package main

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"filedir/client/engine"
)

type computer struct {
	t *testing.T
	s *engine.Syncer
}

func newComputer(t *testing.T, server, user, name, sub string, opt engine.TLSOptions) *computer {
	t.Helper()
	c := engine.NewClient(server, "", opt, nil)
	if _, err := c.SignIn(context.Background(), user, "pw", name); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := engine.Setup(dir); err != nil {
		t.Fatal(err)
	}
	return &computer{t, &engine.Syncer{Client: c, Pair: engine.Pair{Folder: "docs", Sub: sub, Local: dir}, StateFile: filepath.Join(t.TempDir(), "state.json"), Name: name, Chunk: 2}}
}

func (c *computer) sync() engine.Result {
	c.t.Helper()
	r, err := c.s.Run(context.Background())
	if err != nil {
		c.t.Fatalf("%s: %v (%+v)", c.s.Name, err, r)
	}
	return r
}

func (c *computer) write(name, data string) {
	c.t.Helper()
	p := filepath.Join(c.s.Pair.Local, name)
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
		c.t.Fatal(err)
	}
}

func (c *computer) read(name string) string {
	b, err := os.ReadFile(filepath.Join(c.s.Pair.Local, name))
	if err != nil {
		return "(none)"
	}
	return string(b)
}

func onServer(e *siteEnv, name string) string {
	b, err := os.ReadFile(filepath.Join(e.root, name))
	if err != nil {
		return "(none)"
	}
	return string(b)
}

func TestSyncClient(t *testing.T) {
	e := newSiteEnv(t, true)
	a := newComputer(t, e.site.URL, "pat", "one", "", engine.TLSOptions{})
	b := newComputer(t, e.site.URL, "pat", "two", "", engine.TLSOptions{})
	is := func(what, got, want string) {
		t.Helper()
		if got != want {
			t.Fatalf("%s: %q, want %q", what, got, want)
		}
	}
	if r := a.sync(); r.Down != 2 || r.Up != 0 {
		t.Fatalf("first: %+v", r)
	}
	is("downloaded", a.read("sub/b.txt"), "beta")
	b.sync()
	if r := a.sync(); r.Down+r.Up+r.DeletedHere+r.DeletedThere+len(r.Skipped) != 0 {
		t.Fatalf("nothing changed: %+v", r)
	}
	// new, changed, deleted, and an empty file and folder, one way and on to the other computer
	a.write("new/deep/n.txt", "new")
	a.write("a.txt", "alpha two")
	a.write("empty", "")
	a.write("~$lock.docx", "x")
	a.write("x.tmp", "x")
	os.Remove(filepath.Join(a.s.Pair.Local, "sub", "b.txt"))
	var said []string
	a.s.Progress = func(p engine.Progress) {
		said = append(said, fmt.Sprintf("%d/%d %s %s", p.N, p.Total, p.Doing, p.Name))
	}
	a.sync()
	a.s.Progress = nil
	// files only, in the order they are taken up, the deletion last
	is("progress", strings.Join(said, "; "), "1/4 Uploading a.txt; 2/4 Uploading empty; 3/4 Uploading new/deep/n.txt; 4/4 Removing sub/b.txt")
	is("up", onServer(e, "new/deep/n.txt"), "new")
	is("changed", onServer(e, "a.txt"), "alpha two")
	is("empty", onServer(e, "empty"), "")
	is("deleted", onServer(e, "sub/b.txt"), "(none)")
	is("left out", onServer(e, "x.tmp"), "(none)")
	is("left out", onServer(e, "~$lock.docx"), "(none)")
	b.sync()
	is("other new", b.read("new/deep/n.txt"), "new")
	is("other changed", b.read("a.txt"), "alpha two")
	is("other deleted", b.read("sub/b.txt"), "(none)")
	if kept, _ := filepath.Glob(filepath.Join(b.s.Pair.Local, ".filedir-sync", "trash", "*", "a.txt")); len(kept) != 1 {
		t.Fatalf("the replaced file in the trash: %v", kept)
	}

	// both change the same file: both versions are kept
	a.write("a.txt", "from one")
	b.write("a.txt", "from two!")
	a.sync()
	r := b.sync()
	if len(r.Conflicts) != 1 {
		t.Fatalf("conflict: %+v", r)
	}
	is("server's here", b.read("a.txt"), "from one")
	is("ours kept", b.read(r.Conflicts[0]), "from two!")
	b.sync()
	a.sync()
	is("the copy travels", a.read(r.Conflicts[0]), "from two!")
	is("the first stands", onServer(e, "a.txt"), "from one")

	// an edit beats a deletion, whichever side syncs first
	os.Remove(filepath.Join(a.s.Pair.Local, "a.txt"))
	b.write("a.txt", "still wanted")
	b.sync()
	a.sync()
	is("edit wins", a.read("a.txt"), "still wanted")
	os.Remove(filepath.Join(b.s.Pair.Local, "a.txt"))
	b.sync()
	a.write("a.txt", "edited while deleted")
	a.sync()
	is("edit wins again", onServer(e, "a.txt"), "edited while deleted")

	// folders go, deepest first
	os.RemoveAll(filepath.Join(a.s.Pair.Local, "new"))
	a.sync()
	is("folder gone", onServer(e, "new/deep/n.txt"), "(none)")
	if _, err := os.Stat(filepath.Join(e.root, "new")); !os.IsNotExist(err) {
		t.Fatal("the folder stayed on the server")
	}
	b.sync()
	if _, err := os.Stat(filepath.Join(b.s.Pair.Local, "new")); !os.IsNotExist(err) {
		t.Fatal("the folder stayed on the other computer")
	}

	// one subfolder only
	sub := newComputer(t, e.site.URL, "pat", "three", "sub", engine.TLSOptions{})
	a.write("sub/c.txt", "in sub")
	a.sync()
	sub.sync()
	is("sub", sub.read("c.txt"), "in sub")
	is("nothing else", sub.read("a.txt"), "(none)")
	sub.write("d.txt", "from three")
	sub.sync()
	is("into sub", onServer(e, "sub/d.txt"), "from three")

	// read-only
	ro := newComputer(t, e.site.URL, "rita", "ro", "", engine.TLSOptions{})
	ro.sync()
	ro.write("mine.txt", "mine")
	if r := ro.sync(); len(r.Skipped) != 1 || onServer(e, "mine.txt") != "(none)" {
		t.Fatalf("read-only: %+v", r)
	}

	// most of the files gone at once: they are deleted like any others; a missing folder is never a deletion
	for i := range 20 {
		a.write("many/"+strings.Repeat("m", i+1), "x")
	}
	a.sync()
	os.RemoveAll(filepath.Join(a.s.Pair.Local, "many"))
	a.sync()
	is("deleted", onServer(e, "many/m"), "(none)")
	os.RemoveAll(filepath.Join(a.s.Pair.Local, ".filedir-sync"))
	if _, err := a.s.Run(context.Background()); !errors.Is(err, engine.ErrNoFolder) {
		t.Fatalf("no marker: %v", err)
	}
}

// cutter breaks connections: a request now and then is lost on the way in or its answer on the way out, and a big
// answer stops in the middle.
type cutter struct {
	proxy  *httputil.ReverseProxy
	on     atomic.Bool
	cuts   atomic.Int64
	budget int64
}

type cutWriter struct {
	http.ResponseWriter
	left int
}

func (w *cutWriter) Write(p []byte) (int, error) {
	if len(p) > w.left {
		w.ResponseWriter.Write(p[:w.left])
		w.ResponseWriter.(http.Flusher).Flush()
		panic(http.ErrAbortHandler)
	}
	w.left -= len(p)
	return w.ResponseWriter.Write(p)
}

func (c *cutter) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	if !c.on.Load() || r.URL.Path == "/api/sync/token" {
		c.proxy.ServeHTTP(rw, r)
		return
	}
	n := c.cuts.Add(1)
	switch {
	case r.URL.Path == "/api/sync/file":
		c.proxy.ServeHTTP(&cutWriter{rw, 700_000}, r)
	case n%5 == 2: // never arrives
		panic(http.ErrAbortHandler)
	case n%5 == 4: // done, and the answer is lost
		c.proxy.ServeHTTP(httptest.NewRecorder(), r)
		panic(http.ErrAbortHandler)
	default:
		c.proxy.ServeHTTP(rw, r)
	}
}

func TestSyncClientBadNetwork(t *testing.T) {
	e := newSiteEnv(t, true)
	u, _ := url.Parse(e.site.URL)
	cut := &cutter{proxy: &httputil.ReverseProxy{Rewrite: func(p *httputil.ProxyRequest) { p.SetURL(u); p.Out.Host = p.In.Host }}}
	front := httptest.NewTLSServer(cut)
	defer front.Close()

	// its certificate is nobody's: refused, then accepted by its fingerprint, or with checking off
	ctx := context.Background()
	if _, err := engine.NewClient(front.URL, "", engine.TLSOptions{}, nil).SignIn(ctx, "pat", "pw", "x"); err == nil {
		t.Fatal("an unknown certificate was accepted")
	}
	pin, trusted, err := engine.ServerCert(ctx, front.URL)
	if err != nil || trusted || len(pin) != 64 {
		t.Fatalf("certificate: %v %v %q", err, trusted, pin)
	}
	if _, err := engine.NewClient(front.URL, "", engine.TLSOptions{Pin: strings.Repeat("0", 64)}, nil).SignIn(ctx, "pat", "pw", "x"); err == nil {
		t.Fatal("another certificate than the pinned one was accepted")
	}
	a := newComputer(t, front.URL, "pat", "one", "", engine.TLSOptions{Pin: pin})
	b := newComputer(t, front.URL, "pat", "two", "", engine.TLSOptions{Insecure: true})
	a.sync()
	b.sync()
	big := make([]byte, 5<<20)
	rand.NewChaCha8([32]byte{1}).Read(big)
	a.write("big.bin", string(big))
	for i := range 8 {
		a.write("f"+string(rune('0'+i)), strings.Repeat("y", i+1))
	}
	// several at once, some of them alike
	a.s.Parallel, b.s.Parallel = 4, 10
	alike := strings.Repeat("same", 100000)
	for i := range 12 {
		a.write(fmt.Sprintf("alike/%d", i), alike)
	}
	cut.on.Store(true)
	settle := func(c *computer) {
		t.Helper()
		for range 6 {
			r, err := c.s.Run(ctx)
			if err != nil {
				t.Log(c.s.Name, "pass:", err)
				continue
			}
			if len(r.Conflicts) != 0 {
				t.Fatalf("a retry made a conflict: %v", r.Conflicts)
			}
			if len(r.Skipped) == 0 {
				return
			}
			t.Log(c.s.Name, "skipped:", r.Skipped)
		}
		t.Fatal("did not settle")
	}
	settle(a)
	settle(b)
	cut.on.Store(false)
	got, _ := os.ReadFile(filepath.Join(b.s.Pair.Local, "big.bin"))
	if len(got) != len(big) || string(got) != string(big) {
		t.Fatalf("big file: %d bytes of %d", len(got), len(big))
	}
	for i := range 8 {
		if b.read("f"+string(rune('0'+i))) != strings.Repeat("y", i+1) {
			t.Fatalf("file %d", i)
		}
	}
	for i := range 12 {
		if b.read(fmt.Sprintf("alike/%d", i)) != alike {
			t.Fatalf("alike %d", i)
		}
	}
	t.Logf("%d requests through the bad line", cut.cuts.Load())
}

// The folders to choose among come in one request; a server without it (v154 and before) has them in the change feed.
func TestSyncClientSubfolders(t *testing.T) {
	e := newSiteEnv(t, true)
	old := false
	asked := map[string]int{}
	front := e.site.Config.Handler
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked[r.URL.Path]++
		if old && r.URL.Path == "/api/sync/dirs" {
			http.NotFound(w, r)
			return
		}
		front.ServeHTTP(w, r)
	}))
	defer proxy.Close()
	c := newComputer(t, proxy.URL, "pat", "one", "", engine.TLSOptions{}).s.Client
	for _, old = range []bool{false, true} {
		clear(asked)
		got, err := c.Subfolders(context.Background(), "docs")
		if err != nil || strings.Join(got, ",") != "sub" {
			t.Fatalf("old %v: %q %v", old, got, err)
		}
		if feed := asked["/api/sync/changes"] > 0; feed != old {
			t.Fatalf("old %v: the change feed read: %v", old, feed)
		}
	}
}

// A synced folder that is itself a link is synced like any other, and followed links are written through.
func TestSyncClientLinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links need rights there")
	}
	e := newSiteEnv(t, true)
	a := newComputer(t, e.site.URL, "pat", "one", "", engine.TLSOptions{})
	b := newComputer(t, e.site.URL, "pat", "two", "", engine.TLSOptions{})
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(a.s.Pair.Local, link); err != nil {
		t.Fatal(err)
	}
	a.s.Pair.Local = link
	outside := t.TempDir()
	os.WriteFile(filepath.Join(outside, "far.txt"), []byte("first"), 0o644)
	os.Symlink(outside, filepath.Join(link, "away"))
	a.write("near.txt", "near")
	a.s.Follow = true
	sync := func(c *computer) {
		c.sync()
		c.sync()
	}
	sync(a)
	sync(b)
	if got := b.read("away/far.txt"); got != "first" {
		t.Fatalf("through the link: %q", got)
	}
	b.write("away/far.txt", "second, longer")
	sync(b)
	sync(a)
	if got, _ := os.ReadFile(filepath.Join(outside, "far.txt")); string(got) != "second, longer" {
		t.Fatalf("written where the link leads: %q", got)
	}
	// turning it off again deletes nothing anywhere
	a.s.Follow = false
	sync(a)
	sync(b)
	if b.read("away/far.txt") != "second, longer" || b.read("near.txt") != "near" {
		t.Fatal("something went")
	}
}

// A rename on either side is a rename on the other, with nothing sent or fetched.
func TestSyncClientRenames(t *testing.T) {
	e := newSiteEnv(t, true)
	a := newComputer(t, e.site.URL, "pat", "one", "", engine.TLSOptions{})
	b := newComputer(t, e.site.URL, "pat", "two", "", engine.TLSOptions{})
	a.write("old/one.txt", "the first")
	a.write("old/deep/two.txt", "the second")
	a.write("old/same1", "alike")
	a.write("old/same2", "alike")
	a.write("solo.txt", "alone")
	a.sync()
	b.sync()
	move := func(c *computer, from, to string) {
		t.Helper()
		to = filepath.Join(c.s.Pair.Local, to)
		os.MkdirAll(filepath.Dir(to), 0o755)
		if err := os.Rename(filepath.Join(c.s.Pair.Local, from), to); err != nil {
			t.Fatal(err)
		}
	}
	check := func(what string, r engine.Result, n int) {
		t.Helper()
		if r.Renamed != n || r.Up+r.Down+r.DeletedHere+r.DeletedThere > 0 && r.Up+r.Down > 0 || len(r.Skipped)+len(r.Conflicts) > 0 {
			t.Errorf("%s: %+v", what, r)
		}
	}
	run := func(c *computer) engine.Result {
		t.Helper()
		r, err := c.s.Run(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	move(a, "old", "new")
	move(a, "solo.txt", "moved/alone.txt")
	check("sent", run(a), 5)
	check("received", run(b), 5)
	for name, want := range map[string]string{"new/one.txt": "the first", "new/deep/two.txt": "the second", "new/same1": "alike",
		"new/same2": "alike", "moved/alone.txt": "alone"} {
		if got := b.read(name); got != want {
			t.Errorf("%s: %q", name, got)
		}
	}
	for _, gone := range []string{"old", "solo.txt"} {
		if _, err := os.Stat(filepath.Join(b.s.Pair.Local, gone)); !os.IsNotExist(err) {
			t.Errorf("%s is still there: %v", gone, err)
		}
	}
	// settled: the next passes have nothing to do
	for _, c := range []*computer{a, b} {
		check("again", run(c), 0)
	}
	// renamed and changed at once is sent as what it is
	move(a, "new/one.txt", "new/other.txt")
	a.write("new/other.txt", "the first, changed")
	if r := run(a); r.Renamed != 0 || r.Up != 1 || r.DeletedThere != 1 {
		t.Errorf("changed: %+v", r)
	}
	run(b)
	if got := b.read("new/other.txt"); got != "the first, changed" {
		t.Errorf("changed: %q", got)
	}
}

// The speed limits hold files to their pace, up and down.
func TestSyncClientLimits(t *testing.T) {
	e := newSiteEnv(t, true)
	up := newComputer(t, e.site.URL, "pat", "one", "", engine.TLSOptions{})
	down := newComputer(t, e.site.URL, "pat", "two", "", engine.TLSOptions{})
	up.sync()
	down.sync()
	limited := func(c *computer, upMbps, downMbps int) {
		cfg, err := engine.LoadConfig(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		cfg.Server, cfg.Token = e.site.URL, c.s.Client.Token()
		if err := cfg.SetLimits(upMbps, downMbps); err != nil {
			t.Fatal(err)
		}
		c.s.Client = cfg.Client()
	}
	limited(up, 2, 0)
	limited(down, 0, 2)
	up.write("paced.bin", noise(500000, 9)) // two seconds at 2 Mbps: noise, so that it crosses as long as it is
	for _, c := range []*computer{up, down} {
		start := time.Now()
		c.sync()
		if d := time.Since(start); d < 1900*time.Millisecond || d > 6*time.Second {
			t.Errorf("%s: 500 kB at 2 Mbps took %v", c.s.Name, d)
		}
	}
	if got := down.read("paced.bin"); len(got) != 500000 {
		t.Fatalf("arrived: %d bytes", len(got))
	}
}
