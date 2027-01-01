package engine

// The folder here is walked in the order the record is kept in, one folder's names at a time.

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"

	"filedir/client/slices"
)

// found is a name on this computer.
type found struct {
	name        string
	path        string
	dir         bool
	size, modNs int64
	why         string // not empty: it cannot be synced, and what is in it is left alone
	gone        bool   // it went while the folder was being read: left alone too, and nothing to report
}

type frame struct {
	dir, prefix string
	ents        []fs.DirEntry
}

type walker struct {
	s     *Syncer
	root  string
	stack []frame
	// where links have been followed to: nothing is read twice, so that no link leads round in a circle
	taken []string
}

func readNames(dir string) ([]fs.DirEntry, error) {
	f, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	ents, err := f.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	sort.Slice(ents, func(i, j int) bool { return cmpPart(ents[i].Name(), ents[j].Name()) < 0 })
	return ents, nil
}

// newWalker fails if the folder itself cannot be read: it must not pass for an empty one, or everything in it would
// be deleted on the server.
func (s *Syncer) newWalker() (*walker, error) {
	root, err := Resolve(s.Pair.Local)
	if err != nil {
		return nil, err
	}
	ents, err := readNames(root)
	if err != nil {
		return nil, err
	}
	return &walker{s: s, root: root, stack: []frame{{root, "", ents}}, taken: []string{root}}, nil
}

// next gives the next name; false: there are no more.
func (w *walker) next() (found, bool) {
	for len(w.stack) > 0 {
		top := &w.stack[len(w.stack)-1]
		if len(top.ents) == 0 {
			w.stack = w.stack[:len(w.stack)-1]
			continue
		}
		d := top.ents[0]
		top.ents = top.ents[1:]
		f := found{name: path.Join(top.prefix, d.Name()), path: filepath.Join(top.dir, d.Name()), dir: d.IsDir()}
		if w.s.leftOut(f.name, f.dir) {
			continue
		}
		if f.dir {
			return w.enter(f, f.path), true
		}
		info, err := d.Info()
		if os.IsNotExist(err) { // a rename carried out by this pass, or by a person meanwhile
			f.gone, f.why = true, "gone"
			return f, true
		}
		if err == nil && w.s.Follow && isLink(f.path, info.Mode()) {
			if info, err = os.Stat(f.path); err != nil {
				f.why = "a link that leads nowhere"
				return f, true
			}
			to, err := Resolve(f.path)
			if err != nil || inside(to, filepath.Join(w.root, metaDir)) {
				f.why = "a link that cannot be followed"
				return f, true
			}
			if info.IsDir() {
				if w.s.leftOut(f.name, true) {
					continue
				}
				if slices.ContainsFunc(w.taken, func(t string) bool { return inside(to, t) || inside(t, to) }) {
					f.why = "a link to something that is synced already"
					return f, true
				}
				w.taken = append(w.taken, to)
				f.dir = true
				return w.enter(f, to), true
			}
		}
		if err != nil || !info.Mode().IsRegular() {
			f.why = "not a plain file"
			return f, true
		}
		f.size, f.modNs = info.Size(), info.ModTime().UnixNano()
		return f, true
	}
	return found{}, false
}

// enter reads the folder f, at dir, to be walked next.
func (w *walker) enter(f found, dir string) found {
	ents, err := readNames(dir)
	if err != nil {
		f.why = err.Error()
		return f
	}
	w.stack = append(w.stack, frame{dir, f.name, ents})
	return f
}
