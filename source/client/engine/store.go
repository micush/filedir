package engine

// The record of what was synced is kept sorted by name in a file and read in step with the walk of the folder, so
// that a pass holds only what differs, however many files there are.  Changes are gathered by a sorter, which keeps a
// bounded number in memory and the rest in sorted runs on the disk.

import (
	"bufio"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// rec is what is recorded of one name.
type rec struct {
	name  string
	known bool   // the server has spoken of it
	there string // what the server has; "": deleted
	base  seen   // what both last agreed on; no Rev: nothing
	// remoteOnly: this says what the server has and nothing about base
	remoteOnly bool
}

// empty says the record tells nothing that its absence does not.
func (r rec) empty() bool { return r.base.Rev == "" && (!r.known || r.there == "") }

// combine is old with new laid over it.
func combine(old, new rec) rec {
	if new.remoteOnly {
		old.known, old.there = new.known, new.there
		return old
	}
	return new
}

// cmpFold compares two parts of a name without regard to capitals.
func cmpFold(a, b string) int {
	for a != "" && b != "" {
		x, n := utf8.DecodeRuneInString(a)
		y, m := utf8.DecodeRuneInString(b)
		if x, y = unicode.ToLower(x), unicode.ToLower(y); x != y {
			if x < y {
				return -1
			}
			return 1
		}
		a, b = a[n:], b[m:]
	}
	switch {
	case a != "":
		return 1
	case b != "":
		return -1
	}
	return 0
}

// cmpPart orders the names in one folder: without regard to capitals, then by them.
func cmpPart(a, b string) int {
	if c := cmpFold(a, b); c != 0 {
		return c
	}
	return strings.Compare(a, b)
}

// cmpName is the order of a walk: a folder, then all that is in it, then the next.  Names that differ only in
// capitals stand side by side.
func cmpName(a, b string) int {
	for {
		i, j := strings.IndexByte(a, '/'), strings.IndexByte(b, '/')
		x, y := a, b
		if i >= 0 {
			x = a[:i]
		}
		if j >= 0 {
			y = b[:j]
		}
		if c := cmpPart(x, y); c != 0 {
			return c
		}
		switch {
		case i < 0 && j < 0:
			return 0
		case i < 0:
			return -1
		case j < 0:
			return 1
		}
		a, b = a[i+1:], b[j+1:]
	}
}

func putString(w *bufio.Writer, s string) {
	var n [binary.MaxVarintLen64]byte
	w.Write(n[:binary.PutUvarint(n[:], uint64(len(s)))])
	w.WriteString(s)
}

func getString(r *bufio.Reader) (string, error) {
	n, err := binary.ReadUvarint(r)
	if err != nil {
		return "", err
	}
	if n > 1<<16 {
		return "", errors.New("the record is damaged")
	}
	b := make([]byte, n)
	_, err = io.ReadFull(r, b)
	return string(b), err
}

// A revision is 64 hex digits: it is kept as the 32 bytes they stand for.
func putRev(w *bufio.Writer, rev string) {
	var b [32]byte
	switch {
	case rev == "":
		w.WriteByte(0)
	case rev == revDir:
		w.WriteByte(1)
	case len(rev) == 64 && strings.Trim(rev, "0123456789abcdef") == "":
		hex.Decode(b[:], []byte(rev))
		w.WriteByte(2)
		w.Write(b[:])
	default:
		w.WriteByte(3)
		putString(w, rev)
	}
}

func getRev(r *bufio.Reader) (string, error) {
	kind, err := r.ReadByte()
	if err != nil {
		return "", err
	}
	switch kind {
	case 0:
		return "", nil
	case 1:
		return revDir, nil
	case 2:
		var b [32]byte
		_, err := io.ReadFull(r, b[:])
		return hex.EncodeToString(b[:]), err
	case 3:
		return getString(r)
	}
	return "", errors.New("the record is damaged")
}

func putRec(w *bufio.Writer, c rec) {
	putString(w, c.name)
	var flags byte
	if c.known {
		flags |= 1
	}
	if c.remoteOnly {
		flags |= 2
	}
	w.WriteByte(flags)
	putRev(w, c.there)
	putRev(w, c.base.Rev)
	if c.base.Rev != "" && c.base.Rev != revDir {
		var n [2 * binary.MaxVarintLen64]byte
		i := binary.PutVarint(n[:], c.base.Size)
		i += binary.PutVarint(n[i:], c.base.ModNs)
		w.Write(n[:i])
	}
}

// getRec reads one record; io.EOF: there is none.  Anything cut short is an error.
func getRec(r *bufio.Reader) (c rec, err error) {
	if _, err = r.Peek(1); err != nil {
		return c, err
	}
	cut := func(err error) (rec, error) {
		if err == io.EOF {
			err = io.ErrUnexpectedEOF
		}
		return rec{}, err
	}
	if c.name, err = getString(r); err != nil {
		return cut(err)
	}
	flags, err := r.ReadByte()
	if err != nil {
		return cut(err)
	}
	c.known, c.remoteOnly = flags&1 != 0, flags&2 != 0
	if c.there, err = getRev(r); err != nil {
		return cut(err)
	}
	if c.base.Rev, err = getRev(r); err != nil {
		return cut(err)
	}
	if c.base.Rev != "" && c.base.Rev != revDir {
		if c.base.Size, err = binary.ReadVarint(r); err != nil {
			return cut(err)
		}
		if c.base.ModNs, err = binary.ReadVarint(r); err != nil {
			return cut(err)
		}
	}
	return c, nil
}

// source gives records in order; io.EOF at the end.
type source interface {
	next() (rec, error)
}

const storeMagic = "FDS1\n"

// header is the start of the record file.
type header struct {
	id, cursor string // the marker's ID: a record is only good for the directory it was made with
	all, based uint64 // how many records, and how many of them have a base
}

// store reads the record file.
type store struct {
	header
	f    *os.File
	r    *bufio.Reader
	read uint64
}

// openStore opens the record at path; nil: there is none for the directory marked id.
func openStore(path, id string) (*store, error) {
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	s := &store{f: f, r: bufio.NewReaderSize(f, 1<<16)}
	fail := func(err error) (*store, error) {
		f.Close()
		return nil, fmt.Errorf("%s cannot be read: %w", path, err)
	}
	var magic [len(storeMagic)]byte
	var counts [16]byte
	if _, err := io.ReadFull(s.r, magic[:]); err != nil || string(magic[:]) != storeMagic {
		return fail(errors.New("it is not a record of a synced folder"))
	}
	if _, err := io.ReadFull(s.r, counts[:]); err != nil {
		return fail(err)
	}
	s.all, s.based = binary.LittleEndian.Uint64(counts[:]), binary.LittleEndian.Uint64(counts[8:])
	if s.id, err = getString(s.r); err != nil {
		return fail(err)
	}
	if s.cursor, err = getString(s.r); err != nil {
		return fail(err)
	}
	if s.id != id {
		f.Close()
		return nil, nil
	}
	return s, nil
}

func (s *store) next() (rec, error) {
	if s == nil {
		return rec{}, io.EOF
	}
	c, err := getRec(s.r)
	switch {
	case err == nil:
		s.read++
	case err == io.EOF && s.read != s.all: // a file cut short must not pass for a short list
		err = io.ErrUnexpectedEOF
	}
	return c, err
}

func (s *store) close() {
	if s != nil {
		s.f.Close()
	}
}

// replace puts the file from in the place of to.  Tests look at what is open when it is called.
var replace = os.Rename

// writeStore writes the record anew from src, which is in order, and puts it in the old one's place in one step.  old
// is the record src reads from, if it does: it is closed first, as Windows does not replace a file that is open.
func writeStore(path, id, cursor string, src source, old *store) (err error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), "state-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	w := bufio.NewWriterSize(f, 1<<16)
	var counts [16]byte
	w.WriteString(storeMagic)
	w.Write(counts[:])
	putString(w, id)
	putString(w, cursor)
	var all, based uint64
	for {
		c, err := src.next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if c.empty() {
			continue
		}
		c.remoteOnly = false
		all++
		if c.base.Rev != "" {
			based++
		}
		putRec(w, c)
	}
	if err := w.Flush(); err != nil {
		return err
	}
	binary.LittleEndian.PutUint64(counts[:], all)
	binary.LittleEndian.PutUint64(counts[8:], based)
	if _, err := f.WriteAt(counts[:], int64(len(storeMagic))); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	old.close()
	return replace(f.Name(), path)
}

// runLength is how many records the sorter holds before it puts them on the disk.
var runLength = 20000

// sorter takes records in any order and gives them back in the order of names, later ones laid over earlier.
type sorter struct {
	dir  string
	held []rec
	runs []*os.File
	err  error
}

func (s *sorter) add(c rec) {
	s.held = append(s.held, c)
	if len(s.held) >= runLength {
		s.spill()
	}
}

// tidy sorts what is held and makes one record of each name.
func (s *sorter) tidy() {
	sort.SliceStable(s.held, func(i, j int) bool { return cmpName(s.held[i].name, s.held[j].name) < 0 })
	out := s.held[:0]
	for _, c := range s.held {
		if n := len(out); n > 0 && out[n-1].name == c.name {
			out[n-1] = combine(out[n-1], c)
		} else {
			out = append(out, c)
		}
	}
	s.held = out
}

func (s *sorter) spill() {
	if s.err != nil {
		s.held = s.held[:0]
		return
	}
	s.tidy()
	os.MkdirAll(s.dir, 0o700)
	f, err := os.CreateTemp(s.dir, "state-*")
	if err != nil {
		s.err = err
		return
	}
	s.runs = append(s.runs, f)
	w := bufio.NewWriterSize(f, 1<<16)
	for _, c := range s.held {
		putRec(w, c)
	}
	if err := w.Flush(); err != nil {
		s.err = err
	} else if _, err := f.Seek(0, io.SeekStart); err != nil {
		s.err = err
	}
	s.held = s.held[:0]
}

func (s *sorter) close() {
	for _, f := range s.runs {
		f.Close()
		os.Remove(f.Name())
	}
	s.runs, s.held = nil, nil
}

type listed struct{ list []rec }

func (s *listed) next() (rec, error) {
	if len(s.list) == 0 {
		return rec{}, io.EOF
	}
	c := s.list[0]
	s.list = s.list[1:]
	return c, nil
}

type runFile struct{ r *bufio.Reader }

func (f runFile) next() (rec, error) { return getRec(f.r) }

// layers reads several sources in order as one; where they have the same name, a later one is laid over an earlier.
type layers struct {
	from []source
	head []rec
	done []bool
	err  error
}

func newLayers(from ...source) *layers {
	l := &layers{from: from, head: make([]rec, len(from)), done: make([]bool, len(from))}
	for i := range from {
		l.pull(i)
	}
	return l
}

func (l *layers) pull(i int) {
	c, err := l.from[i].next()
	if err != nil {
		l.done[i] = true
		if err != io.EOF && l.err == nil {
			l.err = err
		}
		return
	}
	l.head[i] = c
}

func (l *layers) next() (rec, error) {
	if l.err != nil {
		return rec{}, l.err
	}
	first := -1
	for i := range l.from {
		if !l.done[i] && (first < 0 || cmpName(l.head[i].name, l.head[first].name) < 0) {
			first = i
		}
	}
	if first < 0 {
		return rec{}, io.EOF
	}
	name := l.head[first].name
	c := rec{name: name, remoteOnly: true}
	for i := range l.from {
		if !l.done[i] && l.head[i].name == name {
			c = combine(c, l.head[i])
			l.pull(i)
		}
	}
	return c, l.err
}

// sorted gives what was added, in order.
func (s *sorter) sorted() (source, error) {
	if s.err != nil {
		return nil, s.err
	}
	s.tidy()
	var from []source
	for _, f := range s.runs {
		from = append(from, runFile{bufio.NewReaderSize(f, 1<<14)})
	}
	return newLayers(append(from, &listed{s.held})...), nil
}

// forgotten is a record file whose word on the server no longer counts: the server sends its whole list anew.
type forgotten struct{ source }

func (f forgotten) next() (rec, error) {
	c, err := f.source.next()
	c.known, c.there = false, ""
	return c, err
}

// ForgetState removes what is remembered of a synced folder.  A journal left behind would speak for the folder if it were
// added again.
func ForgetState(state string) {
	os.Remove(journalPath(state))
	os.Remove(state)
}

// The journal takes what has been agreed during a pass, so that it is not lost if the program stops before the end.
func journalPath(state string) string { return state + ".journal" }

func appendJournal(state, id string, list []rec) error {
	f, err := os.OpenFile(journalPath(state), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(f)
	if st, err := f.Stat(); err == nil && st.Size() == 0 {
		putString(w, id)
	}
	for _, c := range list {
		putRec(w, c)
	}
	err = w.Flush()
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}

// foldJournal lays the journal, if there is one, over the record and removes it.
func foldJournal(state, id string) error {
	f, err := os.Open(journalPath(state))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 1<<16)
	changes := &sorter{dir: filepath.Dir(state)}
	defer changes.close()
	if of, err := getString(r); err == nil && of == id {
		for {
			c, err := getRec(r)
			if err != nil {
				break // the end, or an entry that was being written when the program stopped
			}
			changes.add(c)
		}
		old, err := openStore(state, id)
		if err != nil {
			return err
		}
		defer old.close()
		cursor := ""
		if old != nil {
			cursor = old.cursor
		}
		src, err := changes.sorted()
		if err != nil {
			return err
		}
		merged := newLayers(old, src)
		if err := writeStore(state, id, cursor, merged, old); err != nil {
			return err
		}
	}
	f.Close()
	return os.Remove(journalPath(state))
}

// openRecord readies the record of the directory marked id for a pass: one of an older release is turned into the
// sorted kind, and what a pass that was broken off had agreed is taken in.  A directory it was not made with gets an
// empty one: nothing has been agreed there, so nothing is taken for deleted.
func openRecord(path, id string) (*store, error) {
	if b, err := os.Open(path); err == nil {
		var first [1]byte
		b.Read(first[:])
		b.Close()
		if first[0] == '{' {
			if err := convert(path, id); err != nil {
				return nil, err
			}
		}
	}
	if err := foldJournal(path, id); err != nil {
		return nil, err
	}
	return openStore(path, id)
}

// convert rewrites the record of releases up to 170, which was read whole.
func convert(path, id string) error {
	var old struct {
		ID     string            `json:"id"`
		Cursor string            `json:"cursor"`
		Remote map[string]string `json:"remote"`
		Base   map[string]seen   `json:"base"`
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, &old); err != nil {
		return fmt.Errorf("%s cannot be read: %w", path, err)
	}
	changes := &sorter{dir: filepath.Dir(path)}
	defer changes.close()
	for name, base := range old.Base {
		there, known := old.Remote[name]
		changes.add(rec{name: name, known: known, there: there, base: base})
	}
	for name, there := range old.Remote {
		if _, has := old.Base[name]; !has {
			changes.add(rec{name: name, known: true, there: there})
		}
	}
	src, err := changes.sorted()
	if err != nil {
		return err
	}
	return writeStore(path, old.ID, old.Cursor, src, nil)
}
