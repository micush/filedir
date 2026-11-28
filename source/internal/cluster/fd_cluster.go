package cluster

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"filedir/internal/core"
)

// applyFileListener starts the file transfer listener (c.mu is held).  It has its own port so that bulk transfers do not share the
// cluster's control channel; it uses the same node identity and the same signed requests.
func (c *Cluster) applyFileListener(cert tls.Certificate) {
	if c.fsrv != nil && c.flisten == c.cfg.FileListen {
		return
	}
	c.stopFileListener()
	ln, err := net.Listen("tcp", c.cfg.FileListen)
	if err != nil {
		core.Errorf("cluster: cannot listen for file transfer on %s: %v", c.cfg.FileListen, err)
		return
	}
	mux := http.NewServeMux()
	c.registerFileRoutes(mux)
	srv := &http.Server{
		ErrorLog: log.New(io.Discard, "", 0), Handler: mux, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second,
		WriteTimeout: 4 * time.Minute, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10,
		TLSConfig: &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12, ClientAuth: tls.RequestClientCert},
	}
	c.fsrv, c.flisten = srv, c.cfg.FileListen
	go func() {
		if err := srv.ServeTLS(ln, "", ""); err != nil && !errors.Is(err, http.ErrServerClosed) {
			core.Errorf("cluster: file transfer listener stopped: %v", err)
		}
	}()
	core.Infof("cluster: file transfer listening on %s", c.cfg.FileListen)
}

// stopFileListener closes it (c.mu is held, or the cluster is stopping).
func (c *Cluster) stopFileListener() {
	if c.fsrv == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	c.fsrv.Shutdown(ctx)
	cancel()
	c.fsrv, c.flisten = nil, ""
}

// fileAddr is the file transfer address of a peer's cluster address: the same host, the file port.
func (c *Cluster) fileAddr(peer core.ClusterPeer, addr string) string {
	h, _, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	if peer.FilePort > 0 {
		return net.JoinHostPort(h, strconv.Itoa(peer.FilePort))
	}
	c.Mu.Lock()
	fl := c.cfg.FileListen
	c.Mu.Unlock()
	_, p, err := net.SplitHostPort(fl)
	if err != nil {
		p = strconv.Itoa(core.DefaultFilePort)
	}
	return net.JoinHostPort(h, p)
}

// callFiles talks to a peer's file transfer port, trying the addresses it is known by like callRaw does.
func (c *Cluster) CallFiles(ctx context.Context, peer core.ClusterPeer, path string, body []byte, onBody func(io.Reader) error, timeout time.Duration) error {
	var errs []string
	addrs := c.AddrsFor(peer)
	for _, a := range addrs {
		err := c.callAddrWith(true, ctx, c.fileAddr(peer, a), peer, "POST", path, body, onBody, timeout, nil)
		if err == nil {
			c.noteGoodAddr(peer, a)
			return nil
		}
		var pe *PeerError
		if errors.As(err, &pe) || ctx.Err() != nil || len(addrs) == 1 {
			return err
		}
		errs = append(errs, a+": "+err.Error())
	}
	return errors.New(strings.Join(errs, "; "))
}

// SetFileRoutes gives the handlers of the file transfer port (path -> handler), before the port is opened.
func (c *Cluster) SetFileRoutes(routes map[string]core.PeerHandler) {
	c.Mu.Lock()
	c.fileRoutes = routes
	c.Mu.Unlock()
}

// SetRoutes gives the handlers the layers above this one answer on the cluster port ("POST /cluster/proxy" -> handler), before the
// port is opened.
func (c *Cluster) SetRoutes(routes map[string]core.PeerHandler) {
	c.Mu.Lock()
	c.routes = routes
	c.Mu.Unlock()
}

// registerFileRoutes sends the file transfer port's requests to the file sync's handlers, looked up when each comes (the file sync
// may give them after the port is open).
func (c *Cluster) registerFileRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /cluster/files/", c.peerAuth(func(rw http.ResponseWriter, r *http.Request, caller core.ClusterPeer, body []byte) {
		c.Mu.Lock()
		h := c.fileRoutes[r.URL.Path]
		c.Mu.Unlock()
		if h == nil {
			core.JsonError(rw, http.StatusNotFound, "not found")
			return
		}
		h(rw, r, caller, body)
	}))
}
