package files

import (
	"path"
	"strings"
)

// ClientsDir is the folder, at the top of a synced folder, from which sync clients update themselves.  What is in it
// is run on people's computers, so only the admin interface may change it.
const ClientsDir = "FileDirector_Clients"

// ClientsOnly is what is said to anyone else who tries.
const ClientsOnly = "only the admin interface can change /" + ClientsDir

// InClientsDir says whether name, a path inside a synced folder, is that folder or in it.  The case is not looked at:
// a computer that does not tell the cases apart must not find a second one beside it.
func InClientsDir(name string) bool {
	first, _, _ := strings.Cut(strings.TrimPrefix(path.Clean("/"+strings.ReplaceAll(name, "\\", "/")), "/"), "/")
	return strings.EqualFold(first, ClientsDir)
}
