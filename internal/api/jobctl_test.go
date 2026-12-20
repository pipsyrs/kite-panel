package api

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kitepanel/kitepanel/internal/config"
	"github.com/kitepanel/kitepanel/internal/hub"
	"github.com/kitepanel/kitepanel/internal/spec"
	"github.com/kitepanel/kitepanel/internal/store"
)

func TestCancelBackupRules(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	sv := &store.Server{Name: "local"}
	_ = st.CreateServer(ctx, sv)
	s := &Server{cfg: &config.Config{}, store: st, hub: hub.New(st)}
	for _, c := range []struct {
		action, status string
		want           int
	}{
		{spec.ActionRestore, store.JobRunning, 404}, // would leave half of the files
		{spec.ActionFullRestore, store.JobRunning, 404},
		{"app.install", store.JobRunning, 404},
		{spec.ActionBackup, store.JobSuccess, 409},
		{spec.ActionBackup, store.JobRunning, 409}, // valid, but the agent is offline
		{spec.ActionFullBackup, store.JobQueued, 409},
	} {
		j := &store.Job{ServerID: sv.ID, Action: c.action, Params: "{}"}
		_ = st.CreateJob(ctx, j)
		_ = st.SetJobStatus(ctx, j.ID, c.status)
		req := httptest.NewRequest(http.MethodPost, "/api/backups/"+j.ID+"/cancel", nil)
		req.SetPathValue("id", j.ID)
		rec := httptest.NewRecorder()
		s.cancelBackup(rec, req)
		if rec.Code != c.want {
			t.Errorf("%s %s: got %d want %d", c.action, c.status, rec.Code, c.want)
		}
	}
}

func TestControlJobRules(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	sv := &store.Server{Name: "local"}
	_ = st.CreateServer(ctx, sv)
	s := &Server{cfg: &config.Config{}, store: st, hub: hub.New(st)}
	mk := func(action, status string) string {
		j := &store.Job{ServerID: sv.ID, Action: action, Params: `{"action":"install","app":"nginx","version":"mainline"}`}
		_ = st.CreateJob(ctx, j)
		if status != store.JobQueued {
			_ = st.SetJobStatus(ctx, j.ID, status)
		}
		return j.ID
	}
	call := func(id, action string) int {
		req := httptest.NewRequest(http.MethodPost, "/api/jobs/"+id+"/control", bytes.NewBufferString(`{"action":"`+action+`"}`))
		req.Header.Set("Content-Type", "application/json")
		req.SetPathValue("id", id)
		rec := httptest.NewRecorder()
		s.controlJob(rec, req)
		return rec.Code
	}
	running, paused, done, site := mk("app.install", store.JobRunning), mk("app.install", store.JobPaused), mk("app.install", store.JobSuccess), mk(spec.ActionSiteApply, store.JobRunning)
	cases := []struct {
		id, action string
		want       int
	}{
		{site, "stop", 404},       // only App Store jobs
		{running, "explode", 422}, // unknown action
		{running, "resume", 409},  // not paused
		{paused, "pause", 409},    // already paused
		{done, "stop", 409},       // finished
		{running, "retry", 409},   // still running
		{running, "pause", 409},   // valid, but the agent is offline
		{"not-an-id", "stop", 404},
	}
	for _, c := range cases {
		if got := call(c.id, c.action); got != c.want {
			t.Errorf("%s %s: got %d want %d", c.id, c.action, got, c.want)
		}
	}
}

func TestAgentUpdateSpec(t *testing.T) {
	for _, c := range []struct {
		u  spec.AgentUpdate
		ok bool
	}{
		{spec.AgentUpdate{Repo: "pipsyrs/kite-panel", Version: "0.6.4"}, true},
		{spec.AgentUpdate{Repo: "pipsyrs/kite-panel", Version: "0.6.4-dev"}, false},
		{spec.AgentUpdate{Repo: "../evil", Version: "0.6.4"}, false},
		{spec.AgentUpdate{Repo: "a/b/c", Version: "0.6.4"}, false},
		{spec.AgentUpdate{Repo: "a/..", Version: "1.0.0"}, false},
	} {
		if err := c.u.Validate(); (err == nil) != c.ok {
			t.Errorf("%+v: err=%v", c.u, err)
		}
	}
}
