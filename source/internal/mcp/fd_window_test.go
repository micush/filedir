package mcp

import (
	"net/netip"
	"testing"

	"filedir/internal/web"
)

// The files site takes sync clients' uploads, so its listener needs the large HTTP/2 window too.
func TestFilesListenerWindow(t *testing.T) {
	w := &web.WebServer{}
	m := &McpListeners{w: w}
	l, err := m.listen(netip.MustParseAddr("127.0.0.1"))
	if err != nil {
		t.Skip(err)
	}
	defer l.srv.Close()
	if l.srv.HTTP2 == nil || l.srv.HTTP2.MaxReceiveBufferPerStream < 4<<20 {
		t.Fatal("uploads would be held to 1 MB a round trip")
	}
}
