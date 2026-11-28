package core

import (
	"net/http"
)

// PeerHandler answers a signed request from another node.
type PeerHandler func(rw http.ResponseWriter, r *http.Request, caller ClusterPeer, body []byte)
