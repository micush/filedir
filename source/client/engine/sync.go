package engine

import (
	"context"
	"encoding/json"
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
}

// seen is a file as both sides last agreed on it, with what its copy here looked like then.
type seen struct {
	Rev   string `json:"r"`
	Size  int64  `json:"s,omitempty"`
	ModNs int64  `json:"m,omitempty"`
}

type state struct {
	ID     string            `json:"id"` // the marker's: a state is only good for the directory it was made with
	Cursor string            `json:"cursor,omitempty"`
	Remote map[string]string `json:"remote"` // what the server has ("" deleted)
	Base   map[string]seen   `json:"base"`
}

// Result is what a pass did.
type Result struct {
	Up, Down, DeletedHere, DeletedThere int
	Renamed                             int      // on one side or the other, with nothing sent
	Conflicts                           []string // the names this computer's versions were kept under
	Skipped                             []string // what could not be synced, and why
}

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

	st      state
	ro      bool
	ignore  []string
	maxSize int64
	res     Result
	mu      sync.Mutex // guards st, res and the two below, when files move side by side
	saved   time.Time
	started int
	running []Progress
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

func (s *Syncer) load() error {
	id, err := os.ReadFile(filepath.Join(s.Pair.Local, metaDir, markerFile))
	if err != nil || len(id) == 0 {
		return ErrNoFolder
	}
	s.st = state{}
	b, err := os.ReadFile(s.StateFile)
	switch {
	case os.IsNotExist(err):
	case err != nil:
		return err
	default:
		if err := json.Unmarshal(b, &s.st); err != nil {
			return fmt.Errorf("%s cannot be read: %w", s.StateFile, err)
		}
	}
	if s.st.ID != string(id) { // a new or another directory: nothing has been agreed, so nothing is taken for deleted
		s.st = state{ID: string(id)}
	}
	if s.st.Remote == nil {
		s.st.Remote = map[string]string{}
	}
	if s.st.Base == nil {
		s.st.Base = map[string]seen{}
	}
	return nil
}

func (s *Syncer) save() error {
	b, err := json.Marshal(s.st)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.StateFile), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(s.StateFile), "state-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), s.StateFile)
}

// fetchRemote brings s.st.Remote up to date from the change feed.
func (s *Syncer) fetchRemote(ctx context.Context) error {
	cursor := s.st.Cursor
	remote := s.st.Remote
	copied := false
	for {
		p, err := s.Client.changes(ctx, s.Pair.Folder, s.Pair.Sub, cursor)
		if err != nil {
			return err
		}
		if p.Reset && !copied {
			// the whole list comes anew.  What it does not mention is unknown, not deleted: a node that is still
			// catching up lacks files.
			remote, copied = map[string]string{}, true
		}
		for _, e := range p.Entries {
			name := e.Name
			if s.Pair.Sub != "" {
				if name == s.Pair.Sub {
					continue
				}
				name = strings.TrimPrefix(name, s.Pair.Sub+"/")
			}
			switch {
			case e.Deleted:
				remote[name] = revNone
			case e.Dir:
				remote[name] = revDir
			default:
				remote[name] = e.Rev
			}
		}
		cursor = p.Cursor
		if !p.More {
			s.st.Remote, s.st.Cursor = remote, cursor
			return nil
		}
	}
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

// leftOut says a name is not synced: the server's ignore patterns, and what programs and systems leave lying about.
func (s *Syncer) leftOut(name string, dir bool) bool {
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
func (s *Syncer) scan() (map[string]seen, map[string]bool, error) {
	here := map[string]seen{}
	blind := map[string]bool{} // could not be read: left entirely alone
	root, err := Resolve(s.Pair.Local)
	if err != nil {
		return nil, nil, err
	}
	// a folder that cannot be walked must not pass for an empty one: everything in it would be deleted on the server
	if info, err := os.Stat(root); err != nil {
		return nil, nil, err
	} else if !info.IsDir() {
		return nil, nil, fmt.Errorf("%s is not a folder", s.Pair.Local)
	}
	// where links have been followed to: nothing is read twice, so that no link leads round in a circle
	taken := []string{root}
	ignored := func(rel string, why string) {
		blind[rel] = true
		s.skip(rel, why)
	}
	var walk func(dir, prefix string) error
	walk = func(dir, prefix string) error {
		// with the separator at the end, a folder that is still behind a link is walked into
		return filepath.WalkDir(dir+string(filepath.Separator), func(p string, d fs.DirEntry, werr error) error {
			rel, _ := filepath.Rel(dir, p)
			rel = filepath.ToSlash(rel)
			if rel == "." {
				if werr == nil && !d.IsDir() {
					return fmt.Errorf("%s cannot be read as a folder", dir)
				}
				return werr
			}
			rel = path.Join(prefix, rel)
			if s.leftOut(rel, d != nil && d.IsDir()) {
				if d != nil && d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if werr != nil {
				ignored(rel, werr.Error())
				if d != nil && d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				here[rel] = seen{Rev: revDir}
				return nil
			}
			info, err := d.Info()
			if err == nil && s.Follow && isLink(p, info.Mode()) {
				if info, err = os.Stat(p); err != nil {
					ignored(rel, "a link that leads nowhere")
					return nil
				}
				to, err := Resolve(p)
				if err != nil || inside(to, filepath.Join(root, metaDir)) {
					ignored(rel, "a link that cannot be followed")
					return nil
				}
				if info.IsDir() {
					if s.leftOut(rel, true) {
						return nil
					}
					if slices.ContainsFunc(taken, func(t string) bool { return inside(to, t) || inside(t, to) }) {
						ignored(rel, "a link to something that is synced already")
						return nil
					}
					taken = append(taken, to)
					here[rel] = seen{Rev: revDir}
					if err := walk(to, rel); err != nil {
						ignored(rel, err.Error())
					}
					return nil
				}
			}
			if err != nil || !info.Mode().IsRegular() {
				ignored(rel, "not a plain file")
				return nil
			}
			if b, ok := s.st.Base[rel]; ok && b.Rev != revDir && b.Size == info.Size() && b.ModNs == info.ModTime().UnixNano() {
				here[rel] = b
				return nil
			}
			rev, st, err := revOfFile(p)
			if err != nil {
				ignored(rel, err.Error())
				return nil
			}
			here[rel] = seen{rev, st.Size(), st.ModTime().UnixNano()}
			return nil
		})
	}
	err = walk(root, "")
	return here, blind, err
}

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
	if err := s.load(); err != nil {
		return s.res, err
	}
	s.emptyTrash()
	folders, ro, err := s.Client.Folders(ctx)
	if err != nil {
		return s.res, err
	}
	found := false
	for _, f := range folders {
		if f.ID == s.Pair.Folder {
			found, s.ignore, s.maxSize = true, f.Ignore, int64(f.MaxFileMB)<<20
		}
	}
	if !found {
		return s.res, fmt.Errorf("the server has no folder %q", s.Pair.Folder)
	}
	s.ro = ro
	if err := s.fetchRemote(ctx); err != nil {
		return s.res, err
	}
	here, blind, err := s.scan()
	if err != nil {
		return s.res, err
	}
	names := map[string]bool{}
	for n := range here {
		names[n] = true
	}
	for n := range s.st.Base {
		names[n] = true
	}
	for n, r := range s.st.Remote {
		if r != revNone {
			names[n] = true
		}
	}
	folded := map[string]string{} // Windows and macOS take names that differ in case for one file
	var steps []step
	for _, n := range sortedKeys(names) {
		if blind[n] || underBlind(n, blind) {
			continue
		}
		if why := badName(n); why != "" {
			s.skip(n, why)
			continue
		}
		base := s.st.Base[n]
		there, known := s.st.Remote[n]
		if s.leftOut(n, base.Rev == revDir || there == revDir) {
			continue
		}
		if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
			// a name that is on its way out is no rival: that is how a change of capitals alone arrives
			act := decide(here[n].Rev, there, base.Rev, known)
			if act != actDeleteHere && act != actDeleteThere && (there != revNone || here[n].Rev != "") {
				k := strings.ToLower(n)
				if other, ok := folded[k]; ok {
					s.skip(n, "differs only in capitals from "+other)
					continue
				}
				folded[k] = n
			}
		}
		st := step{n, decide(here[n].Rev, there, base.Rev, known), here[n], there, base.Rev, nil}
		if st.act != actNone {
			steps = append(steps, st)
		}
	}
	steps = s.renames(steps)
	// deletions last and deepest first, so that a folder is empty when its turn comes; the rest from the top down
	isDel := func(a action) bool { return a == actDeleteHere || a == actDeleteThere }
	sort.SliceStable(steps, func(i, j int) bool {
		a, b := steps[i], steps[j]
		if isDel(a.act) != isDel(b.act) {
			return !isDel(a.act)
		}
		if isDel(a.act) {
			return strings.Count(a.name, "/") > strings.Count(b.name, "/")
		}
		return false
	})
	err = s.carryOut(ctx, steps)
	if serr := s.save(); serr != nil && err == nil {
		err = serr
	}
	return s.res, err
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
	total := 0
	var before, moves, after []step
	for _, st := range steps {
		if s.doing(st) != "" {
			total++
		}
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
	s.saved, s.started, s.running = time.Now(), 0, nil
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
			doing = &Progress{Doing: d, Name: st.name, N: s.started, Total: total}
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

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func underBlind(name string, blind map[string]bool) bool {
	for i := range name {
		if name[i] == '/' && blind[name[:i]] {
			return true
		}
	}
	return false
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
		if !s.leftOut(name+"/"+e.Name(), e.IsDir()) {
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
		if v.Rev == revNone {
			return
		}
		// a file or folder that both sides have means both have the folders above it
		for d := path.Dir(st.name); d != "."; d = path.Dir(d) {
			s.st.Base[d], s.st.Remote[d] = seen{Rev: revDir}, revDir
		}
	}
	// the old name of a rename is nothing on either side now
	forget := func(name string) {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.st.Base, name)
		s.st.Remote[name] = revNone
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
		err := s.Client.call(ctx, "POST", "/api/sync/delete", map[string]string{"folder": folder, "path": remote, "base": st.there}, nil)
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
