package filesync

import "testing"

func TestJunk(t *testing.T) {
	for _, n := range []string{".DS_Store", "._.DS_Store", "._report.docx", "Thumbs.db", "Desktop.ini", "~$plan.docx", ".~lock.plan.odt#", ".directory", ".Trash-1000", ".fseventsd"} {
		if !Junk(n) {
			t.Error(n, "is kept")
		}
	}
	for _, n := range []string{"DS_Store", ".env", ".git", "a._b", "desktop.ini.bak", "~plan", ".directory-list", "Trash-1000"} {
		if Junk(n) {
			t.Error(n, "is left out")
		}
	}
	f := &Folder{}
	if !f.Ignored("a/._x", false) || !f.Ignored(".Trashes/inner", false) || f.Ignored("a/x", false) {
		t.Error("a folder without patterns")
	}
}
