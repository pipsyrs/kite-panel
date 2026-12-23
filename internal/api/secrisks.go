package api

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kitepanel/kitepanel/internal/auth"
	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
	"github.com/kitepanel/kitepanel/internal/store"
)

// Security Center: the agent checks the server, the panel adds what only it knows (accounts,
// websites, malware scans) and turns the result into a list of risks and a score.

const (
	secSettingsKey = "security_center"
	secKnownKey    = "security_known_high" // high risks already reported
	risksFresh     = 5 * time.Minute
)

type secSettings struct {
	Schedule string `json:"schedule"` // off | daily | weekly
	Weekday  int    `json:"weekday"`  // 0 = Sunday
	Hour     int    `json:"hour"`
	Quick    bool   `json:"quick"`  // the scheduled scan reads only the usual places
	ClamAV   bool   `json:"clamav"` // also use ClamAV when it is installed
	Online   bool   `json:"online"` // look up known vulnerabilities on the internet
}

var defaultSecSettings = secSettings{Schedule: "weekly", Hour: 3, ClamAV: true}

func (x secSettings) valid() bool {
	return slices.Contains([]string{"off", "daily", "weekly"}, x.Schedule) && x.Weekday >= 0 && x.Weekday <= 6 && x.Hour >= 0 && x.Hour <= 23
}

func (s *Server) secSettings(ctx context.Context) secSettings {
	x := defaultSecSettings
	if kv, err := s.store.Settings(ctx); err == nil && kv[secSettingsKey] != "" {
		_ = json.Unmarshal([]byte(kv[secSettingsKey]), &x)
	}
	return x
}

func (s *Server) getSecuritySettings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.secSettings(r.Context()))
}

func (s *Server) putSecuritySettings(w http.ResponseWriter, r *http.Request) {
	in := s.secSettings(r.Context())
	if !readJSON(w, r, &in) {
		return
	}
	if !in.valid() {
		writeErr(w, 422, "a value is out of range")
		return
	}
	raw, _ := json.Marshal(in)
	if err := s.store.SetSettings(r.Context(), map[string]string{secSettingsKey: string(raw)}); err != nil {
		internalErr(w, r, err)
		return
	}
	s.audit(r, "security.settings", fmt.Sprintf("scan %s, online lookup %t", in.Schedule, in.Online))
	writeJSON(w, 200, in)
}

// secState is what the Security Center keeps in memory.
type secState struct {
	mu     sync.Mutex
	checks []spec.SecCheck
	at     time.Time

	scan  scanState
	sites siteCheckState
}

func (x *secState) forget() {
	x.mu.Lock()
	x.checks, x.at = nil, time.Time{}
	x.mu.Unlock()
}

// serverChecks answers with the agent's last checks unless they are old.
func (s *Server) serverChecks(ctx context.Context, force bool) ([]spec.SecCheck, time.Time, error) {
	x := &s.sec
	x.mu.Lock()
	checks, at := x.checks, x.at
	x.mu.Unlock()
	if !force && checks != nil && time.Since(at) < risksFresh {
		return slices.Clone(checks), at, nil
	}
	data, code, msg := s.agentFS(ctx, protocol.ReqSecurityRisks, map[string]any{})
	if code != 0 {
		return nil, at, conflict(msg)
	}
	if err := json.Unmarshal(data, &checks); err != nil {
		return nil, at, err
	}
	at = time.Now()
	x.mu.Lock()
	x.checks, x.at = checks, at
	x.mu.Unlock()
	return slices.Clone(checks), at, nil
}

type riskCheck struct {
	spec.SecCheck
	Ignored *store.IgnoredRisk `json:"ignored,omitempty"`
}

type riskReport struct {
	At     int64       `json:"at"`
	Score  int         `json:"score"`
	High   int         `json:"high"`
	Medium int         `json:"medium"`
	Low    int         `json:"low"`
	Checks []riskCheck `json:"checks"`
}

var riskWeight = map[string]int{"high": 3, "medium": 2, "low": 1}

// With malware on the server nothing else makes it safe.
const malwareMaxScore = 40

func score(checks []spec.SecCheck, ignored map[string]store.IgnoredRisk) riskReport {
	out := riskReport{Checks: []riskCheck{}}
	good, total, infected := 0, 0, false
	for _, c := range checks {
		x := riskCheck{SecCheck: c}
		if ig, ok := ignored[c.ID]; ok && !c.OK {
			x.Ignored = &ig
		} else {
			total += riskWeight[c.Level]
			switch {
			case c.OK:
				good += riskWeight[c.Level]
			case c.Level == "high":
				out.High++
			case c.Level == "medium":
				out.Medium++
			default:
				out.Low++
			}
			infected = infected || c.ID == "malware" && !c.OK && c.Level == "high"
		}
		out.Checks = append(out.Checks, x)
	}
	out.Score = 100
	if total > 0 {
		out.Score = good * 100 / total
	}
	if infected {
		out.Score = min(out.Score, malwareMaxScore)
	}
	slices.SortStableFunc(out.Checks, func(a, b riskCheck) int {
		rank := func(c riskCheck) int {
			switch {
			case c.OK:
				return 2
			case c.Ignored != nil:
				return 1
			}
			return 0
		}
		return cmp.Or(rank(a)-rank(b), riskWeight[b.Level]-riskWeight[a.Level])
	})
	return out
}

func (s *Server) riskReport(ctx context.Context, force bool) (*riskReport, error) {
	checks, at, err := s.serverChecks(ctx, force)
	if err != nil {
		return nil, err
	}
	own, err := s.panelChecks(ctx)
	if err != nil {
		return nil, err
	}
	ignored, err := s.store.IgnoredRisks(ctx)
	if err != nil {
		return nil, err
	}
	out := score(append(checks, own...), ignored)
	out.At = at.Unix()
	return &out, s.store.NoteSecurityDay(ctx, store.SecurityDay{Day: time.Now().Format(time.DateOnly), Score: out.Score, High: out.High, Medium: out.Medium, Low: out.Low})
}

// panelChecks are the ones the agent cannot do.
func (s *Server) panelChecks(ctx context.Context) ([]spec.SecCheck, error) {
	users, err := s.store.ListUsers(ctx)
	if err != nil {
		return nil, err
	}
	var no2FA []string
	for _, u := range users {
		if !u.Disabled && !u.TOTPEnabled && auth.Can(u.Role, auth.PermSecurity) {
			no2FA = append(no2FA, u.Username)
		}
	}
	list := []spec.SecCheck{{ID: "two_factor", Area: "access", Level: "medium", OK: len(no2FA) == 0, Title: "Administrators use two-factor login", Risk: "Administrators without two-factor login",
		Hint: "With only a password, a stolen one is enough to take over the server. Each of them turns it on in their own account.", Detail: strings.Join(no2FA, ", "), Link: "/profile"}}

	sites, err := s.store.ListSites(ctx, nil)
	if err != nil {
		return nil, err
	}
	waf, err := s.loadWAF(ctx)
	if err != nil {
		return nil, err
	}
	var noSSL, noWAF []string
	for _, x := range sites {
		if !x.Enabled {
			continue
		}
		if !x.SSL {
			noSSL = append(noSSL, x.Domain)
		}
		if waf.Off || !waf.Sites[x.ID].Enabled {
			noWAF = append(noWAF, x.Domain)
		}
	}
	if len(sites) > 0 {
		list = append(list,
			spec.SecCheck{ID: "https", Area: "sites", Level: "low", OK: len(noSSL) == 0, Title: "Every website uses HTTPS", Risk: "Websites without HTTPS",
				Hint: "Passwords and cookies of these websites travel unencrypted. Turn on SSL in the website's settings.", Detail: strings.Join(noSSL, ", "), Link: "/websites"},
			spec.SecCheck{ID: "waf", Area: "sites", Level: "medium", OK: len(noWAF) == 0, Title: "The WAF protects every website", Risk: "Websites without WAF protection",
				Hint: "Attacks on these websites are not filtered. Turn on their protection on the WAF page.", Detail: strings.Join(noWAF, ", "), Link: "/waf?tab=sites"})
	}

	high, medium, _, err := s.store.MalwareCounts(ctx)
	if err != nil {
		return nil, err
	}
	mal := spec.SecCheck{ID: "malware", Area: "malware", Level: "high", OK: high+medium == 0, Title: "No malware found", Risk: "Suspicious files or programs were found",
		Hint: "Look at each finding, then move it to the quarantine or ignore it.", Link: "/security?tab=malware"}
	if !mal.OK {
		mal.Detail = strconv.Itoa(high + medium)
		if high == 0 {
			mal.Level = "medium"
		}
	}
	scans, err := s.store.ListMalwareScans(ctx, 30)
	if err != nil {
		return nil, err
	}
	recent := slices.ContainsFunc(scans, func(x *store.MalwareScan) bool {
		return x.Status == "done" && time.Since(time.Unix(x.FinishedAt, 0)) < 31*24*time.Hour
	})
	list = append(list, mal, spec.SecCheck{ID: "malware_scan", Area: "malware", Level: "medium", OK: recent, Title: "The server was scanned for malware this month", Risk: "No malware scan in the last month",
		Hint: "Start a scan, or let one run on a schedule.", Link: "/security?tab=malware"})

	bad, level, err := s.siteIssueSummary(ctx, sites)
	if err != nil {
		return nil, err
	}
	return append(list, spec.SecCheck{ID: "site_software", Area: "sites", Level: cmp.Or(level, "high"), OK: len(bad) == 0, Title: "No known weaknesses in the websites", Risk: "Websites with known weaknesses",
		Hint: "Update the software of these websites and remove files that should not be public.", Detail: strings.Join(bad, ", "), Link: "/security?tab=sites"}), nil
}

func (s *Server) getRisks(w http.ResponseWriter, r *http.Request) {
	out, err := s.riskReport(r.Context(), r.URL.Query().Get("fresh") == "1")
	if err != nil {
		jobErr(w, r, err)
		return
	}
	days, _ := strconv.Atoi(r.URL.Query().Get("days"))
	hist, err := s.store.SecurityHistory(r.Context(), time.Now().AddDate(0, 0, 1-min(max(days, 1), 366)).Format(time.DateOnly))
	if err != nil {
		internalErr(w, r, err)
		return
	}
	writeJSON(w, 200, struct {
		*riskReport
		History []store.SecurityDay `json:"history"`
	}{out, hist})
}

// fixRisks repairs the given checks, or with none given every failed one that is safe to repair.
func (s *Server) fixRisks(w http.ResponseWriter, r *http.Request) {
	var in struct {
		IDs []string `json:"ids"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	title := "Repair security risks"
	if len(in.IDs) == 0 {
		rep, err := s.riskReport(r.Context(), true)
		if err != nil {
			jobErr(w, r, err)
			return
		}
		for _, c := range rep.Checks {
			if !c.OK && c.Ignored == nil && c.Fix == "auto" {
				in.IDs = append(in.IDs, c.ID)
			}
		}
		if len(in.IDs) == 0 {
			writeErr(w, 409, "there is nothing to repair automatically")
			return
		}
	}
	j := spec.SecurityJob{Op: "fix", Fixes: in.IDs}
	if slices.Contains(in.IDs, "firewall") || slices.Contains(in.IDs, "firewall_in") {
		j.KeepPorts = []int{80, 443} // the websites stay reachable
	}
	s.securityJob(w, r, j, title, "security.fix", truncate(strings.Join(in.IDs, ", "), 200))
}

var riskIDRe = regexp.MustCompile(`^(?:[a-z0-9_]{1,40}|site:[0-9a-f-]{36}:[A-Za-z0-9@:._/+ -]{1,300})$`)

func (s *Server) ignoreRisk(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID     string `json:"id"`
		Ignore bool   `json:"ignore"`
		Note   string `json:"note"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if !riskIDRe.MatchString(in.ID) || len(in.Note) > 300 {
		writeErr(w, 422, "invalid request")
		return
	}
	var err error
	if in.Ignore {
		err = s.store.IgnoreRisk(r.Context(), store.IgnoredRisk{ID: in.ID, Note: strings.TrimSpace(in.Note), By: userFrom(r.Context()).Username})
	} else {
		err = s.store.UnignoreRisk(r.Context(), in.ID)
	}
	if err != nil {
		internalErr(w, r, err)
		return
	}
	s.audit(r, map[bool]string{true: "security.risk_ignored", false: "security.risk_restored"}[in.Ignore], truncate(in.ID, 200))
	writeJSON(w, 200, map[string]any{"ok": true})
}

// --- background work ---

// runSecurity follows malware scans, starts the scheduled ones and keeps the score up to date.
func (s *Server) runSecurity(ctx context.Context) {
	var risksAt time.Time
	for {
		wait := 30 * time.Second
		if s.pollScan(ctx) {
			wait = 2 * time.Second
		} else {
			s.scheduledScan(ctx, time.Now())
			if time.Since(risksAt) > time.Hour {
				if s.hourlyRisks(ctx) {
					risksAt = time.Now()
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-s.sec.scan.wake():
		case <-time.After(wait):
		}
	}
}

func (s *Server) hourlyRisks(ctx context.Context) bool {
	if _, err := s.onlineHost(ctx); err != nil {
		return false
	}
	if s.siteChecksDue(ctx) {
		s.startSiteChecks(ctx)
	}
	rep, err := s.riskReport(ctx, true)
	if err != nil {
		slog.Warn("security checks", "err", err)
		return true
	}
	s.noteNewRisks(ctx, rep)
	return true
}

// noteNewRisks reports high risks that were not there last time. Malware has its own alert.
func (s *Server) noteNewRisks(ctx context.Context, rep *riskReport) {
	kv, err := s.store.Settings(ctx)
	if err != nil {
		return
	}
	var known []string
	first := kv[secKnownKey] == ""
	_ = json.Unmarshal([]byte(kv[secKnownKey]), &known)
	now := []string{}
	for _, c := range rep.Checks {
		if c.OK || c.Level != "high" || c.Ignored != nil || c.ID == "malware" {
			continue
		}
		now = append(now, c.ID)
		if first || slices.Contains(known, c.ID) || !s.alertRules(ctx).Risks {
			continue
		}
		msg := c.Hint
		if c.Detail != "" {
			msg += "\n" + truncate(c.Detail, 500)
		}
		s.event(ctx, store.Alert{Rule: "risk", Key: "risk:" + c.ID, Level: "critical", Title: "New security risk: " + c.Risk, Message: msg}, time.Hour)
	}
	slices.Sort(now)
	if raw, _ := json.Marshal(now); string(raw) != kv[secKnownKey] {
		_ = s.store.SetSettings(ctx, map[string]string{secKnownKey: string(raw)})
	}
}
