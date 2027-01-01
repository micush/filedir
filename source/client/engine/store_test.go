package engine

import (
	"fmt"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func all(t *testing.T, s source) (list []rec) {
	t.Helper()
	for {
		c, err := s.next()
		if err == io.EOF {
			return list
		}
		if err != nil {
			t.Fatal(err)
		}
		list = append(list, c)
	}
}

func TestNameOrder(t *testing.T) {
	want := []string{"A", "A/b", "a", "a/B", "a/b", "a/b/c", "a b", "a-b", "a.txt", "ab", "Été", "été"}
	got := append([]string(nil), want...)
	rand.Shuffle(len(got), func(i, j int) { got[i], got[j] = got[j], got[i] })
	sort.Slice(got, func(i, j int) bool { return cmpName(got[i], got[j]) < 0 })
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatal(got)
	}
}

// What goes through the sorter's runs and the record file comes back as it was, later words over earlier ones.
func TestSorterAndStore(t *testing.T) {
	defer func(n int) { runLength = n }(runLength)
	runLength = 7
	dir := t.TempDir()
	path := filepath.Join(dir, "state")
	rev := strings.Repeat("0f", 32)
	want := map[string]rec{}
	s := &sorter{dir: dir}
	defer s.close()
	for i := 0; i < 500; i++ {
		c := rec{name: fmt.Sprintf("d%d/f%d", i%3, rand.Intn(60))}
		switch rand.Intn(3) {
		case 0:
			c.known, c.there, c.base = true, rev, seen{rev, int64(i), -int64(i)}
		case 1:
			c.known, c.there, c.remoteOnly = true, revDir, true
		case 2:
			c.known, c.there = true, "not hex"
		}
		s.add(c)
		old, has := want[c.name]
		if !has {
			old = rec{name: c.name, remoteOnly: true}
		}
		want[c.name] = combine(old, c)
	}
	src, err := s.sorted()
	if err != nil {
		t.Fatal(err)
	}
	if err := writeStore(path, "id", "cur", src, nil); err != nil {
		t.Fatal(err)
	}
	st, err := openStore(path, "id")
	if err != nil || st.cursor != "cur" {
		t.Fatal(st, err)
	}
	got := all(t, st)
	st.close()
	if len(got) != len(want) {
		t.Fatalf("%d of %d", len(got), len(want))
	}
	for i, c := range got {
		w := want[c.name]
		w.remoteOnly = false
		if c != w || i > 0 && cmpName(got[i-1].name, c.name) >= 0 {
			t.Fatalf("%+v, not %+v", c, w)
		}
	}
	if other, err := openStore(path, "another"); other != nil || err != nil {
		t.Fatal("a record of another folder was taken", err)
	}
	// cut short anywhere, it is refused and not taken for a shorter list
	b, _ := os.ReadFile(path)
	for _, n := range []int{3, 20, len(b) / 2, len(b) - 1} {
		os.WriteFile(path, b[:n], 0o600)
		st, err := openStore(path, "id")
		for err == nil {
			_, err = st.next()
		}
		st.close()
		if err == io.EOF {
			t.Errorf("cut at %d of %d it was read to the end", n, len(b))
		}
	}
	s.close()
	// a journal that was being written when the program stopped gives what is whole of it
	os.WriteFile(path, b, 0o600)
	if err := appendJournal(path, "id", []rec{{name: "zz/new", known: true, there: rev, base: seen{rev, 1, 2}}, {name: got[0].name}}); err != nil {
		t.Fatal(err)
	}
	j, _ := os.ReadFile(journalPath(path))
	os.WriteFile(journalPath(path), append(j, 40, 'x'), 0o600)
	st, err = openRecord(path, "id")
	if err != nil {
		t.Fatal(err)
	}
	after := all(t, st)
	st.close()
	if len(after) != len(got) || after[len(after)-1].name != "zz/new" || after[0].name == got[0].name {
		t.Fatalf("%d after the journal", len(after))
	}
	if left, _ := filepath.Glob(path + "*"); len(left) != 1 {
		t.Fatal(left)
	}
}

// The record that releases up to 170 wrote is taken over.
func TestOldRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state")
	rev := strings.Repeat("ab", 32)
	os.WriteFile(path, []byte(`{"id":"id","cursor":"c","remote":{"b":"dir","a":"`+rev+`","gone":""},"base":{"a":{"r":"`+rev+`","s":3,"m":4}}}`), 0o600)
	st, err := openRecord(path, "id")
	if err != nil {
		t.Fatal(err)
	}
	defer st.close()
	got := all(t, st)
	want := []rec{{name: "a", known: true, there: rev, base: seen{rev, 3, 4}}, {name: "b", known: true, there: revDir}}
	if st.cursor != "c" || fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("%s %+v", st.cursor, got)
	}
}
