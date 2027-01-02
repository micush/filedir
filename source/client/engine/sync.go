package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"filedir/client/slices"
)

// Three things are compared for every path: what is on this computer, what the server has, and what both had when
// they last agreed.  Whatever differs from the last agreement has changed.  One side changed: the other takes it over.
// Both changed, differently: both are kept, this computer's under another name.  A deletion on one side does not win
// over an edit on the other.  Nothing is destroyed here: what a sync replaces or removes goes to the trash folder.

const (
	metaDir    = ".filedir-sync" // in the synced folder: the marker, the trash and partial downloads
	markerFile = "marker"
)

// Pair is one folder on the server (or a subfolder of it) and the directory here that mirrors it.
type Pair struct {
	Folder string `json:"folder"`
	Sub    string `json:"sub,omitempty"`
	Local  string `json:"local"`
	// Exclude is what this computer leaves out of it: patterns with commas between them (see Patterns).
	Exclude string `json:"exclude,omitempty"`
	// Owner is the account a private folder was set up for; it is never synced for another (see Folder.Owner).
	Owner string `json:"owner,omitempty"`
}

// seen is a file as both sides last agreed on it, with what its copy here looked like then.
type seen struct {
	Rev   string `json:"r"`
	Size  int64  `json:"s,omitempty"`
	ModNs int64  `json:"m,omitempty"`
}

// state is the part of the record that the step being carried out works on.
type state struct {
	Remote map[string]string // what the server has ("" deleted)
	Base   map[string]seen
}

// Result is what a pass did.
type Result struct {
	Up, Down, DeletedHere, DeletedThere int
	Renamed                             int      // on one side or the other, with nothing sent
	Conflicts                           []string // the names this computer's versions were kept under
	Skipped                             []string // what could not be synced, and why
}

// ErrNotYours: the directory mirrors the private folder of another account than the one signed in.
var ErrNotYours = errors.New("this is another account's private folder; nothing was done")

// ErrNoFolder: the directory is not the one that was set up (not mounted, moved, emptied).
var ErrNoFolder = errors.New("the folder here is not there; nothing was done")

// Progress is the file a pass is on: number N of the Total it has to send, fetch or remove.
type Progress struct {
	Doing    string // "Uploading", "Downloading", "Renaming" or "Removing"
	Name     string // inside the folder, with forward slashes
	N, Total int
	Also     int // other files on their way at the same time
}

// Syncer keeps one pair.
type Syncer struct {
	Client    *Client
	Pair      Pair
	StateFile string         // outside the synced folder
	Name      string         // this computer, for the names of conflict copies
	Progress  func(Progress) // if set, told of each file as it is taken up, and of what is left when one is done
	Parallel  int            // how many files are sent or fetched at once; under 2: one
	Follow    bool           // sync what symbolic links lead to; otherwise links are left alone
	Quiet     *Quiet         // if set, a pass ends early while nothing changed on either side since the last
	Chunk     int            // how many differences are gathered before they are carried out; 0: 4000

	st      state
	ro      bool
	ignore  []string
	exclude []string // Pair.Exclude, taken apart
	maxSize int64
	res     Result
	mu      sync.Mutex // guards st, res and the two below, when files move side by side
	saved   time.Time
	started int
	total   int // how many files there are to send, fetch or remove, as far as was seen beforehand
	running []Progress
	id      string          // the marker's
	dirty   map[string]bool // what was agreed and is not in the journal yet
}

// Setup makes the directory and its marker, once, when the pair is added.
func Setup(local string) error {
	if err := os.MkdirAll(filepath.Join(local, metaDir), 0o700); err != nil {
		return err
	}
	p := filepath.Join(local, metaDir, markerFile)
	if _, err := os.Stat(p); err == nil {
		return nil
	}
	return os.WriteFile(p, []byte(strconvNow()), 0o600)
}

func strconvNow() string { return fmt.Sprintf("%x", time.Now().UnixNano()) }

func (s *Syncer) clear() {
	s.st = state{Remote: map[string]string{}, Base: map[string]seen{}}
	s.dirty = map[string]bool{}
}

// hold takes a record into the part being worked on.
func (s *Syncer) hold(c rec) {
	if c.known {
		s.st.Remote[c.name] = c.there
	}
	if c.base.Rev != "" {
		s.st.Base[c.name] = c.base
	}
}

// save puts what was agreed since the last time into the journal.  s.mu is held, or nothing runs beside.
func (s *Syncer) save() error {
	if len(s.dirty) == 0 {
		return nil
	}
	list := make([]rec, 0, len(s.dirty))
	for name := range s.dirty {
		there, known := s.st.Remote[name]
		list = append(list, rec{name: name, known: known, there: there, base: s.st.Base[name]})
	}
	if err := appendJournal(s.StateFile, s.id, list); err != nil {
		return err
	}
	s.dirty = map[string]bool{}
	return nil
}

// fetchRemote takes in what the server's change feed has to say since the record was last written.
func (s *Syncer) fetchRemote(ctx context.Context) error {
	old, err := openRecord(s.StateFile, s.id)
	if err != nil {
		return err
	}
	defer old.close()
	cursor := ""
	if old != nil {
		cursor = old.cursor
	}
	changes := &sorter{dir: filepath.Dir(s.StateFile)}
	defer changes.close()
	copied := false
	for {
		p, err := s.Client.changes(ctx, s.Pair.Folder, s.Pair.Sub, cursor)
		if err != nil {
			return err
		}
		if p.Reset && !copied {
			// the whole list comes anew.  What it does not mention is unknown, not deleted: a node that is still
			// catching up lacks files.
			copied = true
		}
		for _, e := range p.Entries {
			name := e.Name
			if s.Pair.Sub != "" {
				if name == s.Pair.Sub {
					continue
				}
				name = strings.TrimPrefix(name, s.Pair.Sub+"/")
			}
			c := rec{name: name, known: true, there: e.Rev, remoteOnly: true}
			switch {
			case e.Deleted:
				c.there = revNone
			case e.Dir:
				c.there = revDir
			}
			changes.add(c)
		}
		cursor = p.Cursor
		if !p.More {
			break
		}
	}
	src, err := changes.sorted()
	if err != nil {
		return err
	}
	var under source = old
	if copied {
		under = forgotten{old}
	}
	merged := newLayers(under, src)
	return writeStore(s.StateFile, s.id, cursor, merged, old)
}

// badName says why a name from the server cannot be a file here.  The server is not trusted with where files go.
func badName(name string) string {
	if name == "" || path.Clean(name) != name || !filepath.IsLocal(filepath.FromSlash(name)) || strings.ContainsAny(name, "\\\x00") {
		return "not a name inside the folder"
	}
	for _, part := range strings.Split(name, "/") {
		if strings.EqualFold(part, metaDir) || part == ".." || part == "." {
			return "a reserved name"
		}
		if runtime.GOOS == "windows" {
			base, _, _ := strings.Cut(strings.ToUpper(part), ".")
			reserved := base == "CON" || base == "PRN" || base == "AUX" || base == "NUL" ||
				len(base) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) && base[3] >= '1' && base[3] <= '9'
			if reserved || strings.ContainsAny(part, `<>:"|?*`) || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
				return "not a name Windows allows"
			}
		}
	}
	return ""
}

// leftOut says a name is not synced: this computer's patterns, the server's, and what programs and systems leave
// lying about.
func (s *Syncer) leftOut(name string, dir bool) bool {
	return matches(s.exclude, name, dir) || s.ignored(name, dir)
}

// ignored is what is left out on every computer.  A folder that was deleted may be taken away with such things in it,
// but not with what only this computer leaves out.
func (s *Syncer) ignored(name string, dir bool) bool {
	// the builds that clients update from: fetched when wanted, and not to be changed from here
	top := name
	if s.Pair.Sub != "" {
		top = s.Pair.Sub + "/" + name
	}
	if first, _, _ := strings.Cut(top, "/"); strings.EqualFold(first, ClientsDir) {
		return true
	}
	parts := strings.Split(name, "/")
	for i := range parts {
		isDir := dir || i < len(parts)-1
		base := parts[i]
		if base == metaDir || base == ".filedir" || junk(base) || strings.HasPrefix(base, ".wordcraft-save-") {
			return true
		}
		full := strings.Join(parts[:i+1], "/")
		if s.Pair.Sub != "" {
			full = s.Pair.Sub + "/" + full
		}
		for _, p := range s.ignore {
			dirOnly := strings.HasSuffix(p, "/")
			p = strings.TrimSuffix(p, "/")
			if dirOnly && !isDir {
				continue
			}
			if ok, _ := path.Match(p, full); ok {
				return true
			}
			if ok, _ := path.Match(p, base); ok {
				return true
			}
		}
	}
	return false
}

// scan reads the directory: name to what is there.  A file whose size and time are as last agreed is not read again.
func (s *Syncer) skip(name, why string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.res.Skipped = append(s.res.Skipped, name+": "+why)
}

// count adds one to a number of the result.
func (s *Syncer) count(n *int) {
	s.mu.Lock()
	*n++
	s.mu.Unlock()
}

type action int

const (
	actNone action = iota
	actAgree
	actDownload
	actDeleteHere
	actUpload
	actDeleteThere
	actConflict
	actMoveHere  // renamed on the server: renamed here too
	actMoveThere // renamed here: renamed on the server too
)

// decide compares the three.  known says the server has spoken of the name.
func decide(here, there, base string, known bool) action {
	if !known {
		there = revNone
		if here == base { // the server no longer mentions it and did not say deleted: offered again, not removed
			base = revNone
		}
	}
	switch {
	case here == there:
		if here == base {
			return actNone
		}
		return actAgree
	case here == base:
		if there == revNone {
			return actDeleteHere
		}
		return actDownload
	case there == base:
		if here == revNone {
			return actDeleteThere
		}
		return actUpload
	case here == revNone:
		return actDownload // deleted here, edited there
	case there == revNone:
		return actUpload // edited here, deleted there
	}
	return actConflict
}

type step struct {
	name        string
	act         action
	here        seen
	there, base string
	from        *step // a rename: what was at the old name
}

// Run makes one pass.
func (s *Syncer) Run(ctx context.Context) (Result, error) {
	s.res = Result{}
	// the folder itself may be a link: it is where it leads that is synced, and walking a link finds nothing
	if r, err := Resolve(s.Pair.Local); err == nil {
		s.Pair.Local = r
	}
	marker, err := os.ReadFile(filepath.Join(s.Pair.Local, metaDir, markerFile))
	if err != nil || len(marker) == 0 {
		return s.res, ErrNoFolder
	}
	folders, ro, err := s.Client.Folders(ctx)
	if err != nil {
		return s.res, err
	}
	found := false
	for _, f := range folders {
		if f.ID == s.Pair.Folder {
			// before anything is looked at: one account's files must not reach another's private folder
			if f.Owner != s.Pair.Owner {
				return s.res, ErrNotYours
			}
			found, s.ignore, s.maxSize = true, f.Ignore, int64(f.MaxFileMB)<<20
		}
	}
	if !found {
		return s.res, fmt.Errorf("the server has no folder %q", s.Pair.Folder)
	}
	s.ro, s.id = ro, string(marker)
	s.exclude = Patterns(s.Pair.Exclude)
	// summed before the pass looks, so that what changes while it runs is seen by the next
	var key string
	var sum uint64
	quiet := false
	if s.Quiet != nil {
		key = s.key(marker, ro)
		start := time.Now()
		sum, quiet = s.sum()
		s.Quiet.Took = time.Since(start)
		if quiet {
			same, err := s.nothingNew(ctx, key, sum)
			if err != nil {
				return s.res, err
			}
			if same {
				s.res.Skipped = append([]string(nil), s.Quiet.skipped...)
				return s.res, nil
			}
		}
		*s.Quiet = Quiet{Took: s.Quiet.Took} // it says nothing until this pass has gone through
	}
	s.emptyTrash()
	if err := s.fetchRemote(ctx); err != nil {
		return s.res, err
	}
	s.clear()
	s.saved, s.started, s.total, s.running = time.Now(), 0, 0, nil
	err = s.reconcile(ctx)
	// what was agreed goes into the record, also when the pass broke off
	if serr := s.save(); serr != nil && err == nil {
		err = serr
	}
	if serr := foldJournal(s.StateFile, s.id); serr != nil && err == nil {
		err = serr
	}
	s.st, s.dirty = state{}, nil
	if quiet && err == nil && ctx.Err() == nil {
		cursor := ""
		if st, err := openStore(s.StateFile, s.id); err == nil && st != nil {
			cursor = st.cursor
			st.close()
		}
		*s.Quiet = Quiet{key: key, cursor: cursor, sum: sum, at: time.Now().Round(0), skipped: append([]string(nil), s.res.Skipped...), Took: s.Quiet.Took}
	}
	return s.res, err
}

// pair is one name as the record and the walk have it.
type pair struct {
	rec  rec
	here *found // nil: not on this computer
}

// compare reads the record and the folder side by side and calls use for every name in either that is to be looked
// at.  What cannot be looked at is left entirely alone, with all that is in it; tell says whether to report it.
func (s *Syncer) compare(ctx context.Context, tell bool, use func(pair, func(why string)) error) error {
	record, err := openStore(s.StateFile, s.id)
	if err != nil {
		return err
	}
	defer record.close()
	walk, err := s.newWalker()
	if err != nil {
		return err
	}
	skip := func(name, why string) {
		if tell {
			s.skip(name, why)
		}
	}
	c, cerr := record.next()
	f, has := walk.next()
	blind := "" // all below this is left alone
	var forget []rec
	// the name last taken at each depth: two that differ only in capitals are one file on Windows and macOS
	var taken []string
	for n := 0; cerr == nil || has; n++ {
		if n%1000 == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		var p pair
		order := 0
		switch {
		case cerr != nil:
			order = 1
		case !has:
			order = -1
		default:
			order = cmpName(c.name, f.name)
		}
		if order <= 0 {
			p.rec = c
			c, cerr = record.next()
		}
		if order >= 0 {
			here := f
			p.here, p.rec.name = &here, f.name
			f, has = walk.next()
		}
		name := p.rec.name
		if blind != "" && strings.HasPrefix(name, blind) {
			continue
		}
		if p.here != nil && p.here.why != "" {
			if !p.here.gone {
				skip(name, p.here.why)
			}
			blind = name + "/"
			continue
		}
		if p.here == nil && p.rec.empty() {
			continue
		}
		if why := badName(name); why != "" {
			skip(name, why)
			continue
		}
		if dir := p.rec.base.Rev == revDir || p.rec.there == revDir; s.leftOut(name, dir) {
			if p.rec.base.Rev != "" && matches(s.exclude, name, dir) {
				forget = append(forget, rec{name: name, known: p.rec.known, there: p.rec.there})
				if len(forget) >= 4000 {
					if err := appendJournal(s.StateFile, s.id, forget); err != nil {
						return err
					}
					forget = forget[:0]
				}
			}
			continue
		}
		if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
			// a name that is on its way out is no rival: that is how a change of capitals alone arrives
			gone := !p.rec.known || p.rec.there == revNone
			leaving := p.rec.base.Rev != "" && (p.here == nil && (gone || p.rec.there == p.rec.base.Rev) || p.here != nil && gone)
			if !leaving {
				parts := strings.Split(name, "/")
				d := len(parts) - 1
				if d < len(taken) && taken[d] != parts[d] && strings.EqualFold(taken[d], parts[d]) && strings.Join(taken[:d], "/") == strings.Join(parts[:d], "/") {
					skip(name, "differs only in capitals from "+strings.Join(taken[:d+1], "/"))
					blind = name + "/"
					continue
				}
				taken = append(taken[:0], parts...)
			}
		}
		if err := use(p, func(why string) { skip(name, why); blind = name + "/" }); err != nil {
			return err
		}
	}
	if cerr != nil && cerr != io.EOF {
		return cerr
	}
	if len(forget) > 0 {
		return appendJournal(s.StateFile, s.id, forget)
	}
	return nil
}

// here is what is on this computer under p, reading the file only if its size and time do not say it is unchanged.
func here(p pair) (seen, error) {
	f, base := p.here, p.rec.base
	switch {
	case f == nil:
		return seen{}, nil
	case f.dir:
		return seen{Rev: revDir}, nil
	case base.Rev != "" && base.Rev != revDir && base.Size == f.size && base.ModNs == f.modNs:
		return base, nil
	}
	rev, st, err := revOfFile(f.path)
	if err != nil {
		return seen{}, err
	}
	return seen{rev, st.Size(), st.ModTime().UnixNano()}, nil
}

func isDel(a action) bool { return a == actDeleteHere || a == actDeleteThere }

// reconcile compares the three and carries out what differs.  It reads twice.  The first time only to find what was
// deleted, which is little and is kept, so that a file which went from one place and came to another is renamed.
// The second time what differs is carried out a chunk at a time.  Deletions come last and deepest first, so that a
// folder is empty when its turn comes.
func (s *Syncer) reconcile(ctx context.Context) error {
	var deletes []step
	held := map[string]rec{} // the records of the deletions
	err := s.compare(ctx, false, func(p pair, _ func(string)) error {
		c := p.rec
		changed := p.here == nil || c.base.Rev == "" || !c.known || c.base.Rev != c.there ||
			!p.here.dir && (p.here.size != c.base.Size || p.here.modNs != c.base.ModNs)
		if !changed {
			return nil
		}
		if !(p.here != nil && p.here.dir) && c.there != revDir && c.base.Rev != revDir {
			s.total++ // roughly the files there are to send, fetch or remove, for Progress
		}
		// only what has a base can have been deleted, and with the file here and on the server it has not been
		if c.base.Rev == "" || p.here != nil && c.known && c.there != revNone {
			return nil
		}
		h, err := here(p)
		if err != nil {
			return nil
		}
		if act := decide(h.Rev, c.there, c.base.Rev, c.known); isDel(act) {
			deletes = append(deletes, step{c.name, act, h, c.there, c.base.Rev, nil})
			held[c.name] = c
		}
		return nil
	})
	if err != nil {
		return err
	}
	size := s.Chunk
	if size <= 0 {
		size = 4000
	}
	var chunk []step
	var records []rec
	flush := func() error {
		if len(chunk) == 0 {
			return nil
		}
		// what came may be what went from elsewhere
		list := s.renames(append(append(make([]step, 0, len(deletes)+len(chunk)), deletes...), chunk...))
		left := map[string]bool{}
		var now []step
		for _, st := range list {
			if isDel(st.act) {
				left[st.name] = true
			} else {
				now = append(now, st)
			}
		}
		s.clear()
		for _, c := range records {
			s.hold(c)
		}
		rest := deletes[:0]
		for _, d := range deletes {
			if left[d.name] {
				rest = append(rest, d)
			} else {
				s.hold(held[d.name])
			}
		}
		deletes = rest
		err := s.carryOut(ctx, now)
		if serr := s.save(); serr != nil && err == nil {
			err = serr
		}
		chunk, records = chunk[:0], records[:0]
		return err
	}
	err = s.compare(ctx, true, func(p pair, unreadable func(string)) error {
		c := p.rec
		h, err := here(p)
		if err != nil {
			unreadable(err.Error())
			return nil
		}
		act := decide(h.Rev, c.there, c.base.Rev, c.known)
		if act == actNone || isDel(act) {
			return nil
		}
		chunk = append(chunk, step{c.name, act, h, c.there, c.base.Rev, nil})
		records = append(records, c)
		if len(chunk) >= size {
			return flush()
		}
		return nil
	})
	if err == nil {
		err = flush()
	}
	if err != nil {
		return err
	}
	if len(deletes) == 0 {
		return nil
	}
	// a folder that was taken away while the pass ran must not pass for one that was emptied
	if m, err := os.ReadFile(filepath.Join(s.Pair.Local, metaDir, markerFile)); err != nil || string(m) != s.id {
		return ErrNoFolder
	}
	sort.SliceStable(deletes, func(i, j int) bool { return strings.Count(deletes[i].name, "/") > strings.Count(deletes[j].name, "/") })
	s.clear()
	for _, d := range deletes {
		s.hold(held[d.name])
	}
	return s.carryOut(ctx, deletes)
}

// renames finds the files that only changed their name: one that went and one that came with the same content become
// one step that renames, so that nothing is sent or fetched.  One that was also changed is not recognised.
func (s *Syncer) renames(steps []step) []step {
	type key struct {
		to  action // what the step that goes with it does
		rev string
	}
	gone := map[key][]int{}
	for i, st := range steps {
		switch {
		case st.act == actDeleteHere && st.here.Rev != revDir && st.here.Rev != revNone:
			gone[key{actDownload, st.here.Rev}] = append(gone[key{actDownload, st.here.Rev}], i)
		case st.act == actDeleteThere && st.there != revDir && st.there != revNone && !s.ro:
			gone[key{actUpload, st.there}] = append(gone[key{actUpload, st.there}], i)
		}
	}
	used := map[int]bool{}
	// files of one name first: a folder that was renamed may hold several that are alike
	for _, sameName := range []bool{true, false} {
		for i, st := range steps {
			var k key
			switch {
			case st.act == actDownload && st.here.Rev == revNone && st.there != revDir:
				k = key{actDownload, st.there}
			case st.act == actUpload && st.there == revNone && st.here.Rev != revDir:
				k = key{actUpload, st.here.Rev}
			default:
				continue
			}
			list := gone[k]
			for n, j := range list {
				if sameName && !strings.EqualFold(path.Base(steps[j].name), path.Base(st.name)) {
					continue
				}
				from := steps[j]
				steps[i].from = &from
				steps[i].act = actMoveHere
				if k.to == actUpload {
					steps[i].act = actMoveThere
				}
				used[j] = true
				gone[k] = slices.Delete(list, n, n+1)
				break
			}
		}
	}
	out := steps[:0]
	for i, st := range steps {
		if !used[i] {
			out = append(out, st)
		}
	}
	return out
}

// carryOut takes the steps: first what has to be done in order (folders, conflicts), then the files to send and fetch,
// Parallel of them at once, and the removals last.  It ends at the first failure that leaves no point in going on.
func (s *Syncer) carryOut(ctx context.Context, steps []step) error {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	var before, moves, after []step
	for _, st := range steps {
		switch {
		case st.act == actDeleteHere || st.act == actDeleteThere:
			after = append(after, st)
		case st.act == actMoveHere || st.act == actMoveThere,
			st.act == actDownload && st.there != revDir && st.here.Rev != revDir,
			st.act == actUpload && st.here.Rev != revDir:
			moves = append(moves, st)
		default:
			before = append(before, st)
		}
	}
	var firstErr error
	fail := func(err error) {
		s.mu.Lock()
		if firstErr == nil {
			firstErr = err
		}
		s.mu.Unlock()
		stop() // the others break off; what they have fetched is kept for the next pass
	}
	failed := func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return firstErr != nil
	}
	one := func(st step) {
		if ctx.Err() != nil {
			if !failed() {
				fail(ctx.Err())
			}
			return
		}
		var doing *Progress
		if d := s.doing(st); d != "" {
			s.mu.Lock()
			s.started++
			doing = &Progress{Doing: d, Name: st.name, N: s.started, Total: max(s.total, s.started)}
			s.running = append(s.running, *doing)
			s.tell()
			s.mu.Unlock()
		}
		err := s.do(ctx, st)
		s.mu.Lock()
		if doing != nil {
			for i, p := range s.running {
				if p.Name == st.name {
					s.running = append(s.running[:i], s.running[i+1:]...)
					break
				}
			}
			if len(s.running) > 0 {
				s.tell()
			}
		}
		if err == nil && time.Since(s.saved) > 5*time.Second {
			s.saved = time.Now()
			err = s.save()
			if err != nil {
				s.mu.Unlock()
				fail(err)
				return
			}
		}
		s.mu.Unlock()
		switch {
		case err == nil:
		case errors.Is(err, errMoved) || isConflict(err):
			s.skip(st.name, "it changed meanwhile; the next pass takes it")
		case errors.Is(err, ErrSignIn) || passing(err) || ctx.Err() != nil:
			if !failed() { // else: broken off because another failed
				fail(err) // the network or the sign-in: no point going on
			}
		default:
			s.skip(st.name, err.Error())
		}
	}
	inTurn := func(list []step) {
		for _, st := range list {
			if failed() {
				break
			}
			one(st)
		}
	}
	atOnce := func(list []step) {
		work := make(chan step)
		var wg sync.WaitGroup
		for n, end := 0, max(1, min(s.Parallel, len(list))); n < end; n++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for st := range work {
					if !failed() {
						one(st)
					}
				}
			}()
		}
		for _, st := range list {
			if failed() {
				break
			}
			work <- st
		}
		close(work)
		wg.Wait()
	}
	// Making and removing on the server costs a round trip each, so those go side by side too.  A folder has to be
	// there before what is in it, and has to be emptied before it goes: folders are taken one depth at a time.
	byDepth := func(list []step, deepestFirst bool) {
		levels := map[int][]step{}
		var depths []int
		for _, st := range list {
			d := strings.Count(st.name, "/")
			if levels[d] == nil {
				depths = append(depths, d)
			}
			levels[d] = append(levels[d], st)
		}
		sort.Ints(depths)
		if deepestFirst {
			sort.Sort(sort.Reverse(sort.IntSlice(depths)))
		}
		for _, d := range depths {
			atOnce(levels[d])
		}
	}
	var first, newFolders, gone, goneFolders, last []step
	for _, st := range before {
		if st.act == actUpload {
			newFolders = append(newFolders, st)
		} else {
			first = append(first, st)
		}
	}
	for _, st := range after {
		switch {
		case st.act != actDeleteThere:
			last = append(last, st)
		case st.there == revDir:
			goneFolders = append(goneFolders, st)
		default:
			gone = append(gone, st)
		}
	}
	inTurn(first)
	byDepth(newFolders, false)
	atOnce(moves)
	atOnce(gone)
	byDepth(goneFolders, true)
	inTurn(last)
	return firstErr
}

// tell reports the file taken up last of those still on their way.  s.mu is held, so that reports come in order.
func (s *Syncer) tell() {
	if s.Progress != nil {
		p := s.running[len(s.running)-1]
		p.N, p.Also = s.started, len(s.running)-1
		s.Progress(p)
	}
}

// inside: a is b, or is in it.
func inside(a, b string) bool {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" { // names there do not differ by their capitals
		a, b = strings.ToLower(a), strings.ToLower(b)
	}
	rel, err := filepath.Rel(b, a)
	return err == nil && (rel == "." || filepath.IsLocal(rel))
}

// stat looks at what is at p: at what a link leads to when links are followed, otherwise at the link.
func (s *Syncer) stat(p string) (os.FileInfo, error) {
	if s.Follow {
		return os.Stat(p)
	}
	return os.Lstat(p)
}

// move renames, and copies where a followed link leads to another disk.
func move(from, to string) error {
	err := os.Rename(from, to)
	if err == nil || !crossDevice(err) {
		return err
	}
	st, err := os.Lstat(from)
	if err != nil {
		return err
	}
	switch {
	case st.Mode()&fs.ModeSymlink != 0:
		target, err := os.Readlink(from)
		if err != nil {
			return err
		}
		if err := os.Symlink(target, to); err != nil {
			return err
		}
	case st.Mode().IsRegular():
		// the name is one that is never synced, should the program stop halfway
		tmp := filepath.Join(filepath.Dir(to), ".~lock.filedir-"+filepath.Base(to))
		if err := copyFile(from, tmp, st); err != nil {
			os.Remove(tmp)
			return err
		}
		if err := os.Rename(tmp, to); err != nil {
			os.Remove(tmp)
			return err
		}
	default:
		return errors.New("a folder cannot be moved to another disk")
	}
	return os.Remove(from)
}

func copyFile(from, to string, st os.FileInfo) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, st.Mode().Perm())
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Chtimes(to, st.ModTime(), st.ModTime())
}

// disk is the path of a name, after checking that every step on the way is a directory: a link counts as one only
// when links are followed.
func (s *Syncer) disk(name string) (string, error) {
	p := s.Pair.Local
	parts := strings.Split(name, "/")
	for i, part := range parts {
		p = filepath.Join(p, part)
		if i == len(parts)-1 {
			break
		}
		st, err := s.stat(p)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return "", local(err)
		}
		if !st.IsDir() {
			return "", local(fmt.Errorf("%s is in the way", part))
		}
	}
	return p, nil
}

// untouched says what is at p is still what the scan saw.
func (s *Syncer) untouched(p string, was seen) bool {
	st, err := s.stat(p)
	switch {
	case was.Rev == revNone:
		return os.IsNotExist(err)
	case err != nil:
		return false
	case was.Rev == revDir:
		return st.IsDir()
	}
	return st.Mode().IsRegular() && st.Size() == was.Size && st.ModTime().UnixNano() == was.ModNs
}

// trash moves what is at p into the pair's trash.
func (s *Syncer) trash(name, p string) error {
	dst := filepath.Join(s.Pair.Local, metaDir, "trash", time.Now().Format("20060102-150405.000000"), filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return local(err)
	}
	if err := move(p, dst); err != nil {
		return local(err)
	}
	return nil
}

// onlyLeftOut says a folder holds nothing but files that are not synced.
func (s *Syncer) onlyLeftOut(p, name string) bool {
	ents, err := os.ReadDir(p)
	if err != nil {
		return false
	}
	for _, e := range ents {
		if !s.ignored(name+"/"+e.Name(), e.IsDir()) {
			return false
		}
	}
	return true
}

// emptyTrash removes what has been in the trash for 30 days.
func (s *Syncer) emptyTrash() {
	d := filepath.Join(s.Pair.Local, metaDir, "trash")
	ents, err := os.ReadDir(d)
	if err != nil {
		return
	}
	for _, e := range ents {
		when, err := time.ParseInLocation("20060102-150405.000000", e.Name(), time.Local)
		if err == nil && time.Since(when) > 30*24*time.Hour {
			os.RemoveAll(filepath.Join(d, e.Name()))
		}
	}
}

func (s *Syncer) remoteName(n string) string {
	if s.Pair.Sub == "" {
		return n
	}
	return s.Pair.Sub + "/" + n
}

// doing says what a step does to a file, for Progress: "" for folders and for what moves nothing.
func (s *Syncer) doing(st step) string {
	switch {
	case st.act == actDownload && st.there != revDir, st.act == actConflict && st.there != revDir && st.here.Rev != revDir:
		return "Downloading"
	case st.act == actUpload && st.here.Rev != revDir && !s.ro:
		return "Uploading"
	case st.act == actDeleteHere && st.here.Rev != revDir, st.act == actDeleteThere && st.there != revDir && !s.ro:
		return "Removing"
	case st.act == actMoveHere || st.act == actMoveThere:
		return "Renaming"
	}
	return ""
}

func (s *Syncer) do(ctx context.Context, st step) error {
	p, err := s.disk(st.name)
	if err != nil {
		return err
	}
	folder, remote := s.Pair.Folder, s.remoteName(st.name)
	agree := func(v seen) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if v.Rev == revNone {
			delete(s.st.Base, st.name)
		} else {
			s.st.Base[st.name] = v
		}
		s.st.Remote[st.name] = v.Rev
		s.dirty[st.name] = true
		if v.Rev == revNone {
			return
		}
		// a file or folder that both sides have means both have the folders above it
		for d := path.Dir(st.name); d != "."; d = path.Dir(d) {
			s.st.Base[d], s.st.Remote[d] = seen{Rev: revDir}, revDir
			s.dirty[d] = true
		}
	}
	// the old name of a rename is nothing on either side now
	forget := func(name string) {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.st.Base, name)
		s.st.Remote[name] = revNone
		s.dirty[name] = true
	}
	switch st.act {
	case actMoveHere:
		old, err := s.disk(st.from.name)
		if err != nil {
			return err
		}
		// on a disk that takes capitals for the same, the new name finds the old file
		if !s.untouched(old, st.from.here) || !strings.EqualFold(st.from.name, st.name) && !s.untouched(p, st.here) {
			return errMoved
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return local(err)
		}
		if err := move(old, p); err != nil {
			return local(err)
		}
		info, err := s.stat(p)
		if err != nil {
			return local(err)
		}
		s.count(&s.res.Renamed)
		forget(st.from.name)
		agree(seen{st.there, info.Size(), info.ModTime().UnixNano()})
	case actMoveThere:
		if !s.untouched(p, st.here) {
			return errMoved
		}
		err := s.Client.call(ctx, "POST", "/api/sync/rename",
			map[string]string{"folder": folder, "from": s.remoteName(st.from.name), "to": remote, "base": st.from.there}, nil)
		var refused *apiError
		if errors.As(err, &refused) && !passing(err) && !errors.Is(err, ErrSignIn) {
			// the server will not rename it: send it under the new name, then take the old one away
			if err := s.give(ctx, st, p, revNone, agree); err != nil {
				return err
			}
			return s.do(ctx, *st.from)
		}
		if err != nil {
			return err
		}
		s.count(&s.res.Renamed)
		forget(st.from.name)
		agree(st.here)
	case actAgree:
		agree(st.here)
	case actDownload:
		return s.take(ctx, st, p, agree)
	case actDeleteHere:
		if !s.untouched(p, st.here) {
			return errMoved
		}
		if st.here.Rev == revDir {
			if err := os.Remove(p); err != nil { // only when empty
				if !s.onlyLeftOut(p, st.name) {
					s.skip(st.name, "deleted on the server; kept here because it is not empty")
					return nil
				}
				if err := s.trash(st.name, p); err != nil {
					return err
				}
			}
		} else if err := s.trash(st.name, p); err != nil {
			return err
		}
		s.count(&s.res.DeletedHere)
		agree(seen{})
	case actDeleteThere:
		if s.ro {
			s.skip(st.name, "deleted here; this account may only read")
			return nil
		}
		// it may have come back since the folder was read
		if _, err := s.stat(p); !os.IsNotExist(err) {
			return errMoved
		}
		err := s.Client.call(ctx, "POST", "/api/sync/delete", map[string]string{"folder": folder, "path": remote, "base": st.there}, nil)
		// the server keeps a folder that still holds something: here that may be what this computer leaves out.  The
		// folder is then no longer agreed on, and comes back.
		if st.there == revDir && len(s.exclude) > 0 && isConflict(err) {
			s.mu.Lock()
			defer s.mu.Unlock()
			delete(s.st.Base, st.name)
			s.dirty[st.name] = true
			return nil
		}
		if err != nil {
			return err
		}
		s.count(&s.res.DeletedThere)
		agree(seen{})
	case actUpload:
		base := st.there
		s.mu.Lock()
		_, known := s.st.Remote[st.name]
		s.mu.Unlock()
		if !known {
			base = revNone
		}
		return s.give(ctx, st, p, base, agree)
	case actConflict:
		if st.here.Rev == revDir || st.there == revDir {
			s.skip(st.name, "a file on one side and a folder on the other; rename one of them")
			return nil
		}
		if !s.untouched(p, st.here) {
			return errMoved
		}
		ext := filepath.Ext(p)
		kept := fmt.Sprintf("%s (conflict %s %s)%s", strings.TrimSuffix(p, ext), safeName(s.Name), time.Now().Format("2006-01-02 150405"), ext)
		if err := os.Rename(p, kept); err != nil {
			return local(err)
		}
		rel, _ := filepath.Rel(s.Pair.Local, kept)
		s.res.Conflicts = append(s.res.Conflicts, filepath.ToSlash(rel))
		st.here = seen{}
		return s.take(ctx, st, p, agree) // the copy kept here goes up in the next pass
	}
	return nil
}

func safeName(n string) string {
	return strings.Map(func(r rune) rune {
		if strings.ContainsRune(`<>:"/\|?*`, r) || r < 32 {
			return '-'
		}
		return r
	}, n)
}

// take brings the server's version to p.
func (s *Syncer) take(ctx context.Context, st step, p string, agree func(seen)) error {
	if st.there == revDir {
		if st.here.Rev != revNone && st.here.Rev != revDir {
			if !s.untouched(p, st.here) {
				return errMoved
			}
			if err := s.trash(st.name, p); err != nil {
				return err
			}
		}
		if err := os.MkdirAll(p, 0o755); err != nil {
			return local(err)
		}
		agree(seen{Rev: revDir})
		return nil
	}
	if st.here.Rev == revDir {
		s.skip(st.name, "a folder here and a file on the server; rename the folder")
		return nil
	}
	tmp := filepath.Join(s.Pair.Local, metaDir, "tmp")
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		return local(err)
	}
	if len(st.there) != 64 || strings.Trim(st.there, "0123456789abcdef") != "" {
		return errors.New("the server sent something that is not a revision")
	}
	// named for the file as well as for what is in it: two files that are alike may be on their way at once
	id, _, err := revOfReader(strings.NewReader(st.name), 0)
	if err != nil {
		return err
	}
	part := filepath.Join(tmp, st.there+"-"+id[:16]+".part")
	if err := s.Client.download(ctx, s.Pair.Folder, s.remoteName(st.name), st.there, part); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return local(err)
	}
	// a file that is a followed link is written where it leads, and stays a link
	if s.Follow {
		if l, err := os.Lstat(p); err == nil && l.Mode()&fs.ModeSymlink != 0 {
			if to, err := filepath.EvalSymlinks(p); err == nil {
				p = to
			}
		}
	}
	if !s.untouched(p, st.here) { // edited while the download ran
		return errMoved
	}
	mode := os.FileMode(0o644)
	if st.here.Rev != revNone {
		if old, err := os.Lstat(p); err == nil {
			mode = old.Mode().Perm()
		}
		if err := s.trash(st.name, p); err != nil {
			return err
		}
	}
	os.Chmod(part, mode)
	if err := move(part, p); err != nil {
		return local(err)
	}
	info, err := os.Lstat(p)
	if err != nil {
		return local(err)
	}
	s.count(&s.res.Down)
	agree(seen{st.there, info.Size(), info.ModTime().UnixNano()})
	return nil
}

// give sends what is at p to the server.
func (s *Syncer) give(ctx context.Context, st step, p, base string, agree func(seen)) error {
	if s.ro {
		s.skip(st.name, "changed here; this account may only read")
		return nil
	}
	if st.here.Rev == revDir {
		if err := s.Client.call(ctx, "POST", "/api/sync/mkdir", map[string]string{"folder": s.Pair.Folder, "path": s.remoteName(st.name)}, nil); err != nil {
			return err
		}
		agree(seen{Rev: revDir})
		return nil
	}
	if s.maxSize > 0 && st.here.Size > s.maxSize {
		s.skip(st.name, "larger than the folder allows")
		return nil
	}
	if !s.untouched(p, st.here) {
		return errMoved
	}
	if err := s.Client.upload(ctx, s.Pair.Folder, s.remoteName(st.name), p, st.here.Size, base, st.here.Rev); err != nil {
		return err
	}
	s.count(&s.res.Up)
	agree(st.here)
	return nil
}
