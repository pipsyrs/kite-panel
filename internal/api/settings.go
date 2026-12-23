package api

import (
	"context"
	"errors"
	"fmt"
	"github.com/kitepanel/kitepanel"
	"log/slog"
	"net"
	"net/http"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kitepanel/kitepanel/internal/hub"
	"github.com/kitepanel/kitepanel/internal/secure"
	"github.com/kitepanel/kitepanel/internal/spec"
	"github.com/kitepanel/kitepanel/internal/store"
	"github.com/kitepanel/kitepanel/internal/updater"
)

var defaultSettings = map[string]string{
	"panel_name":             "", // "" = KitePanel
	"primary_color":          "#6162b4",
	"entry_path":             "",
	"ip_whitelist":           "",
	"session_hours":          "12",
	"session_idle_minutes":   "120", // sign out after this long without activity; 0 = off
	"require_2fa":            "off", // off | admins | all
	"update_channel":         "stable",
	"app_auto_update":        "off", // off | patch
	"auto_update_hour":       "3",
	"metrics_enabled":        "on", // store the measurements behind the Monitoring charts
	"metrics_retention_days": "30",
	"log_retention_days":     "31", // raw website log files (access, error, WAF)
	// Runtime versions for the server terminal and root cron jobs; "" = the system's own.
	"runtime_php":    "",
	"runtime_nodejs": "",
	"runtime_python": "",
	"runtime_go":     "",
}

// defaultRuntimes are the runtime versions chosen in Settings.
func (s *Server) defaultRuntimes() spec.Runtimes {
	out := spec.Runtimes{}
	for _, k := range spec.RuntimeKinds {
		if v := s.settings.Get("runtime_" + k); v != "" {
			out[k] = v
		}
	}
	return out
}

// runtimesFor is what a shell in a website gets: its own runtime, else the defaults.
func (s *Server) runtimesFor(x *store.Site) spec.Runtimes {
	if x == nil {
		return s.defaultRuntimes()
	}
	return (&spec.Site{Type: x.Type, PHPVersion: x.PHPVersion, RuntimeVersion: x.RuntimeVersion}).Runtimes(s.defaultRuntimes())
}

type settingsCache struct {
	store *store.Store
	mu    sync.RWMutex
	vals  map[string]string
}

func newSettingsCache(s *store.Store) *settingsCache {
	c := &settingsCache{store: s}
	c.reload()
	return c
}

func (c *settingsCache) reload() {
	vals := map[string]string{}
	for k, v := range defaultSettings {
		vals[k] = v
	}
	stored, err := c.store.Settings(context.Background())
	if err != nil {
		slog.Error("load settings", "err", err)
	}
	for k, v := range stored {
		if _, ok := defaultSettings[k]; ok {
			vals[k] = v
		}
	}
	c.mu.Lock()
	c.vals = vals
	c.mu.Unlock()
}

func (c *settingsCache) Get(k string) string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.vals[k]
}

func (c *settingsCache) All() map[string]string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make(map[string]string, len(c.vals))
	for k, v := range c.vals {
		out[k] = v
	}
	return out
}

var (
	entryRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{6,32}$`)
)

func intIn(v string, lo, hi int) bool {
	n, err := strconv.Atoi(v)
	return err == nil && n >= lo && n <= hi
}

func validateSetting(k, v string) bool {
	switch k {
	case "panel_name":
		return validPanelName(v)
	case "primary_color":
		return colorRe.MatchString(v)
	case "entry_path":
		return v == "" || (entryRe.MatchString(v) && v != "login" && v != "assets" && v != "api")
	case "ip_whitelist":
		for _, item := range strings.Split(v, ",") {
			item = strings.TrimSpace(item)
			if item == "" {
				continue
			}
			if _, _, err := net.ParseCIDR(item); err != nil && net.ParseIP(item) == nil {
				return false
			}
		}
		return len(v) <= 2000
	case "session_hours":
		return intIn(v, 1, 168)
	case "session_idle_minutes":
		return intIn(v, 0, 10080)
	case "require_2fa":
		return v == "off" || v == "admins" || v == "all"
	case "update_channel":
		return v == "stable" || v == "beta"
	case "app_auto_update":
		return v == "off" || v == "patch"
	case "auto_update_hour":
		return intIn(v, 0, 23)
	case "metrics_enabled":
		return v == "on" || v == "off"
	case "metrics_retention_days":
		return intIn(v, 1, 365)
	case "log_retention_days":
		return intIn(v, spec.MinLogDays, spec.MaxLogDays)
	}
	if kind, ok := strings.CutPrefix(k, "runtime_"); ok {
		return v == "" || spec.Runtimes{kind: v}.Validate() == nil
	}
	return false
}

func (s *Server) publicSettings(w http.ResponseWriter, r *http.Request) {
	out := map[string]string{"panel_name": s.panelName(), "primary_color": s.settings.Get("primary_color"), "logo": s.logo(r.Context()).etag}
	if c := s.recaptcha(r.Context()); c.active() {
		out["recaptcha_site_key"] = c.SiteKey
	}
	writeJSON(w, 200, out)
}

func (s *Server) getSettings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.settings.All())
}

func (s *Server) putSettings(w http.ResponseWriter, r *http.Request) {
	var in map[string]string
	if !readJSON(w, r, &in) {
		return
	}
	for k, v := range in {
		v = strings.TrimSpace(v)
		in[k] = v
		if _, known := defaultSettings[k]; !known || !validateSetting(k, v) {
			writeErr(w, 422, "invalid value for "+truncate(k, 40))
			return
		}
	}
	if k := "primary_color"; in[k] != "" {
		in[k] = strings.ToLower(in[k])
	}
	// Requiring 2FA: the admin who turns it on must already use it.
	if v := in["require_2fa"]; v != "" && v != "off" && !userFrom(r.Context()).TOTPEnabled {
		writeErr(w, 422, "turn on two-factor authentication for your own account first")
		return
	}
	// Refuse an allow-list that would lock the current admin out.
	if wl, ok := in["ip_whitelist"]; ok && wl != "" && !ipAllowed(s.clientIP(r), wl) {
		writeErr(w, 422, "your current IP ("+s.clientIP(r)+") must be in the whitelist")
		return
	}
	if err := s.store.SetSettings(r.Context(), in); err != nil {
		internalErr(w, r, err)
		return
	}
	s.settings.reload()
	// Keep the admin who enabled the security entrance signed in on this browser.
	if entry := s.settings.Get("entry_path"); entry != "" {
		http.SetCookie(w, &http.Cookie{Name: entryCookie, Value: secure.Hash("entry:" + entry), Path: "/", HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteStrictMode})
	}
	keys := make([]string, 0, len(in))
	for k := range in {
		keys = append(keys, k)
	}
	s.audit(r, "settings.updated", strings.Join(keys, ","))
	if _, ok := in["log_retention_days"]; ok {
		s.syncLogRetention(r.Context(), actorID(r))
	}
	if slices.ContainsFunc(keys, func(k string) bool { return strings.HasPrefix(k, "runtime_") }) {
		s.syncCron(r.Context(), actorID(r)) // root cron jobs use the defaults
	}
	writeJSON(w, 200, s.settings.All())
}

func (s *Server) listAudit(w http.ResponseWriter, r *http.Request) {
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if page < 1 {
		page = 1
	}
	const per = 50
	items, total, err := s.store.ListAudit(r.Context(), store.AuditFilter{}, per, (page-1)*per)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"items": items, "total": total, "page": page, "per_page": per})
}

func (s *Server) systemInfo(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"version": s.version, "go": runtime.Version(), "os": runtime.GOOS, "arch": runtime.GOARCH,
		"uptime": int64(time.Since(s.started).Seconds()), "started": s.started.UnixMilli(), "signed_updates": updater.PublicKey != "", "update_repo": s.cfg.UpdateRepo,
		"agent_version": s.localAgentVersion(r.Context()), "agent_self_update": minSelfUpdateAgent})
}

func (s *Server) localAgentVersion(ctx context.Context) string {
	if sv, ok := s.local(ctx); ok {
		return s.hub.AgentVersion(sv.ID)
	}
	return ""
}

func (s *Server) applyUpdate(w http.ResponseWriter, r *http.Request) {
	if !s.updating.CompareAndSwap(false, true) {
		writeErr(w, 409, "a panel update is already running")
		return
	}
	defer s.updating.Store(false)
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()
	// Every stage goes to the browser as it happens; the update dialog shows them as a terminal.
	logf := func(line string) {
		s.hub.Broadcast(hub.Event{Type: "update.log", AdminOnly: true, Data: map[string]string{"line": line}})
	}
	// step drives the progress bar: check, agent, download (pct), install, restart.
	step := func(name string, pct int) {
		s.hub.Broadcast(hub.Event{Type: "update.step", AdminOnly: true, Data: map[string]any{"step": name, "pct": pct}})
	}
	fail := func(code int, msg string) {
		logf("Error: " + msg)
		writeErr(w, code, msg)
	}
	step("check", 0)
	logf("Checking the latest release on github.com/" + s.cfg.UpdateRepo)
	rel, err := s.updater.Latest(ctx, s.settings.Get("update_channel"))
	if err != nil {
		fail(502, "could not reach the release server")
		return
	}
	if !s.updater.Newer(rel.Version) {
		fail(409, "already on the latest version")
		return
	}
	logf(fmt.Sprintf("Updating KitePanel %s -> %s", s.version, rel.Version))
	// The agent goes first: if it cannot update, the panel stays on the version that matches it.
	step("agent", 0)
	logf("Updating the server agent first")
	agentManual := false
	if err := s.updateAgent(ctx, actorID(r), rel.Version); err != nil {
		var c errConflict
		switch {
		case errors.Is(err, errAgentBusy), !(errors.Is(err, errAgentTooOld) || errors.As(err, &c)):
			logf("Error: the server agent could not be updated: " + err.Error())
			writeAgentErr(w, err)
			return
		default: // too old, offline or not enrolled
			agentManual = true
			logf("The server agent cannot update itself: update it by hand afterwards (see the update dialog)")
		}
	} else {
		logf("Server agent is on " + rel.Version)
	}
	if err := s.updater.ApplyLog(ctx, rel, logf, step); err != nil {
		slog.Error("update failed", "err", err)
		fail(500, "update failed, the current version was kept (see panel log)")
		return
	}
	s.audit(r, "panel.updated", s.version+" -> "+rel.Version)
	step("restart", 0)
	logf("Installed " + rel.Version + ": restarting the panel")
	writeJSON(w, 200, map[string]any{"ok": true, "version": rel.Version, "restarting": true, "agent_manual": agentManual})
	s.restartSoon()
}

func (s *Server) rollback(w http.ResponseWriter, r *http.Request) {
	if err := s.updater.Rollback(); err != nil {
		writeErr(w, 409, err.Error())
		return
	}
	s.audit(r, "panel.rollback", s.version)
	writeJSON(w, 200, map[string]any{"ok": true, "restarting": true})
	s.restartSoon()
}

func (s *Server) restartSoon() {
	if s.Shutdown == nil {
		return
	}
	go func() {
		time.Sleep(time.Second)
		s.Shutdown()
	}()
}

// StartWorkers runs periodic jobs: upstream version checks, auto-updates and housekeeping.
func (s *Server) StartWorkers(ctx context.Context) {
	go s.watchUpdates(ctx)
	go s.runMonitor(ctx)
	go s.runWAFHistory(ctx)
	go s.runSecurity(ctx)
	go func() {
		time.Sleep(10 * time.Second)
		for {
			cctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			n, errs := s.checkUpstream(cctx)
			cancel()
			slog.Info("upstream versions checked", "branches", n, "errors", len(errs))
			select {
			case <-ctx.Done():
				return
			case <-time.After(12 * time.Hour):
			}
		}
	}()
	go func() {
		t := time.NewTicker(time.Hour)
		defer t.Stop()
		lastRun := ""
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-t.C:
				_ = s.store.PurgeExpiredSessions(ctx)
				_ = s.store.PurgeAlerts(ctx, now.AddDate(0, 0, -90).Unix())
				_ = s.store.PurgeUptime(ctx, now.AddDate(0, 0, -30).Unix())
				if idle := s.idleLimit(); idle > 0 {
					_ = s.store.PurgeIdleSessions(ctx, int64(idle.Seconds()))
				}
				s.autoGeoIP(ctx)
				days, _ := strconv.Atoi(s.settings.Get("metrics_retention_days"))
				_ = s.store.PurgeMetrics(ctx, now.AddDate(0, 0, -max(days, 1)).Unix())
				hour, _ := strconv.Atoi(s.settings.Get("auto_update_hour"))
				day := now.Format("2006-01-02")
				if s.settings.Get("app_auto_update") == "patch" && now.Hour() == hour && lastRun != day {
					lastRun = day
					s.autoUpdateApps(ctx)
				}
			}
		}
	}()
}

// changelog lists what changed per version (from the embedded CHANGELOG.md).
func (s *Server) changelog(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, 200, map[string]any{"current": kitepanel.Version(), "releases": kitepanel.Changelog()})
}
