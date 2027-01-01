package files

import (
	"context"
	"errors"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"filedir/filesync"
	"filedir/internal/core"
)

// The file manager's calls.  They act on this node's copy of the folder; the next scan gives the change a version and the other nodes
// take it.  Every call is a POST except reading, so the read-only account is refused the others by the same rule as everywhere else.

const FdTextMax = 1 << 20 // the largest file the editor opens

func FdFail(rw http.ResponseWriter, err error) {
	code, msg := http.StatusInternalServerError, "that did not work"
	switch {
	case errors.Is(err, filesync.ErrBadName):
		code, msg = http.StatusBadRequest, "that name is not allowed"
	case errors.Is(err, filesync.ErrNotFound):
		code, msg = http.StatusNotFound, "not found"
	case errors.Is(err, filesync.ErrExists):
		code, msg = http.StatusConflict, "that name is already there"
	case errors.Is(err, filesync.ErrIsDir):
		code, msg = http.StatusConflict, "that is a folder"
	case errors.Is(err, filesync.ErrTooBig):
		code, msg = http.StatusRequestEntityTooLarge, "the file is larger than this folder allows"
	case errors.Is(err, filesync.ErrQuota):
		code, msg = http.StatusInsufficientStorage, "your private folder is full"
	case errors.Is(err, filesync.ErrNoMarker):
		code, msg = http.StatusServiceUnavailable, "the folder is not there (is its disk mounted?)"
	case errors.Is(err, filesync.ErrDiskFull):
		code, msg = http.StatusInsufficientStorage, "the disk is full up to the limit set for files (Configure > Folders)"
	default:
		core.Warnf("files: %v", err)
	}
	core.WriteJSON(rw, code, map[string]any{"ok": false, "error": msg})
}

// fdNoDeadlines lifts the server's read and write time limits for one request: a file is as long in coming or going as its size and the
// person's line make it, and the limits (a minute to read, five to write) are there for requests that are small.
func FdNoDeadlines(rw http.ResponseWriter) {
	rc := http.NewResponseController(rw)
	rc.SetReadDeadline(time.Time{})
	rc.SetWriteDeadline(time.Time{})
}

// A big upload arrives in pieces, so that a connection that drops costs one piece, not the file: begin says how much is here (it finds the
// upload again by who, where, what and how big, so a page that was reloaded takes it up too), each piece starts where that ends, and
// finish puts the file in place.  The pieces wait on this node: if the next ask reaches another node, the upload starts again.
type FdUpload struct {
	Id, User, Folder, Path string    `json:"-"`
	Size                   int64     `json:"-"`
	Last                   time.Time `json:"-"`
	Done                   bool      `json:"-"` // finished: asking again gets the same answer
	N                      int64     `json:"-"`
	Key, Base, Want, Rev   string    `json:"-"` // the sync client's uploads (internal/web/sync.go)
}

var (
	FdUpMu  sync.Mutex
	FdUps   = map[string]*FdUpload{} // by id
	FdUpKey = map[string]string{}    // user|folder|path|size -> id
)

func FdUpExpire() { // the caller holds fdUpMu
	for id, u := range FdUps {
		if time.Since(u.Last) > 48*time.Hour || (u.Done && time.Since(u.Last) > 10*time.Minute) {
			delete(FdUps, id)
			if u.Key != "" {
				delete(FdUpKey, u.Key)
			} else {
				delete(FdUpKey, u.User+"|"+u.Folder+"|"+u.Path+"|"+strconv.FormatInt(u.Size, 10))
			}
		}
	}
}

// rescan asks for a scan soon, without waiting for it, and without piling them up.
func (f *FdFolder) Rescan() {
	f.rsMu.Lock()
	defer f.rsMu.Unlock()
	if f.rsRunning {
		f.rsDirty = true // one is on its way or waiting: it will see this change too
		return
	}
	f.rsRunning = true
	go func() {
		for {
			t0 := time.Now()
			f.scanNow()
			took := time.Since(t0)
			f.rsMu.Lock()
			if !f.rsDirty {
				f.rsRunning = false
				f.rsMu.Unlock()
				return
			}
			f.rsDirty = false
			f.rsMu.Unlock()
			// Changes came while it ran (an upload of thousands of files makes one every few milliseconds): the next scan waits twice as long
			// as this one took, so scanning never takes more than a third of the time, and there is never more than one.
			time.Sleep(max(time.Second, 2*took))
		}
	}()
}

func FdAudit(s *core.Session, format string, a ...any) {
	core.Infof("web: "+s.User+": "+format, a...)
}

// fdFreeName gives a name in the folder that is not taken: "name copy.ext", then "name copy 2.ext", and so on.
func FdFreeName(f *FdFolder, rel string) (string, error) {
	dir, base := path.Split(rel)
	ext := path.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	if base == stem+ext && strings.HasPrefix(base, ".") && ext == base {
		stem, ext = base, ""
	}
	for i := 1; i < 1000; i++ {
		n := stem + " copy"
		if i > 1 {
			n += " " + strconv.Itoa(i)
		}
		cand := dir + n + ext
		if _, err := f.F.Stat(cand); errors.Is(err, filesync.ErrNotFound) {
			return cand, nil
		} else if err != nil {
			return "", err
		}
	}
	return "", filesync.ErrExists
}

// fdCopyJob is one copy in progress: it goes on after the request that started it was answered.
type FdCopyJob struct {
	Id, User, Dest string             `json:"-"`
	Total          int64              `json:"-"`
	Done           atomic.Int64       `json:"-"`
	Mu             sync.Mutex         `json:"-"`
	State          string             `json:"-"` // running, done or failed
	Err            string             `json:"-"`
	Ended          time.Time          `json:"-"`
	Cancel         context.CancelFunc `json:"-"`
}

var (
	FdCopyMu   sync.Mutex
	FdCopyJobs = map[string]*FdCopyJob{}
)
