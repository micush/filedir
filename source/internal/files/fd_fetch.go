package files

import (
	"context"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// Upload from URL: the node fetches a file from a web address into the folder the person is in.  Only http and https; the address the
// connection really goes to (after the name is resolved, and after every redirect) must not be this host or a link-local address, so a
// pasted URL cannot be used to reach what only the node itself can (its own services, a cloud metadata address).  Private network
// addresses are allowed: fetching from a server on the same network is the point.

const fdFetchMaxRedirects = 5

// fdFetchBlocked says whether the node refuses to connect to ip.  A variable so that a test can reach a server on loopback.
var FdFetchBlocked = func(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsLoopback() || ip.IsUnspecified() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast()
}

func FdFetchClient() *http.Client {
	d := &net.Dialer{
		Timeout: 20 * time.Second,
		Control: func(network, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}
			ip, err := netip.ParseAddr(host)
			if err != nil || FdFetchBlocked(ip) {
				return errors.New("that address is not one the node may fetch from")
			}
			return nil
		},
	}
	return &http.Client{
		Transport: &http.Transport{DialContext: d.DialContext, TLSHandshakeTimeout: 20 * time.Second, ResponseHeaderTimeout: 60 * time.Second, DisableCompression: true},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > fdFetchMaxRedirects {
				return errors.New("too many redirects")
			}
			if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
				return errors.New("redirected to something that is not http or https")
			}
			return nil
		},
	}
}

// fdFetchName is the file name a fetched file is given: the one the server names, else the last part of the address.
func FdFetchName(u *url.URL, disp string) string {
	if _, p, err := mime.ParseMediaType(disp); err == nil {
		if n := path.Base(strings.ReplaceAll(p["filename"], "\\", "/")); n != "" && n != "." && n != "/" {
			return n
		}
	}
	if n := path.Base(u.Path); n != "" && n != "." && n != "/" {
		if un, err := url.PathUnescape(n); err == nil {
			return un
		}
		return n
	}
	return "download"
}

// fdFetchJob is one fetch in progress: it goes on after the request that started it has been answered, and the page asks how far it is.
type FdFetchJob struct {
	Id, User, Dest, Host string             `json:"-"`
	Total                int64              `json:"-"` // from Content-Length; -1 when the server did not say
	Received             atomic.Int64       `json:"-"`
	Mu                   sync.Mutex         `json:"-"`
	State                string             `json:"-"` // running, done, failed or cancelled
	Err                  string             `json:"-"`
	Size                 int64              `json:"-"`
	Ended                time.Time          `json:"-"`
	Cancel               context.CancelFunc `json:"-"`
}

var (
	FdFetchMu   sync.Mutex
	FdFetchJobs = map[string]*FdFetchJob{}
)

const FdFetchMaxRunning = 4

// fdFetchGC forgets the jobs that ended more than ten minutes ago; the caller holds fdFetchMu.
func FdFetchGC() {
	for id, j := range FdFetchJobs {
		j.Mu.Lock()
		old := j.State != "running" && time.Since(j.Ended) > 10*time.Minute
		j.Mu.Unlock()
		if old {
			delete(FdFetchJobs, id)
		}
	}
}

type FdCountReader struct {
	R io.Reader     `json:"-"`
	N *atomic.Int64 `json:"-"`
}

func (c FdCountReader) Read(p []byte) (int, error) {
	n, err := c.R.Read(p)
	c.N.Add(int64(n))
	return n, err
}

func FdFetchJobOf(id, user string) *FdFetchJob {
	FdFetchMu.Lock()
	defer FdFetchMu.Unlock()
	if j := FdFetchJobs[id]; j != nil && j.User == user {
		return j
	}
	return nil
}

// fdFetchErr is the reason a fetch failed, without the address the node tried to reach.
func FdFetchErr(err error) string {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	return err.Error()
}
