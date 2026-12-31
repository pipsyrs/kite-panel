package api

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/kitepanel/kitepanel/internal/auth"
	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
	"github.com/kitepanel/kitepanel/internal/store"
)

func installBody(app string) map[string]any {
	return map[string]any{"domain": "shop.test", "type": "static", "php_version": "8.4", "upload_mb": 64,
		"install": map[string]any{"app": app, "engine": "mysql", "db_name": "shop_test", "title": "Shop", "admin_user": "ana", "admin_email": "ana@example.com"}}
}

// One request makes the website, its database record and one job that carries both.
func TestInstallWordPress(t *testing.T) {
	p := newTestPanel(t, auth.RoleAdmin)
	jobs := fakeAgent(t, p, store.InstalledApp{ID: "nginx", Version: "mainline"}, store.InstalledApp{ID: "php", Version: "8.4"}, store.InstalledApp{ID: "mariadb", Version: "11.8", Port: 3307})
	p.login("")
	ctx := context.Background()
	w, out := p.do("POST", "/api/sites", installBody("wordpress"))
	if w.Code != 201 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	j := nextJob(t, jobs, spec.ActionSiteInstall)
	var i spec.SiteInstall
	if err := json.Unmarshal(j.Payload, &i); err != nil {
		t.Fatal(err)
	}
	if err := i.Validate(); err != nil {
		t.Fatalf("the agent would refuse it: %v", err)
	}
	admin := out["admin"].(map[string]any)
	if i.Site.Type != "php" || i.Site.Preset != "wordpress" || i.Site.DocRoot != "." || i.DBPort != 3307 ||
		admin["password"] != i.AdminPassword || i.AdminPassword == i.Database.Password {
		t.Errorf("payload %+v, admin %v", i, admin)
	}
	id := out["site"].(map[string]any)["id"].(string)
	dbs, _ := p.st.ListDatabases(ctx, []string{id})
	if len(dbs) != 1 || dbs[0].Name != "shop_test" || dbs[0].Status != "pending" {
		t.Fatalf("databases %+v", dbs)
	}
	// Passwords stay out of what the panel keeps about the job.
	all, _ := p.st.ListJobs(ctx, nil, id, spec.ActionSiteInstall, false, 10)
	if len(all) != 1 || jobTarget(all[0].Params) != `{"id":"`+dbs[0].ID+`"}` {
		t.Fatalf("jobs %+v", all)
	}
}

func TestInstallRefused(t *testing.T) {
	p := newTestPanel(t, auth.RoleAdmin)
	fakeAgent(t, p, store.InstalledApp{ID: "nginx", Version: "mainline"}, store.InstalledApp{ID: "php", Version: "8.4"}, store.InstalledApp{ID: "postgresql", Version: "17"})
	p.login("")
	ctx := context.Background()
	with := func(app, k string, v any) map[string]any {
		b := installBody(app)
		b["install"].(map[string]any)[k] = v
		return b
	}
	for name, tc := range map[string]struct {
		body map[string]any
		code int
	}{
		"no mysql":       {installBody("wordpress"), 409},
		"postgresql":     {with("wordpress", "engine", "postgresql"), 422},
		"no composer":    {with("laravel", "engine", "postgresql"), 409},
		"unknown app":    {installBody("joomla"), 422},
		"admin email":    {with("wordpress", "admin_email", "x"), 422},
		"reserved name":  {with("wordpress", "db_name", "mysql"), 422},
		"admin password": {with("wordpress", "admin_password", "mine"), 400},
	} {
		if w, _ := p.do("POST", "/api/sites", tc.body); w.Code != tc.code {
			t.Errorf("%s: %d %s, want %d", name, w.Code, w.Body, tc.code)
		}
	}
	// A name in use leaves no website behind.
	if err := p.st.CreateDatabase(ctx, &store.Database{Engine: "mysql", Name: "shop_test", Username: "shop_test"}); err != nil {
		t.Fatal(err)
	}
	sv, _ := p.s.local(ctx)
	_ = p.st.SetServerApps(ctx, sv.ID, []store.InstalledApp{{ID: "nginx", Version: "mainline"}, {ID: "php", Version: "8.4"}, {ID: "mysql", Version: "8.4"}})
	if w, _ := p.do("POST", "/api/sites", installBody("wordpress")); w.Code != 409 {
		t.Errorf("taken database name: %d %s", w.Code, w.Body)
	}
	if l, _ := p.st.ListSites(ctx, nil); len(l) != 0 {
		t.Errorf("a refused install left %d websites", len(l))
	}
}

// The records follow what is really on the server when the job ends.
func TestInstallDone(t *testing.T) {
	for name, tc := range map[string]struct {
		res      protocol.JobResult
		site, db string // "" = the record is gone
		ssl      bool
	}{
		"installed":        {protocol.JobResult{OK: true, Data: json.RawMessage(`{"site":true,"database":true,"ssl_expires_at":4000000000}`)}, "active", "active", true},
		"app failed":       {protocol.JobResult{Error: "x", Data: json.RawMessage(`{"site":true,"database":false}`)}, "active", "", false},
		"cleanup failed":   {protocol.JobResult{Error: "x", Data: json.RawMessage(`{"site":true,"database":true}`)}, "active", "active", false},
		"website failed":   {protocol.JobResult{Error: "x", Data: json.RawMessage(`{"site":false,"database":false}`)}, "error", "", false},
		"nothing created":  {protocol.JobResult{Error: "x", Data: json.RawMessage(`{"site":false,"database":false,"untouched":true}`)}, "", "", false},
		"lost, untouched":  {protocol.JobResult{Error: "x", Lost: true, Data: json.RawMessage(`{"untouched":true}`)}, "error", "error", false},
		"agent too old":    {protocol.JobResult{Error: "unknown action"}, "error", "", false},
		"agent went away":  {protocol.JobResult{Error: "x", Lost: true}, "error", "error", false},
		"stopped in queue": {protocol.JobResult{Error: "x", Stopped: true}, "error", "", false},
	} {
		t.Run(name, func(t *testing.T) {
			p := newTestPanel(t, auth.RoleOwner)
			ctx := context.Background()
			x := newTestSite(t, p)
			d := &store.Database{Engine: "mysql", Name: "shop", Username: "shop", SiteID: &x.ID}
			if err := p.st.CreateDatabase(ctx, d); err != nil {
				t.Fatal(err)
			}
			_ = p.st.SetDatabasePasswordPending(ctx, d.ID, "sealed")
			p.s.onJobDone(ctx, &store.Job{SiteID: &x.ID, Action: spec.ActionSiteInstall, Params: `{"id":"` + d.ID + `"}`}, tc.res)
			got, err := p.st.SiteByID(ctx, x.ID)
			if tc.site == "" {
				if !errors.Is(err, store.ErrNotFound) {
					t.Errorf("the website is still there: %+v, %v", got, err)
				}
			} else if err != nil || got.Status != tc.site || got.SSL != tc.ssl {
				t.Errorf("website %+v, %v", got, err)
			}
			db := ""
			if rec, err := p.st.DatabaseByID(ctx, d.ID); err == nil {
				db = rec.Status
				if !rec.HasPassword {
					t.Error("the database password was not kept")
				}
			}
			if db != tc.db {
				t.Errorf("database %q, want %q", db, tc.db)
			}
		})
	}
}
