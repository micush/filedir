package web

import (
	"net/http"
	"strconv"
	"time"

	"filedir/internal/core"
)

// handleMCPUsage: GET /api/mcpusage?window=1h|24h|7d[&to=UNIX] (the window ends then, instead of now)
func (w *WebServer) handleMCPUsage(rw http.ResponseWriter, r *http.Request, s *core.Session) {
	win := 24 * time.Hour
	switch r.URL.Query().Get("window") {
	case "", "24h":
	case "1h":
		win = time.Hour
	case "7d":
		win = 7 * 24 * time.Hour
	default:
		core.JsonError(rw, http.StatusBadRequest, "window: 1h, 24h or 7d")
		return
	}
	var to time.Time
	if s := r.URL.Query().Get("to"); s != "" {
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil || n <= 0 {
			core.JsonError(rw, http.StatusBadRequest, "to: unix seconds")
			return
		}
		to = time.Unix(n, 0)
	}
	if w.Usage == nil {
		w.Usage = core.NewMCPUsage("")
	}
	core.WriteJSON(rw, http.StatusOK, w.Usage.Report(win, to))
}
