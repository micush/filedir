package engine

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// TLSOptions says how the server's certificate is checked.  The zero value checks it as a browser does.
type TLSOptions struct {
	Pin      string `json:"pin,omitempty"`      // trust exactly the certificate with this SHA-256 (hex), whoever signed it
	Insecure bool   `json:"insecure,omitempty"` // accept any certificate: whoever can intercept the connection can pose as the server
}

func (o TLSOptions) config() *tls.Config {
	c := &tls.Config{MinVersion: tls.VersionTLS12}
	switch {
	case o.Pin != "":
		want := strings.ToLower(strings.ReplaceAll(o.Pin, ":", ""))
		c.InsecureSkipVerify = true // the check below takes the place of the usual one
		c.VerifyConnection = func(s tls.ConnectionState) error {
			if len(s.PeerCertificates) == 0 || subtle.ConstantTimeCompare([]byte(fingerprint(s.PeerCertificates[0])), []byte(want)) != 1 {
				return errors.New("the server's certificate is not the one that was accepted")
			}
			return nil
		}
	case o.Insecure:
		c.InsecureSkipVerify = true
	}
	return c
}

func fingerprint(c *x509.Certificate) string {
	h := sha256.Sum256(c.Raw)
	return hex.EncodeToString(h[:])
}

// ServerCert connects to a server and reports its certificate, so that a person can be asked whether to pin it.
// trusted says the usual check passes, so there is nothing to ask.
func ServerCert(ctx context.Context, server string) (pin string, trusted bool, err error) {
	u, err := url.Parse(server)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return "", false, errors.New("the server address starts with https://")
	}
	host := u.Host
	if u.Port() == "" {
		host = net.JoinHostPort(u.Hostname(), "443")
	}
	d := tls.Dialer{Config: &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12}} // only to look: nothing is sent
	conn, err := d.DialContext(ctx, "tcp", host)
	if err != nil {
		return "", false, err
	}
	defer conn.Close()
	certs := conn.(*tls.Conn).ConnectionState().PeerCertificates
	if len(certs) == 0 {
		return "", false, errors.New("the server sent no certificate")
	}
	pool := x509.NewCertPool()
	for _, c := range certs[1:] {
		pool.AddCert(c)
	}
	_, verr := certs[0].Verify(x509.VerifyOptions{DNSName: u.Hostname(), Intermediates: pool})
	return fingerprint(certs[0]), verr == nil, nil
}

// ErrSignIn: the server wants the name and password again.
var ErrSignIn = errors.New("sign in again")

// ErrRefused: the server did not take the name and password.
var ErrRefused = errors.New("the name or password is wrong, or the account may not use files")

// apiError is an answer that is not a success.
type apiError struct {
	Code   int
	Msg    string
	Rev    *string
	Offset *int64
}

func (e *apiError) Error() string { return fmt.Sprintf("server: %d %s", e.Code, e.Msg) }

func isConflict(err error) bool {
	var e *apiError
	return errors.As(err, &e) && e.Code == http.StatusConflict
}

// Client talks to one server.
type Client struct {
	Server string // https://host[:port]

	mu      sync.Mutex
	token   string
	onToken func(string) // told when the server hands out a fresh token
	recheck time.Duration

	link   *link         // the connection
	answer time.Duration // how long a question that is answered at once may take
	sleep  func(context.Context, time.Duration) error
	tries  int
	stall  time.Duration // a transfer with nothing moving for this long is broken off
	chunk  int           // the most of a file in one request
	put    int           // a file up to this size goes up in one request
	canPut atomic.Bool   // and the server takes it that way
	canZip atomic.Bool   // and compressed
	plain  *atomic.Bool  // set: nothing is compressed; nil or unset: files are, where it helps

	upRate, downRate atomic.Int64 // bytes a second on the network, as last seen

	answered func(version string) // told what release the server says it is; "": it does not say
	up       *Limiter             // of the files' own bytes; nil: none
	down     *Limiter
}

// NewClient makes a client for server; token may be empty until SignIn.
func NewClient(server, token string, opt TLSOptions, onToken func(string)) *Client {
	return &Client{Server: strings.TrimRight(server, "/"), token: token, onToken: onToken,
		link: newLink(strings.TrimRight(server, "/"), opt), answer: 30 * time.Second,
		tries: 6, stall: time.Minute, chunk: 8 << 20, put: 1 << 20,
		sleep: func(ctx context.Context, d time.Duration) error {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(d):
				return nil
			}
		}}
}

// Token is the sign-in as it is now.
func (c *Client) Token() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.token
}

func (c *Client) setToken(t string) {
	c.mu.Lock()
	c.token = t
	f := c.onToken
	c.mu.Unlock()
	if f != nil {
		f(t)
	}
}

// sending is how long the bytes of a request may stand still, and how long the server then has to answer.
const sending = 5 * time.Minute

// stallReader breaks a request off when its body stops moving.
type stallReader struct {
	r     io.Reader
	timer *time.Timer
	d     time.Duration
}

func (s stallReader) Read(p []byte) (int, error) {
	s.timer.Reset(s.d)
	return s.r.Read(p)
}

// send makes one request.  The caller closes the body, which also ends the stall watch.
func (c *Client) send(ctx context.Context, method, path string, body []byte, hdr map[string]string) (*http.Response, io.ReadCloser, error) {
	outer := ctx
	ctx, cancel := context.WithCancel(ctx)
	wait := sending
	if method == "GET" && (strings.HasPrefix(path, "/api/sync/changes?") || path == "/api/sync/folders") {
		wait = c.answer // answered at once: a connection that says nothing is dead
	}
	timer := time.AfterFunc(wait, cancel)
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.Server+path, rd)
	if err != nil {
		cancel()
		return nil, nil, err
	}
	if t := c.Token(); t != "" {
		req.Header.Set("Authorization", "Bearer "+t)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	if len(body) > 0 {
		// a large piece on a slow line takes long: what ends it is standing still, not the time it takes
		req.GetBody = func() (io.ReadCloser, error) {
			var r io.Reader = bytes.NewReader(body)
			if strings.HasPrefix(path, "/api/sync/upload/") {
				r = c.up.through(ctx, r)
			}
			return io.NopCloser(stallReader{r, timer, sending}), nil
		}
		req.Body, _ = req.GetBody() // the length is already set, from the reader it replaces
	}
	hc := c.link.get()
	lost := func() {
		if outer.Err() == nil {
			c.link.drop(hc) // the next try is made on a new connection
		}
	}
	res, err := hc.Do(req)
	if err != nil {
		timer.Stop()
		cancel()
		lost()
		return nil, nil, err
	}
	if t := res.Header.Get("X-Filedir-Token"); t != "" {
		c.setToken(t)
	}
	timer.Reset(c.stall)
	return res, struct {
		io.Reader
		io.Closer
	}{failing{stallReader{res.Body, timer, c.stall}, lost}, closer(func() error { timer.Stop(); err := res.Body.Close(); cancel(); return err })}, nil
}

type closer func() error

func (f closer) Close() error { return f() }

func readError(res *http.Response, body io.Reader) error {
	e := &apiError{Code: res.StatusCode, Msg: http.StatusText(res.StatusCode)}
	var in struct {
		Error  string
		Rev    *string
		Offset *int64
	}
	if json.NewDecoder(io.LimitReader(body, 1<<16)).Decode(&in) == nil {
		if in.Error != "" {
			e.Msg = in.Error
		}
		e.Rev, e.Offset = in.Rev, in.Offset
	}
	if res.StatusCode == http.StatusUnauthorized {
		return ErrSignIn
	}
	return e
}

// retry runs f until it succeeds, fails for good, or has been tried often enough: a network that drops and a server
// that says it is busy are waited out, longer each time.
func (c *Client) retry(ctx context.Context, f func() (wait time.Duration, err error)) error {
	pause := time.Second
	for i := 1; ; i++ {
		wait, err := f()
		if err == nil || ctx.Err() != nil || i >= c.tries || !passing(err) {
			return err
		}
		if wait < pause {
			wait = pause
		}
		if err := c.sleep(ctx, wait); err != nil {
			return err
		}
		pause = min(pause*2, 30*time.Second)
	}
}

// passing says an error may be gone on a later try.
func passing(err error) bool {
	if errors.Is(err, ErrSignIn) || errors.Is(err, errLocal) {
		return false
	}
	var e *apiError
	if errors.As(err, &e) {
		return e.Code == 429 || e.Code == 502 || e.Code == 503 || e.Code == 504
	}
	var certErr *tls.CertificateVerificationError
	return !errors.As(err, &certErr) && !strings.Contains(err.Error(), "not the one that was accepted")
}

// errLocal marks a failure on this computer, which the network has nothing to do with.
var errLocal = errors.New("on this computer")

func local(err error) error { return fmt.Errorf("%w: %w", errLocal, err) }

func retryAfter(res *http.Response) time.Duration {
	n, _ := strconv.Atoi(res.Header.Get("Retry-After"))
	return time.Duration(min(n, 600)) * time.Second
}

// call sends JSON (in nil: none) and reads the data of the answer into out.
func (c *Client) call(ctx context.Context, method, path string, in, out any) error {
	var body []byte
	hdr := map[string]string{}
	if in != nil {
		body, _ = json.Marshal(in)
		hdr["Content-Type"] = "application/json"
	}
	return c.retry(ctx, func() (time.Duration, error) {
		res, rd, err := c.send(ctx, method, path, body, hdr)
		if err != nil {
			return 0, err
		}
		defer rd.Close()
		if res.StatusCode != http.StatusOK {
			return retryAfter(res), readError(res, rd)
		}
		env := struct{ Data any }{Data: out}
		return 0, json.NewDecoder(rd).Decode(&env)
	})
}

// SignIn trades name and password for a token.  It is not tried again by itself: a repeated wrong password locks the
// address out.
func (c *Client) SignIn(ctx context.Context, user, password, device string) (readOnly bool, err error) {
	c.mu.Lock()
	c.token = "" // not handed to onToken: nothing is stored until a sign-in succeeds
	c.mu.Unlock()
	body, _ := json.Marshal(map[string]string{"username": user, "password": password, "device": device})
	res, rd, err := c.send(ctx, "POST", "/api/sync/token", body, map[string]string{"Content-Type": "application/json"})
	if err != nil {
		return false, err
	}
	defer rd.Close()
	if res.StatusCode == http.StatusNotFound {
		return false, errors.New("there is no filedir files site at this address")
	}
	if res.StatusCode != http.StatusOK {
		e := readError(res, rd)
		if res.StatusCode == http.StatusUnauthorized {
			return false, ErrRefused
		}
		return false, e
	}
	var env struct {
		Data struct {
			Token    string `json:"token"`
			ReadOnly bool   `json:"read_only"`
			Recheck  int    `json:"recheck_seconds"`
		}
	}
	if err := json.NewDecoder(rd).Decode(&env); err != nil || env.Data.Token == "" {
		return false, errors.New("that does not look like a filedir server")
	}
	c.mu.Lock()
	c.recheck = time.Duration(env.Data.Recheck) * time.Second
	c.mu.Unlock()
	c.setToken(env.Data.Token)
	return env.Data.ReadOnly, nil
}

// Recheck is how long the last SignIn lasts when the server has to see the password again after it; 0 when the
// sign-in stays.
func (c *Client) Recheck() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.recheck
}

// SignOut takes the token back.
func (c *Client) SignOut(ctx context.Context) error {
	err := c.call(ctx, "POST", "/api/sync/signout", nil, nil)
	if err == nil {
		c.setToken("")
	}
	return err
}

// Folder is a folder the server offers.
type Folder struct {
	ID        string   `json:"id"`
	Ignore    []string `json:"ignore"`
	MaxFileMB int      `json:"max_file_mb"`
	// The account's own private folder: Owner names the account, Used and Limit are in bytes.
	Private bool   `json:"private"`
	Owner   string `json:"owner"`
	Used    int64  `json:"used"`
	Limit   int64  `json:"limit"`
}

// Folders lists the server's folders and says whether this account only looks.
func (c *Client) Folders(ctx context.Context) ([]Folder, bool, error) {
	var d struct {
		Folders  []Folder `json:"folders"`
		ReadOnly bool     `json:"read_only"`
		Put      bool     `json:"put"`
		Gzip     bool     `json:"gzip"`
		Version  string   `json:"version"`
	}
	err := c.call(ctx, "GET", "/api/sync/folders", nil, &d)
	if err == nil {
		c.canPut.Store(d.Put)
		c.canZip.Store(d.Gzip)
		if c.answered != nil {
			c.answered(d.Version)
		}
	}
	return d.Folders, d.ReadOnly, err
}

type change struct {
	Name    string `json:"path"`
	Dir     bool   `json:"dir"`
	Size    int64  `json:"size"`
	Rev     string `json:"rev"`
	Deleted bool   `json:"deleted"`
}

type changePage struct {
	Entries []change `json:"entries"`
	Cursor  string   `json:"cursor"`
	More    bool     `json:"more"`
	Reset   bool     `json:"reset"`
}

func (c *Client) changes(ctx context.Context, folder, under, cursor string) (p changePage, err error) {
	q := url.Values{"folder": {folder}, "cursor": {cursor}}
	if under != "" {
		q.Set("path", under)
	}
	err = c.call(ctx, "GET", "/api/sync/changes?"+q.Encode(), nil, &p)
	return p, err
}

// download fetches a file at revision rev into part, going on from what part already holds.
func (c *Client) download(ctx context.Context, folder, name, rev, part string) error {
	q := url.Values{"folder": {folder}, "path": {name}}
	get := func() (time.Duration, error) {
		f, err := os.OpenFile(part, os.O_CREATE|os.O_WRONLY, 0o600) // no O_APPEND: Windows cannot shorten such a file
		if err != nil {
			return 0, local(err)
		}
		defer f.Close()
		have, err := f.Seek(0, io.SeekEnd)
		if err != nil {
			return 0, local(err)
		}
		hdr := map[string]string{"If-Match": `"` + rev + `"`}
		if have > 0 {
			hdr["Range"] = "bytes=" + strconv.FormatInt(have, 10) + "-"
		}
		path := "/api/sync/file?" + q.Encode()
		if c.compresses(&c.downRate) {
			// asked for both ways: a server that does not know the parameter sends the file as it is
			path += "&gzip=1"
			hdr["Accept-Encoding"] = "gzip"
		}
		start := time.Now()
		res, rd, err := c.send(ctx, "GET", path, nil, hdr)
		if err != nil {
			return 0, err
		}
		defer rd.Close()
		switch res.StatusCode {
		case http.StatusOK:
			if err := f.Truncate(0); err != nil {
				return 0, local(err)
			}
			if _, err := f.Seek(0, io.SeekStart); err != nil {
				return 0, local(err)
			}
		case http.StatusPartialContent:
		case http.StatusRequestedRangeNotSatisfiable:
			return 0, nil // all here already: the check below says whether it is right
		default:
			return retryAfter(res), readError(res, rd)
		}
		sent := &tally{r: c.down.through(ctx, rd)} // the limit is on what crosses the network
		var body io.Reader = sent
		if res.Header.Get("Content-Encoding") == "gzip" {
			if body, err = gzip.NewReader(body); err != nil {
				return 0, err
			}
		}
		n, err := io.Copy(f, body)
		if err != nil {
			return 0, err
		}
		timed(&c.downRate, n, sent.n, start)
		return 0, f.Sync()
	}
	// tries are counted from the last time something arrived: a poor line gets a big file across in many pieces
	size := func() int64 {
		if st, err := os.Stat(part); err == nil {
			return st.Size()
		}
		return 0
	}
	var err error
	for {
		had := size()
		if err = c.retry(ctx, get); err == nil || ctx.Err() != nil || !passing(err) || size() <= had {
			break
		}
	}
	if err != nil {
		var e *apiError
		if errors.As(err, &e) && (e.Code == http.StatusPreconditionFailed || e.Code == http.StatusNotFound) {
			os.Remove(part)
			return errMoved
		}
		return err
	}
	got, _, err := revOfFile(part)
	if err != nil {
		return local(err)
	}
	if got != rev {
		os.Remove(part)
		return errMoved
	}
	return nil
}

// errMoved: the file changed on one side while it was being moved; the next pass sees to it.
var errMoved = errors.New("it changed while it was on its way")

// putFile sends a whole small file in one request.  buf is as long as the file is to be.
func (c *Client) putFile(ctx context.Context, folder, name string, f *os.File, buf []byte, base, rev string) error {
	if n, err := f.ReadAt(buf, 0); n < len(buf) {
		if err == nil || err == io.EOF {
			return errMoved // it got shorter
		}
		return local(err)
	}
	q := url.Values{"folder": {folder}, "path": {name}, "base": {base}, "rev": {rev}}
	route, body := "put", buf
	if z := c.pack(buf); z != nil {
		route, body = "zput", z
		q.Set("size", strconv.Itoa(len(buf)))
	}
	res, rd, err := c.send(ctx, "POST", "/api/sync/upload/"+route+"?"+q.Encode(), body, map[string]string{"Content-Type": "application/octet-stream"})
	if err != nil {
		return err
	}
	defer rd.Close()
	if route == "zput" && noRoute(res) {
		c.canZip.Store(false)
		return c.putFile(ctx, folder, name, f, buf, base, rev)
	}
	if res.StatusCode != http.StatusOK {
		return readError(res, rd)
	}
	var env struct{ Data struct{ Rev string } }
	if err := json.NewDecoder(rd).Decode(&env); err != nil {
		return err
	}
	if env.Data.Rev != rev {
		return errors.New("the server did not say the file arrived")
	}
	return nil
}

// SetCompress turns compression off or on again; a client starts with it on.
func (c *Client) SetCompress(on bool) {
	if c.plain == nil {
		c.plain = new(atomic.Bool)
	}
	c.plain.Store(!on)
}

// pack is b compressed, or nil when it is to go as it is.
func (c *Client) pack(b []byte) []byte {
	if !c.canZip.Load() || !c.compresses(&c.upRate) {
		return nil
	}
	return packed(b)
}

// noRoute: the node that answered does not know the request; it has not been updated.
func noRoute(res *http.Response) bool {
	return res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusMethodNotAllowed
}

// upload sends the file at src (at revision rev) over base.
func (c *Client) upload(ctx context.Context, folder, name, src string, size int64, base, rev string) error {
	f, err := os.Open(src)
	if err != nil {
		return local(err)
	}
	defer f.Close()
	buf := make([]byte, min(int64(c.chunk), max(size, 1)))
	lost, furthest := 0, int64(0)
	whole := size <= int64(c.put)
	for {
		if whole && c.canPut.Load() {
			err = c.putFile(ctx, folder, name, f, buf[:size], base, rev)
			var e *apiError
			switch {
			case err == nil:
				return nil
			case errors.As(err, &e) && e.Code == http.StatusUnprocessableEntity:
				return errMoved // the file changed while it was read
			case errors.As(err, &e) && (e.Code == http.StatusNotFound || e.Code == http.StatusMethodNotAllowed):
				c.canPut.Store(false) // another node, not yet updated: send it in pieces
				continue
			}
			if lost++; !passing(err) || lost >= c.tries || ctx.Err() != nil {
				return err
			}
			if err := c.sleep(ctx, time.Duration(lost)*time.Second); err != nil {
				return err
			}
			whole = false // on a line that breaks off, go on from what arrived
			continue
		}
		var b struct {
			ID     string `json:"id"`
			Offset int64  `json:"offset"`
			Done   bool   `json:"done"`
		}
		err = c.call(ctx, "POST", "/api/sync/upload/begin", map[string]any{"folder": folder, "path": name, "size": size, "base": base, "rev": rev}, &b)
		if err != nil || b.Done {
			return err
		}
		off := b.Offset
		if off > furthest { // a try that broke off still got somewhere
			furthest, lost = off, 0
		}
		for off < size && err == nil {
			n, rerr := f.ReadAt(buf[:min(int64(len(buf)), size-off)], off)
			if n == 0 {
				if rerr == nil || rerr == io.EOF {
					return errMoved // it got shorter
				}
				return local(rerr)
			}
			var res *http.Response
			var rd io.ReadCloser
			start := time.Now()
			route, body := "chunk", buf[:n]
			if z := c.pack(body); z != nil {
				route, body = "zchunk", z
			}
			res, rd, err = c.send(ctx, "POST", "/api/sync/upload/"+route+"?id="+b.ID+"&offset="+strconv.FormatInt(off, 10), body, map[string]string{"Content-Type": "application/octet-stream"})
			if err != nil {
				break
			}
			if route == "zchunk" && noRoute(res) {
				c.canZip.Store(false) // (or it does not know the upload: then beginning again, below, sets it right)
			}
			var env struct{ Data struct{ Offset int64 } }
			if res.StatusCode != http.StatusOK {
				err = readError(res, rd)
			} else if err = json.NewDecoder(rd).Decode(&env); err == nil {
				if env.Data.Offset <= off {
					err = errors.New("the upload does not advance")
				}
				timed(&c.upRate, env.Data.Offset-off, int64(len(body)), start)
				off = env.Data.Offset
				lost = 0
			}
			rd.Close()
		}
		if err == nil {
			err = c.call(ctx, "POST", "/api/sync/upload/finish", map[string]string{"id": b.ID}, nil)
		}
		if err == nil {
			return nil
		}
		var e *apiError
		if errors.As(err, &e) && e.Code == http.StatusUnprocessableEntity {
			return errMoved // the file changed while it was read
		}
		// an upload this node does not know, or one that is at another place, is begun again
		again := passing(err) || errors.As(err, &e) && (e.Code == http.StatusNotFound || e.Code == http.StatusMethodNotAllowed || e.Code == http.StatusConflict && e.Offset != nil)
		if lost++; !again || lost >= c.tries || ctx.Err() != nil {
			return err
		}
		if err := c.sleep(ctx, time.Duration(lost)*time.Second); err != nil {
			return err
		}
	}
}
