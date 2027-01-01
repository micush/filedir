package web

import (
	"net/http"

	"filedir/internal/core"
	"filedir/internal/files"
)

// clientsRefused answers a change to the clients' folder that does not come from a person in the admin interface,
// and says so.  s is nil for a public link.
func clientsRefused(rw http.ResponseWriter, s *core.Session, names ...string) bool {
	if s != nil && s.Site != core.SiteFiles && !s.Mcp {
		return false
	}
	for _, n := range names {
		if files.InClientsDir(n) {
			core.JsonError(rw, http.StatusForbidden, files.ClientsOnly)
			return true
		}
	}
	return false
}
