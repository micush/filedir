package files

import (
	"testing"

	"filedir/internal/core"
)

func TestRootFolderName(t *testing.T) {
	ok := core.FilesConfig{Folders: []core.FolderCfg{{ID: "/", Path: "/var/lib/filedir/root"}, {ID: "docs", Path: "/srv/docs"}}}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"//", "/a", "a/b", ""} {
		c := core.FilesConfig{Folders: []core.FolderCfg{{ID: bad, Path: "/srv/x"}}}
		if c.Validate() == nil {
			t.Errorf("%q was accepted as a folder name", bad)
		}
	}
	if FdDBName("/") == "/" || core.FolderIDRe.MatchString(FdDBName("/")) {
		t.Fatal("the root's index directory could clash with a folder's")
	}
}
