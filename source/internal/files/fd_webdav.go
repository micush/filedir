package files

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/xml"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"filedir/filesync"
	"filedir/internal/core"
)

// WebDAV on the files site, at /dav/.  A drive in Windows, a folder in Finder, davfs2, rclone, Cyberduck and the Office programs reach the
// synced folders through it.  It is the same folders, the same people and the same rules as the Files page:
//   - the name and password are the sign-in page's (host accounts, then the directory), with its lockout, and the same groups decide who
//     may come and who may only look;
//   - the layout is the Files page's: if there is a root folder ("/"), /dav/ is that folder with the other folders listed in it,
//     otherwise /dav/ lists the folders;
//   - a write is made in this node's copy, and the next scan gives it a version for the other nodes.
// A person who signs in through SSO has no password to give, so cannot use it.  Locks are handed out and not enforced (the clients that
// ask for one before they write need only the answer).

const (
	DavPrefix  = "/dav"
	davCredTTL = time.Minute // a sign-in that was good is not asked again for this long: a client sends its password with every request
)

type davCred struct {
	AD   bool // signed in against the directory
	Ro   bool `json:"-"`
	exp  time.Time
	seen time.Time
}

type DavCreds struct {
	mu   sync.Mutex
	salt [16]byte
	m    map[[32]byte]davCred
}

func (c *DavCreds) key(user, pass string) [32]byte {
	if c.salt == ([16]byte{}) {
		rand.Read(c.salt[:])
	}
	h := sha256.New()
	h.Write(c.salt[:])
	h.Write([]byte(user + "\x00" + pass))
	var k [32]byte
	h.Sum(k[:0])
	return k
}

// get returns a good sign-in from the last minute, and whether the person has been seen at all lately (so one line in the log is
// enough for a client that signs in again every minute).
func (c *DavCreds) Get(user, pass string) (cr davCred, ok, recent bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cr, found := c.m[c.key(user, pass)]
	if !found {
		return cr, false, false
	}
	return cr, time.Now().Before(cr.exp), time.Since(cr.seen) < 10*time.Minute
}

func (c *DavCreds) Put(user, pass string, ro, ad bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[[32]byte]davCred{}
	}
	now := time.Now()
	if len(c.m) > 2000 {
		for k, v := range c.m {
			if now.Sub(v.seen) > 10*time.Minute {
				delete(c.m, k)
			}
		}
	}
	c.m[c.key(user, pass)] = davCred{Ro: ro, AD: ad, exp: now.Add(davCredTTL), seen: now}
}

// ── where a URL points ──

type DavTarget struct {
	F       *FdFolder `json:"-"` // nil: the list of folders (there is no root folder)
	Id, Rel string    `json:"-"`
	Own     bool      `json:"-"` // whoever asks has a private folder, which is listed at the top
}

func (t DavTarget) Top() bool { return t.Rel == "" }

// davResolve says which folder and which name in it a URL path is.  The first part names a synced folder when there is one of that name;
// otherwise it is a name in the root folder.
func DavResolve(urlPath string) (DavTarget, bool) { return DavResolveFor(urlPath, nil) }

// DavResolveFor is DavResolve for someone whose private folder is own (nil: none).
func DavResolveFor(urlPath string, own *FdFolder) (DavTarget, bool) {
	p := strings.TrimPrefix(urlPath, DavPrefix)
	p = strings.Trim(path.Clean("/"+p), "/")
	if FdSvc == nil {
		return DavTarget{}, false
	}
	root := FdSvc.Get(core.FdRootID)
	if root != nil && root.F == nil {
		root = nil
	}
	if p == "" {
		if root != nil {
			return DavTarget{F: root, Id: core.FdRootID, Own: own != nil}, true
		}
		return DavTarget{Own: own != nil}, true
	}
	first, rest, _ := strings.Cut(p, "/")
	if strings.EqualFold(first, core.PrivateName) { // never a name in the shared files
		if own == nil || own.F == nil {
			return DavTarget{}, false
		}
		return DavTarget{F: own, Id: core.PrivateName, Rel: rest}, true
	}
	if first != core.FdRootID {
		if f := FdSvc.Get(first); f != nil && f.F != nil {
			return DavTarget{F: f, Id: first, Rel: rest}, true
		}
	}
	if root != nil {
		return DavTarget{F: root, Id: core.FdRootID, Rel: p}, true
	}
	return DavTarget{}, false
}

// href is the URL of an item: folders end in a slash.
func davHref(segs []string, dir bool) string {
	var b strings.Builder
	b.WriteString(DavPrefix)
	for _, s := range segs {
		if s != "" {
			b.WriteString("/" + (&url.URL{Path: s}).EscapedPath())
		}
	}
	if dir || len(segs) == 0 {
		b.WriteString("/")
	}
	return b.String()
}

func DavSegs(p string) []string {
	p = strings.Trim(strings.TrimPrefix(path.Clean("/"+strings.TrimPrefix(p, DavPrefix)), "/"), "/")
	if p == "" {
		return nil
	}
	return strings.Split(p, "/")
}

// ── the answer to PROPFIND ──

type davItem struct {
	Href string `json:"-"`
	Name string `json:"-"`
	Dir  bool   `json:"-"`
	size int64
	mod  time.Time
}

func DavEtag(it davItem) string {
	return `"` + strconv.FormatInt(it.size, 16) + "-" + strconv.FormatInt(it.mod.UnixNano(), 16) + `"`
}

func DavXML(s string) string {
	var b strings.Builder
	xml.EscapeText(&b, []byte(s))
	return b.String()
}

type davPropReq struct {
	allprop, propname bool
	Props             []xml.Name `json:"-"`
}

// davParseProps reads what a PROPFIND or PROPPATCH names: the children of every <prop>, or allprop / propname.
func DavParseProps(body []byte) davPropReq {
	var out davPropReq
	d := xml.NewDecoder(strings.NewReader(string(body)))
	depth, propAt := 0, -1
	for {
		tok, err := d.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			switch {
			case t.Name.Local == "allprop":
				out.allprop = true
			case t.Name.Local == "propname":
				out.propname = true
			case t.Name.Local == "prop" && propAt < 0:
				propAt = depth
			case propAt >= 0 && depth == propAt+1:
				out.Props = append(out.Props, t.Name)
			}
		case xml.EndElement:
			if depth == propAt {
				propAt = -1
			}
			depth--
		}
	}
	return out
}

var davKnown = []string{"resourcetype", "displayname", "getcontentlength", "getlastmodified", "creationdate", "getcontenttype", "getetag", "supportedlock", "lockdiscovery"}

func davPropValue(it davItem, name string) (string, bool) {
	switch name {
	case "resourcetype":
		if it.Dir {
			return "<D:collection/>", true
		}
		return "", true
	case "displayname":
		return DavXML(it.Name), true
	case "getcontentlength":
		return strconv.FormatInt(it.size, 10), !it.Dir
	case "getlastmodified":
		return it.mod.UTC().Format(http.TimeFormat), true
	case "creationdate":
		return it.mod.UTC().Format(time.RFC3339), true
	case "getcontenttype":
		if it.Dir {
			return "", false
		}
		return DavXML(DavType(it.Name)), true
	case "getetag":
		return DavXML(DavEtag(it)), !it.Dir
	case "supportedlock":
		return "<D:lockentry><D:lockscope><D:exclusive/></D:lockscope><D:locktype><D:write/></D:locktype></D:lockentry>", true
	case "lockdiscovery":
		return "", true
	}
	return "", false
}

func DavType(name string) string {
	if t := mime.TypeByExtension(path.Ext(name)); t != "" {
		return t
	}
	return "application/octet-stream"
}

func DavWriteItem(b *strings.Builder, it davItem, rq davPropReq) {
	b.WriteString("<D:response><D:href>" + DavXML(it.Href) + "</D:href>")
	var ok, missing strings.Builder
	switch {
	case rq.propname:
		for _, n := range davKnown {
			if _, has := davPropValue(it, n); has {
				ok.WriteString("<D:" + n + "/>")
			}
		}
	case len(rq.Props) > 0:
		for _, n := range rq.Props {
			if n.Space == "DAV:" {
				if v, has := davPropValue(it, n.Local); has {
					ok.WriteString("<D:" + n.Local)
					if v == "" {
						ok.WriteString("/>")
					} else {
						ok.WriteString(">" + v + "</D:" + n.Local + ">")
					}
					continue
				}
			}
			missing.WriteString("<" + DavXML(n.Local) + ` xmlns="` + DavXML(n.Space) + `"/>`)
		}
	default:
		for _, n := range davKnown {
			if v, has := davPropValue(it, n); has {
				if v == "" {
					ok.WriteString("<D:" + n + "/>")
				} else {
					ok.WriteString("<D:" + n + ">" + v + "</D:" + n + ">")
				}
			}
		}
	}
	if ok.Len() > 0 || missing.Len() == 0 {
		b.WriteString("<D:propstat><D:prop>" + ok.String() + "</D:prop><D:status>HTTP/1.1 200 OK</D:status></D:propstat>")
	}
	if missing.Len() > 0 {
		b.WriteString("<D:propstat><D:prop>" + missing.String() + "</D:prop><D:status>HTTP/1.1 404 Not Found</D:status></D:propstat>")
	}
	b.WriteString("</D:response>")
}

func DavMulti(rw http.ResponseWriter, body string) {
	rw.Header().Set("Content-Type", `application/xml; charset="utf-8"`)
	rw.WriteHeader(http.StatusMultiStatus)
	io.WriteString(rw, `<?xml version="1.0" encoding="utf-8"?><D:multistatus xmlns:D="DAV:">`+body+`</D:multistatus>`)
}

func DavItemOf(href, name string, st os.FileInfo) davItem {
	return davItem{Href: href, Name: name, Dir: st.IsDir(), size: st.Size(), mod: st.ModTime()}
}

// davStat describes what a target is.  The list of folders and a folder's top are collections.
func DavStat(t DavTarget, segs []string) (davItem, error) {
	name := ""
	if len(segs) > 0 {
		name = segs[len(segs)-1]
	}
	if t.F == nil {
		return davItem{Href: davHref(nil, true), Dir: true, mod: time.Now()}, nil
	}
	st, err := t.F.F.LocalStat(t.Rel)
	if err != nil {
		return davItem{}, err
	}
	if !st.IsDir() && !st.Mode().IsRegular() {
		return davItem{}, filesync.ErrNotFound // a link or a device is not shown
	}
	return DavItemOf(davHref(segs, st.IsDir()), name, st), nil
}

func DavChildren(t DavTarget, segs []string) ([]davItem, error) {
	var out []davItem
	if t.F == nil || (t.Id == core.FdRootID && t.Rel == "") {
		for _, f := range FdSvc.list() {
			if f.Cfg.ID == core.FdRootID || f.F == nil {
				continue
			}
			out = append(out, davItem{Href: davHref(append(append([]string{}, segs...), f.Cfg.ID), true), Name: f.Cfg.ID, Dir: true, mod: time.Now()})
		}
		if t.Own {
			out = append(out, davItem{Href: davHref(append(append([]string{}, segs...), core.PrivateName), true), Name: core.PrivateName, Dir: true, mod: time.Now()})
		}
		if t.F == nil {
			return out, nil
		}
	}
	mounts := map[string]bool{}
	for _, it := range out {
		mounts[it.Name] = true
	}
	ents, err := t.F.F.ReadDir(t.Rel)
	if err != nil {
		return nil, err
	}
	for _, st := range ents {
		if (!st.IsDir() && !st.Mode().IsRegular()) || (t.Rel == "" && mounts[st.Name()]) {
			continue
		}
		out = append(out, DavItemOf(davHref(append(append([]string{}, segs...), st.Name()), st.IsDir()), st.Name(), st))
	}
	return out, nil
}

// ── the handler ──

func DavFail(rw http.ResponseWriter, err error) {
	code, msg := http.StatusInternalServerError, "that did not work"
	switch {
	case errors.Is(err, filesync.ErrBadName):
		code, msg = http.StatusForbidden, "that name is not allowed"
	case errors.Is(err, filesync.ErrNotFound):
		code, msg = http.StatusNotFound, "not found"
	case errors.Is(err, filesync.ErrExists):
		code, msg = http.StatusPreconditionFailed, "that name is already there"
	case errors.Is(err, filesync.ErrIsDir):
		code, msg = http.StatusMethodNotAllowed, "that is a folder"
	case errors.Is(err, filesync.ErrQuota):
		code, msg = http.StatusInsufficientStorage, "your private folder is full"
	case errors.Is(err, filesync.ErrTooBig):
		code, msg = http.StatusRequestEntityTooLarge, "the file is larger than this folder allows"
	case errors.Is(err, filesync.ErrNoMarker):
		code, msg = http.StatusServiceUnavailable, "the folder is not there (is its disk mounted?)"
	case errors.Is(err, filesync.ErrDiskFull):
		code, msg = http.StatusInsufficientStorage, "the disk is full up to the limit set for files"
	default:
		core.Warnf("webdav: %v", err)
	}
	http.Error(rw, msg, code)
}

const DavAllow = "OPTIONS, GET, HEAD, PROPFIND, PROPPATCH, PUT, DELETE, MKCOL, MOVE, COPY, LOCK, UNLOCK"

// davParentThere says whether the folder above a name exists.
func DavParentThere(t DavTarget) bool {
	p := path.Dir(t.Rel)
	if p == "." {
		return true
	}
	st, err := t.F.F.LocalStat(p)
	return err == nil && st.IsDir()
}

// davCopyTree copies a file, or a folder and what is in it, from one place to another (which may be in another synced folder).
func DavCopyTree(src, dst DavTarget, shallow bool) error {
	return DavCopyTreeN(context.Background(), src, dst, shallow, nil)
}

// davTreeSize is how many bytes of files a tree holds.
func DavTreeSize(t DavTarget) int64 {
	st, err := t.F.F.Stat(t.Rel)
	if err != nil {
		return 0
	}
	if !st.IsDir() {
		return st.Size()
	}
	var n int64
	kids, _ := t.F.F.ReadDir(t.Rel)
	for _, k := range kids {
		if k.IsDir() || k.Mode().IsRegular() {
			c := t
			c.Rel = path.Join(t.Rel, k.Name())
			n += DavTreeSize(c)
		}
	}
	return n
}

// davCopyTreeN copies like davCopyTree and counts the bytes of files copied into done (when it is not nil).
func DavCopyTreeN(ctx context.Context, src, dst DavTarget, shallow bool, done *atomic.Int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	st, err := src.F.F.Stat(src.Rel)
	if err != nil {
		return err
	}
	if st.IsDir() {
		if err := dst.F.F.Mkdir(dst.Rel); err != nil {
			return err
		}
		if shallow {
			return nil
		}
		kids, err := src.F.F.ReadDir(src.Rel)
		if err != nil {
			return err
		}
		for _, k := range kids {
			if !k.IsDir() && !k.Mode().IsRegular() {
				continue
			}
			s2, d2 := src, dst
			s2.Rel, d2.Rel = path.Join(src.Rel, k.Name()), path.Join(dst.Rel, k.Name())
			if err := DavCopyTreeN(ctx, s2, d2, false, done); err != nil {
				return err
			}
		}
		return nil
	}
	fh, _, err := src.F.F.OpenRead(src.Rel)
	if err != nil {
		return err
	}
	defer fh.Close()
	var rd io.Reader = fdCtxReader{ctx, fh}
	if done != nil {
		rd = FdCountReader{rd, done}
	}
	_, err = dst.F.F.WriteFileHashed(dst.Rel, rd, st.Size())
	return err
}

// fdCtxReader stops reading when its context ends, so a copy that is cancelled stops at the next read.
type fdCtxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c fdCtxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}
