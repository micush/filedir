package web

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"

	"filedir/internal/core"
)

// A sync sign-in is a signed token that any node accepts without keeping anything about it.  Taking one back is
// therefore a list of its own: "u:name" (all of an account's tokens) or "d:id" (one computer's) and since when.
// The list only grows and two lists are joined by keeping the later time for each, so nodes can exchange it in any
// order.  Each node keeps it in a file.

const (
	syncRevokedFile = "sync-revoked.json"
	syncRevokedAge  = time.Minute // how old a node's knowledge of the others' lists may be when it takes a token
)

type syncRevoked struct {
	mu     sync.Mutex
	loaded bool
	m      map[string]int64
	asked  time.Time
}

// revokeShare carries the list to the other nodes and brings theirs back.
type revokeShare interface {
	Revoked(mine map[string]int64) []map[string]int64
}

func (s *syncRevoked) loadLocked(dir string) {
	if s.loaded {
		return
	}
	s.loaded, s.m = true, map[string]int64{}
	if dir == "" {
		return
	}
	if b, err := os.ReadFile(filepath.Join(dir, syncRevokedFile)); err == nil {
		if err := json.Unmarshal(b, &s.m); err != nil || s.m == nil {
			core.Warnf("web: sync: %s cannot be read; sign-ins taken back before are accepted again: %v", syncRevokedFile, err)
			s.m = map[string]int64{}
		}
	}
}

// merge joins in into the list, keeps it, and returns a copy of the whole.
func (s *syncRevoked) merge(dir string, in map[string]int64) map[string]int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked(dir)
	changed := false
	for k, t := range in {
		if t > s.m[k] && len(k) < 300 {
			s.m[k], changed = t, true
		}
	}
	if changed && dir != "" {
		b, _ := json.Marshal(s.m)
		p := filepath.Join(dir, syncRevokedFile)
		if err := core.WriteAtomic(p, b, 0o600); err != nil {
			core.Warnf("web: sync: cannot keep the list of sign-ins taken back: %v", err)
		}
	}
	out := make(map[string]int64, len(s.m))
	for k, t := range s.m {
		out[k] = t
	}
	return out
}

func (w *WebServer) revokeSync(key string) {
	all := w.syncRev.merge(w.StateDir, map[string]int64{key: time.Now().Unix()})
	w.syncSeen.clear()
	if sh, ok := w.Share.(revokeShare); ok {
		go sh.Revoked(all)
	}
}

// syncIsRevoked says whether a token of this account and computer, first issued at born, was taken back.  The other
// nodes are asked for their lists when that was last done a while ago: a node that was down catches up first.
func (w *WebServer) syncIsRevoked(user, device string, born int64) bool {
	s := &w.syncRev
	s.mu.Lock()
	ask := time.Since(s.asked) > syncRevokedAge
	if ask {
		s.asked = time.Now()
	}
	s.mu.Unlock()
	all := w.syncRev.merge(w.StateDir, nil)
	if sh, ok := w.Share.(revokeShare); ask && ok {
		for _, theirs := range sh.Revoked(all) {
			all = w.syncRev.merge(w.StateDir, theirs)
		}
	}
	u, d := all["u:"+user], all["d:"+device]
	return u != 0 && u >= born || d != 0
}

func (c *clusterShare) Revoked(mine map[string]int64) []map[string]int64 {
	peers := c.peers()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	ch := make(chan map[string]int64, len(peers))
	for _, p := range peers {
		go func(p core.ClusterPeer) {
			var out sessReply
			if err := c.cl.Call(ctx, p, "POST", "/cluster/websession", SessMsg{Op: "revoked", Revoked: mine}, &out, 3*time.Second); err != nil {
				out.Revoked = nil
			}
			ch <- out.Revoked
		}(p)
	}
	var all []map[string]int64
	for range peers {
		if m := <-ch; m != nil {
			all = append(all, m)
		}
	}
	return all
}
