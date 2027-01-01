package web

// The sync client's sign-in with single sign-on.  The client listens on its own computer's loopback address and opens
// the browser at handleSyncSSOPage; the person signs in with the provider as on the files site; the browser is then
// sent back to the client with a code, which the client exchanges for its token.  The code is no use without the
// secret the client kept (its hash went along at the start), and it is only ever sent to 127.0.0.1, so a link somebody
// else made delivers nothing to them.
//
// Nothing here can tell that an account was closed at the provider, so such a token is not renewed: after syncSSOLife
// the person signs in again.  Taking the person off filedir's own list of users cuts them off within a minute.

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"time"

	"filedir/internal/core"
)

const (
	// keys of their own: a node that does not know of single sign-on tokens refuses them outright
	syncSSOKeyContext  = "filedir sync sso token v1"
	syncCodeKeyContext = "filedir sync sso code v1"
	syncSSOLife        = 30 * 24 * time.Hour
	syncCodeLife       = 2 * time.Minute
)

// syncSSOAsk is what a client's sign-in carries through the provider and back.
type syncSSOAsk struct {
	port                     int
	challenge, state, device string
}

var (
	syncChallengeRe = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
	syncStateRe     = regexp.MustCompile(`^[A-Za-z0-9_-]{16,128}$`)
)

// syncAskFrom reads the client's part of a sign-in from a request; ok is false when it is not well formed.
func syncAskFrom(q url.Values) (a syncSSOAsk, ok bool) {
	port, err := strconv.Atoi(q.Get("port"))
	a = syncSSOAsk{port: port, challenge: q.Get("challenge"), state: q.Get("state"), device: cut(q.Get("device"), 64)}
	return a, err == nil && port >= 1024 && port <= 65535 && syncChallengeRe.MatchString(a.challenge) && syncStateRe.MatchString(a.state)
}

func (w *WebServer) handleSyncProviders(rw http.ResponseWriter, r *http.Request) {
	list := []string{}
	for _, p := range w.SsoCfg().Providers() {
		list = append(list, p.Title)
	}
	syncOK(rw, map[string]any{"providers": list})
}

// handleSyncSSOPage asks the person in the browser which account to sign the computer in with.
func (w *WebServer) handleSyncSSOPage(rw http.ResponseWriter, r *http.Request) {
	a, ok := syncAskFrom(r.URL.Query())
	if !ok {
		http.Error(rw, "Start this from FileDirector Sync.", http.StatusBadRequest)
		return
	}
	links := ""
	for _, p := range w.SsoCfg().Providers() {
		q := url.Values{"p": {p.Id}, "port": {strconv.Itoa(a.port)}, "challenge": {a.challenge}, "state": {a.state}, "device": {a.device}}
		links += `<p><a href="/api/sync/sso/start?` + html.EscapeString(q.Encode()) + `">Sign in with ` + html.EscapeString(p.Title) + `</a></p>`
	}
	if links == "" {
		links = "<p>This server has no single sign-on set up.</p>"
	}
	rw.Header().Set("Content-Type", "text/html; charset=utf-8")
	rw.Header().Set("Cache-Control", "no-store")
	io.WriteString(rw, `<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width">`+
		`<title>FileDirector Sync</title><link rel="stylesheet" href="/style.css"></head><body><main style="max-width:28em;margin:4em auto;padding:0 1em">`+
		`<h1>FileDirector Sync</h1><p>Sign in to let <strong>`+html.EscapeString(a.device)+`</strong> sync your files.</p>`+links+`</main></body></html>`)
}

func (w *WebServer) handleSyncSSOStart(rw http.ResponseWriter, r *http.Request) {
	a, ok := syncAskFrom(r.URL.Query())
	if !ok {
		http.Error(rw, "Start this from FileDirector Sync.", http.StatusBadRequest)
		return
	}
	w.ssoBegin(rw, r, core.SiteFiles, &a)
}

type syncCode struct {
	syncClaims
	Challenge string `json:"c"`
}

// syncSSOReturn sends the browser back to the client with its code.  email is who the provider vouched for and who is
// on the list of users.
func (w *WebServer) syncSSOReturn(rw http.ResponseWriter, r *http.Request, a *syncSSOAsk, email, provider, ip string) {
	key := w.LinkKey(syncCodeKeyContext)
	if len(key) == 0 {
		ssoFail(rw, r, "This node has no key to sign with.")
		return
	}
	code := syncSignAny(key, syncCode{syncClaims{User: email, SSO: provider, Exp: time.Now().Add(syncCodeLife).Unix()}, a.challenge})
	http.SetCookie(rw, &http.Cookie{Name: SsoCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
	core.Infof("web: single sign-on: %q allowed a sync client (%q) from %s", email, a.device, ip)
	http.Redirect(rw, r, "http://127.0.0.1:"+strconv.Itoa(a.port)+"/?"+url.Values{"code": {code}, "state": {a.state}}.Encode(), http.StatusFound)
}

func (w *WebServer) handleSyncSSOToken(rw http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		core.JsonError(rw, http.StatusForbidden, "cross-origin request refused")
		return
	}
	var in struct{ Code, Verifier, Device string }
	if !core.ReadJSON(rw, r, maxLoginBody, &in) {
		return
	}
	var c syncCode
	sum := sha256.Sum256([]byte(in.Verifier))
	now := time.Now()
	if !syncOpenAny(w.LinkKey(syncCodeKeyContext), in.Code, &c) || now.Unix() > c.Exp || c.SSO == "" ||
		subtle.ConstantTimeCompare([]byte(base64.RawURLEncoding.EncodeToString(sum[:])), []byte(c.Challenge)) != 1 {
		core.JsonError(rw, http.StatusUnauthorized, "That sign-in expired. Try again.")
		return
	}
	ok, ro := w.ssoAllowed(c.User, c.SSO)
	key := w.LinkKey(syncSSOKeyContext)
	if !ok || len(key) == 0 {
		core.JsonError(rw, http.StatusUnauthorized, "Login failed")
		return
	}
	claims := syncClaims{User: c.User, SSO: c.SSO, Device: RandToken(), Born: now.Unix(), Issued: now.Unix(), Exp: now.Add(syncSSOLife).Unix()}
	core.Infof("web: login: %q signed in a sync client (%q) from %s with single sign-on (%s)", c.User, cut(in.Device, 64), core.ClientIP(r), AccessWord(ro))
	syncOK(rw, map[string]any{"user": c.User, "read_only": ro, "token": syncSign(key, claims)})
}

// ssoAllowed says what filedir's list of users now gives an account of a provider that is still set up.
func (w *WebServer) ssoAllowed(email, provider string) (ok, ro bool) {
	cfg := w.SsoCfg()
	if cfg.Provider(provider) == nil {
		return false, false
	}
	return cfg.SsoLevel(email, provider)
}
