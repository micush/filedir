package engine

// Signing in through the browser, for single sign-on accounts, which have no password to type here.  The server's page
// sends the browser back to a listener of ours on the loopback address with a code, which is exchanged for the token
// together with a secret that never left this program.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"runtime"
	"strconv"
	"time"
)

func secretWord() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}

// ErrNoSSO: the server has nobody to sign in with through a browser.
var ErrNoSSO = errors.New("this server has no single sign-on set up")

// Providers names the single sign-on providers the server offers.
func (c *Client) Providers(ctx context.Context) ([]string, error) {
	res, rd, err := c.send(ctx, "GET", "/api/sync/providers", nil, nil)
	if err != nil {
		return nil, err
	}
	defer rd.Close()
	if res.StatusCode == http.StatusNotFound {
		return nil, ErrNoSSO // a server from before version 177
	}
	if res.StatusCode != http.StatusOK {
		return nil, readError(res, rd)
	}
	var env struct {
		Data struct {
			Providers []string `json:"providers"`
		}
	}
	if err := json.NewDecoder(rd).Decode(&env); err != nil {
		return nil, errors.New("that does not look like a filedir server")
	}
	return env.Data.Providers, nil
}

// SignInBrowser signs in through the browser.  open is given the address to show there; the call returns when the
// person has signed in, or when ctx ends.
func (c *Client) SignInBrowser(ctx context.Context, device string, open func(string) error) (user string, readOnly bool, err error) {
	c.mu.Lock()
	c.token, c.recheck = "", 0
	c.mu.Unlock()
	list, err := c.Providers(ctx)
	if err != nil {
		return "", false, err
	}
	if len(list) == 0 {
		return "", false, ErrNoSSO
	}
	verifier, err := secretWord()
	if err != nil {
		return "", false, err
	}
	state, err := secretWord()
	if err != nil {
		return "", false, err
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", false, err
	}
	got := make(chan string, 1)
	srv := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != "/" || q.Get("state") != state || q.Get("code") == "" {
			http.NotFound(rw, r)
			return
		}
		rw.Header().Set("Content-Type", "text/plain; charset=utf-8")
		io.WriteString(rw, "You can close this tab and return to FileDirector Sync.")
		select {
		case got <- q.Get("code"):
		default:
		}
	})}
	go srv.Serve(l)
	defer func() {
		t, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		srv.Shutdown(t)
		srv.Close()
	}()
	sum := sha256.Sum256([]byte(verifier))
	q := url.Values{"port": {strconv.Itoa(l.Addr().(*net.TCPAddr).Port)}, "challenge": {base64.RawURLEncoding.EncodeToString(sum[:])},
		"state": {state}, "device": {device}}
	if err := open(c.Server + "/api/sync/sso?" + q.Encode()); err != nil {
		return "", false, err
	}
	var code string
	select {
	case code = <-got:
	case <-ctx.Done():
		return "", false, errors.New("the sign-in in the browser was not finished")
	}
	body, _ := json.Marshal(map[string]string{"code": code, "verifier": verifier, "device": device})
	res, rd, err := c.send(ctx, "POST", "/api/sync/sso/token", body, map[string]string{"Content-Type": "application/json"})
	if err != nil {
		return "", false, err
	}
	defer rd.Close()
	if res.StatusCode != http.StatusOK {
		return "", false, readError(res, rd)
	}
	var env struct {
		Data struct {
			Token    string `json:"token"`
			User     string `json:"user"`
			ReadOnly bool   `json:"read_only"`
		}
	}
	if err := json.NewDecoder(rd).Decode(&env); err != nil || env.Data.Token == "" {
		return "", false, errors.New("that does not look like a filedir server")
	}
	c.setToken(env.Data.Token)
	return env.Data.User, env.Data.ReadOnly, nil
}

// OpenBrowser shows an address in the person's web browser.
func OpenBrowser(address string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", address)
	case "darwin":
		cmd = exec.Command("/usr/bin/open", address)
	default:
		cmd = exec.Command("xdg-open", address)
	}
	if err := cmd.Start(); err != nil {
		return errors.New("the web browser could not be opened: " + err.Error())
	}
	go cmd.Wait()
	return nil
}
