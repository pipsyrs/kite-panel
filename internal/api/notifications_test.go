package api

import (
	"context"
	"testing"
	"time"

	"github.com/kitepanel/kitepanel/internal/auth"
	"github.com/kitepanel/kitepanel/internal/store"
)

func titles(m map[string]any) map[string]bool {
	out := map[string]bool{}
	for _, x := range m["items"].([]any) {
		it := x.(map[string]any)
		if a, ok := it["alert"].(map[string]any); ok {
			out[a["title"].(string)] = true
		} else {
			out[it["job"].(map[string]any)["action"].(string)] = true
		}
	}
	return out
}

func seedNotifications(t *testing.T, p *testPanel) {
	t.Helper()
	ctx := context.Background()
	sv := &store.Server{Name: "local"}
	if err := p.st.CreateServer(ctx, sv); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"mine.test", "other.test"} {
		x := &store.Site{Domain: d, Type: "static", UploadMB: 64, Enabled: true}
		if err := p.st.CreateSite(ctx, x); err != nil {
			t.Fatal(err)
		}
		if d == "mine.test" {
			if err := p.st.SetUserSites(ctx, p.u.ID, []string{x.ID}); err != nil {
				t.Fatal(err)
			}
		}
		if err := p.st.InsertAlert(ctx, &store.Alert{Rule: "uptime", Key: d, Level: "critical", Title: "down " + d, SiteID: &x.ID, Status: store.AlertFiring}); err != nil {
			t.Fatal(err)
		}
		j := &store.Job{ServerID: sv.ID, SiteID: &x.ID, UserID: &p.u.ID, Action: "apply." + d, Params: "{}"}
		if err := p.st.CreateJob(ctx, j); err != nil {
			t.Fatal(err)
		}
		if err := p.st.FinishJob(ctx, j.ID, true, ""); err != nil {
			t.Fatal(err)
		}
	}
	p.s.raise(ctx, store.Alert{Rule: "cpu", Key: "cpu", Level: "warning", Title: "server-wide"})
	for action, ok := range map[string]bool{"auto.ok": true, "auto.failed": false} {
		j := &store.Job{ServerID: sv.ID, Action: action, Params: "{}"}
		if err := p.st.CreateJob(ctx, j); err != nil {
			t.Fatal(err)
		}
		if err := p.st.FinishJob(ctx, j.ID, ok, ""); err != nil {
			t.Fatal(err)
		}
	}
	running := &store.Job{ServerID: sv.ID, UserID: &p.u.ID, Action: "still.running", Params: "{}"}
	if err := p.st.CreateJob(ctx, running); err != nil {
		t.Fatal(err)
	}
}

func TestNotificationsOfAdmin(t *testing.T) {
	p := newTestPanel(t, auth.RoleAdmin)
	seedNotifications(t, p)
	p.login("")
	rec, m := p.do("GET", "/api/notifications", nil)
	if rec.Code != 200 {
		t.Fatal(rec.Code, m)
	}
	got := titles(m)
	for _, want := range []string{"down mine.test", "down other.test", "server-wide", "apply.mine.test", "apply.other.test", "auto.failed"} {
		if !got[want] {
			t.Errorf("%s is missing in %v", want, got)
		}
	}
	if got["auto.ok"] || got["still.running"] {
		t.Errorf("listed too much: %v", got)
	}
}

func TestNotificationsOfWebsiteUser(t *testing.T) {
	p := newTestPanel(t, auth.RoleDeveloper)
	seedNotifications(t, p)
	p.login("")
	_, m := p.do("GET", "/api/notifications", nil)
	got := titles(m)
	if len(got) != 2 || !got["down mine.test"] || !got["apply.mine.test"] {
		t.Errorf("a website user sees %v", got)
	}
}

func TestNotificationsSeen(t *testing.T) {
	p := newTestPanel(t, auth.RoleAdmin)
	p.login("")
	seen := func() int64 {
		_, m := p.do("GET", "/api/notifications", nil)
		return int64(m["seen_at"].(float64))
	}
	first := seen()
	if first == 0 {
		t.Error("a new user starts with everything unread")
	}
	now := time.Now().Unix()
	// A time ahead must not hide what comes later, and an old one brings nothing back.
	for _, until := range []int64{now + 3600, 1} {
		if rec, m := p.do("POST", "/api/notifications/seen", map[string]any{"until": until}); rec.Code != 200 {
			t.Fatal(rec.Code, m)
		}
		if at := seen(); at < first || at > now+5 {
			t.Errorf("until %d: seen at %d, now %d", until, at, now)
		}
	}
	if rec, _ := p.do("POST", "/api/notifications/seen", map[string]any{"until": 0}); rec.Code != 422 {
		t.Error(rec.Code)
	}
}

// Without any website there is nothing to see; an empty list must never mean "all".
func TestNotificationsOfUserWithoutWebsites(t *testing.T) {
	p := newTestPanel(t, auth.RoleDeveloper)
	seedNotifications(t, p)
	if err := p.st.SetUserSites(context.Background(), p.u.ID, nil); err != nil {
		t.Fatal(err)
	}
	p.login("")
	_, m := p.do("GET", "/api/notifications", nil)
	if got := titles(m); len(got) != 0 {
		t.Errorf("a user without websites sees %v", got)
	}
}
