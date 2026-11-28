package core

import (
	"testing"
)

func TestFilesDiskLimitSetting(t *testing.T) {
	if (FilesConfig{}).DiskPct() != 80 || (FilesConfig{MaxDiskPct: 100}).DiskPct() != 0 || (FilesConfig{MaxDiskPct: 65}).DiskPct() != 65 {
		t.Fatal("the limit is 80 unless set, and 100 is none")
	}
	for _, v := range []int{-1, 5, 101} {
		if (&FilesConfig{MaxDiskPct: v}).Validate() == nil {
			t.Fatalf("%d was accepted", v)
		}
	}
	if (&FilesConfig{MaxDiskPct: 90}).Validate() != nil || (&FilesConfig{}).Validate() != nil {
		t.Fatal("a good limit was refused")
	}
	if c := (&FilesConfig{MaxDiskPct: 70}).clone(); c == nil || c.MaxDiskPct != 70 {
		t.Fatalf("clone: %+v", c)
	}
}
