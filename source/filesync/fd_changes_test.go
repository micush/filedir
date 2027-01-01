package filesync

import (
	"fmt"
	"math/rand"
	"testing"
)

// Pages of the change feed give every wanted entry once, oldest first, whatever the page length.
func TestChangePages(t *testing.T) {
	ix := &index{files: map[string]*FileInfo{}}
	r := rand.New(rand.NewSource(1))
	const n = 1000
	for _, i := range r.Perm(n) {
		name := fmt.Sprint("f", i)
		ix.files[name] = &FileInfo{Name: name, Seq: int64(i + 1)}
	}
	ix.seq = n
	for _, limit := range []int{1, 2, 7, 100, n - 1, n, n + 1} {
		for _, every := range []int64{1, 3, 999, 2000} {
			keep := func(fi *FileInfo) bool { return fi.Seq%every == 0 }
			var at int64
			var got []int64
			for {
				list, max, more := ix.page(at, limit, keep)
				for _, fi := range list {
					got = append(got, fi.Seq)
				}
				if max != n || len(list) > limit || more && len(list) < limit {
					t.Fatalf("limit %d every %d: %d entries, max %d, more %v", limit, every, len(list), max, more)
				}
				if !more {
					break
				}
				at = list[len(list)-1].Seq
			}
			if len(got) != int(n/every) {
				t.Fatalf("limit %d every %d: %d entries", limit, every, len(got))
			}
			for i, s := range got {
				if s != int64(i+1)*every {
					t.Fatalf("limit %d every %d: entry %d is %d", limit, every, i, s)
				}
			}
		}
	}
}
