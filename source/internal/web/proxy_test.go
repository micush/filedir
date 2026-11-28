package web

import (
	"testing"
)

// Monitor ▸ Log asks the node picked in the top bar: its call must be relayable.  /api/logs (the log collector's, gone) is not.
func TestProxyRelaysLogCalls(t *testing.T) {
	if err := ProxyAllowed("GET", "/api/log?level=warn&n=100"); err != nil {
		t.Errorf("/api/log: %v", err)
	}
	for _, p := range []string{"/api/logs/search?q=x&range=1h", "/api/logs/senders", "/api/logs/status"} {
		if ProxyAllowed("GET", p) == nil {
			t.Errorf("%s is relayed, but nothing answers it", p)
		}
	}
}
