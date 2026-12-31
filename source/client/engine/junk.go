package engine

import "strings"

// junk is filesync.Junk (which does not build on Windows): what desktops and office programs leave behind is not
// synced, also with a server too old to leave it out itself.
func junk(base string) bool {
	low := strings.ToLower(base)
	switch low {
	case ".ds_store", ".spotlight-v100", ".trashes", ".fseventsd", ".temporaryitems", ".apdisk",
		".documentrevisions-v100", ".appledouble", "thumbs.db", "desktop.ini", ".directory":
		return true
	}
	for _, p := range []string{"._", "~$", ".~lock.", ".trash-"} {
		if strings.HasPrefix(low, p) {
			return true
		}
	}
	return false
}
