package api

import (
	"encoding/json"
	"net/http"
	"slices"
	"unicode/utf8"
)

// The dashboard overview: every user picks up to six modules and their order.

const (
	maxDashboardModules = 6
	maxMemo             = 10_000 // characters
)

var dashboardModules = []string{"sites", "ftp", "databases", "security", "memo", "monitor", "waf", "ssh", "ssl", "alerts", "uptime", "processes", "cron", "services"}

func (s *Server) getDashboard(w http.ResponseWriter, r *http.Request) {
	d, err := s.store.UserDashboard(r.Context(), userFrom(r.Context()).ID)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	var mods []string // null: the default
	_ = json.Unmarshal([]byte(d.Modules), &mods)
	writeJSON(w, 200, map[string]any{"modules": mods, "memo": d.Memo})
}

func (s *Server) putDashboardModules(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Modules []string `json:"modules"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if len(in.Modules) > maxDashboardModules {
		writeErr(w, 422, "the overview shows at most 6 modules")
		return
	}
	for i, m := range in.Modules {
		if !slices.Contains(dashboardModules, m) || slices.Contains(in.Modules[:i], m) {
			writeErr(w, 422, "unknown or repeated overview module")
			return
		}
	}
	if in.Modules == nil {
		in.Modules = []string{}
	}
	raw, _ := json.Marshal(in.Modules)
	if err := s.store.SetDashboardModules(r.Context(), userFrom(r.Context()).ID, string(raw)); err != nil {
		internalErr(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"modules": in.Modules})
}

func (s *Server) putDashboardMemo(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Memo string `json:"memo"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if utf8.RuneCountInString(in.Memo) > maxMemo {
		writeErr(w, 422, "the memo holds at most 10,000 characters")
		return
	}
	if err := s.store.SetDashboardMemo(r.Context(), userFrom(r.Context()).ID, in.Memo); err != nil {
		internalErr(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}
