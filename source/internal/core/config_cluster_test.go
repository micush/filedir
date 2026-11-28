package core

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestClusterOptionsAreAlwaysOn(t *testing.T) {
	var c ClusterConfig
	if err := json.Unmarshal([]byte(`{"enabled": false, "share_cert": false, "listen": ":1234"}`), &c); err != nil {
		t.Fatalf("an older file with the keys must load: %v", err)
	}
	if !c.Enabled || !c.ShareCert || c.Listen != ":1234" {
		t.Fatalf("not forced on: %+v", c)
	}
	b, _ := json.Marshal(c)
	if strings.Contains(string(b), "enabled") || strings.Contains(string(b), "share_cert") {
		t.Fatalf("options written back: %s", b)
	}
	if err := json.Unmarshal([]byte(`{"bogus": 1}`), &c); err == nil {
		t.Fatal("unknown keys must still be refused")
	}
}

// A configuration that still has the NTP Director's ntp block is refused, so its settings are never dropped in silence.
func TestNTPBlockRefused(t *testing.T) {
	var dc DaemonConfig
	err := dc.UnmarshalJSON([]byte(`{"groups":[],"ntp":{"mcp_acl":["10.0.0.1"]}}`))
	if err == nil || !strings.Contains(err.Error(), `"settings"`) {
		t.Fatalf("an ntp block was accepted: %v", err)
	}
	if err := dc.UnmarshalJSON([]byte(`{"groups":[],"settings":{"mcp_acl":["10.0.0.1"]}}`)); err != nil || len(dc.Settings.MCPACL) != 1 {
		t.Fatalf("the settings block was not read: %v %+v", err, dc.Settings)
	}
}

// log_listen and log_dir were the log collector's settings (logdir).  A file that still has them loads, and they are not written back.
func TestOldLogCollectorKeysLoad(t *testing.T) {
	var dc DaemonConfig
	if err := json.Unmarshal([]byte(`{"groups":[],"log_listen":["0.0.0.0"],"log_dir":"/var/lib/filedir/logs"}`), &dc); err != nil {
		t.Fatalf("an old config with log_listen and log_dir: %v", err)
	}
	if err := dc.Validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}
	b, _ := json.Marshal(&dc)
	if strings.Contains(string(b), "log_listen") || strings.Contains(string(b), "log_dir") {
		t.Fatalf("written back: %s", b)
	}
}

// filedir.conf.example is what QUICKSTART.md and the installer tell people to copy as their config: it must load and validate.
func TestExampleConfigLoads(t *testing.T) {
	dc, err := LoadConfig("../../filedir.conf.example")
	if err != nil {
		t.Fatalf("../../filedir.conf.example does not load: %v", err)
	}
	if err := dc.Validate(); err != nil {
		t.Fatalf("../../filedir.conf.example does not validate: %v", err)
	}
}
