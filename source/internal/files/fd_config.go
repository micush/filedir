package files

import (
	"filedir/internal/core"
)

// fdDBName is the name of the directory that holds a folder's index: its name, or a name no folder can have for the root.
func FdDBName(id string) string {
	if id == core.FdRootID {
		return "_root"
	}
	return id
}
