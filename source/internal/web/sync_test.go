package web

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSyncToken(t *testing.T) {
	key, now := []byte("key"), time.Unix(1_000_000, 0)
	c := syncClaims{User: "pat", Device: "d", Born: now.Unix(), Issued: now.Unix(), Exp: now.Add(syncIdle).Unix()}
	tok := syncSign(key, c)
	if got, ok := syncOpen(key, tok, now); !ok || got != c {
		t.Fatalf("open: %v %+v", ok, got)
	}
	if _, ok := syncOpen(key, tok, now.Add(syncIdle+time.Hour)); ok {
		t.Fatal("ran out, still good")
	}
	if _, ok := syncOpen([]byte("other"), tok, now); ok {
		t.Fatal("another cluster's token")
	}
	for _, bad := range []string{"", ".", "a.b", tok + "x", "x" + tok} {
		if _, ok := syncOpen(key, bad, now); ok {
			t.Fatalf("accepted %q", bad)
		}
	}
}

func TestSyncShadow(t *testing.T) {
	old := UsersShadowFile
	t.Cleanup(func() { UsersShadowFile = old })
	UsersShadowFile = filepath.Join(t.TempDir(), "shadow")
	born := int64(20000 * 86400)
	now := time.Unix(born+10*86400, 0)
	for line, good := range map[string]bool{
		"pat:$6$x:19999:0:99999:7:::":      true,
		"pat:$6$x:20000:0:99999:7:::":      true,  // changed the day of the sign-in
		"pat:$6$x:20001:0:99999:7:::":      false, // changed since
		"pat:$6$x:0:0:99999:7:::":          false, // has to be changed
		"pat:!$6$x:19999:0:99999:7:::":     false, // locked
		"pat:$6$x:19999:0:99999:7::20005:": false, // expired
		"pat:$6$x:19999:0:99999:7::30000:": true,
		"other:!:19999:0:99999:7:::":       true, // no line of its own
	} {
		os.WriteFile(UsersShadowFile, []byte(line+"\n"), 0o600)
		if got := shadowStillGood("pat", born, now); got != good {
			t.Errorf("%s: %v, want %v", line, got, good)
		}
	}
}

type fakeRevoked struct{ theirs map[string]int64 }

func (f *fakeRevoked) Put(SessionRec)         {}
func (f *fakeRevoked) Del(string)             {}
func (f *fakeRevoked) Get(string) *SessionRec { return nil }
func (f *fakeRevoked) Revoked(map[string]int64) []map[string]int64 {
	return []map[string]int64{f.theirs}
}

// A sign-in taken back on another node is refused here, and stays refused after a restart with that node gone.
func TestSyncRevokedFromPeers(t *testing.T) {
	dir := t.TempDir()
	w := &WebServer{StateDir: dir, Share: &fakeRevoked{map[string]int64{"u:pat": 500, "d:lost": 1}}}
	if !w.syncIsRevoked("pat", "d", 500) || !w.syncIsRevoked("sam", "lost", 900) {
		t.Fatal("not heard of")
	}
	if w.syncIsRevoked("pat", "d", 501) || w.syncIsRevoked("sam", "d", 1) {
		t.Fatal("too much refused")
	}
	again := &WebServer{StateDir: dir}
	if !again.syncIsRevoked("pat", "d", 500) {
		t.Fatal("forgotten over a restart")
	}
	if got := again.syncRev.merge(dir, map[string]int64{"u:pat": 100}); got["u:pat"] != 500 {
		t.Fatalf("an older time won: %v", got)
	}
}
