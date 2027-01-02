package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"filedir/client/engine"
	"filedir/internal/core"
	"filedir/internal/files"
)

// Only its owner gets at a private folder, whichever way somebody else asks for it.
func TestPrivateFolders(t *testing.T) {
	e := newSiteEnv(t, true)
	web := func(user string, base string) *siteClient {
		c := &siteClient{e: e}
		if c.login(user, "pw") != 200 {
			t.Fatalf("login %s", user)
		}
		return c
	}
	pat, alice, rita := web("pat", e.site.URL), web("alice", e.site.URL), web("rita", e.site.URL)
	req := func(c *siteClient, method, path string, body any) (int, string) {
		code, b, _ := c.req(e.site.URL, method, path, body)
		return code, string(b)
	}
	want := func(what string, code int, body string, codes ...int) {
		t.Helper()
		for _, w := range codes {
			if code == w {
				return
			}
		}
		t.Fatalf("%s: %d, want %v: %s", what, code, codes, body)
	}
	const secret = "pat's own words"
	psync := signIn(t, e, "pat")
	r := psync.do("POST", "/api/sync/upload/put?folder=private&path=secret.txt&base=&rev="+revOf(t, secret), []byte(secret))
	want("sync put", r.code, string(r.raw), 200)
	kept := filepath.Join(files.FdSvc.PrivateBaseForTest(), "local-pat", "secret.txt")
	if b, err := os.ReadFile(kept); err != nil || string(b) != secret {
		t.Fatalf("not where it belongs: %v %q", err, b)
	}
	if strings.HasPrefix(kept, e.root+string(os.PathSeparator)) {
		t.Fatal("inside the shared files")
	}
	code, b := req(pat, "GET", "/api/files/list?folder=private", nil)
	want("own list", code, b, 200)
	if !strings.Contains(b, "secret.txt") {
		t.Fatalf("own list: %s", b)
	}
	code, b = req(pat, "GET", "/api/files/search?q=secret", nil)
	if !strings.Contains(b, "secret.txt") {
		t.Fatalf("own search: %d %s", code, b)
	}
	code, b = req(pat, "GET", "/api/files/status", nil)
	if !strings.Contains(b, `"private"`) || !strings.Contains(b, `"limit":10737418240`) {
		t.Fatalf("own status: %d %s", code, b)
	}
	if code, b, _ := dav(t, e, "pat", "GET", "/dav/private/secret.txt", ""); code != 200 || b != secret {
		t.Fatalf("own webdav: %d %q", code, b)
	}
	if code, b, _ := dav(t, e, "pat", "PROPFIND", "/dav/", "", "Depth", "1"); code != 207 || !strings.Contains(b, "/dav/private/") {
		t.Fatalf("own webdav top: %d %s", code, b)
	}

	// an administrator, and a read-only account, asking in every way
	adm := &siteClient{e: e}
	code, ab, h := adm.req(e.adm.URL, "POST", "/api/login", map[string]string{"username": "alice", "password": "pw"})
	want("admin GUI login", code, string(ab), 200)
	for _, ck := range h.Values("Set-Cookie") {
		adm.cookie, _, _ = strings.Cut(ck, ";")
	}
	var m map[string]any
	json.Unmarshal(ab, &m)
	adm.csrf, _ = m["csrf"].(string)
	async := signIn(t, e, "alice")
	clean := func(what, body string) {
		t.Helper()
		if strings.Contains(body, secret) || strings.Contains(body, "secret.txt") {
			t.Fatalf("%s gives it away: %s", what, body)
		}
	}
	names := []string{"~local-pat", "local-pat", "private/../~local-pat", "..%2F..%2Fdata.private%2Flocal-pat", "private"}
	for _, who := range []struct {
		name, base string
		c          *siteClient
	}{{"alice", e.site.URL, alice}, {"rita", e.site.URL, rita}, {"alice in the admin GUI", e.adm.URL, adm}} {
		for _, folder := range names {
			for _, path := range []string{
				"/api/files/list?folder=" + folder, "/api/files/download?folder=" + folder + "&path=secret.txt",
				"/api/files/text?folder=" + folder + "&path=secret.txt", "/api/files/zip?folder=" + folder + "&path=secret.txt",
				"/api/files/size?folder=" + folder + "&path=secret.txt", "/api/files/trash/list?folder=" + folder,
			} {
				code, b, _ := who.c.req(who.base, "GET", path, nil)
				if folder != "private" && code == 200 {
					t.Fatalf("%s: %s: %d %s", who.name, path, code, b)
				}
				clean(who.name+" "+path, string(b))
			}
			for path, body := range map[string]map[string]any{
				"/api/files/copy":   {"folder": folder, "path": "secret.txt", "toFolder": "docs", "to": "stolen.txt"},
				"/api/files/rename": {"folder": folder, "path": "secret.txt", "to": "moved.txt"},
				"/api/files/delete": {"folder": folder, "path": "secret.txt"},
				"/api/files/share":  {"folder": folder, "path": "secret.txt"},
			} {
				code, b, _ := who.c.req(who.base, "POST", path, body)
				if code == 200 {
					t.Fatalf("%s: %s %s: %d %s", who.name, path, folder, code, b)
				}
			}
		}
		_, sb, _ := who.c.req(who.base, "GET", "/api/files/search?q=secret", nil)
		if strings.Contains(string(sb), "secret.txt") {
			t.Fatalf("%s search: %s", who.name, sb)
		}
		_, sb, _ = who.c.req(who.base, "GET", "/api/files/status", nil)
		if strings.Contains(string(sb), "local-pat") {
			t.Fatalf("%s status: %s", who.name, sb)
		}
	}
	for _, folder := range []string{"~local-pat", "local-pat", "private"} {
		for _, path := range []string{"/api/sync/file?folder=" + folder + "&path=secret.txt", "/api/sync/changes?folder=" + folder, "/api/sync/blocks?folder=" + folder + "&path=secret.txt"} {
			r := async.do("GET", path, nil)
			if folder != "private" && r.code == 200 {
				t.Fatalf("alice's client: %s: %d %s", path, r.code, r.raw)
			}
			clean("alice's client "+path, string(r.raw))
		}
	}
	for _, p := range []string{"/dav/private/secret.txt", "/dav/~local-pat/secret.txt", "/dav/local-pat/secret.txt", "/dav/private/../~local-pat/secret.txt", "/dav/docs/../../data.private/local-pat/secret.txt"} {
		for _, who := range []string{"alice", "rita", ""} {
			if code, b, _ := dav(t, e, who, "GET", p, ""); code == 200 || strings.Contains(b, secret) {
				t.Fatalf("webdav %s %s: %d %s", who, p, code, b)
			}
		}
		if code, _, _ := dav(t, e, "alice", "COPY", p, "", "Destination", e.site.URL+"/dav/docs/stolen.txt"); code < 300 {
			t.Fatalf("webdav copy %s: %d", p, code)
		}
	}
	if b, err := os.ReadFile(kept); err != nil || string(b) != secret {
		t.Fatalf("it was changed: %v %q", err, b)
	}
	if _, err := os.Stat(filepath.Join(e.root, "stolen.txt")); err == nil {
		t.Fatal("it was copied out")
	}

	// read-only accounts have none
	code, b = req(rita, "GET", "/api/files/status", nil)
	if strings.Contains(b, `"private"`) {
		t.Fatalf("read-only status: %d %s", code, b)
	}
	rs := signIn(t, e, "rita")
	if r := rs.do("GET", "/api/sync/folders", nil); strings.Contains(string(r.raw), `"private"`) {
		t.Fatalf("read-only folders: %s", r.raw)
	}
	if _, err := os.Stat(filepath.Join(files.FdSvc.PrivateBaseForTest(), "local-rita")); err == nil {
		t.Fatal("a folder was made for a read-only account")
	}

	// no public link, even for the owner
	code, b = req(pat, "POST", "/api/files/share", map[string]any{"folder": "private", "path": "secret.txt"})
	if code == 200 {
		t.Fatalf("a public link to a private file: %s", b)
	}
	// the owner's trash, which is not the shared one
	code, b = req(pat, "POST", "/api/files/delete", map[string]any{"folder": "private", "path": "secret.txt"})
	want("delete", code, b, 200)
	code, b = req(pat, "GET", "/api/files/trash/list?folder=private", nil)
	want("own trash", code, b, 200)
	if !strings.Contains(b, "secret.txt") {
		t.Fatalf("own trash: %s", b)
	}
	code, b = req(alice, "GET", "/api/files/trash/list?folder=private", nil)
	clean("alice's trash", b)
	code, b = req(pat, "GET", "/api/files/trash/list?folder=docs", nil)
	want("the shared trash on the files site", code, b, 403, 404)
	code, b = req(pat, "POST", "/api/files/trash/empty", map[string]any{"folder": "docs"})
	want("emptying the shared trash on the files site", code, b, 403, 404)

	// the limits page: who and how much, never what
	code, pb, _ := adm.req(e.adm.URL, "GET", "/api/private", nil)
	want("limits page", code, string(pb), 200)
	if !strings.Contains(string(pb), `"user":"pat"`) || !strings.Contains(string(pb), `"default_gb":10`) {
		t.Fatalf("limits page: %s", pb)
	}
	if code, _, _ := pat.req(e.site.URL, "GET", "/api/private", nil); code == 200 {
		t.Fatal("the limits page on the files site")
	}
}

// Over the limit nothing new is taken, and nothing is deleted.
func TestPrivateLimit(t *testing.T) {
	e := newSiteEnv(t, true)
	c := signIn(t, e, "pat")
	put := func(name, data string) syncRes {
		return c.do("POST", "/api/sync/upload/put?folder=private&path="+name+"&base=&rev="+revOf(t, data), []byte(data))
	}
	if r := put("first", "x"); r.code != 200 {
		t.Fatalf("%d %s", r.code, r.raw)
	}
	big := filepath.Join(files.FdSvc.PrivateBaseForTest(), "local-pat", "big")
	f, err := os.Create(big)
	if err != nil {
		t.Fatal(err)
	}
	f.Truncate(1 << 30) // all of the 1 GB limit below, without filling the disk
	f.Close()
	folder, err := files.FdSvc.PrivateFolder("local-pat")
	if err != nil {
		t.Fatal(err)
	}
	folder.F.Scan()
	old := files.FdSvc.CfgFn
	files.FdSvc.CfgFn = func() core.FilesConfig {
		cfg := old()
		cfg.PrivateLimits = map[string]int{"local-pat": 1}
		return cfg
	}
	if r := put("second", "y"); r.code == 200 {
		t.Fatalf("taken past the limit: %s", r.raw)
	}
	if code, b, _ := dav(t, e, "pat", "PUT", "/dav/private/third", "z"); code != 507 {
		t.Fatalf("webdav past the limit: %d %s", code, b)
	}
	if _, err := os.Stat(big); err != nil {
		t.Fatal("deleted")
	}
	r := c.do("GET", "/api/sync/folders", nil)
	if !bytes.Contains(r.raw, []byte(`"limit":1073741824`)) {
		t.Fatalf("folders: %s", r.raw)
	}
}

// The other node gets a private folder it has never been asked for, and it stays private there.
func TestPrivateReplication(t *testing.T) {
	files.FdNoTell.Store(true)
	t.Cleanup(func() { files.FdNoTell.Store(false) })
	a, b := newFdTestNode(t, "A"), newFdTestNode(t, "B")
	b.join(a.tnode)
	a.sync()
	b.sync()
	f, err := a.svc.PrivateFolder("sso-pat@example.com")
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("for pat only")
	if err := os.WriteFile(filepath.Join(a.svc.PrivateBaseForTest(), "sso-pat@example.com", "n.txt"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	f.F.Scan()
	got := filepath.Join(b.svc.PrivateBaseForTest(), "sso-pat@example.com", "n.txt")
	for i := 0; ; i++ {
		b.svc.SyncAll()
		if x, err := os.ReadFile(got); err == nil && bytes.Equal(x, data) {
			break
		}
		if i == 100 {
			t.Fatal("B never got it")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if b.svc.Get("~sso-pat@example.com") != nil || b.svc.Get("private") != nil {
		t.Fatal("an ordinary folder on B")
	}
	if b.has("n.txt", data) {
		t.Fatal("among the shared files on B")
	}
}

// A shared folder that already has the reserved name is moved aside with all it holds.
func TestPrivateNameMovedAside(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "files")
	os.MkdirAll(filepath.Join(root, "Private", "in"), 0o755)
	os.WriteFile(filepath.Join(root, "Private", "in", "a"), []byte("kept"), 0o644)
	os.MkdirAll(filepath.Join(root, "work", "private"), 0o755)
	s := files.NewFdService(nil, nil, filepath.Join(dir, "state"))
	s.CfgFn = func() core.FilesConfig {
		return core.FilesConfig{Folders: []core.FolderCfg{{ID: core.FdRootID, Path: root}}}
	}
	t.Cleanup(s.Stop)
	s.Reconcile()
	s.ScanAll()
	moved := filepath.Join(root, "private-shared", "in", "a")
	for i := 0; ; i++ {
		if x, err := os.ReadFile(moved); err == nil && string(x) == "kept" {
			break
		}
		if i == 250 {
			t.Fatal("not moved aside")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := os.Stat(filepath.Join(root, "work", "private")); err != nil {
		t.Fatal("a deeper folder of that name was moved")
	}
}

// Switched off, there are none for anybody; a computer that synced one keeps its files, and on again all is there.
func TestPrivateOff(t *testing.T) {
	e := newSiteEnv(t, true)
	pc := newComputer(t, e.site.URL, "pat", "one", "", engine.TLSOptions{})
	pc.s.Pair.Folder, pc.s.Pair.Owner = "private", "local-pat"
	pc.write("mine.txt", "mine")
	pc.sync()
	off := atomic.Bool{}
	old := files.FdSvc.CfgFn
	files.FdSvc.CfgFn = func() core.FilesConfig {
		cfg := old()
		cfg.PrivateOff = off.Load()
		return cfg
	}
	off.Store(true)
	c := signIn(t, e, "pat")
	if r := c.do("GET", "/api/sync/folders", nil); bytes.Contains(r.raw, []byte(`"private"`)) {
		t.Fatalf("still listed: %s", r.raw)
	}
	if r := c.do("GET", "/api/sync/file?folder=private&path=mine.txt", nil); r.code != 404 {
		t.Fatalf("still served: %d %s", r.code, r.raw)
	}
	if code, b, _ := dav(t, e, "pat", "GET", "/dav/private/mine.txt", ""); code != 404 {
		t.Fatalf("webdav: %d %s", code, b)
	}
	w := &siteClient{e: e}
	w.login("pat", "pw")
	for _, p := range []string{"/api/files/status", "/api/files/search?q=mine", "/api/files/list?folder=private"} {
		if _, b, _ := w.req(e.site.URL, "GET", p, nil); bytes.Contains(b, []byte("mine.txt")) || bytes.Contains(b, []byte(`"private"`)) {
			t.Fatalf("%s: %s", p, b)
		}
	}
	if r, err := pc.s.Run(context.Background()); err == nil && r.DeletedHere != 0 {
		t.Fatalf("the client deleted: %+v", r)
	}
	if pc.read("mine.txt") != "mine" {
		t.Fatal("the local file is gone")
	}
	off.Store(false)
	pc.sync()
	if code, b, _ := dav(t, e, "pat", "GET", "/dav/private/mine.txt", ""); code != 200 || b != "mine" {
		t.Fatalf("not back: %d %q", code, b)
	}
	if pc.read("mine.txt") != "mine" {
		t.Fatal("the local file is gone")
	}
}

// The base folder can be changed: the folders go there with their files, and back.
func TestPrivateBaseMoved(t *testing.T) {
	e := newSiteEnv(t, true)
	c := signIn(t, e, "pat")
	if r := c.do("POST", "/api/sync/upload/put?folder=private&path=f&base=&rev="+revOf(t, "mine"), []byte("mine")); r.code != 200 {
		t.Fatalf("%d %s", r.code, r.raw)
	}
	var dir atomic.Value
	dir.Store("")
	old := files.FdSvc.CfgFn
	files.FdSvc.CfgFn = func() core.FilesConfig {
		cfg := old()
		cfg.PrivateDir = dir.Load().(string)
		return cfg
	}
	first := files.FdSvc.PrivateBaseForTest()
	there := func(base string) {
		t.Helper()
		files.FdSvc.Reconcile()
		for i := 0; ; i++ {
			code, b, _ := dav(t, e, "pat", "GET", "/dav/private/f", "")
			if code == 200 && b == "mine" && files.FdSvc.PrivateBaseForTest() == base {
				break
			}
			if i == 250 {
				t.Fatalf("not at %s: %d %q", base, code, b)
			}
			time.Sleep(20 * time.Millisecond)
		}
		if x, err := os.ReadFile(filepath.Join(base, "local-pat", "f")); err != nil || string(x) != "mine" {
			t.Fatalf("%v %q", err, x)
		}
	}
	second := filepath.Join(t.TempDir(), "elsewhere")
	dir.Store(second)
	there(second)
	if _, err := os.Stat(filepath.Join(first, "local-pat")); err == nil {
		t.Fatal("left behind")
	}
	dir.Store("")
	there(first)

	// one that goes missing is not made afresh, which would read as everything deleted
	files.FdSvc.Stop()
	os.Rename(filepath.Join(first, "local-pat"), filepath.Join(first, "away~x"))
	folder, err := files.FdSvc.PrivateFolder("local-pat")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := folder.F.Scan(); err == nil {
		t.Fatal("a missing folder was scanned")
	}
	for _, e := range folder.F.Entries() {
		if e.Deleted {
			t.Fatalf("%s taken for deleted", e.Name)
		}
	}
	if _, err := os.Stat(filepath.Join(first, "local-pat")); err == nil {
		t.Fatal("made afresh")
	}
}

// The real client: one account's private directory is never sent to another's, and a full folder is counted.
func TestPrivateClient(t *testing.T) {
	e := newSiteEnv(t, true)
	pat := newComputer(t, e.site.URL, "pat", "one", "", engine.TLSOptions{})
	list, _, err := pat.s.Client.Folders(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	f, ok := engine.Private(list)
	if !ok || f.Owner != "local-pat" || f.Limit != 10<<30 {
		t.Fatalf("%+v", list)
	}
	pat.s.Pair.Folder, pat.s.Pair.Owner = "private", f.Owner
	pat.write("mine.txt", "mine")
	pat.sync()

	alice := newComputer(t, e.site.URL, "alice", "two", "", engine.TLSOptions{})
	pat.write("later.txt", "also mine")
	other := &engine.Syncer{Client: alice.s.Client, Pair: pat.s.Pair, StateFile: pat.s.StateFile, Name: "two"}
	if _, err := other.Run(context.Background()); !errors.Is(err, engine.ErrNotYours) {
		t.Fatalf("synced for another account: %v", err)
	}
	other.Pair.Owner = "" // nor one that does not say whose it is
	if _, err := other.Run(context.Background()); !errors.Is(err, engine.ErrNotYours) {
		t.Fatalf("synced without an owner: %v", err)
	}
	for _, name := range []string{"mine.txt", "later.txt"} {
		if _, err := os.Stat(filepath.Join(files.FdSvc.PrivateBaseForTest(), "local-alice", name)); err == nil {
			t.Fatalf("%s reached alice's folder", name)
		}
	}

	big := filepath.Join(files.FdSvc.PrivateBaseForTest(), "local-pat", "big")
	fh, err := os.Create(big)
	if err != nil {
		t.Fatal(err)
	}
	fh.Truncate(1 << 30)
	fh.Close()
	folder, err := files.FdSvc.PrivateFolder("local-pat")
	if err != nil {
		t.Fatal(err)
	}
	folder.F.Scan()
	old := files.FdSvc.CfgFn
	files.FdSvc.CfgFn = func() core.FilesConfig {
		cfg := old()
		cfg.PrivateLimits = map[string]int{"local-pat": 1}
		return cfg
	}
	pat.s.Pair.Exclude = "big" // not fetched here
	r := pat.sync()
	if engine.Full(r) != 1 {
		t.Fatalf("%+v", r)
	}
	if pat.read("later.txt") != "also mine" {
		t.Fatal("the file that did not fit is gone")
	}
}

// With a root folder, the private folder is no part of it: not in its listing, not under it on the disk.
func TestPrivateNotInRoot(t *testing.T) {
	e := newSiteEnv(t, true)
	root := filepath.Join(t.TempDir(), "shared")
	files.FdSvc.CfgFn = func() core.FilesConfig {
		return core.FilesConfig{Folders: []core.FolderCfg{{ID: core.FdRootID, Path: root}}}
	}
	files.FdSvc.Reconcile()
	c := &siteClient{e: e}
	c.login("pat", "pw")
	_, st, _ := c.req(e.site.URL, "GET", "/api/files/status", nil)
	code, b, _ := c.req(e.site.URL, "GET", "/api/files/list?folder=%2F", nil)
	if code != 200 || bytes.Contains(b, []byte(`"private"`)) || !bytes.Contains(st, []byte(`"private"`)) {
		t.Fatalf("%d %s / %s", code, b, st)
	}
}
