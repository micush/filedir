package engine

// The connection to the server.  It is kept from one pass to the next, so that a server with many clients does not
// make a new TLS handshake for each of them every time they ask.  One that stops answering is given up.

import (
	"io"
	"net/http"
	"sync"
	"time"
)

// idle is how long a connection is kept with nothing on it: longer than the longest wait between two passes, and
// shorter than the server keeps it.
const idle = 45 * time.Second

// link is shared by the clients that a Config makes.
type link struct {
	opt    TLSOptions
	server string

	mu   sync.Mutex
	hc   *http.Client
	used time.Time // by the clock on the wall, which goes on while a computer sleeps
}

func newLink(server string, opt TLSOptions) *link {
	return &link{server: server, opt: opt, hc: newHTTP(opt)}
}

func newHTTP(opt TLSOptions) *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = opt.config()
	tr.ResponseHeaderTimeout = 2 * time.Minute
	tr.MaxIdleConnsPerHost = MostParallel // files side by side keep their connections
	tr.IdleConnTimeout = idle
	return &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// get is what to make a request with.  What was open before a computer slept is likely gone.
func (l *link) get() *http.Client {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now().Round(0) // without the monotonic clock, which stands still in sleep
	if !l.used.IsZero() && now.Sub(l.used) > idle {
		l.renew()
	}
	l.used = now
	return l.hc
}

// drop gives up the connections of hc after a request on them failed.  Closing idle ones is not enough: over HTTP/2
// a request that was given up still counts as on the connection until the other end says so, and a dead one never does.
func (l *link) drop(hc *http.Client) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.hc == hc {
		l.renew()
	}
}

func (l *link) renew() {
	l.hc.CloseIdleConnections()
	l.hc = newHTTP(l.opt)
}

// failing reports a body that stops coming, unless the caller gave up.
type failing struct {
	r    io.Reader
	lost func()
}

func (f failing) Read(p []byte) (int, error) {
	n, err := f.r.Read(p)
	if err != nil && err != io.EOF {
		f.lost()
	}
	return n, err
}
