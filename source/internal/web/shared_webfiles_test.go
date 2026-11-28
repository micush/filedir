package web

import (
	"testing"

	"filedir/internal/core"
)

func TestFilesLinkHost(t *testing.T) {
	dc := core.NewDaemonConfig()
	dc.Groups = []core.GroupConfig{{GroupID: 1, VIP4: "10.0.0.1/24", VIP6: "fd00::1/64"}}
	if h := filesLinkHost(dc); h != "10.0.0.1" {
		t.Fatalf("vip: %q", h)
	}
	dc.Groups[0].VIP4 = ""
	if h := filesLinkHost(dc); h != "[fd00::1]" {
		t.Fatalf("v6 vip: %q", h)
	}
	dc.Groups[0].VIP4, dc.Groups[0].ExtraVIPs = "10.0.0.1/24", []string{"203.0.113.53", "203.0.113.54"}
	if h := filesLinkHost(dc); h != "203.0.113.53" {
		t.Fatalf("anycast comes first: %q", h)
	}
	dc.Groups[0].PausedVIPs = []string{"203.0.113.53"}
	if h := filesLinkHost(dc); h != "203.0.113.54" {
		t.Fatalf("a paused anycast address is skipped: %q", h)
	}
	dc.Groups[0].PausedAll = true
	if h := filesLinkHost(dc); h != "" {
		t.Fatalf("a paused gateway gives none: %q", h)
	}
}

func TestGatewayFQDNs(t *testing.T) {
	dc := core.NewDaemonConfig()
	dc.Groups = []core.GroupConfig{{GroupID: 1, VIP4: "10.0.0.1/24", FQDN: "files.example.com", AnycastFQDN: "any.example.com", ExtraVIPs: []string{"203.0.113.53"}}}
	if h := filesLinkHost(dc); h != "any.example.com" {
		t.Fatalf("anycast name first: %q", h)
	}
	dc.Groups[0].PausedAll = false
	dc.Groups[0].PausedVIPs = []string{"203.0.113.53"}
	if h := filesLinkHost(dc); h != "files.example.com" {
		t.Fatalf("then the gateway's name: %q", h)
	}
	dc.Groups[0].FQDN = ""
	if h := filesLinkHost(dc); h != "10.0.0.1" {
		t.Fatalf("then the address: %q", h)
	}
	g := dc.Groups[0]
	g.AnycastFQDN = "bad name"
	if g.Validate() == nil {
		t.Fatal("a name with a space was accepted")
	}
	g.AnycastFQDN, g.FQDN = "ok.example.com", "files.example.com"
	sh := core.SharedOf(&core.DaemonConfig{Groups: []core.GroupConfig{g}})
	var back core.GroupConfig
	core.ApplySharedGroup(&back, sh.Groups[0])
	if back.FQDN != g.FQDN || back.AnycastFQDN != g.AnycastFQDN {
		t.Fatalf("names are not shared: %+v", back)
	}
}
