package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"filedir/client/engine"
	"filedir/internal/core"
)

// A sync client signs in with a single sign-on account through the browser.
func TestSyncSSO(t *testing.T) {
	e := newSiteEnv(t, true)
	idp := newFakeIdP(t)
	core.SsoInsecure, core.SsoGoogleIssuer = true, idp.srv.URL
	defer func() { core.SsoInsecure, core.SsoGoogleIssuer = false, "https://accounts.google.com" }()
	users := func(list ...string) {
		pol := *e.ws.Policy.Load()
		pol.GoogleClientID, pol.GoogleClientSecret = "gid", idp.secret
		pol.Users = list
		if err := pol.Validate(); err != nil {
			t.Fatal(err)
		}
		e.ws.Policy.Store(&pol)
	}
	users("alice@example.com rw", "bob@example.com")

	hc := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	get := func(address, cookie string) (*http.Response, string) {
		t.Helper()
		req, _ := http.NewRequest("GET", address, nil)
		if cookie != "" {
			req.Header.Set("Cookie", cookie)
		}
		res, err := hc.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		return res, string(b)
	}
	// what the person's browser does; it gives back where the server sends it last
	var email, last string
	browse := func(address string) string {
		t.Helper()
		_, page := get(address, "")
		m := regexp.MustCompile(`href="(/api/sync/sso/start\?[^"]+)"`).FindStringSubmatch(page)
		if m == nil {
			t.Fatalf("no button: %s", page)
		}
		start, _ := get(e.site.URL+html.UnescapeString(m[1]), "")
		to, _ := url.Parse(start.Header.Get("Location"))
		idp.nonce, idp.challnge, idp.redirect = to.Query().Get("nonce"), to.Query().Get("code_challenge"), to.Query().Get("redirect_uri")
		idp.mut = func(c, h map[string]any) { c["email"] = email }
		cookie := ""
		for _, c := range start.Cookies() {
			cookie = c.Name + "=" + c.Value
		}
		back, _ := get(e.site.URL+"/api/sso/callback?code=good-code&state="+url.QueryEscape(to.Query().Get("state")), cookie)
		for _, c := range back.Cookies() {
			if c.Value != "" {
				t.Fatalf("a sync sign-in made a browser session: %s", c.Name)
			}
		}
		return back.Header.Get("Location")
	}
	signIn := func(who string, mangle func(string) string) (*engine.Client, string, bool, error) {
		t.Helper()
		email = who
		c := engine.NewClient(e.site.URL, "", engine.TLSOptions{}, nil)
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		name, ro, err := c.SignInBrowser(ctx, `pc <b>`, func(address string) error {
			last = browse(address)
			if strings.HasPrefix(last, "http://127.0.0.1:") {
				to := last
				if mangle != nil {
					to = mangle(to)
				}
				get(to, "")
			}
			return nil
		})
		return c, name, ro, err
	}

	ctx := context.Background()
	c, name, ro, err := signIn("alice@example.com", nil)
	if err != nil || name != "alice@example.com" || ro {
		t.Fatal(name, ro, err, last)
	}
	if list, _, err := c.Folders(ctx); err != nil || len(list) != 2 || list[1].ID != "private" {
		t.Fatal(list, err)
	}
	// the code is no use without the secret the client kept
	u, _ := url.Parse(last)
	res, err := hc.Post(e.site.URL+"/api/sync/sso/token", "application/json",
		strings.NewReader(`{"code":"`+u.Query().Get("code")+`","verifier":"guess"}`))
	if err != nil || res.StatusCode != 401 {
		t.Fatal("a code without its secret", res.StatusCode, err)
	}
	res.Body.Close()
	// nor is the code itself a token, and a token that was changed is refused
	for _, tok := range []string{u.Query().Get("code"), c.Token() + "x"} {
		if _, _, err := engine.NewClient(e.site.URL, tok, engine.TLSOptions{}, nil).Folders(ctx); err == nil {
			t.Fatal("accepted", tok)
		}
	}
	// a wrong state is not taken for the answer
	if _, _, _, err := signIn("alice@example.com", func(s string) string { return strings.Replace(s, "state=", "state=x", 1) }); err == nil {
		t.Fatal("another state was taken")
	}
	if _, _, ro, err := signIn("bob@example.com", nil); err != nil || !ro {
		t.Fatal("a read-only account", ro, err)
	}
	if _, _, _, err := signIn("mallory@example.com", nil); err == nil || strings.HasPrefix(last, "http://127.0.0.1") {
		t.Fatal("someone not on the list", last, err)
	}
	// taken off the list: the token stops
	d, _, _, err := signIn("alice@example.com", nil)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond) // what an account may do is remembered by sign-in, to the second
	d, _, _, err = signIn("bob@example.com", nil)
	if err != nil {
		t.Fatal(err)
	}
	users("alice@example.com rw")
	if _, _, err := d.Folders(ctx); err == nil {
		t.Fatal("bob is off the list and still gets in")
	}
	// the page does not take markup from the computer's name, and wants a well-formed request
	sum := sha256.Sum256([]byte("v"))
	ok := url.Values{"port": {"5000"}, "challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "state": {"0123456789abcdef"}, "device": {"<script>"}}
	if r, page := get(e.site.URL+"/api/sync/sso?"+ok.Encode(), ""); r.StatusCode != 200 || strings.Contains(page, "<script>") {
		t.Fatal(r.StatusCode, page)
	}
	for _, bad := range []string{"80", "x", "70000"} {
		ok.Set("port", bad)
		if r, _ := get(e.site.URL+"/api/sync/sso/start?p=google&"+ok.Encode(), ""); r.StatusCode != 400 {
			t.Fatal("port", bad, r.StatusCode)
		}
	}
}
