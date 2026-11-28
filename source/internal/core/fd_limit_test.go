package core

import (
	"testing"
)

func TestFilesLimitSettings(t *testing.T) {
	for _, c := range []FilesConfig{{LimitUploadMbit: -1}, {LimitDownloadMbit: 100001}, {LimitReplMbit: -5}} {
		if c.Validate() == nil {
			t.Fatalf("%+v was accepted", c)
		}
	}
	c := (&FilesConfig{LimitUploadMbit: 10, LimitDownloadMbit: 20, LimitReplMbit: 30}).clone()
	if c == nil || c.LimitUploadMbit != 10 || c.LimitDownloadMbit != 20 || c.LimitReplMbit != 30 {
		t.Fatalf("clone: %+v", c)
	}
	if (&FilesConfig{LimitReplMbit: 100}).Validate() != nil {
		t.Fatal("a good limit was refused")
	}
}
