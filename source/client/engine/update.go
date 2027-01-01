package engine

// A client updates itself from the folder FileDirector_Clients at the top of a synced folder on the server, which only
// the admin interface can change.  The builds in it say in their names which release and which kind they are:
// FileDirectorSync-170-windows-amd64.exe, FileDirectorSync-170-macos.zip, FileDirectorSync-170-linux-arm64.

import (
	"context"
	"os"
	"runtime"
	"strconv"
	"strings"
)

// ClientsDir is that folder.
const ClientsDir = "FileDirector_Clients"

// BuildKind is which build this is: a client is only ever replaced by another of its own kind.
func BuildKind() string { return buildKind(runtime.GOOS, runtime.GOARCH, runtime.Version()) }

func buildKind(goos, goarch, gover string) string {
	old := strings.HasPrefix(gover, "go1.20") // built for older systems
	switch goos {
	case "darwin":
		if old {
			return "macos-legacy" // one program for both processors
		}
		return "macos"
	case "windows":
		switch {
		case old && goarch == "386":
			return "windows-legacy-x86"
		case old:
			return "windows-legacy"
		}
	}
	return goos + "-" + goarch
}

// BuildName is what the build of a release and kind is called.
func BuildName(version int, kind string) string {
	name := "FileDirectorSync-" + strconv.Itoa(version) + "-" + kind
	switch {
	case strings.HasPrefix(kind, "windows"):
		return name + ".exe"
	case strings.HasPrefix(kind, "macos"):
		return name + ".zip"
	}
	return name
}

// buildVersion is the release in name if name is a build of kind.
func buildVersion(name, kind string) (int, bool) {
	rest, ok := strings.CutPrefix(name, "FileDirectorSync-")
	if !ok {
		return 0, false
	}
	number, _, _ := strings.Cut(rest, "-")
	v, err := strconv.Atoi(number)
	return v, err == nil && v > 0 && name == BuildName(v, kind)
}

// Update is a newer build on the server.
type Update struct {
	Version           int
	folder, name, rev string
}

// ID tells this build from any other, one uploaded later under the same name included.
func (u *Update) ID() string { return u.name + " " + u.rev }

// FindUpdate looks for the newest build of kind that is newer than the release have; nil: there is none.
func (c *Client) FindUpdate(ctx context.Context, kind string, have int) (*Update, error) {
	folders, _, err := c.Folders(ctx)
	if err != nil {
		return nil, err
	}
	var best *Update
	for _, f := range folders {
		revs := map[string]string{} // as the pages of the list leave it
		for cursor := ""; ; {
			p, err := c.changes(ctx, f.ID, ClientsDir, cursor)
			if err != nil {
				return nil, err
			}
			for _, e := range p.Entries {
				name, ok := strings.CutPrefix(e.Name, ClientsDir+"/")
				if !ok {
					continue
				}
				if e.Deleted || e.Dir {
					delete(revs, name)
				} else {
					revs[name] = e.Rev
				}
			}
			if cursor = p.Cursor; !p.More {
				break
			}
		}
		for name, rev := range revs {
			if v, ok := buildVersion(name, kind); ok && v > have && (best == nil || v > best.Version) {
				best = &Update{v, f.ID, ClientsDir + "/" + name, rev}
			}
		}
	}
	return best, nil
}

// FetchUpdate downloads u to the file at path, whole and as the server has it.
func (c *Client) FetchUpdate(ctx context.Context, u *Update, path string) error {
	os.Remove(path)
	return c.download(ctx, u.folder, u.name, u.rev, path)
}
