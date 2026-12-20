package store

import (
	"context"
	"testing"
)

func TestAppJobsAndStates(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	sv := &Server{Name: "local"}
	if err := st.CreateServer(ctx, sv); err != nil {
		t.Fatal(err)
	}
	mk := func(action string) *Job {
		j := &Job{ServerID: sv.ID, Action: action, Params: "{}"}
		if err := st.CreateJob(ctx, j); err != nil {
			t.Fatal(err)
		}
		return j
	}
	install, site, agent := mk("app.install"), mk("site.apply"), mk("agent.update")
	for _, l := range []string{"==> [1/3] apt_key x", "noise", "==> [2/3] apt_install nginx", "Setting up nginx"} {
		_ = st.AppendJobOutput(ctx, install.ID, l)
	}
	_ = st.SetJobStatus(ctx, install.ID, JobPaused)
	if open, err := st.ListJobs(ctx, nil, "", "app.install", true, 10); err != nil || len(open) != 1 || open[0].Step != "[2/3] apt_install nginx" {
		t.Fatalf("step of an open job: %+v %v", open, err)
	}
	_ = st.FinishJobAs(ctx, agent.ID, JobStopped, "stopped by user")

	jobs, err := st.ListAppJobs(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]*Job{}
	for _, j := range jobs {
		got[j.ID] = j
	}
	if len(jobs) != 2 || got[site.ID] != nil {
		t.Fatalf("want only App Store and agent jobs, got %d", len(jobs))
	}
	if j := got[install.ID]; j.Status != JobPaused || j.Step != "[2/3] apt_install nginx" {
		t.Fatalf("install: status %q step %q", j.Status, j.Step)
	}
	if j := got[agent.ID]; j.Status != JobStopped || j.Step != "" || j.FinishedAt == nil {
		t.Fatalf("agent: %+v", j)
	}

	// A disconnect also closes paused jobs.
	if ok, err := st.FailOpenJob(ctx, install.ID, "agent disconnected"); !ok || err != nil {
		t.Fatalf("open job not failed: %v %v", ok, err)
	}
	if ok, _ := st.FailOpenJob(ctx, agent.ID, "agent disconnected"); ok {
		t.Fatal("a finished job was failed again")
	}
	if j, _ := st.JobByID(ctx, install.ID); j.Status != JobFailed {
		t.Fatalf("paused job after disconnect: %q", j.Status)
	}
}

func TestListJobsByAction(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	sv := &Server{Name: "local"}
	if err := st.CreateServer(ctx, sv); err != nil {
		t.Fatal(err)
	}
	for _, a := range []string{"site.git_deploy", "site.apply", "site.git_deploy"} {
		if err := st.CreateJob(ctx, &Job{ServerID: sv.ID, Action: a, Params: "{}"}); err != nil {
			t.Fatal(err)
		}
	}
	all, _ := st.ListJobs(ctx, nil, "", "", false, 50)
	deploys, err := st.ListJobs(ctx, nil, "", "site.git_deploy", false, 50)
	if err != nil || len(all) != 3 || len(deploys) != 2 {
		t.Fatalf("all %d, deploys %d, %v", len(all), len(deploys), err)
	}
	for _, j := range deploys {
		if j.Action != "site.git_deploy" {
			t.Fatalf("got %s", j.Action)
		}
	}
}

// Every finished job has a log, also when its task wrote nothing.
func TestFinishedJobHasLog(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	sv := &Server{Name: "local"}
	if err := st.CreateServer(ctx, sv); err != nil {
		t.Fatal(err)
	}
	mk := func(params, line string) string {
		j := &Job{ServerID: sv.ID, Action: "site.apply", Params: params}
		if err := st.CreateJob(ctx, j); err != nil {
			t.Fatal(err)
		}
		if line != "" {
			_ = st.AppendJobOutput(ctx, j.ID, line)
		}
		return j.ID
	}
	ok, failed, stopped, broken, logged, lost := mk(`{"title":"Update a.test"}`, ""), mk(`{"title":"Update a.test"}`, ""), mk("{}", ""), mk("not json", ""), mk("{}", "$ nginx -t"), mk("{}", "$ nginx -t")
	if open, _ := st.ListJobs(ctx, nil, "", "", true, 50); len(open) != 6 {
		t.Fatalf("%d open jobs, want 6", len(open))
	}
	_ = st.FinishJob(ctx, ok, true, "")
	_ = st.FinishJob(ctx, failed, false, "nginx: bad config")
	_ = st.FinishJobAs(ctx, stopped, JobStopped, "")
	_ = st.FinishJob(ctx, broken, true, "")
	_ = st.FinishJob(ctx, logged, true, "")
	_, _ = st.FailOpenJob(ctx, lost, "interrupted")
	for id, want := range map[string]string{
		ok:      "==> Update a.test: done\n",
		failed:  "==> Update a.test: failed: nginx: bad config\n",
		stopped: "==> site.apply: stopped\n",
		broken:  "==> site.apply: done\n",
		logged:  "$ nginx -t\n",
		lost:    "$ nginx -t\nERROR: interrupted\n",
	} {
		if j, err := st.JobByID(ctx, id); err != nil || j.Output != want || j.FinishedAt == nil {
			t.Errorf("log %q, want %q (%v)", j.Output, want, err)
		}
	}
	if open, _ := st.ListJobs(ctx, nil, "", "", true, 50); len(open) != 0 {
		t.Fatalf("%d open jobs left", len(open))
	}
}
