package api

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/kitepanel/kitepanel/internal/auth"
	"github.com/kitepanel/kitepanel/internal/store"
)

func confirmIdentity(t *testing.T, p *testPanel) {
	t.Helper()
	if w, out := p.do("POST", "/api/auth/reauth", map[string]string{"password": p.pw}); w.Code != 200 {
		t.Fatalf("reauth: %d %v", w.Code, out)
	}
}

func TestRestartNeedsRightsPasswordAndNoTask(t *testing.T) {
	p := newTestPanel(t, auth.RoleDeveloper)
	p.login("")
	if w, _ := p.do("POST", "/api/system/restart", map[string]string{"target": "server"}); w.Code != 403 {
		t.Fatalf("developer: %d", w.Code)
	}

	p = newTestPanel(t, auth.RoleAdmin)
	stopped := make(chan struct{})
	p.s.Shutdown = func() { close(stopped) }
	fakeAgent(t, p)
	p.login("")
	if _, err := p.st.DB.Exec(`UPDATE sessions SET reauth_at=0`); err != nil { // a fresh sign-in counts as confirmed
		t.Fatal(err)
	}
	if w, out := p.do("POST", "/api/system/restart", map[string]string{"target": "panel"}); w.Code != 403 || out["reauth"] != true {
		t.Fatalf("no password asked: %d %v", w.Code, out)
	}
	confirmIdentity(t, p)
	if w, _ := p.do("POST", "/api/system/restart", map[string]string{"target": "moon"}); w.Code != 422 {
		t.Fatalf("unknown target: %d", w.Code)
	}
	ctx := context.Background()
	sv, _ := p.st.LocalServer(ctx)
	job := &store.Job{ServerID: sv.ID, Action: "backup.run", Params: "{}"}
	if err := p.st.CreateJob(ctx, job); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"panel", "server"} {
		if w, _ := p.do("POST", "/api/system/restart", map[string]string{"target": target}); w.Code != 409 {
			t.Fatalf("%s restarted during a task: %d", target, w.Code)
		}
	}
	_ = p.st.FinishJob(ctx, job.ID, true, "")
	p.s.updating.Store(true)
	if w, _ := p.do("POST", "/api/system/restart", map[string]string{"target": "panel"}); w.Code != 409 {
		t.Fatalf("restarted during an update: %d", w.Code)
	}
	p.s.updating.Store(false)
	if w, out := p.do("POST", "/api/system/restart", map[string]string{"target": "panel"}); w.Code != 202 {
		t.Fatalf("panel: %d %v", w.Code, out)
	}
	select {
	case <-stopped:
	case <-time.After(3 * time.Second):
		t.Fatal("the panel did not stop")
	}
}

func TestDashboardIsPerUserAndLimited(t *testing.T) {
	p := newTestPanel(t, auth.RoleViewer)
	p.login("")
	if _, out := p.do("GET", "/api/dashboard", nil); out["modules"] != nil || out["memo"] != "" {
		t.Fatalf("default: %v", out)
	}
	for name, mods := range map[string][]string{
		"seven":    {"sites", "ftp", "databases", "security", "memo", "monitor", "waf"},
		"unknown":  {"sites", "nope"},
		"repeated": {"sites", "sites"},
	} {
		if w, _ := p.do("PUT", "/api/dashboard/modules", map[string]any{"modules": mods}); w.Code != 422 {
			t.Errorf("%s accepted: %d", name, w.Code)
		}
	}
	if w, out := p.do("PUT", "/api/dashboard/modules", map[string]any{"modules": []string{"memo", "sites"}}); w.Code != 200 {
		t.Fatalf("save: %d %v", w.Code, out)
	}
	if w, _ := p.do("PUT", "/api/dashboard/memo", map[string]string{"memo": strings.Repeat("é", maxMemo+1)}); w.Code != 422 {
		t.Fatalf("long memo: %d", w.Code)
	}
	if w, _ := p.do("PUT", "/api/dashboard/memo", map[string]string{"memo": "renew domain"}); w.Code != 200 {
		t.Fatalf("memo: %d", w.Code)
	}
	if _, out := p.do("GET", "/api/dashboard", nil); fmt.Sprint(out["modules"]) != "[memo sites]" || out["memo"] != "renew domain" {
		t.Fatalf("saved: %v", out)
	}
	if d, err := p.st.UserDashboard(context.Background(), "someone-else"); err != nil || d.Memo != "" {
		t.Fatalf("leaked to another user: %+v %v", d, err)
	}
}

func TestMetricHistoryRangesAndClear(t *testing.T) {
	p := newTestPanel(t, auth.RoleOwner)
	fakeAgent(t, p)
	p.login("")
	ctx := context.Background()
	sv, _ := p.st.LocalServer(ctx)
	now := time.Now().Unix() / 60 * 60
	five := 5.0
	for i := range int64(10) {
		pt := store.MetricPoint{TS: now - i*60, CPU: 10, Load5: &five, Nets: []store.NetPoint{{Iface: "eth0", Rx: 7, Tx: 9}}}
		if i > 7 { // recorded by an older version
			pt.Load5, pt.Nets = nil, nil
		}
		if err := p.st.InsertMetric(ctx, sv.ID, pt); err != nil {
			t.Fatal(err)
		}
	}
	get := func(q string) string {
		w, _ := p.do("GET", "/api/server/metrics?"+q, nil)
		if w.Code != 200 {
			t.Fatalf("%s: %d %s", q, w.Code, w.Body)
		}
		return w.Body.String()
	}
	span := fmt.Sprintf("from=%d&to=%d", now-540, now+60)
	all := get(span)
	if strings.Count(all, `"ts"`) != 10 || strings.Count(all, `"load5":null`) != 2 {
		t.Fatalf("history: %s", all)
	}
	if one := get(span + "&iface=eth0"); strings.Count(one, `"net_tx":9`) != 8 {
		t.Fatalf("interface: %s", one)
	}
	for _, bad := range []string{"from=5&to=4", "from=0&to=99999999999", fmt.Sprintf("from=%d&to=%d", now-800*86400, now), span + "&iface=a%20b"} {
		if w, _ := p.do("GET", "/api/server/metrics?"+bad, nil); w.Code != 422 {
			t.Errorf("%s: %d", bad, w.Code)
		}
	}
	_, info := p.do("GET", "/api/server/metrics/info", nil)
	if info["enabled"] != true || info["days"] != 30.0 || info["size"].(float64) <= 0 {
		t.Fatalf("info: %v", info)
	}
	confirmIdentity(t, p)
	if w, _ := p.do("PUT", "/api/settings", map[string]string{"metrics_enabled": "off"}); w.Code != 200 || p.s.hub.KeepMetrics() {
		t.Fatalf("not turned off: %d", w.Code)
	}
	if w, _ := p.do("DELETE", "/api/server/metrics", nil); w.Code != 200 {
		t.Fatalf("clear: %d", w.Code)
	}
	if left := get(span); left != "[]\n" && left != "[]" {
		t.Fatalf("left: %q", left)
	}
}

func TestClearMetricsNeedsSettingsRight(t *testing.T) {
	p := newTestPanel(t, auth.RoleViewer)
	p.login("")
	if w, _ := p.do("DELETE", "/api/server/metrics", nil); w.Code != 403 {
		t.Fatalf("viewer: %d", w.Code)
	}
}
