package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/kitepanel/kitepanel/internal/auth"
	"github.com/kitepanel/kitepanel/internal/hub"
	"github.com/kitepanel/kitepanel/internal/notify"
	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/store"
)

// --- notification channels (settings.manage) ---

type channelView struct {
	*store.NotifyChannel
	Config map[string]any `json:"config"` // secrets replaced by "set": true flags
}

func (s *Server) viewChannel(c *store.NotifyChannel) channelView {
	v := channelView{NotifyChannel: c, Config: map[string]any{}}
	cfg, err := s.channelConfig(c)
	if err != nil {
		return v
	}
	raw, _ := json.Marshal(cfg)
	_ = json.Unmarshal(raw, &v.Config)
	for _, k := range notify.Secrets {
		_, set := v.Config[k]
		delete(v.Config, k)
		v.Config[k+"_set"] = set
	}
	return v
}

func (s *Server) listChannels(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListChannels(r.Context())
	if err != nil {
		internalErr(w, r, err)
		return
	}
	out := make([]channelView, 0, len(list))
	for _, c := range list {
		out = append(out, s.viewChannel(c))
	}
	writeJSON(w, 200, out)
}

type channelInput struct {
	Name    string        `json:"name"`
	Kind    string        `json:"kind"`
	Enabled bool          `json:"enabled"`
	Config  notify.Config `json:"config"`
}

// saveChannel creates (no id) or updates a channel; empty secrets keep the stored ones.
func (s *Server) saveChannel(w http.ResponseWriter, r *http.Request) {
	var in channelInput
	if !readJSON(w, r, &in) {
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len(in.Name) > 60 {
		writeErr(w, 422, "name must be 1-60 characters")
		return
	}
	c := &store.NotifyChannel{Name: in.Name, Kind: in.Kind, Enabled: in.Enabled}
	if id := r.PathValue("id"); id != "" {
		old, err := s.store.ChannelByID(r.Context(), id)
		if err != nil {
			writeErr(w, 404, "channel not found")
			return
		}
		prev, err := s.channelConfig(old)
		if err == nil {
			if in.Config.SMTPPass == "" {
				in.Config.SMTPPass = prev.SMTPPass
			}
			if in.Config.BotToken == "" {
				in.Config.BotToken = prev.BotToken
			}
			if in.Config.Secret == "" {
				in.Config.Secret = prev.Secret
			}
		}
		c.ID, c.Kind = old.ID, old.Kind
	}
	in.Config.SMTPHost, in.Config.From, in.Config.To = strings.TrimSpace(in.Config.SMTPHost), strings.TrimSpace(in.Config.From), strings.TrimSpace(in.Config.To)
	in.Config.URL, in.Config.ChatID = strings.TrimSpace(in.Config.URL), strings.TrimSpace(in.Config.ChatID)
	if err := notify.Validate(c.Kind, in.Config); err != nil {
		writeErr(w, 422, err.Error())
		return
	}
	raw, _ := json.Marshal(in.Config)
	c.Config = s.sealer.Seal(string(raw))
	if err := s.store.SaveChannel(r.Context(), c); err != nil {
		internalErr(w, r, err)
		return
	}
	s.audit(r, "notify.channel_saved", c.Kind+" "+c.Name)
	saved, _ := s.store.ChannelByID(r.Context(), c.ID)
	writeJSON(w, 200, s.viewChannel(saved))
}

func (s *Server) deleteChannel(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, 404, "channel not found")
		return
	}
	c, err := s.store.ChannelByID(r.Context(), id)
	if err != nil {
		writeErr(w, 404, "channel not found")
		return
	}
	if err := s.store.DeleteChannel(r.Context(), id); err != nil {
		internalErr(w, r, err)
		return
	}
	s.audit(r, "notify.channel_deleted", c.Kind+" "+c.Name)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// testChannel sends a test message and reports the delivery error, if any.
func (s *Server) testChannel(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, 404, "channel not found")
		return
	}
	c, err := s.store.ChannelByID(r.Context(), id)
	if err != nil {
		writeErr(w, 404, "channel not found")
		return
	}
	msg := notify.Message{Title: "Test notification", Text: "Notifications from KitePanel reach this channel.", Level: "info", Event: "test",
		Host: s.hostLabel(r.Context()), Time: time.Now()}
	if err := s.sendChannel(r.Context(), c, msg); err != nil {
		writeErr(w, 422, "sending failed: "+truncate(err.Error(), 300))
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// --- alert rules (settings.manage) ---

func (s *Server) getAlertRules(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.alertRules(r.Context()))
}

func (s *Server) putAlertRules(w http.ResponseWriter, r *http.Request) {
	var in alertRules
	if !readJSON(w, r, &in) {
		return
	}
	if err := in.validate(); err != nil {
		writeErr(w, 422, err.Error())
		return
	}
	raw, _ := json.Marshal(in)
	if err := s.store.SetSettings(r.Context(), map[string]string{alertRulesKey: string(raw)}); err != nil {
		internalErr(w, r, err)
		return
	}
	s.audit(r, "alerts.rules_updated", "")
	writeJSON(w, 200, in)
}

// --- alerts ---

func (s *Server) listAlerts(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r.Context())
	f := store.AlertFilter{Status: r.URL.Query().Get("status")}
	if f.Status != "" && f.Status != store.AlertFiring && f.Status != store.AlertResolved && f.Status != store.AlertEvent {
		writeErr(w, 422, "invalid status")
		return
	}
	// Developers and viewers see only their websites' alerts; server-wide ones are for admins.
	if !auth.Can(u.Role, auth.PermAuditView) {
		ids, err := s.allowedSites(r.Context(), u)
		if err != nil {
			internalErr(w, r, err)
			return
		}
		if ids == nil {
			ids = []string{}
		}
		f.Sites = ids
	}
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	page = max(page, 1)
	const per = 50
	items, total, err := s.store.ListAlerts(r.Context(), f, per, (page-1)*per)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"items": items, "total": total, "page": page, "per_page": per})
}

func (s *Server) resolveAlert(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, 404, "alert not found")
		return
	}
	if err := s.store.ResolveAlert(r.Context(), id); err != nil {
		internalErr(w, r, err)
		return
	}
	s.audit(r, "alert.resolved", id)
	s.hub.Broadcast(hub.Event{Type: "alert", AdminOnly: true})
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// --- uptime checks ---

type uptimeInput struct {
	SiteID       string `json:"site_id"`
	Path         string `json:"path"`
	HTTPS        bool   `json:"https"`
	ExpectStatus int    `json:"expect_status"`
	Keyword      string `json:"keyword"`
	IntervalSec  int    `json:"interval_sec"`
	Enabled      bool   `json:"enabled"`
}

func (in *uptimeInput) validate() string {
	in.Path = strings.TrimSpace(in.Path)
	if in.Path == "" {
		in.Path = "/"
	}
	p, _, _ := strings.Cut(in.Path, "?")
	if !strings.HasPrefix(p, "/") || len(in.Path) > 500 || strings.ContainsAny(in.Path, " \t\r\n#\\") || strings.Contains(p, "/../") || strings.HasSuffix(p, "/..") {
		return "path must start with / and contain no spaces"
	}
	if in.ExpectStatus != 0 && (in.ExpectStatus < 100 || in.ExpectStatus > 599) {
		return "expected status must be 100-599 or empty"
	}
	if len(in.Keyword) > 200 {
		return "keyword is too long"
	}
	if in.IntervalSec != 60 && in.IntervalSec != 300 && in.IntervalSec != 600 && in.IntervalSec != 1800 && in.IntervalSec != 3600 {
		return "invalid interval"
	}
	return ""
}

func (s *Server) listUptime(w http.ResponseWriter, r *http.Request) {
	ids, err := s.allowedSites(r.Context(), userFrom(r.Context()))
	if err != nil {
		internalErr(w, r, err)
		return
	}
	list, err := s.store.ListUptimeChecks(r.Context(), ids)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	writeJSON(w, 200, list)
}

// loadUptime finds a check the user may manage.
func (s *Server) loadUptime(w http.ResponseWriter, r *http.Request) (*store.UptimeCheck, bool) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, 404, "check not found")
		return nil, false
	}
	c, err := s.store.UptimeCheckByID(r.Context(), id)
	if err != nil || !s.canAccessSite(r.Context(), userFrom(r.Context()), c.SiteID) {
		writeErr(w, 404, "check not found")
		return nil, false
	}
	return c, true
}

func (s *Server) saveUptime(w http.ResponseWriter, r *http.Request) {
	var in uptimeInput
	if !readJSON(w, r, &in) {
		return
	}
	if msg := in.validate(); msg != "" {
		writeErr(w, 422, msg)
		return
	}
	c := &store.UptimeCheck{}
	if r.PathValue("id") != "" {
		old, ok := s.loadUptime(w, r)
		if !ok {
			return
		}
		c = old
	} else {
		if !store.ValidID(in.SiteID) || !s.canAccessSite(r.Context(), userFrom(r.Context()), in.SiteID) {
			writeErr(w, 404, "website not found")
			return
		}
		if _, err := s.store.SiteByID(r.Context(), in.SiteID); err != nil {
			writeErr(w, 404, "website not found")
			return
		}
		c.SiteID = in.SiteID
	}
	c.Path, c.HTTPS, c.ExpectStatus, c.Keyword, c.IntervalSec, c.Enabled = in.Path, in.HTTPS, in.ExpectStatus, in.Keyword, in.IntervalSec, in.Enabled
	if err := s.store.SaveUptimeCheck(r.Context(), c); err != nil {
		internalErr(w, r, err)
		return
	}
	saved, err := s.store.UptimeCheckByID(r.Context(), c.ID)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	s.audit(r, "uptime.saved", saved.Domain+saved.Path)
	writeJSON(w, 200, saved)
}

func (s *Server) deleteUptime(w http.ResponseWriter, r *http.Request) {
	c, ok := s.loadUptime(w, r)
	if !ok {
		return
	}
	if err := s.store.DeleteUptimeCheck(r.Context(), c.ID); err != nil {
		internalErr(w, r, err)
		return
	}
	s.settle(context.WithoutCancel(r.Context()), "uptime:"+c.ID)
	s.audit(r, "uptime.deleted", c.Domain+c.Path)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// runUptimeNow checks once and returns the result.
func (s *Server) runUptimeNow(w http.ResponseWriter, r *http.Request) {
	c, ok := s.loadUptime(w, r)
	if !ok {
		return
	}
	res := s.runUptimeCheck(context.WithoutCancel(r.Context()), c, s.alertRules(r.Context()))
	writeJSON(w, 200, map[string]any{"up": res.up, "code": res.code, "ms": res.ms, "error": res.err})
}

func (s *Server) uptimeHistory(w http.ResponseWriter, r *http.Request) {
	c, ok := s.loadUptime(w, r)
	if !ok {
		return
	}
	hours, _ := strconv.Atoi(r.URL.Query().Get("hours"))
	if hours < 1 || hours > 24*30 {
		hours = 24
	}
	pts, err := s.store.UptimeHistory(r.Context(), c.ID, time.Now().Add(-time.Duration(hours)*time.Hour).Unix())
	if err != nil {
		internalErr(w, r, err)
		return
	}
	writeJSON(w, 200, pts)
}

// --- processes ---

func (s *Server) listProcesses(w http.ResponseWriter, r *http.Request) {
	sortBy := r.URL.Query().Get("sort")
	if sortBy != "mem" {
		sortBy = "cpu"
	}
	if data, ok := s.fileCall(w, r, protocol.ReqProcesses, map[string]any{"sort": sortBy, "limit": 100}); ok {
		writeRaw(w, data)
	}
}

func (s *Server) killProcess(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Signal string `json:"signal"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	pid, err := strconv.Atoi(r.PathValue("pid"))
	if err != nil || pid <= 0 || (in.Signal != "TERM" && in.Signal != "KILL") {
		writeErr(w, 422, "invalid process or signal")
		return
	}
	if data, ok := s.fileCall(w, r, protocol.ReqProcessKill, map[string]any{"pid": pid, "signal": in.Signal}); ok {
		s.audit(r, "process.signal", in.Signal+" "+strconv.Itoa(pid))
		writeRaw(w, data)
	}
}
