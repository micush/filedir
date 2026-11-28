package core

import (
	"testing"
)

func TestFilesGroupsAreValidated(t *testing.T) {
	w := DefaultWeb()
	w.FilesGroup = "users, viewers"
	if err := w.Validate(); err != nil {
		t.Fatal(err)
	}
	w.FilesReadGroup = "bad:name"
	if err := w.Validate(); err == nil {
		t.Fatal("a group name with a colon was accepted")
	}
}
