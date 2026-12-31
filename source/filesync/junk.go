package filesync

import "strings"

// Junk says whether a file or folder of this name is what macOS, Windows, Linux desktops and office programs leave
// behind.  Every synced folder leaves these out, whatever its own ignore patterns say.  Capitals do not matter:
// Windows writes both desktop.ini and Desktop.ini.  The sync client has the same list (client/engine/junk.go).
func Junk(base string) bool {
	low := strings.ToLower(base)
	switch low {
	case ".ds_store", ".spotlight-v100", ".trashes", ".fseventsd", ".temporaryitems", ".apdisk",
		".documentrevisions-v100", ".appledouble", // macOS
		"thumbs.db", "desktop.ini", // Windows
		".directory": // KDE
		return true
	}
	for _, p := range []string{
		"._",      // macOS: the other half of a file, on a share that cannot hold it
		"~$",      // Microsoft Office: who has a document open
		".~lock.", // LibreOffice: the same
		".trash-", // Linux desktops: a trash on a mounted drive
	} {
		if strings.HasPrefix(low, p) {
			return true
		}
	}
	return false
}
