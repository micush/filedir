package files

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"filedir/internal/core"
)

// A node that asks for the index without saying which block hash it uses (version 80 or older) is told to update; one that says is served.
func TestIndexRequestsFromOldNodesAreRefusedWithAReason(t *testing.T) {
	s := NewFdService(nil, nil, "")
	for _, tc := range []struct {
		body string
		code int
		msg  string
	}{
		{`{"folder":"x","after":0}`, http.StatusConflict, "blake3"},
		{`{"folder":"x","after":0,"alg":"blake3"}`, http.StatusNotFound, "no such folder"},
	} {
		rw := httptest.NewRecorder()
		s.peerFilesIndex(rw, httptest.NewRequest("POST", "/cluster/files/index", nil), core.ClusterPeer{}, []byte(tc.body))
		if rw.Code != tc.code || !strings.Contains(rw.Body.String(), tc.msg) {
			t.Errorf("%s: %d %s", tc.body, rw.Code, rw.Body.String())
		}
	}
}
