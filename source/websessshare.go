package main

import (
	"encoding/json"
	"net/http"

	"filedir/internal/core"
	"filedir/internal/web"
)

// peerWebSession is what a member does with another's message.
func (mg *Mgmt) peerWebSession(rw http.ResponseWriter, r *http.Request, caller core.ClusterPeer, body []byte) {
	var m web.SessMsg
	if json.Unmarshal(body, &m) != nil || m.Op == "" {
		core.JsonError(rw, http.StatusBadRequest, "bad request")
		return
	}
	w := mg.web.Load()
	if w == nil {
		core.JsonError(rw, http.StatusServiceUnavailable, "the web server is not running")
		return
	}
	b, _ := json.Marshal(w.SessionFromPeer(m))
	rw.Header().Set("Content-Type", "application/json")
	rw.Write(b)
}
