package api

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/kitepanel/kitepanel/internal/auth"
	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
	"github.com/kitepanel/kitepanel/internal/store"
)

// waitJob returns the next job the fake agent gets, nil when none comes.
func waitJob(jobs chan protocol.Job, wait time.Duration) *protocol.Job {
	select {
	case j := <-jobs:
		return &j
	case <-time.After(wait):
		return nil
	}
}

// finishOpen ends the open job of an action the way the hub does.
func finishOpen(t *testing.T, p *testPanel, action string, res protocol.JobResult) {
	t.Helper()
	ctx := context.Background()
	open, err := p.st.ListJobs(ctx, nil, "", action, true, 5)
	if err != nil || len(open) != 1 {
		t.Fatalf("%s: %d open jobs, %v", action, len(open), err)
	}
	_ = p.st.FinishJob(ctx, open[0].ID, res.OK, res.Error)
	p.s.onJobDone(ctx, open[0], res)
}

// A failed certificate must not make a broken website look healthy, nor a healthy one broken.
func TestFailedSSLKeepsSiteStatus(t *testing.T) {
	p := newTestPanel(t, auth.RoleOwner)
	ctx := context.Background()
	x := newTestSite(t, p)
	for _, tc := range []struct {
		before string
		ok     bool
		want   string
	}{
		{"error", false, "error"},
		{"active", false, "active"},
		{"pending", false, "error"},
		{"deleting", false, "deleting"},
		{"error", true, "active"},
		{"deleting", true, "deleting"},
	} {
		if err := p.st.SetSiteStatus(ctx, x.ID, tc.before); err != nil {
			t.Fatal(err)
		}
		p.s.onJobDone(ctx, &store.Job{SiteID: &x.ID, Action: spec.ActionSiteSSL, Params: "{}"}, protocol.JobResult{OK: tc.ok})
		if got, err := p.st.SiteByID(ctx, x.ID); err != nil || got.Status != tc.want {
			t.Errorf("%s, ok=%v: got %q, want %q (%v)", tc.before, tc.ok, got.Status, tc.want, err)
		}
	}
}

// A WAF sync counts as done only once the agent has done it.
func TestFailedWAFSyncRunsAgain(t *testing.T) {
	p := newTestPanel(t, auth.RoleOwner)
	ctx := context.Background()
	jobs := fakeAgent(t, p, store.InstalledApp{ID: "nginx", Version: "mainline"})
	if err := p.st.SetSettings(ctx, map[string]string{wafSettingKey: `{}`}); err != nil {
		t.Fatal(err)
	}
	for _, ok := range []bool{false, true} {
		p.s.resyncWAF(ctx)
		if j := waitJob(jobs, 3*time.Second); j == nil || j.Action != spec.ActionWAF {
			t.Fatalf("ok=%v: not synced: %+v", ok, j)
		}
		finishOpen(t, p, spec.ActionWAF, protocol.JobResult{OK: ok, Error: map[bool]string{false: "nginx -t failed"}[ok]})
	}
	p.s.resyncWAF(ctx)
	if j := waitJob(jobs, 200*time.Millisecond); j != nil {
		t.Fatalf("synced again after a success: %s", j.Action)
	}
	// A change by a user says nothing about the version.
	p.s.onJobDone(ctx, &store.Job{Action: spec.ActionWAF, Params: `{"title":"x"}`}, protocol.JobResult{Error: "boom"})
	if kv, _ := p.st.Settings(ctx); kv[wafSyncedKey] != p.s.syncVersion(ctx) {
		t.Fatalf("synced version %q", kv[wafSyncedKey])
	}
}

func TestFailedDBToolsSyncRunsAgain(t *testing.T) {
	p := newTestPanel(t, auth.RoleOwner)
	ctx := context.Background()
	jobs := fakeAgent(t, p, store.InstalledApp{ID: "nginx", Version: "mainline"})
	st, err := p.s.loadDBTools(ctx)
	if err != nil {
		t.Fatal(err)
	}
	st.Secret, st.Active = "abcdefghijklmnopqrstuvwx", dbToolsState{PhpMyAdmin: true, PHP: "8.3", Port: 8081}
	if err := p.s.saveDBTools(ctx, st); err != nil {
		t.Fatal(err)
	}
	for _, ok := range []bool{false, true} {
		p.s.resyncDBTools(ctx)
		if j := waitJob(jobs, 3*time.Second); j == nil || j.Action != spec.ActionDBTools {
			t.Fatalf("ok=%v: not published: %+v", ok, j)
		}
		finishOpen(t, p, spec.ActionDBTools, protocol.JobResult{OK: ok})
		if got, _ := p.s.loadDBTools(ctx); got.Pending != nil || !got.Active.PhpMyAdmin {
			t.Fatalf("ok=%v: state %+v", ok, got)
		}
	}
	p.s.resyncDBTools(ctx)
	if j := waitJob(jobs, 200*time.Millisecond); j != nil {
		t.Fatalf("published again after a success: %s", j.Action)
	}
}

// A password reset cut off half-way may or may not have reached the server: the old password
// stays, and the same new one is set again once the agent is back.
func TestLostPasswordResetRunsAgain(t *testing.T) {
	p := newTestPanel(t, auth.RoleOwner)
	ctx := context.Background()
	d := &store.Database{Engine: "mysql", Name: "shop", Username: "shop"}
	if err := p.st.CreateDatabase(ctx, d); err != nil {
		t.Fatal(err)
	}
	_ = p.st.SetDatabasePasswordPending(ctx, d.ID, p.s.sealer.Seal("old-password-1"))
	_ = p.st.SettleDatabasePassword(ctx, d.ID, true)
	_ = p.st.SetDatabaseStatus(ctx, d.ID, "active")
	current := func() string {
		sealed, err := p.st.DatabasePassword(ctx, d.ID)
		if err != nil {
			t.Fatal(err)
		}
		pw, _ := p.s.sealer.Open(sealed)
		return pw
	}
	jobs := fakeAgent(t, p, store.InstalledApp{ID: "mariadb", Version: "11.4"})
	p.login("")
	reset := func(pw string) {
		t.Helper()
		if w, out := p.do("POST", "/api/databases/"+d.ID+"/password", map[string]string{"password": pw}); w.Code != 202 {
			t.Fatalf("reset: %d %v", w.Code, out)
		}
	}
	sent := func(want string) {
		t.Helper()
		var got spec.Database
		j := waitJob(jobs, 3*time.Second)
		if j == nil || j.Action != spec.ActionDBPassword || json.Unmarshal(j.Payload, &got) != nil || got.Password != want || got.Name != "shop" {
			t.Fatalf("job %+v, want password %q", j, want)
		}
	}

	reset("new-password-2")
	sent("new-password-2")
	finishOpen(t, p, spec.ActionDBPassword, protocol.JobResult{Error: "agent disconnected", Lost: true})
	if got := current(); got != "old-password-1" {
		t.Fatalf("while unknown: %q", got)
	}
	p.s.retryDBPasswords(ctx)
	sent("new-password-2")
	finishOpen(t, p, spec.ActionDBPassword, protocol.JobResult{Error: "the database server is down"}) // still unknown
	p.s.retryDBPasswords(ctx)
	sent("new-password-2")
	finishOpen(t, p, spec.ActionDBPassword, protocol.JobResult{OK: true})
	if got := current(); got != "new-password-2" {
		t.Fatalf("after the retry: %q", got)
	}
	p.s.retryDBPasswords(ctx)
	if j := waitJob(jobs, 200*time.Millisecond); j != nil {
		t.Fatalf("set again after a success: %s", j.Action)
	}

	// A newer reset replaces one that waits to be repeated.
	reset("new-password-3")
	sent("new-password-3")
	finishOpen(t, p, spec.ActionDBPassword, protocol.JobResult{Lost: true})
	reset("new-password-4")
	sent("new-password-4")
	p.s.retryDBPasswords(ctx)
	if j := waitJob(jobs, 200*time.Millisecond); j != nil {
		t.Fatalf("the replaced reset ran again: %s", j.Payload)
	}
	// A plain failure changes nothing on the server: the new password is dropped.
	finishOpen(t, p, spec.ActionDBPassword, protocol.JobResult{Error: "denied"})
	if pending, _ := p.st.DatabasePasswordPending(ctx, d.ID); pending != "" || current() != "new-password-2" {
		t.Fatalf("after a failure: pending %v, current %q", pending != "", current())
	}
}

// A restore whose report did not arrive is not a plain success.
func TestRestoreWithoutReportAlerts(t *testing.T) {
	p := newTestPanel(t, auth.RoleOwner)
	ctx := context.Background()
	alerts := func() (n int) {
		_ = p.st.DB.QueryRow(`SELECT COUNT(*) FROM alerts WHERE title='Full restore incomplete'`).Scan(&n)
		return n
	}
	j := &store.Job{Action: spec.ActionFullRestore, Params: "{}"}
	p.s.onJobDone(ctx, j, protocol.JobResult{OK: true, Data: json.RawMessage(`{"sites":[],"databases":[]}`)})
	if n := alerts(); n != 0 {
		t.Fatalf("%d alerts for a complete restore", n)
	}
	p.s.onJobDone(ctx, j, protocol.JobResult{OK: true, DataLost: true})
	if n := alerts(); n != 1 {
		t.Fatalf("%d alerts for a restore without a report", n)
	}
}
