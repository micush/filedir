package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"filedir/client/engine"
	"filedir/internal/files"
	"filedir/internal/web"
)

// Only the admin interface changes the folder that clients update from.
func TestClientsDirAdminOnly(t *testing.T) {
	if files.ClientsDir != engine.ClientsDir {
		t.Fatal("the server and the client name the folder differently")
	}
	for name, in := range map[string]bool{"FileDirector_Clients": true, "/FileDirector_Clients/x": true, "filedirector_clients/x": true,
		"a/../FileDirector_Clients/x": true, "./FileDirector_Clients": true, "FileDirector_Clients2": false, "a/FileDirector_Clients": false, "": false} {
		if files.InClientsDir(name) != in {
			t.Errorf("%q: %v", name, !in)
		}
	}
	e := newSiteEnv(t, true)
	const dir = files.ClientsDir
	if err := os.MkdirAll(filepath.Join(e.root, dir), 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(e.root, dir, "build"), []byte("real"), 0o644)
	c := signIn(t, e, "pat")
	c.do("GET", "/api/sync/folders", nil)
	refused := func(what string, r syncRes) {
		t.Helper()
		if r.code != http.StatusForbidden {
			t.Errorf("%s: %d %s", what, r.code, r.raw)
		}
	}
	rev := revOf(t, "evil")
	refused("begin", c.do("POST", "/api/sync/upload/begin", map[string]any{"folder": "docs", "path": dir + "/new", "size": 4, "base": "", "rev": rev}))
	q := url.Values{"folder": {"docs"}, "path": {dir + "/new"}, "base": {""}, "rev": {rev}}
	refused("put", c.do("POST", "/api/sync/upload/put?"+q.Encode(), []byte("evil")))
	refused("mkdir", c.do("POST", "/api/sync/mkdir", map[string]string{"folder": "docs", "path": dir + "/d"}))
	refused("delete", c.do("POST", "/api/sync/delete", map[string]string{"folder": "docs", "path": dir + "/build", "base": revOf(t, "real")}))
	refused("rename out", c.do("POST", "/api/sync/rename", map[string]string{"folder": "docs", "from": dir, "to": "moved", "base": "dir"}))
	refused("rename in", c.do("POST", "/api/sync/rename", map[string]string{"folder": "docs", "from": "a.txt", "to": dir + "/a.txt", "base": revOf(t, "alpha")}))
	// it can still be read
	if r := c.do("GET", "/api/sync/file?folder=docs&path="+dir+"/build", nil); r.code != 200 || string(r.raw) != "real" {
		t.Errorf("read: %d %s", r.code, r.raw)
	}
	got, _ := os.ReadFile(filepath.Join(e.root, dir, "build"))
	if string(got) != "real" {
		t.Fatalf("changed: %q", got)
	}
	if _, err := os.Stat(filepath.Join(e.root, dir, "new")); !os.IsNotExist(err) {
		t.Fatal("something was put there")
	}

	// the web page for people, and WebDAV: no change there either
	p := &siteClient{e: e}
	if code := p.login("pat", "pw"); code != 200 {
		t.Fatalf("sign in: %d", code)
	}
	for _, x := range []struct {
		path string
		body map[string]any
	}{
		{"/api/files/upload/begin", map[string]any{"folder": "docs", "path": dir + "/n", "size": 1}},
		{"/api/files/mkdir", map[string]any{"folder": "docs", "path": dir + "/d"}},
		{"/api/files/delete", map[string]any{"folder": "docs", "path": dir}},
		{"/api/files/rename", map[string]any{"folder": "docs", "from": dir + "/build", "to": "b"}},
		{"/api/files/copy", map[string]any{"folder": "docs", "path": "a.txt", "toFolder": "docs", "to": dir + "/a"}},
		{"/api/files/copy", map[string]any{"folder": "docs", "path": dir + "/build", "toFolder": "docs", "to": "b", "move": true}},
	} {
		if code, b, _ := p.req(e.site.URL, "POST", x.path, x.body); code != 403 {
			t.Errorf("page %s: %d %s", x.path, code, b)
		}
	}
	if code, b, _ := p.req(e.site.URL, "POST", "/api/files/upload?folder=docs&path="+dir+"/n", []byte("x")); code != 403 {
		t.Errorf("page upload: %d %s", code, b)
	}
	for _, x := range [][3]string{{"PUT", "/dav/docs/" + dir + "/n", ""}, {"DELETE", "/dav/docs/" + dir + "/build", ""}, {"MKCOL", "/dav/docs/" + dir + "/d", ""},
		{"MOVE", "/dav/docs/" + dir, "/dav/docs/gone"}, {"MOVE", "/dav/docs/a.txt", "/dav/docs/" + dir + "/a"}, {"COPY", "/dav/docs/a.txt", "/dav/docs/" + dir + "/a"}} {
		var hdr []string
		if x[2] != "" {
			hdr = []string{"Destination", e.site.URL + x[2]}
		}
		if code, b, _ := dav(t, e, "pat", x[0], x[1], "evil", hdr...); code != 403 {
			t.Errorf("dav %s %s: %d %s", x[0], x[1], code, b)
		}
	}
	if code, b, _ := dav(t, e, "pat", "GET", "/dav/docs/"+dir+"/build", ""); code != 200 || b != "real" {
		t.Errorf("dav read: %d %s", code, b)
	}

	// an administrator in the admin interface does change it
	res, err := http.Post(e.adm.URL+"/api/login", "application/json", strings.NewReader(`{"username":"alice","password":"pw"}`))
	if err != nil {
		t.Fatal(err)
	}
	var in map[string]any
	json.NewDecoder(res.Body).Decode(&in)
	res.Body.Close()
	adm := &siteClient{e: e}
	adm.csrf, _ = in["csrf"].(string)
	for _, ck := range res.Cookies() {
		if ck.Name == web.SessionCookie {
			adm.cookie = ck.Name + "=" + ck.Value
		}
	}
	if code, b, _ := adm.req(e.adm.URL, "POST", "/api/files/upload?folder=docs&path="+dir+"/FileDirectorSync-999-linux-amd64", []byte("new")); code != 200 {
		t.Fatalf("admin upload: %d %s", code, b)
	}
	if code, b, _ := adm.req(e.adm.URL, "POST", "/api/files/delete", map[string]any{"folder": "docs", "path": dir + "/build"}); code != 200 {
		t.Fatalf("admin delete: %d %s", code, b)
	}
}

// A client finds the newest build of its own kind, and leaves the folder out of what it syncs.
func TestClientUpdateFound(t *testing.T) {
	e := newSiteEnv(t, true)
	dir := filepath.Join(e.root, files.ClientsDir)
	os.MkdirAll(dir, 0o755)
	for _, n := range []string{"FileDirectorSync-170-linux-amd64", "FileDirectorSync-172-linux-amd64", "FileDirectorSync-175-windows-amd64.exe",
		"FileDirectorSync-180-linux-amd64.txt", "notes.txt"} {
		os.WriteFile(filepath.Join(dir, n), []byte(n), 0o644)
	}
	files.FdSvc.ScanAll()
	ctx := context.Background()
	c := engine.NewClient(e.site.URL, "", engine.TLSOptions{}, nil)
	if _, err := c.SignIn(ctx, "rita", "pw", "one"); err != nil { // a read-only account updates too
		t.Fatal(err)
	}
	u, err := c.FindUpdate(ctx, "linux-amd64", 169)
	if err != nil || u == nil || u.Version != 172 {
		t.Fatalf("%+v %v", u, err)
	}
	got := filepath.Join(t.TempDir(), "build")
	if err := c.FetchUpdate(ctx, u, got); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(got); string(b) != "FileDirectorSync-172-linux-amd64" {
		t.Fatalf("%q", b)
	}
	for _, have := range []int{172, 200} { // never the same one again, and never back
		if u, err := c.FindUpdate(ctx, "linux-amd64", have); err != nil || u != nil {
			t.Fatalf("%d: %+v %v", have, u, err)
		}
	}
	pc := newComputer(t, e.site.URL, "pat", "two", "", engine.TLSOptions{})
	os.MkdirAll(filepath.Join(pc.s.Pair.Local, "filedirector_clients"), 0o755)
	pc.write("filedirector_clients/mine", "x")
	pc.sync()
	if _, err := os.Stat(filepath.Join(pc.s.Pair.Local, files.ClientsDir)); err == nil {
		t.Error("the builds were synced")
	}
	if _, err := os.Stat(filepath.Join(e.root, "filedirector_clients", "mine")); err == nil {
		t.Error("a file was sent into a folder of that name")
	}
}
