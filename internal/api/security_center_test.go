package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kitepanel/kitepanel/internal/auth"
	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
	"github.com/kitepanel/kitepanel/internal/store"
	"github.com/kitepanel/kitepanel/internal/vulndb"
)

func TestScore(t *testing.T) {
	checks := []spec.SecCheck{{ID: "a", Level: "high", OK: true}, {ID: "b", Level: "medium"}, {ID: "c", Level: "low"}}
	if r := score(checks, nil); r.Score != 50 || r.Medium != 1 || r.Low != 1 || r.Checks[0].ID != "b" || r.Checks[2].ID != "a" {
		t.Fatalf("%+v", r)
	}
	if r := score(checks, map[string]store.IgnoredRisk{"b": {}, "a": {}}); r.Score != 75 || r.Medium != 0 || r.Checks[1].Ignored == nil {
		t.Fatalf("ignored: %+v", r)
	}
	many := []spec.SecCheck{{ID: "malware", Level: "high"}}
	for range 20 {
		many = append(many, spec.SecCheck{ID: "x", Level: "high", OK: true})
	}
	if r := score(many, nil); r.Score != malwareMaxScore {
		t.Fatalf("infected server scores %d", r.Score)
	}
}

func alertsOf(t *testing.T, p *testPanel, rule string) []*store.Alert {
	t.Helper()
	all, _, err := p.st.ListAlerts(context.Background(), store.AlertFilter{}, 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	return slices.DeleteFunc(all, func(a *store.Alert) bool { return a.Rule != rule })
}

// secAgent plays the agent: one scan at a time, with the findings the test wants.
type secAgent struct {
	sync.Mutex
	checks   []spec.SecCheck
	found    []store.MalwareFinding
	poll     protocol.MalwarePoll
	asked    []string
	boxErr   string
	lastPath string
}

func (a *secAgent) answer(req protocol.Request) protocol.Response {
	a.Lock()
	defer a.Unlock()
	a.asked = append(a.asked, req.Kind)
	ok := func(v any) protocol.Response { b, _ := json.Marshal(v); return protocol.Response{Data: b} }
	var q struct {
		ID    string `json:"id"`
		Path  string `json:"path"`
		After int    `json:"after"`
	}
	_ = json.Unmarshal(req.Params, &q)
	switch req.Kind {
	case protocol.ReqSecurityRisks:
		return ok(a.checks)
	case protocol.ReqMalwarePoll:
		p := a.poll
		p.Findings, _ = json.Marshal(a.found[min(q.After, len(a.found)):])
		p.Progress = json.RawMessage(`{"files":10,"checked":9,"clam":"ok"}`)
		return ok(p)
	case protocol.ReqMalwareQuarantine, protocol.ReqMalwareRestore, protocol.ReqMalwareDelete:
		a.lastPath = q.Path
		if a.boxErr != "" {
			return protocol.Response{Error: a.boxErr}
		}
	}
	return ok(map[string]any{"ok": true})
}

func TestMalwareFlow(t *testing.T) {
	p := newTestPanel(t, auth.RoleAdmin)
	bad := store.MalwareFinding{Kind: "file", Path: "/www/wwwroot/a.test/x.php", Rule: "php-exec-input", Name: "Web shell", Level: "high", SHA256: strings.Repeat("a", 64), Size: 9, Movable: true}
	sys := store.MalwareFinding{Kind: "file", Path: "/usr/bin/ls", Rule: "changed-program", Name: "Changed", Level: "high", SHA256: strings.Repeat("b", 64)}
	ag := &secAgent{poll: protocol.MalwarePoll{Known: true, Running: true}, found: []store.MalwareFinding{bad, sys}}
	answeringAgent(t, p, ag.answer)
	p.login("")
	ctx := context.Background()

	if w, _ := p.do("POST", "/api/security/malware/scan", map[string]any{"quick": false}); w.Code != 202 {
		t.Fatal(w.Code, w.Body)
	}
	if w, _ := p.do("POST", "/api/security/malware/scan", map[string]any{}); w.Code != 409 {
		t.Fatal("two scans at once", w.Code)
	}
	if !p.s.pollScan(ctx) {
		t.Fatal("not running")
	}
	ag.Lock()
	ag.poll.Running = false
	ag.Unlock()
	if p.s.pollScan(ctx) || p.s.sec.scan.running() {
		t.Fatal("still running")
	}
	list := func(q string) []store.MalwareFinding {
		t.Helper()
		w, _ := p.do("GET", "/api/security/malware/findings"+q, nil)
		var out struct{ Items []store.MalwareFinding }
		if json.Unmarshal(w.Body.Bytes(), &out) != nil || w.Code != 200 {
			t.Fatal(w.Code, w.Body)
		}
		return out.Items
	}
	got := list("")
	if len(got) != 2 {
		t.Fatalf("%+v", got)
	}
	alerts := alertsOf(t, p, "malware")
	if len(alerts) != 1 || alerts[0].Rule != "malware" || alerts[0].Level != "critical" || !strings.Contains(alerts[0].Message, bad.Path) {
		t.Fatalf("alerts %+v", alerts)
	}
	i := slices.IndexFunc(got, func(f store.MalwareFinding) bool { return f.Path == bad.Path })
	id, sysID := got[i].ID, got[1-i].ID

	act := func(url string, ids ...string) (int, []actFailure) {
		t.Helper()
		w, _ := p.do("POST", url, map[string]any{"ids": ids})
		var out struct {
			Done   int
			Failed []actFailure
		}
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		if w.Code != 200 {
			t.Fatal(url, w.Code, w.Body)
		}
		return out.Done, out.Failed
	}
	// System programs and files that changed stay where they are.
	if n, f := act("/api/security/malware/findings/quarantine", sysID); n != 0 || len(f) != 1 {
		t.Fatal("system file moved")
	}
	ag.boxErr = "the file changed since the scan; scan again"
	if n, f := act("/api/security/malware/findings/quarantine", id); n != 0 || len(f) != 1 || f[0].Error != ag.boxErr {
		t.Fatal(n, f)
	}
	if _, total, _ := p.st.ListQuarantined(ctx, 10, 0); total != 0 {
		t.Fatal("a refused file is listed in the quarantine")
	}
	ag.boxErr = ""
	if n, _ := act("/api/security/malware/findings/quarantine", id); n != 1 || ag.lastPath != bad.Path {
		t.Fatal("not quarantined")
	}
	if len(list("")) != 1 {
		t.Fatal("still listed")
	}
	box, _, _ := p.st.ListQuarantined(ctx, 10, 0)
	if len(box) != 1 || box[0].By != "alice" {
		t.Fatalf("%+v", box)
	}
	// Putting it back lists it as ignored, until its content changes.
	if n, _ := act("/api/security/malware/quarantine/restore", box[0].ID); n != 1 || len(list("?ignored=1")) != 1 || len(list("")) != 1 {
		t.Fatal("restore")
	}
	if fresh, _ := p.st.NoteMalware(ctx, "s", []store.MalwareFinding{bad}); len(fresh) != 0 {
		t.Fatal("an ignored file was reported again")
	}
	changed := bad
	changed.SHA256 = strings.Repeat("c", 64)
	if fresh, _ := p.st.NoteMalware(ctx, "s", []store.MalwareFinding{changed}); len(fresh) != 1 || len(list("")) != 2 {
		t.Fatal("a changed file stayed ignored")
	}
	// The next whole scan finds nothing: the list is empty again. A quick one only clears its folders.
	if err := p.st.ForgetMalware(ctx, "t", []string{"/www/wwwroot"}); err != nil || len(list("")) != 1 {
		t.Fatal("quick scan", err)
	}
	if err := p.st.ForgetMalware(ctx, "t", nil); err != nil || len(list("")) != 0 {
		t.Fatal("whole scan", err)
	}
	for _, x := range []struct {
		url  string
		body any
	}{{"/api/security/malware/findings/quarantine", map[string]any{"ids": []string{"../x"}}}, {"/api/security/malware/findings/ignore", map[string]any{"ids": []string{}}},
		{"/api/security/risks/ignore", map[string]any{"id": "x'; --", "ignore": true}}, {"/api/security/risks/fix", map[string]any{"ids": []string{"rm -rf"}}}} {
		if w, _ := p.do("POST", x.url, x.body); w.Code != 422 && w.Code != 400 {
			t.Errorf("%s accepted %v: %d", x.url, x.body, w.Code)
		}
	}
}

// A scan whose agent was restarted ends as failed and keeps what is known.
func TestScanLost(t *testing.T) {
	p := newTestPanel(t, auth.RoleAdmin)
	ag := &secAgent{}
	answeringAgent(t, p, ag.answer)
	ctx := context.Background()
	x := &store.MalwareScan{ID: store.NewID(), StartedAt: time.Now().Unix(), Status: "running"}
	if err := p.st.SaveMalwareScan(ctx, x); err != nil {
		t.Fatal(err)
	}
	_, _ = p.st.NoteMalware(ctx, "old", []store.MalwareFinding{{Kind: "file", Path: "/a", Rule: "r", Level: "high"}})
	if p.s.pollScan(ctx) {
		t.Fatal("still running")
	}
	scans, _ := p.st.ListMalwareScans(ctx, 5)
	if high, _, _, _ := p.st.MalwareCounts(ctx); scans[0].Status != "failed" || high != 1 {
		t.Fatalf("%+v %d", scans[0], high)
	}
}

func TestScheduledScan(t *testing.T) {
	p := newTestPanel(t, auth.RoleAdmin)
	ag := &secAgent{poll: protocol.MalwarePoll{Known: true}}
	answeringAgent(t, p, ag.answer)
	ctx := context.Background()
	at := time.Now()
	set := func(x secSettings) {
		raw, _ := json.Marshal(x)
		_ = p.st.SetSettings(ctx, map[string]string{secSettingsKey: string(raw)})
	}
	count := func() int { l, _ := p.st.ListMalwareScans(ctx, 10); return len(l) }
	set(secSettings{Schedule: "off", Hour: at.Hour()})
	p.s.scheduledScan(ctx, at)
	set(secSettings{Schedule: "weekly", Hour: at.Hour(), Weekday: (int(at.Weekday()) + 1) % 7})
	p.s.scheduledScan(ctx, at)
	set(secSettings{Schedule: "daily", Hour: (at.Hour() + 1) % 24})
	p.s.scheduledScan(ctx, at)
	if count() != 0 {
		t.Fatal("started at the wrong time")
	}
	set(secSettings{Schedule: "daily", Hour: at.Hour()})
	p.s.scheduledScan(ctx, at)
	p.s.pollScan(ctx)
	p.s.scheduledScan(ctx, at)
	if count() != 1 {
		t.Fatalf("%d scans", count())
	}
}

func TestRisks(t *testing.T) {
	p := newTestPanel(t, auth.RoleAdmin)
	ag := &secAgent{checks: []spec.SecCheck{{ID: "ssh_tries", Level: "low", Fix: "auto", Risk: "Tries"}, {ID: "firewall", Level: "high", Fix: "confirm", Risk: "Off"}, {ID: "kernel", Level: "low", Fix: "auto"}}}
	jobs := answeringAgent(t, p, ag.answer)
	p.login("")
	ctx := context.Background()
	get := func(q string) riskReport {
		t.Helper()
		w, _ := p.do("GET", "/api/security/risks"+q, nil)
		var r riskReport
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &r) != nil {
			t.Fatal(w.Code, w.Body)
		}
		return r
	}
	r := get("")
	if r.High != 1 || r.Checks[0].ID != "firewall" {
		t.Fatalf("%+v", r)
	}
	if h, _ := p.st.SecurityHistory(ctx, "2000-01-01"); len(h) != 1 || h[0].Score != r.Score {
		t.Fatalf("history %+v", h)
	}
	if w, _ := p.do("POST", "/api/security/risks/ignore", map[string]any{"id": "kernel", "ignore": true, "note": "ok"}); w.Code != 200 {
		t.Fatal(w.Body)
	}
	fix := func(ids ...string) spec.SecurityJob {
		t.Helper()
		if w, _ := p.do("POST", "/api/security/risks/fix", map[string]any{"ids": ids}); w.Code != 202 {
			t.Fatal(w.Code, w.Body)
		}
		var j spec.SecurityJob
		select {
		case x := <-jobs:
			_ = json.Unmarshal(x.Payload, &j)
		case <-time.After(5 * time.Second):
			t.Fatal("no job")
		}
		return j
	}
	// One click: only what is safe, and not what is ignored.
	if j := fix(); !slices.Equal(j.Fixes, []string{"ssh_tries"}) {
		t.Fatalf("%+v", j)
	}
	if j := fix("firewall"); !slices.Contains(j.KeepPorts, 443) {
		t.Fatalf("the firewall would cut off the websites: %+v", j)
	}
	// Only high risks that appear later are reported.
	p.s.hourlyRisks(ctx)
	if a := alertsOf(t, p, "risk"); len(a) != 0 {
		t.Fatalf("alert for a known risk: %+v", a)
	}
	ag.Lock()
	ag.checks = append(ag.checks, spec.SecCheck{ID: "root_accounts", Level: "high", Risk: "Roots", Detail: "toor"})
	ag.Unlock()
	p.s.hourlyRisks(ctx)
	p.s.hourlyRisks(ctx)
	if a := alertsOf(t, p, "risk"); len(a) != 1 || !strings.Contains(a[0].Message, "toor") {
		t.Fatalf("%+v", a)
	}
}

func TestSecurityNeedsPermission(t *testing.T) {
	p := newTestPanel(t, auth.RoleDeveloper)
	p.login("")
	for _, u := range []string{"risks", "malware", "malware/findings", "malware/quarantine", "sites", "settings"} {
		if w, _ := p.do("GET", "/api/security/"+u, nil); w.Code != http.StatusForbidden {
			t.Errorf("%s: %d", u, w.Code)
		}
	}
}

type fakeVulns struct {
	list []vulndb.Vuln
	err  error
	n    int
}

func (f *fakeVulns) Lookup(context.Context, []protocol.SoftItem) ([]vulndb.Vuln, error) {
	f.n++
	return f.list, f.err
}

func TestSiteReport(t *testing.T) {
	soft := protocol.SiteSoftware{Items: []protocol.SoftItem{{Kind: "wordpress", Name: "WordPress", Version: "6.0"}, {Kind: "composer", Name: "a/b", Version: "1"}},
		Issues: []protocol.SoftIssue{{Kind: "exposed", Level: "high", Path: "public/dümp'.sql"}}}
	db := &fakeVulns{list: []vulndb.Vuln{{Item: soft.Items[0], ID: "insecure", Level: "high"}}, err: errors.New("down")}
	r := buildSiteReport(context.Background(), soft, false, db)
	if db.n != 0 || len(r.Issues) != 1 || r.Packages != 1 || len(r.Software) != 1 {
		t.Fatalf("offline: %d lookups, %+v", db.n, r)
	}
	if !riskIDRe.MatchString("site:" + store.NewID() + ":" + r.Issues[0].Key) {
		t.Fatalf("this cannot be ignored: %q", r.Issues[0].Key)
	}
	if r = buildSiteReport(context.Background(), soft, true, db); !r.Failed || len(r.Issues) != 2 {
		t.Fatalf("online: %+v", r)
	}
}

func TestClamavInstall(t *testing.T) {
	p := newTestPanel(t, auth.RoleAdmin)
	ag := &secAgent{poll: protocol.MalwarePoll{MemTotal: 2 << 30, MemFree: 1 << 30, ClamLacks: "memory"}}
	jobs := answeringAgent(t, p, ag.answer)
	p.login("")
	if w, _ := p.do("GET", "/api/security/malware", nil); w.Code != 200 || !strings.Contains(w.Body.String(), `"clam_lacks":"memory"`) {
		t.Fatal(w.Code, w.Body)
	}
	if w, _ := p.do("POST", "/api/security/malware/clamav", map[string]any{}); w.Code != 202 {
		t.Fatal(w.Code, w.Body)
	}
	select {
	case j := <-jobs:
		if !strings.Contains(string(j.Payload), `"op":"clamav_install"`) {
			t.Fatal(string(j.Payload))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no job")
	}
}
