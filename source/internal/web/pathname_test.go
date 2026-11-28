package web

import (
	"testing"

	"filedir/internal/core"
)

func TestNamesThatReachOutsideAreRefused(t *testing.T) {
	if _, err := fixSSSD("../../etc/x"); err == nil {
		t.Error("fixSSSD took a service name with a path in it")
	}
	changed, failed := core.RelaxReversePath("../..", "eth0")
	if len(changed) != 0 || len(failed) == 0 {
		t.Errorf("relaxReversePath took a bad name: changed %v failed %v", changed, failed)
	}
}
