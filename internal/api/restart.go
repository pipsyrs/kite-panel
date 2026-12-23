package api

import (
	"encoding/json"
	"net/http"

	"github.com/kitepanel/kitepanel/internal/protocol"
)

// restart restarts the panel service or the whole server. Open tasks run over the panel's
// connection to the agent, so both are refused until they are done.
func (s *Server) restart(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Target string `json:"target"` // panel | server
	}
	if !readJSON(w, r, &in) {
		return
	}
	if in.Target != "panel" && in.Target != "server" {
		writeErr(w, 422, "choose what to restart: panel or server")
		return
	}
	if s.updating.Load() {
		writeErr(w, 409, "a panel update is running: wait until it is done")
		return
	}
	open, err := s.store.ListJobs(r.Context(), nil, "", "", true, 1)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	if len(open) > 0 {
		writeErr(w, 409, "a task is still running: wait until it is done (see Activity)")
		return
	}
	if in.Target == "panel" {
		if s.Shutdown == nil {
			writeErr(w, 409, "the panel cannot restart itself here")
			return
		}
		s.audit(r, "panel.restart", s.version)
		writeJSON(w, 202, map[string]any{"ok": true})
		s.restartSoon()
		return
	}
	data, code, msg := s.agentFS(r.Context(), protocol.ReqReboot, map[string]any{})
	if msg == "unknown request" {
		code, msg = 409, "the server agent is too old to restart the server: update it first"
	}
	if code != 0 {
		writeErr(w, code, msg)
		return
	}
	s.audit(r, "server.restart", "")
	writeJSON(w, 202, json.RawMessage(data))
}
