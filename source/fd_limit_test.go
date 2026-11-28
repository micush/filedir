package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"filedir/internal/core"
	"filedir/internal/files"
)

func TestFilesLimitsHoldUploadsAndDownloads(t *testing.T) {
	e := newSiteEnv(t, true)
	pat := &siteClient{e: e}
	if pat.login("pat", "pw") != 200 {
		t.Fatal("login")
	}
	body := []byte(strings.Repeat("y", 768<<10))
	files.FdSetLimits(core.FilesConfig{LimitUploadMbit: 16, LimitDownloadMbit: 16})
	t.Cleanup(func() { files.FdSetLimits(core.FilesConfig{}) })
	t0 := time.Now()
	if code, b, _ := pat.req(e.site.URL, "POST", "/api/files/upload?folder=docs&path=big.bin", body); code != 200 {
		t.Fatalf("upload: %d %s", code, b)
	}
	if d := time.Since(t0); d < 200*time.Millisecond {
		t.Fatalf("768 KiB uploaded in %s at a limit of 2 MB/s", d)
	}
	t0 = time.Now()
	if code, b, _ := pat.req(e.site.URL, "GET", "/api/files/download?folder=docs&path=big.bin", nil); code != 200 || len(b) != len(body) {
		t.Fatalf("download: %d %d", code, len(b))
	}
	if d := time.Since(t0); d < 200*time.Millisecond {
		t.Fatalf("768 KiB downloaded in %s at a limit of 2 MB/s", d)
	}
	files.FdSetLimits(core.FilesConfig{})
	t0 = time.Now()
	pat.req(e.site.URL, "GET", "/api/files/download?folder=docs&path=big.bin", nil)
	if time.Since(t0) > 150*time.Millisecond {
		t.Fatal("still slow with no limit")
	}
}

// What a node sends to the others is held to the replication limit of that node.
func TestFilesReplicationLimit(t *testing.T) {
	files.FdNoTell.Store(true)
	t.Cleanup(func() { files.FdNoTell.Store(false); files.FdSetLimits(core.FilesConfig{}) })
	a, b := newFdTestNode(t, "A"), newFdTestNode(t, "B")
	b.join(a.tnode)
	a.sync()
	b.sync()
	big := bytes.Repeat([]byte("0123456789abcdef"), 192<<10) // 3 MiB
	a.write(t, "big.bin", big)
	a.svc.ScanAll()
	files.FdSetLimits(core.FilesConfig{LimitReplMbit: 16}) // 2 MB/s: a second and a half
	t0 := time.Now()
	b.svc.SyncAll()
	d := time.Since(t0)
	if !b.has("big.bin", big) {
		t.Fatal("B did not get the file")
	}
	if d < 900*time.Millisecond {
		t.Fatalf("3 MiB crossed in %s at a limit of 2 MB/s", d)
	}
}
