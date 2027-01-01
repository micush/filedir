package web

import (
	"strings"
	"testing"
	"time"

	"filedir/internal/core"
)

// A single sign-on token ends after syncSSOLife and is signed with a key of its own.
func TestSyncSSOTokenEnds(t *testing.T) {
	key, now := []byte("k"), time.Now()
	tok := syncSign(key, syncClaims{User: "a@b.c", SSO: "google", Exp: now.Add(syncSSOLife).Unix()})
	if c, ok := syncOpen(key, tok, now.Add(29*24*time.Hour)); !ok || c.SSO != "google" {
		t.Fatal("too soon")
	}
	if _, ok := syncOpen(key, tok, now.Add(31*24*time.Hour)); ok {
		t.Fatal("still good")
	}
}

// A name with @ is a single sign-on account: no password is looked at for it, on either site.
func TestAtNameHasNoPassword(t *testing.T) {
	var w WebServer // nothing set up: the refusal comes before any account is asked about
	for _, site := range []string{SiteAdmin, core.SiteFiles} {
		if _, _, reason := w.verifyCreds(site, "alice@example.lan", "pw", &core.WebConfig{}); !strings.Contains(reason, "single sign-on") {
			t.Errorf("%s: %q", site, reason)
		}
	}
}
