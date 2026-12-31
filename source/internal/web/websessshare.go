package web

import (
	"context"
	"sync"
	"time"

	"filedir/internal/cluster"
	"filedir/internal/core"
)

// Sessions of the files site are the same on every node.  The site is served on the gateways' addresses, so a person's next request may
// be answered by any node: the one that was serving them fails, the election moves the VIP, or an anycast route changes.  A session
// is therefore sent to the other members, over the signed and pinned cluster channel, when it is made, ended, or changes who may do
// what, and its activity is passed on at most every sessTouchEvery so the idle time holds everywhere.  A node that gets a cookie it
// does not know asks the others for it before it turns the person away, so a node that missed a message (it was down, it has just
// joined) still serves them.  What travels is the session's record: the SHA-256 of the cookie (never the cookie), the user, the CSRF
// token and the times.  The management GUI's sessions are not shared: an administrator works on one node's address.
//
// A session that is ended is remembered on each node for as long as it could have lived (dead), so a message that arrives late does
// not bring it back.  That memory is not kept over a restart: a node that was down when a person signed out still has the session,
// and passes it on again if the person's old cookie is used there before it runs out.

const (
	sessTouchEvery = 20 * time.Second
	missedFor      = 30 * time.Second
	fetchRate      = 20.0 // asks of the other nodes per second, for cookies this node does not know (so made-up cookies cannot make the cluster busy)
	FetchBurst     = 40.0
)

// sessionShare carries sessions to and from the other nodes.
type sessionShare interface {
	Put(rec SessionRec)
	Del(key string)
	Get(key string) *SessionRec // the record of a session, from any node that has it; nil when none does
}

type SessMsg struct {
	Op  string      `json:"op"` // put, del or get
	Rec *SessionRec `json:"rec,omitempty"`
	Key string      `json:"key,omitempty"`
	// Revoked: sync sign-ins taken back (syncrevoke.go), with op "revoked"
	Revoked map[string]int64 `json:"revoked,omitempty"`
}

type sessReply struct {
	Rec     *SessionRec      `json:"rec,omitempty"`
	Revoked map[string]int64 `json:"revoked,omitempty"`
}

// clusterShare is the real thing: the members of the management cluster.
type clusterShare struct{ cl *cluster.Cluster }

func (c *clusterShare) peers() []core.ClusterPeer {
	if c.cl == nil || !c.cl.Enabled() {
		return nil
	}
	return c.cl.Snapshot().Peers
}

func (c *clusterShare) tell(m SessMsg) {
	var wg sync.WaitGroup
	for _, p := range c.peers() {
		wg.Add(1)
		go func(p core.ClusterPeer) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := c.cl.Call(ctx, p, "POST", "/cluster/websession", m, nil, 5*time.Second); err != nil {
				core.Debugf("web: files: session %s to %s: %v", m.Op, p.Addr, err)
			}
		}(p)
	}
	wg.Wait()
}

func (c *clusterShare) Put(rec SessionRec) { c.tell(SessMsg{Op: "put", Rec: &rec}) }
func (c *clusterShare) Del(key string)     { c.tell(SessMsg{Op: "del", Key: key}) }

func (c *clusterShare) Get(key string) *SessionRec {
	peers := c.peers()
	if len(peers) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	ch := make(chan *SessionRec, len(peers))
	for _, p := range peers {
		go func(p core.ClusterPeer) {
			var out sessReply
			if err := c.cl.Call(ctx, p, "POST", "/cluster/websession", SessMsg{Op: "get", Key: key}, &out, 3*time.Second); err != nil {
				out.Rec = nil
			}
			ch <- out.Rec
		}(p)
	}
	for range peers {
		if r := <-ch; r != nil {
			return r // the first node that has it
		}
	}
	return nil
}

// ── this node's side ──

// recOfLocked is the record of a session (w.mu held).
func (w *WebServer) recOfLocked(key string, s *core.Session) SessionRec {
	return SessionRec{Key: key, User: s.User, CSRF: s.Csrf, Created: s.Created.Unix(), Last: s.Last.Unix(), RO: s.ReadOnly, IP: s.Ip, SSO: s.Sso, SSOProv: s.SsoProv, LDAP: s.Ldap, Site: s.Site}
}

// shareOut runs fn against the sharing, if there is one.
func (w *WebServer) shareOut(fn func(sessionShare)) {
	if w.Share != nil {
		fn(w.Share)
	}
}

// pushSession sends one session to the other nodes and waits for them (briefly: a node that does not answer is given up on).
func (w *WebServer) pushSession(key string) {
	w.Mu.Lock()
	s := w.Sessions[key]
	if s == nil || s.Site != core.SiteFiles {
		w.Mu.Unlock()
		return
	}
	rec := w.recOfLocked(key, s)
	w.Mu.Unlock()
	w.shareOut(func(sh sessionShare) { sh.Put(rec) })
}

func validSessKey(k string) bool {
	if len(k) != 64 {
		return false
	}
	for _, c := range k {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// validToken says whether a cookie value has the shape randToken makes.
func validToken(t string) bool {
	if len(t) != 43 {
		return false
	}
	for _, c := range t {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

// fetchAllow is the limit on asking the other nodes for a cookie this one does not know.
func (w *WebServer) fetchAllow() bool {
	w.fetchMu.Lock()
	defer w.fetchMu.Unlock()
	now := time.Now()
	if w.fetchAt.IsZero() {
		w.fetchTk = FetchBurst
	} else {
		w.fetchTk = min(FetchBurst, w.fetchTk+now.Sub(w.fetchAt).Seconds()*fetchRate)
	}
	w.fetchAt = now
	if w.fetchTk < 1 {
		return false
	}
	w.fetchTk--
	return true
}

// pullSession asks the other nodes for the session a cookie belongs to, and keeps it if one has it.
func (w *WebServer) pullSession(tok, key string) *core.Session {
	if w.Share == nil || !validToken(tok) {
		return nil
	}
	w.Mu.Lock()
	if t, ok := w.missed[key]; ok && time.Since(t) < missedFor {
		w.Mu.Unlock()
		return nil
	}
	if _, gone := w.dead[key]; gone {
		w.Mu.Unlock()
		return nil
	}
	w.Mu.Unlock()
	if !w.fetchAllow() {
		return nil
	}
	rec := w.Share.Get(key)
	if rec == nil || rec.Key != key || !w.installSession(*rec) {
		w.Mu.Lock()
		if len(w.missed) > 4096 {
			w.missed = map[string]time.Time{}
		}
		w.missed[key] = time.Now()
		w.Mu.Unlock()
		return nil
	}
	w.Mu.Lock()
	s := w.Sessions[key]
	w.Mu.Unlock()
	if s != nil {
		core.Infof("web: files: the session of %q was taken over from another node", s.User)
		w.SaveSessions()
	}
	return s
}

// installSession takes a session another node sent.  It is checked as if a stranger had sent it, and what is already here is only brought
// up to date: the later activity wins, and a session this node ended is not brought back.  The group is looked at again on first use.
func (w *WebServer) installSession(r SessionRec) bool {
	if r.Site != core.SiteFiles || !validSessKey(r.Key) || !validUsername(r.User) || r.CSRF == "" || len(r.CSRF) > 128 || len(r.SSOProv) > 128 {
		return false
	}
	now := time.Now()
	created, last := time.Unix(r.Created, 0), time.Unix(r.Last, 0)
	if created.After(now.Add(cluster.ClockSkew)) || now.Sub(created) > SessionMaxAge || now.Sub(last) > w.Policy.Load().SessionIdle() {
		return false
	}
	if last.After(now) {
		last = now
	}
	w.Mu.Lock()
	defer w.Mu.Unlock()
	if _, gone := w.dead[r.Key]; gone {
		return false
	}
	if s := w.Sessions[r.Key]; s != nil {
		if s.Site != core.SiteFiles || s.User != r.User {
			return false
		}
		if last.After(s.Last) {
			s.Last, s.ReadOnly = last, r.RO
		}
		return true
	}
	// how the person signed in travels with the session: the node that takes it over rechecks the group the same way (a directory or
	// single sign-on user has no account here to look up, and would otherwise be ended as "no longer in the group")
	w.Sessions[r.Key] = &core.Session{User: r.User, Csrf: r.CSRF, Created: created, Last: last, ReadOnly: r.RO, Ip: r.IP, Site: core.SiteFiles, Key: r.Key, Pushed: now,
		Ldap: r.LDAP, Sso: r.SSO, SsoProv: r.SSOProv}
	return true
}

// sessionFromPeer answers another node's message.
func (w *WebServer) SessionFromPeer(m SessMsg) sessReply {
	switch m.Op {
	case "revoked":
		return sessReply{Revoked: w.syncRev.merge(w.StateDir, m.Revoked)}
	case "put":
		if m.Rec != nil && w.installSession(*m.Rec) {
			w.SaveSessions()
		}
	case "del":
		if validSessKey(m.Key) {
			w.Mu.Lock()
			if s := w.Sessions[m.Key]; s == nil || s.Site == core.SiteFiles {
				delete(w.Sessions, m.Key)
				w.dead[m.Key] = time.Now()
			}
			w.Mu.Unlock()
			w.SaveSessions()
		}
	case "get":
		if !validSessKey(m.Key) {
			return sessReply{}
		}
		now := time.Now()
		w.Mu.Lock()
		defer w.Mu.Unlock()
		if s := w.Sessions[m.Key]; s != nil && s.Site == core.SiteFiles && now.Sub(s.Created) <= SessionMaxAge && now.Sub(s.Last) <= w.Policy.Load().SessionIdle() {
			r := w.recOfLocked(m.Key, s)
			return sessReply{Rec: &r}
		}
	}
	return sessReply{}
}
