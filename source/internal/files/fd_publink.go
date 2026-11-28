package files

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"time"
)

// Public download links: "Copy public link" on the Files page makes a link that downloads one file with no sign-in, for a few days.
// The link carries what it opens (folder, path, expiry) and a signature made with a key derived from the cluster secret, so every node
// of the cluster (and the anycast address, whichever node answers) accepts the same link, and nothing is stored.  Anyone who has the
// link can download that one file until it runs out; it cannot be used for anything else.  A link cannot be taken back before it
// expires except by replacing the cluster secret, so the choices are short: 1, 7 or 30 days.

const (
	PubLinkMaxDays = 30
	PubLinkContext = "filedir files public link v1"
)

type PubLink struct {
	Folder string `json:"f"`
	Path   string `json:"p"`
	Exp    int64  `json:"e"`
}

func PubLinkSign(key []byte, l PubLink) string {
	b, _ := json.Marshal(l)
	body := base64.RawURLEncoding.EncodeToString(b)
	m := hmac.New(sha256.New, key)
	m.Write([]byte(body))
	return body + "." + base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// pubLinkOpen checks a token's signature and expiry and returns what it opens.
func PubLinkOpen(key []byte, token string, now time.Time) (PubLink, bool) {
	var l PubLink
	i := -1
	for j := len(token) - 1; j >= 0; j-- {
		if token[j] == '.' {
			i = j
			break
		}
	}
	if i < 0 || len(key) == 0 {
		return l, false
	}
	body, sig := token[:i], token[i+1:]
	got, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil {
		return l, false
	}
	m := hmac.New(sha256.New, key)
	m.Write([]byte(body))
	if !hmac.Equal(got, m.Sum(nil)) {
		return l, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(body)
	if err != nil || json.Unmarshal(raw, &l) != nil || now.Unix() > l.Exp {
		return PubLink{}, false
	}
	return l, true
}

// Transfer links for MCP.  files_download_url and files_upload_url hand an assistant a link that moves one file with plain HTTP, so the
// bytes never pass through the conversation: whatever has a shell and can reach the gateway runs curl on it.  A download link is the
// public link above, just short (minutes); an upload link names the one file it may write, and is signed with a key of its own.  Both
// are stateless like the public link, so whichever node the gateway address reaches accepts them, and both run out; neither can be
// used for anything else.  An upload link can be used again until it runs out, and each use replaces that one file (the old one goes
// to the trash, as with files_write).
const (
	PubUpContext   = "filedir files upload link v1"
	LinkMaxMinutes = 24 * 60
	LinkDefMinutes = 15
)

type McpHostKey struct{}
