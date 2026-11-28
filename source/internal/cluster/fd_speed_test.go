package cluster

import (
	"testing"
)

func TestPooledClientIsReused(t *testing.T) {
	if pooledClientAs("127.0.0.1:1", "aa", nil) != pooledClientAs("127.0.0.1:1", "aa", nil) {
		t.Fatal("a new client for the same peer")
	}
	if pooledClientAs("127.0.0.1:1", "aa", nil) == pooledClientAs("127.0.0.1:2", "aa", nil) {
		t.Fatal("one client for two peers")
	}
}
