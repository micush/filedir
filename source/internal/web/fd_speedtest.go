package web

import (
	"encoding/json"
	"io"
	"net/http"

	"filedir/internal/core"
	"filedir/internal/files"
)

// handleFilesSpeedTest runs the test on this node.  It sends and receives a lot, so it is for a person to start.
func (w *WebServer) handleFilesSpeedTest(rw http.ResponseWriter, r *http.Request, s *core.Session) {
	var in struct {
		MB   int    `json:"mb"`
		From string `json:"from"`
	}
	json.NewDecoder(io.LimitReader(r.Body, 1<<10)).Decode(&in)
	if in.MB <= 0 {
		in.MB = 512
	}
	if in.MB > files.FdSpeedMaxMB {
		in.MB = files.FdSpeedMaxMB
	}
	if files.FdSvc == nil {
		core.JsonError(rw, http.StatusServiceUnavailable, "files are not running here")
		return
	}
	if !files.FdSpeedBusy.CompareAndSwap(false, true) {
		core.JsonError(rw, http.StatusConflict, "a speed test is running already")
		return
	}
	defer files.FdSpeedBusy.Store(false)
	files.FdAudit(s, "files: speed test (%d MB from %s)", in.MB, map[bool]string{true: "each node", false: in.From}[in.From == ""])
	core.WriteJSON(rw, http.StatusOK, map[string]any{"ok": true, "data": files.FdSvc.SpeedTest(r.Context(), in.MB, in.From)})
}
