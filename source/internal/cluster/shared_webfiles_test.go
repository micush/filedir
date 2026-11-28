package cluster

import (
	"testing"

	"filedir/internal/core"
)

// The files site's groups are shared by the cluster, and a cluster that has none hashes as it did before they existed.
func TestSharedWebFilesGroups(t *testing.T) {
	dc := core.NewDaemonConfig()
	base := core.SharedOf(dc)
	if base.WebFiles != nil {
		t.Fatal("no files site, yet the document carries one")
	}
	dc.Web.FilesGroup, dc.Web.FilesReadGroup = "fileusers", "fileviewers"
	sh := core.SharedOf(dc)
	if sh.WebFiles == nil || sh.Hash() == base.Hash() {
		t.Fatal("the groups are not in the shared document")
	}
	if err := sh.Validate(); err != nil {
		t.Fatal(err)
	}
	other := core.NewDaemonConfig()
	if changed, err := MergeShared(other, sh, nil); err != nil || !changed {
		t.Fatalf("merge: %v %v", changed, err)
	}
	if other.Web.FilesGroup != "fileusers" || other.Web.FilesReadGroup != "fileviewers" {
		t.Fatalf("a replica did not take the groups: %+v", other.Web)
	}
	// the primary turns the site off: so does the replica
	off := core.SharedOf(core.NewDaemonConfig())
	if _, err := MergeShared(other, off, nil); err != nil || other.Web.FilesGroup != "" || other.Web.FilesReadGroup != "" {
		t.Fatalf("the site stayed on: %+v %v", other.Web, err)
	}
}
