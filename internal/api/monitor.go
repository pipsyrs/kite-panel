package api

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kitepanel/kitepanel/internal/hub"
	"github.com/kitepanel/kitepanel/internal/notify"
	"github.com/kitepanel/kitepanel/internal/store"
)

const alertRulesKey = "alert_rules"

type threshold struct {
	On      bool    `json:"on"`
	Value   float64 `json:"value"`   // percent (load: per CPU core)
	Minutes int     `json:"minutes"` // how long it must last
}

// alertRules says what raises an alert. Stored as JSON in settings.
type alertRules struct {
	CPU         threshold `json:"cpu"`
	Memory      threshold `json:"memory"`
	Disk        threshold `json:"disk"`
	Load        threshold `json:"load"`
	Service     bool      `json:"service"`      // a service (nginx, php-fpm, mysql…) failed
	Agent       bool      `json:"agent"`        // the agent is offline
	SSLDays     int       `json:"ssl_days"`     // certificate expires within N days; 0 = off
	Uptime      bool      `json:"uptime"`       // an uptime check is down
	Backup      bool      `json:"backup"`       // a backup failed
	LoginNewIP  bool      `json:"login_new_ip"` // sign-in from an address not seen before
	LoginFailed int       `json:"login_failed"` // failed sign-ins within 15 minutes; 0 = off
	WAFSpike    int       `json:"waf_spike"`    // blocked requests within 5 minutes; 0 = off
	Update      bool      `json:"update"`       // a panel update is available
	Quota       bool      `json:"quota"`        // a website uses more disk than its quota
	Malware     bool      `json:"malware"`      // the scanner found something new
	Risks       bool      `json:"risks"`        // a new high security risk
	Repeat      int       `json:"repeat"`       // remind about firing alerts every N minutes; 0 = once
}

var defaultAlertRules = alertRules{
	CPU:     threshold{On: true, Value: 90, Minutes: 5},
	Memory:  threshold{On: true, Value: 90, Minutes: 5},
	Disk:    threshold{On: true, Value: 90, Minutes: 1},
	Load:    threshold{On: false, Value: 2, Minutes: 10},
	Service: true, Agent: true, SSLDays: 14, Uptime: true, Backup: true,
	LoginNewIP: true, LoginFailed: 20, WAFSpike: 500, Update: true, Quota: true, Malware: true, Risks: true,
}

func (t threshold) valid(maxValue float64) bool {
	return t.Value > 0 && t.Value <= maxValue && t.Minutes >= 0 && t.Minutes <= 1440
}

func (r alertRules) validate() error {
	if !r.CPU.valid(100) || !r.Memory.valid(100) || !r.Disk.valid(100) || !r.Load.valid(100) {
		return fmt.Errorf("thresholds must be between 1 and 100 and last at most 1440 minutes")
	}
	if r.SSLDays < 0 || r.SSLDays > 60 || r.LoginFailed < 0 || r.LoginFailed > 10000 || r.WAFSpike < 0 || r.WAFSpike > 1000000 || r.Repeat < 0 || r.Repeat > 10080 {
		return fmt.Errorf("a value is out of range")
	}
	return nil
}

func (s *Server) alertRules(ctx context.Context) alertRules {
	r := defaultAlertRules
	if kv, err := s.store.Settings(ctx); err == nil && kv[alertRulesKey] != "" {
		_ = json.Unmarshal([]byte(kv[alertRulesKey]), &r)
	}
	return r
}

// monitor holds the alert engine's in-memory state.
type monitor struct {
	mu           sync.Mutex
	since        map[string]time.Time // when a threshold was first crossed
	lastNotify   map[string]time.Time // throttles events and reminders per key
	failedLogin  []time.Time
	wafHits      []wafHit
	offlineAt    time.Time
	sslChecked   time.Time
	quotaChecked time.Time
	running      map[string]bool // uptime checks in flight
}

type wafHit struct {
	at time.Time
	n  int
}

// monState returns the monitor, creating it for servers built without New (tests).
func (s *Server) monState() *monitor {
	s.monOnce.Do(func() {
		if s.mon == nil {
			s.mon = newMonitor()
		}
	})
	return s.mon
}

func newMonitor() *monitor {
	return &monitor{since: map[string]time.Time{}, lastNotify: map[string]time.Time{}, running: map[string]bool{}}
}

// --- raising and resolving ---

func (s *Server) hostLabel(ctx context.Context) string {
	if sv, ok := s.local(ctx); ok && sv.Hostname != "" {
		return sv.Hostname
	}
	h, _ := os.Hostname()
	return h
}

// announce tells the browsers about an alert; one of a website also goes to that website's users.
func (s *Server) announce(a *store.Alert) {
	ev := hub.Event{Type: "alert", AdminOnly: a.SiteID == nil, Data: a}
	if a.SiteID != nil {
		ev.SiteID = *a.SiteID
	}
	s.hub.Broadcast(ev)
}

// raise opens an alert for key unless one is already firing (then it may send a reminder).
func (s *Server) raise(ctx context.Context, a store.Alert) {
	if cur, err := s.store.FiringAlert(ctx, a.Key); err == nil {
		rules := s.alertRules(ctx)
		if rules.Repeat > 0 && s.throttle(a.Key, time.Duration(rules.Repeat)*time.Minute) {
			s.deliver(ctx, cur, a.Level)
		}
		return
	}
	a.Status = store.AlertFiring
	if err := s.store.InsertAlert(ctx, &a); err != nil {
		slog.Error("alert", "err", err)
		return
	}
	s.throttle(a.Key, 0)
	s.announce(&a)
	s.deliver(ctx, &a, a.Level)
}

// settle resolves the firing alert for key, if any.
func (s *Server) settle(ctx context.Context, key string) {
	cur, err := s.store.FiringAlert(ctx, key)
	if err != nil {
		return
	}
	if s.store.ResolveAlert(ctx, cur.ID) != nil {
		return
	}
	cur.Status = store.AlertResolved
	s.announce(cur)
	s.deliver(ctx, cur, "resolved")
}

// event records a one-off alert; the same key notifies at most once per quiet period.
func (s *Server) event(ctx context.Context, a store.Alert, quiet time.Duration) {
	if !s.throttle(a.Key, quiet) {
		return
	}
	a.Status = store.AlertEvent
	if err := s.store.InsertAlert(ctx, &a); err != nil {
		return
	}
	s.announce(&a)
	s.deliver(ctx, &a, a.Level)
}

// throttle reports whether key may notify now (and records it).
func (s *Server) throttle(key string, quiet time.Duration) bool {
	m := s.monState()
	m.mu.Lock()
	defer m.mu.Unlock()
	if last, ok := m.lastNotify[key]; ok && quiet > 0 && time.Since(last) < quiet {
		return false
	}
	m.lastNotify[key] = time.Now()
	return true
}

// deliver sends an alert to every enabled channel in the background.
func (s *Server) deliver(ctx context.Context, a *store.Alert, level string) {
	chans, err := s.store.ListChannels(ctx)
	if err != nil || len(chans) == 0 {
		return
	}
	title := a.Title
	if level == "resolved" {
		title = "Resolved: " + a.Title
	}
	msg := notify.Message{Title: title, Text: a.Message, Level: level, Event: a.Rule, Host: s.hostLabel(ctx), Time: time.Now()}
	for _, c := range chans {
		if !c.Enabled {
			continue
		}
		go s.sendChannel(context.WithoutCancel(ctx), c, msg)
	}
}

func (s *Server) sendChannel(ctx context.Context, c *store.NotifyChannel, msg notify.Message) error {
	cfg, err := s.channelConfig(c)
	if err == nil {
		err = notify.Send(ctx, c.Kind, cfg, msg)
	}
	if err != nil {
		slog.Warn("notification failed", "channel", c.Name, "err", err)
		s.store.ChannelSent(ctx, c.ID, err.Error())
		return err
	}
	s.store.ChannelSent(ctx, c.ID, "")
	return nil
}

func (s *Server) channelConfig(c *store.NotifyChannel) (notify.Config, error) {
	var cfg notify.Config
	raw, err := s.sealer.Open(c.Config)
	if err != nil {
		return cfg, fmt.Errorf("channel settings cannot be read")
	}
	return cfg, json.Unmarshal([]byte(raw), &cfg)
}

// --- the periodic checks ---

// runMonitor evaluates the alert rules every 30 seconds.
func (s *Server) runMonitor(ctx context.Context) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.monitorTick(ctx)
		}
	}
}

func (s *Server) monitorTick(ctx context.Context) {
	rules := s.alertRules(ctx)
	sv, ok := s.local(ctx)
	if !ok {
		return
	}
	s.checkAgent(ctx, rules, sv)
	if m, ok := s.hub.Latest()[sv.ID]; ok && sv.Online && time.Since(time.Unix(m.TS, 0)) < 2*time.Minute {
		cpus := max(sv.CPUs, 1)
		s.checkThreshold(ctx, "cpu", "CPU usage", rules.CPU, m.CPU, "%")
		if m.MemTotal > 0 {
			s.checkThreshold(ctx, "memory", "Memory usage", rules.Memory, float64(m.MemUsed)*100/float64(m.MemTotal), "%")
		}
		if m.DiskTotal > 0 {
			s.checkThreshold(ctx, "disk", "Disk usage", rules.Disk, float64(m.DiskUsed)*100/float64(m.DiskTotal), "%")
		}
		s.checkThreshold(ctx, "load", "Load per CPU core", rules.Load, m.Load[0]/float64(cpus), "")
	}
	s.checkServices(ctx, rules, sv)
	s.runUptimeChecks(ctx, rules)
	if time.Since(s.monState().quotaChecked) > 30*time.Minute {
		s.monState().quotaChecked = time.Now()
		go s.checkQuotas(context.WithoutCancel(ctx), rules)
	}
	if time.Since(s.monState().sslChecked) > 6*time.Hour {
		s.monState().sslChecked = time.Now()
		go s.checkCertificates(context.WithoutCancel(ctx), rules)
	}
}

func (s *Server) checkAgent(ctx context.Context, rules alertRules, sv *store.Server) {
	m := s.monState()
	m.mu.Lock()
	if sv.Online {
		m.offlineAt = time.Time{}
	} else if m.offlineAt.IsZero() {
		m.offlineAt = time.Now()
	}
	offline := !m.offlineAt.IsZero() && time.Since(m.offlineAt) > 2*time.Minute
	m.mu.Unlock()
	if rules.Agent && offline {
		s.raise(ctx, store.Alert{Rule: "agent", Key: "agent", Level: "critical", Title: "Agent offline",
			Message: "The KitePanel agent has not been connected for more than 2 minutes. Changes and monitoring are paused."})
	} else if !offline {
		s.settle(ctx, "agent")
	}
}

// checkThreshold fires when value stays at or above the threshold for its minutes.
func (s *Server) checkThreshold(ctx context.Context, key, name string, t threshold, value float64, unit string) {
	m := s.monState()
	m.mu.Lock()
	over := t.On && value >= t.Value
	if !over {
		delete(m.since, key)
	} else if _, ok := m.since[key]; !ok {
		m.since[key] = time.Now()
	}
	lasting := over && time.Since(m.since[key]) >= time.Duration(t.Minutes)*time.Minute
	m.mu.Unlock()
	switch {
	case lasting:
		level := "warning"
		if value >= 98 && unit == "%" {
			level = "critical"
		}
		msg := fmt.Sprintf("%s is %.1f%s (limit %.0f%s", name, value, unit, t.Value, unit)
		if t.Minutes > 0 {
			msg += fmt.Sprintf(" for %d minutes", t.Minutes)
		}
		s.raise(ctx, store.Alert{Rule: key, Key: key, Level: level, Title: name + " high", Message: msg + ")."})
	case !over:
		s.settle(ctx, key)
	}
}

func (s *Server) checkServices(ctx context.Context, rules alertRules, sv *store.Server) {
	failed := map[string]string{}
	if rules.Service && sv.Online {
		for _, a := range sv.Apps {
			if a.Status == "failed" {
				failed["service:"+a.ID+"@"+a.Version] = strings.TrimSpace(a.ID + " " + a.Version)
			}
		}
	}
	for key, name := range failed {
		s.raise(ctx, store.Alert{Rule: "service", Key: key, Level: "critical", Title: "Service failed: " + name,
			Message: "The " + name + " service has stopped with an error. Open Repair or the App Store to restart it."})
	}
	open, _, err := s.store.ListAlerts(ctx, store.AlertFilter{Status: store.AlertFiring}, 500, 0)
	if err != nil {
		return
	}
	for _, a := range open {
		if a.Rule == "service" && failed[a.Key] == "" && (sv.Online || !rules.Service) {
			s.settle(ctx, a.Key)
		}
	}
}

// --- SSL certificates ---

// probeCert reads the certificate nginx serves for domain on this host.
func probeCert(ctx context.Context, domain string) (time.Time, error) {
	d := &tls.Dialer{NetDialer: &net.Dialer{Timeout: 5 * time.Second},
		Config: &tls.Config{ServerName: domain, InsecureSkipVerify: true}} // only the expiry is read
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	conn, err := d.DialContext(ctx, "tcp", "127.0.0.1:443")
	if err != nil {
		return time.Time{}, err
	}
	defer conn.Close()
	certs := conn.(*tls.Conn).ConnectionState().PeerCertificates
	if len(certs) == 0 {
		return time.Time{}, fmt.Errorf("no certificate")
	}
	if err := certs[0].VerifyHostname(domain); err != nil {
		return time.Time{}, err // nginx served another site's or the default certificate
	}
	return certs[0].NotAfter, nil
}

// checkCertificates syncs certificate expiry after renewals and warns before they expire.
func (s *Server) checkCertificates(ctx context.Context, rules alertRules) {
	sites, err := s.store.ListSites(ctx, nil)
	if err != nil {
		return
	}
	for _, x := range sites {
		key := "ssl:" + x.ID
		if !x.SSL {
			s.settle(ctx, key)
			continue
		}
		exp, err := probeCert(ctx, x.Domain)
		if err != nil {
			continue
		}
		if x.SSLExpiresAt == nil || absDiff(*x.SSLExpiresAt, exp.Unix()) > 3600 {
			e := exp.Unix()
			_ = s.store.SetSiteSSL(ctx, x.ID, true, &e) // certbot renewed it outside the panel
		}
		days := int(time.Until(exp).Hours() / 24)
		if rules.SSLDays > 0 && days <= rules.SSLDays {
			level := "warning"
			if days <= 3 {
				level = "critical"
			}
			id := x.ID
			s.raise(ctx, store.Alert{Rule: "ssl", Key: key, Level: level, SiteID: &id, Title: "SSL certificate expires soon: " + x.Domain,
				Message: fmt.Sprintf("The certificate of %s expires on %s (%d days). Check that automatic renewal works.", x.Domain, exp.Format("2006-01-02"), days)})
		} else {
			s.settle(ctx, key)
		}
	}
}

func absDiff(a, b int64) int64 {
	if a > b {
		return a - b
	}
	return b - a
}

// --- uptime checks ---

// uptimeClient always connects to this server's nginx: the domain only picks the website,
// so a check can never be pointed at another host.
func uptimeClient() *http.Client {
	d := &net.Dialer{Timeout: 5 * time.Second}
	tr := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			_, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			return d.DialContext(ctx, "tcp", net.JoinHostPort(localWebHost, port))
		},
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
		ResponseHeaderTimeout: 15 * time.Second,
		DisableKeepAlives:     true,
		Proxy:                 nil,
	}
	return &http.Client{Transport: tr, Timeout: 20 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// localWebHost and localWebPorts are changed in tests.
var (
	localWebHost  = "127.0.0.1"
	localWebPorts = [2]string{"80", "443"}
)

type uptimeResult struct {
	up   bool
	code int
	ms   int
	err  string
}

func probeUptime(ctx context.Context, c *store.UptimeCheck) uptimeResult {
	scheme, port := "http", localWebPorts[0]
	if c.HTTPS {
		scheme, port = "https", localWebPorts[1]
	}
	u := scheme + "://" + net.JoinHostPort(c.Domain, port) + c.Path
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		u = scheme + "://" + c.Domain + c.Path
	}
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return uptimeResult{err: "invalid URL"}
	}
	req.Header.Set("User-Agent", "KitePanel-Uptime/1")
	start := time.Now()
	res, err := uptimeClient().Do(req)
	ms := int(time.Since(start).Milliseconds())
	if err != nil {
		msg := err.Error()
		if ue, ok := err.(interface{ Unwrap() error }); ok && ue.Unwrap() != nil {
			msg = ue.Unwrap().Error()
		}
		return uptimeResult{ms: ms, err: msg}
	}
	defer res.Body.Close()
	r := uptimeResult{code: res.StatusCode, ms: ms}
	if c.ExpectStatus > 0 {
		r.up = res.StatusCode == c.ExpectStatus
	} else {
		r.up = res.StatusCode < 400
	}
	if !r.up {
		r.err = "unexpected status " + strconv.Itoa(res.StatusCode)
	}
	if r.up && c.Keyword != "" {
		body, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		if !strings.Contains(string(body), c.Keyword) {
			r.up, r.err = false, "keyword not found"
		}
	}
	return r
}

func (s *Server) runUptimeChecks(ctx context.Context, rules alertRules) {
	checks, err := s.store.ListUptimeChecks(ctx, nil)
	if err != nil {
		return
	}
	now := time.Now().Unix()
	for _, c := range checks {
		if !c.Enabled || (c.LastCheckedAt != nil && now-*c.LastCheckedAt < int64(c.IntervalSec)-5) {
			continue
		}
		s.monState().mu.Lock()
		busy := s.monState().running[c.ID]
		s.monState().running[c.ID] = true
		s.monState().mu.Unlock()
		if busy {
			continue
		}
		go func(c *store.UptimeCheck) {
			defer func() {
				s.monState().mu.Lock()
				delete(s.monState().running, c.ID)
				s.monState().mu.Unlock()
			}()
			s.runUptimeCheck(context.WithoutCancel(ctx), c, rules)
		}(c)
	}
}

func (s *Server) runUptimeCheck(ctx context.Context, c *store.UptimeCheck, rules alertRules) uptimeResult {
	r := probeUptime(ctx, c)
	_ = s.store.RecordUptime(ctx, c.ID, r.up, r.code, r.ms, r.err)
	s.hub.Broadcast(hub.Event{Type: "uptime", SiteID: c.SiteID, Data: map[string]any{"id": c.ID, "up": r.up, "code": r.code, "ms": r.ms}})
	key := "uptime:" + c.ID
	if r.up || !rules.Uptime {
		s.settle(ctx, key)
		return r
	}
	site := c.SiteID
	s.raise(ctx, store.Alert{Rule: "uptime", Key: key, Level: "critical", SiteID: &site, Title: "Website down: " + c.Domain + c.Path,
		Message: fmt.Sprintf("%s%s does not answer as expected: %s.", c.Domain, c.Path, r.err)})
	return r
}

// --- events from elsewhere in the panel ---

func (s *Server) noteLogin(ctx context.Context, u *store.User, ip string) {
	if !s.alertRules(ctx).LoginNewIP || ip == "" {
		return
	}
	if seen, err := s.store.SeenLoginIP(ctx, u.ID, ip); err != nil || seen {
		return
	}
	s.event(ctx, store.Alert{Rule: "login", Key: "login:" + u.ID + ":" + ip, Level: "info", Title: "New sign-in for " + u.Username,
		Message: fmt.Sprintf("%s signed in from %s, an address not used before. If this was not them, change the password and sign out other sessions.", u.Username, ip)}, time.Hour)
}

func (s *Server) noteLoginFailed(ctx context.Context) {
	limit := s.alertRules(ctx).LoginFailed
	if limit <= 0 {
		return
	}
	m := s.monState()
	m.mu.Lock()
	cut := time.Now().Add(-15 * time.Minute)
	kept := m.failedLogin[:0]
	for _, t := range m.failedLogin {
		if t.After(cut) {
			kept = append(kept, t)
		}
	}
	m.failedLogin = append(kept, time.Now())
	n := len(m.failedLogin)
	m.mu.Unlock()
	if n >= limit {
		s.event(ctx, store.Alert{Rule: "login", Key: "login_failed", Level: "warning", Title: "Many failed sign-ins",
			Message: fmt.Sprintf("%d failed sign-ins in the last 15 minutes. Someone may be guessing passwords; consider the IP allow-list or a security entrance.", n)}, 30*time.Minute)
	}
}

func (s *Server) noteWAF(n int) {
	s.wafKick() // the history (and the WAF page) follow live blocks within seconds
	ctx := context.Background()
	limit := s.alertRules(ctx).WAFSpike
	if limit <= 0 || n <= 0 {
		return
	}
	m := s.monState()
	m.mu.Lock()
	cut := time.Now().Add(-5 * time.Minute)
	total := n
	kept := m.wafHits[:0]
	for _, h := range m.wafHits {
		if h.at.After(cut) {
			kept = append(kept, h)
			total += h.n
		}
	}
	m.wafHits = append(kept, wafHit{at: time.Now(), n: n})
	m.mu.Unlock()
	if total >= limit {
		s.event(ctx, store.Alert{Rule: "waf", Key: "waf_spike", Level: "warning", Title: "Attack spike blocked by the WAF",
			Message: fmt.Sprintf("The WAF blocked %d requests in the last 5 minutes. Open WAF → Live to see where they come from.", total)}, 30*time.Minute)
	}
}

func (s *Server) noteBackupFailed(ctx context.Context, title, errMsg string) {
	if !s.alertRules(ctx).Backup {
		return
	}
	s.event(ctx, store.Alert{Rule: "backup", Key: "backup:" + title, Level: "critical", Title: "Backup failed: " + title,
		Message: "The backup did not finish: " + truncate(errMsg, 500)}, 0)
}

// noteBackupIncomplete warns about a backup that was written without some of its parts.
func (s *Server) noteBackupIncomplete(ctx context.Context, title, errMsg string) {
	if !s.alertRules(ctx).Backup {
		return
	}
	s.event(ctx, store.Alert{Rule: "backup", Key: "backup:" + title, Level: "warning", Title: "Backup incomplete: " + title,
		Message: truncate(errMsg, 500)}, 0)
}

// noteRestoreIncomplete warns that a full restore ran without the panel learning what came back.
func (s *Server) noteRestoreIncomplete(ctx context.Context) {
	if !s.alertRules(ctx).Backup {
		return
	}
	s.event(ctx, store.Alert{Rule: "backup", Key: "restore:full", Level: "critical", Title: "Full restore incomplete",
		Message: "The server was restored, but the panel could not read the report: restored websites and databases may be missing from its lists."}, 0)
}

// noteRootDropped warns that a website came back without the settings only an admin may give.
func (s *Server) noteRootDropped(ctx context.Context, domain string) {
	slog.Warn("restore: the backup is not from this panel, so its Nginx config and Docker access were left out", "site", domain)
	if !s.alertRules(ctx).Backup {
		return
	}
	s.event(ctx, store.Alert{Rule: "backup", Key: "restore:root:" + domain, Level: "warning", Title: "Restored without Nginx config: " + domain,
		Message: "This panel did not make the backup, so its own Nginx config and Docker access were left out. Set them again on the website's page if you trust where it came from."}, 0)
}

func (s *Server) noteUpdate(ctx context.Context, version string) {
	if !s.alertRules(ctx).Update {
		return
	}
	s.event(ctx, store.Alert{Rule: "update", Key: "update:" + version, Level: "info", Title: "KitePanel " + version + " is available",
		Message: "A new KitePanel version is available. Click the version number in the panel to update."}, 0)
}

// backupLabel is the job's title ("Back up example.com") without the verb.
func backupLabel(j *store.Job) string {
	var meta struct {
		Title string `json:"title"`
	}
	_ = json.Unmarshal([]byte(j.Params), &meta)
	if t := strings.TrimPrefix(meta.Title, "Back up "); t != "" {
		return t
	}
	return j.Action
}
