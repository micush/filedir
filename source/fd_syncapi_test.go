package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"filedir/filesync"
)

type syncClient struct {
	t     *testing.T
	e     *siteEnv
	token string
}

type syncRes struct {
	code  int
	Error string          `json:"error"`
	Rev   string          `json:"rev"`
	Data  json.RawMessage `json:"data"`
	raw   []byte
	hdr   http.Header
}

func (r syncRes) get(v any) { json.Unmarshal(r.Data, v) }

func (c *syncClient) do(method, path string, body any, hdr ...string) syncRes {
	c.t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case []byte:
		rd = bytes.NewReader(b)
	case nil:
	default:
		j, _ := json.Marshal(b)
		rd = bytes.NewReader(j)
	}
	req, _ := http.NewRequest(method, c.e.site.URL+path, rd)
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	var out syncRes
	out.raw, _ = io.ReadAll(res.Body)
	json.Unmarshal(out.raw, &out)
	out.code, out.hdr = res.StatusCode, res.Header
	return out
}

func signIn(t *testing.T, e *siteEnv, user string) *syncClient {
	t.Helper()
	c := &syncClient{t: t, e: e}
	r := c.do("POST", "/api/sync/token", map[string]string{"username": user, "password": "pw", "device": "laptop"})
	if r.code != 200 {
		t.Fatalf("sign in %s: %d %s", user, r.code, r.raw)
	}
	var d struct{ Token string }
	r.get(&d)
	c.token = d.Token
	return c
}

func revOf(t *testing.T, data string) string {
	t.Helper()
	blocks, n, err := filesync.HashBlocks(strings.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	return filesync.Rev(n, blocks)
}

// upload sends data in two pieces and returns the answer of the finish, or of begin when that settled it.
func (c *syncClient) upload(path, data, base string) syncRes {
	c.t.Helper()
	begin := map[string]any{"folder": "docs", "path": path, "size": len(data), "base": base, "rev": revOf(c.t, data)}
	r := c.do("POST", "/api/sync/upload/begin", begin)
	var d struct {
		ID     string
		Offset int
		Done   bool
	}
	r.get(&d)
	if r.code != 200 || d.Done {
		return r
	}
	if d.Offset < len(data)/2 {
		c.do("POST", "/api/sync/upload/chunk?id="+d.ID+"&offset="+strconv.Itoa(d.Offset), []byte(data[d.Offset:len(data)/2]))
	}
	r = c.do("POST", "/api/sync/upload/begin", begin) // taken up again after a break
	r.get(&d)
	c.do("POST", "/api/sync/upload/chunk?id="+d.ID+"&offset="+strconv.Itoa(d.Offset), []byte(data[d.Offset:]))
	return c.do("POST", "/api/sync/upload/finish", map[string]string{"id": d.ID})
}

type changes struct {
	Entries []filesync.Change
	Cursor  string
	More    bool
	Reset   bool
}

func (c *syncClient) changes(query string) changes {
	c.t.Helper()
	r := c.do("GET", "/api/sync/changes?folder=docs"+query, nil)
	if r.code != 200 {
		c.t.Fatalf("changes: %d %s", r.code, r.raw)
	}
	var d changes
	r.get(&d)
	return d
}

func TestSyncAPI(t *testing.T) {
	e := newSiteEnv(t, true)
	anon := &syncClient{t: t, e: e}
	want := func(what string, r syncRes, code int) {
		t.Helper()
		if r.code != code {
			t.Fatalf("%s: %d, want %d: %s", what, r.code, code, r.raw)
		}
	}
	want("no token", anon.do("GET", "/api/sync/folders", nil), 401)
	want("wrong password", anon.do("POST", "/api/sync/token", map[string]string{"username": "pat", "password": "no"}), 401)
	want("nobody", anon.do("POST", "/api/sync/token", map[string]string{"username": "eve", "password": "pw"}), 401)
	c := signIn(t, e, "pat")
	want("folders", c.do("GET", "/api/sync/folders", nil), 200)
	want("tampered token", (&syncClient{t: t, e: e, token: "x" + c.token}).do("GET", "/api/sync/folders", nil), 401)
	want("a token is not a session", (&syncClient{t: t, e: e}).do("GET", "/api/files/list?folder=docs", nil, "Authorization", "Bearer "+c.token), 401)

	// the first list, in pages
	seen := map[string]filesync.Change{}
	cur := ""
	for {
		d := c.changes("&limit=1&cursor=" + cur)
		cur = d.Cursor
		for _, ch := range d.Entries {
			seen[ch.Name] = ch
		}
		if d.Reset {
			t.Fatal("reset")
		}
		if !d.More {
			break
		}
	}
	if seen["a.txt"].Rev != revOf(t, "alpha") || !seen["sub"].Dir || seen["sub/b.txt"].Size != 4 {
		t.Fatalf("list: %+v", seen)
	}
	if d := c.changes("&path=sub"); len(d.Entries) != 2 {
		t.Fatalf("one subfolder: %+v", d.Entries)
	}
	var list struct {
		Dirs []string `json:"dirs"`
	}
	if r := c.do("GET", "/api/sync/dirs?folder=docs", nil); r.code != 200 {
		t.Fatalf("dirs: %d %s", r.code, r.raw)
	} else {
		r.get(&list)
	}
	if strings.Join(list.Dirs, ",") != "sub" {
		t.Fatalf("dirs: %q", list.Dirs)
	}
	if d := c.changes("&cursor=other.node.1.1"); !d.Reset || len(d.Entries) != 3 {
		t.Fatalf("a cursor from elsewhere: %+v", d)
	}
	gz := c.do("GET", "/api/sync/changes?folder=docs", nil, "Accept-Encoding", "gzip")
	if gz.hdr.Get("Content-Encoding") != "gzip" {
		t.Fatal("not compressed")
	}
	if z, err := gzip.NewReader(bytes.NewReader(gz.raw)); err != nil {
		t.Fatal(err)
	} else if b, _ := io.ReadAll(z); !strings.Contains(string(b), "a.txt") {
		t.Fatalf("compressed: %s", b)
	}

	// download: whole, a part, and a part of a file that changed
	r := c.do("GET", "/api/sync/file?folder=docs&path=a.txt", nil)
	if r.code != 200 || string(r.raw) != "alpha" || r.hdr.Get("ETag") != `"`+revOf(t, "alpha")+`"` {
		t.Fatalf("file: %d %q %v", r.code, r.raw, r.hdr)
	}
	r = c.do("GET", "/api/sync/file?folder=docs&path=a.txt", nil, "Range", "bytes=2-", "If-Match", `"`+revOf(t, "alpha")+`"`)
	if r.code != 206 || string(r.raw) != "pha" {
		t.Fatalf("part: %d %q", r.code, r.raw)
	}
	want("part of a changed file", c.do("GET", "/api/sync/file?folder=docs&path=a.txt", nil, "Range", "bytes=2-", "If-Match", `"old"`), 412)
	want("blocks", c.do("GET", "/api/sync/blocks?folder=docs&path=a.txt", nil), 200)

	// writes on a condition
	disk := func(name string) string {
		b, _ := os.ReadFile(filepath.Join(e.root, name))
		return string(b)
	}
	want("new file", c.upload("new.txt", "hello world", ""), 200)
	want("same upload again", c.upload("new.txt", "hello world", ""), 200)
	r = c.upload("new.txt", "other", "")
	want("it is there already", r, 409)
	if r.Rev != revOf(t, "hello world") || disk("new.txt") != "hello world" {
		t.Fatalf("overwritten or no rev: %q %q", r.Rev, disk("new.txt"))
	}
	want("replace", c.upload("a.txt", "alpha two", revOf(t, "alpha")), 200)
	// changed on the server's disk, not scanned yet: the old revision does not do
	os.WriteFile(filepath.Join(e.root, "a.txt"), []byte("edited on the server"), 0o644)
	want("unscanned change", c.upload("a.txt", "mine", revOf(t, "alpha two")), 409)
	if disk("a.txt") != "edited on the server" {
		t.Fatalf("lost an edit: %q", disk("a.txt"))
	}
	want("empty file", c.upload("empty.txt", "", ""), 200)
	want("ignored name", c.upload("x.tmp", "x", ""), 400)
	want("outside", c.upload("../x", "x", ""), 400)
	want("the folder's own data", c.upload(".filedir/x", "x", ""), 400)
	// a change made while the pieces were on their way
	b := c.do("POST", "/api/sync/upload/begin", map[string]any{"folder": "docs", "path": "new.txt", "size": 4, "base": revOf(t, "hello world"), "rev": revOf(t, "late")})
	var id struct{ ID string }
	b.get(&id)
	c.do("POST", "/api/sync/upload/chunk?id="+id.ID+"&offset=0", []byte("late"))
	os.WriteFile(filepath.Join(e.root, "new.txt"), []byte("sooner"), 0o644)
	want("finish after a change", c.do("POST", "/api/sync/upload/finish", map[string]string{"id": id.ID}), 409)
	if disk("new.txt") != "sooner" {
		t.Fatalf("lost an edit: %q", disk("new.txt"))
	}
	// what arrives is not what was announced
	b = c.do("POST", "/api/sync/upload/begin", map[string]any{"folder": "docs", "path": "bad.txt", "size": 4, "base": "", "rev": revOf(t, "good")})
	b.get(&id)
	c.do("POST", "/api/sync/upload/chunk?id="+id.ID+"&offset=0", []byte("evil"))
	want("wrong content", c.do("POST", "/api/sync/upload/finish", map[string]string{"id": id.ID}), 422)
	if disk("bad.txt") != "" {
		t.Fatal("wrong content put in place")
	}

	// a small file in one request: what begin refuses is refused here too
	put := func(path, data, base, rev string) syncRes {
		q := url.Values{"folder": {"docs"}, "path": {path}, "base": {base}, "rev": {rev}}
		return c.do("POST", "/api/sync/upload/put?"+q.Encode(), []byte(data))
	}
	want("put", put("put.txt", "whole", "", revOf(t, "whole")), 200)
	want("put again", put("put.txt", "whole", "", revOf(t, "whole")), 200)
	want("put over another", put("put.txt", "other", "", revOf(t, "other")), 409)
	want("put wrong content", put("bad.txt", "evil", "", revOf(t, "good")), 422)
	want("put outside", put("../x", "x", "", revOf(t, "x")), 400)
	want("put the folder's own data", put(".filedir/x", "x", "", revOf(t, "x")), 400)
	want("put too large", put("big", strings.Repeat("x", 8<<20+1), "", revOf(t, "x")), 413)
	if disk("put.txt") != "whole" || disk("bad.txt") != "" || disk("big") != "" {
		t.Fatal("put left the wrong files")
	}

	// rename, mkdir, delete; each may be sent twice
	ren := map[string]string{"folder": "docs", "from": "new.txt", "to": "sub/new.txt", "base": revOf(t, "sooner")}
	want("rename", c.do("POST", "/api/sync/rename", ren), 200)
	want("rename again", c.do("POST", "/api/sync/rename", ren), 200)
	want("rename onto a file", c.do("POST", "/api/sync/rename", map[string]string{"folder": "docs", "from": "a.txt", "to": "sub/b.txt", "base": revOf(t, "edited on the server")}), 409)
	md := map[string]string{"folder": "docs", "path": "d"}
	want("mkdir", c.do("POST", "/api/sync/mkdir", md), 200)
	want("mkdir again", c.do("POST", "/api/sync/mkdir", md), 200)
	want("delete a stale file", c.do("POST", "/api/sync/delete", map[string]string{"folder": "docs", "path": "a.txt", "base": revOf(t, "alpha")}), 409)
	want("delete a full folder", c.do("POST", "/api/sync/delete", map[string]string{"folder": "docs", "path": "sub", "base": "dir"}), 409)
	del := map[string]string{"folder": "docs", "path": "a.txt", "base": revOf(t, "edited on the server")}
	want("delete", c.do("POST", "/api/sync/delete", del), 200)
	want("delete again", c.do("POST", "/api/sync/delete", del), 200)
	want("delete an empty folder", c.do("POST", "/api/sync/delete", map[string]string{"folder": "docs", "path": "d", "base": "dir"}), 200)

	// the feed says what happened since the cursor
	since := c.changes("&cursor=" + cur)
	got := map[string]filesync.Change{}
	for _, ch := range since.Entries {
		got[ch.Name] = ch
	}
	if since.Reset || !got["a.txt"].Deleted || !got["new.txt"].Deleted || got["sub/new.txt"].Rev != revOf(t, "sooner") {
		t.Fatalf("since: %+v", since.Entries)
	}

	// read-only
	ro := signIn(t, e, "rita")
	want("read-only reads", ro.do("GET", "/api/sync/file?folder=docs&path=sub/b.txt", nil), 200)
	want("read-only writes", ro.upload("ro.txt", "x", ""), 403)
	want("read-only puts", ro.do("POST", "/api/sync/upload/put?folder=docs&path=ro.txt&base=&rev="+revOf(t, "x"), []byte("x")), 403)
	want("read-only deletes", ro.do("POST", "/api/sync/delete", del), 403)

	// taken back: by signing out, and when the account changes
	second := signIn(t, e, "pat")
	want("sign out", second.do("POST", "/api/sync/signout", nil), 200)
	want("after sign-out", second.do("GET", "/api/sync/folders", nil), 401)
	want("the other computer stays", c.do("GET", "/api/sync/folders", nil), 200)
	e.ws.EndSessionsFor("pat")
	want("after the password changed", c.do("GET", "/api/sync/folders", nil), 401)
	want("the other account stays", ro.do("GET", "/api/sync/folders", nil), 200)
}
