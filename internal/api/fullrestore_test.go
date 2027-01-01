package api

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/kitepanel/kitepanel/internal/auth"
	"github.com/kitepanel/kitepanel/internal/secure"
	"github.com/kitepanel/kitepanel/internal/spec"
	"github.com/kitepanel/kitepanel/internal/store"
)

func TestFullRestoreReaddsDeleted(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	sealer, _ := secure.LoadSealer(dir)
	other, _ := secure.LoadSealer(t.TempDir())
	s := &Server{store: st, sealer: sealer, settings: newSettingsCache(st)}
	ctx := context.Background()

	site := &store.Site{Domain: "a.com", Type: "static", Enabled: true, UploadMB: 64, Note: "keep me", AppEnvSealed: other.Seal(`{"K":"v"}`)}
	if err := st.CreateSite(ctx, site); err != nil {
		t.Fatal(err)
	}
	db := &store.Database{Engine: "mysql", Name: "a_db", Username: "a_user", SiteID: &site.ID}
	if err := st.CreateDatabase(ctx, db); err != nil {
		t.Fatal(err)
	}
	cron := &store.Cron{SiteID: &site.ID, Name: "queue", Schedule: "* * * * *", Command: "php artisan schedule:run", Enabled: true}
	if err := st.SaveCron(ctx, cron); err != nil {
		t.Fatal(err)
	}
	ftp := &store.FTPAccount{SiteID: site.ID, Username: "deploy", SFTP: true}
	if err := st.CreateFTP(ctx, ftp); err != nil {
		t.Fatal(err)
	}
	_ = st.SetSettings(ctx, map[string]string{wafSettingKey: `{"sites":{"` + site.ID + `":{"enabled":true,"mode":"block","sqli":true}}}`})
	dev := &store.User{Username: "dev", Email: "dev@example.com", PasswordHash: "x", Role: "developer"}
	if err := st.CreateUser(ctx, dev); err != nil {
		t.Fatal(err)
	}
	_ = st.SetUserSites(ctx, dev.ID, []string{site.ID})
	for _, b := range []*store.BackupSchedule{{Kind: "site", TargetID: site.ID, Frequency: "daily", Hour: 2, Keep: 5, Format: "zip", Enabled: true},
		{Kind: "database", TargetID: db.ID, Frequency: "weekly", Hour: 4, Keep: 3, Enabled: true}} {
		if err := st.SaveBackupSchedule(ctx, b); err != nil {
			t.Fatal(err)
		}
	}
	j := spec.FullBackupJob{Sites: []spec.FullSite{{Domain: "a.com", User: site.SysUser}}, Databases: []spec.FullDB{{Engine: "mysql", Name: "a_db", User: "a_user"}}}
	s.panelRows(ctx, &j, []string{site.ID}, []string{db.ID})
	if err := j.Validate(false); err != nil {
		t.Fatal(err)
	}
	_ = st.DeleteBackupSchedulesFor(ctx, "site", site.ID)
	_ = st.DeleteBackupSchedulesFor(ctx, "database", db.ID)
	_ = st.DeleteDatabase(ctx, db.ID)
	_ = st.DeleteSite(ctx, site.ID) // cascades to its cron job, FTP account and user access
	s.forgetWAFSite(ctx, site.ID)
	if c, _ := st.ListCrons(ctx, nil); len(c) != 0 {
		t.Fatalf("cron not deleted with the site: %d", len(c))
	}

	// A record that does not match its entry is ignored.
	bad := j.Sites[0]
	bad.Domain = "b.com"
	raw, _ := json.Marshal(map[string]any{"sites": append(j.Sites, bad), "databases": j.Databases})
	s.fullRestoreDone(ctx, raw)

	got, err := st.SiteByID(ctx, site.ID)
	if err != nil {
		t.Fatalf("website not re-added: %v", err)
	}
	if got.Domain != "a.com" || got.SysUser != site.SysUser || got.Note != "keep me" || got.AppEnvSealed != "" {
		t.Fatalf("re-added website: %+v", got)
	}
	gdb, err := st.DatabaseByID(ctx, db.ID)
	if err != nil || gdb.Status != "active" || gdb.SiteID == nil || *gdb.SiteID != site.ID {
		t.Fatalf("database not re-added: %+v %v", gdb, err)
	}
	if list, _ := st.ListSites(ctx, nil); len(list) != 1 {
		t.Fatalf("sites: %d", len(list))
	}
	if c, _ := st.ListCrons(ctx, nil); len(c) != 1 || c[0].ID != cron.ID || c[0].Command != cron.Command {
		t.Fatalf("cron jobs: %+v", c)
	}
	if f, _ := st.ListFTP(ctx, nil); len(f) != 1 || f[0].Username != "deploy" || f[0].Status != "active" {
		t.Fatalf("FTP accounts: %+v", f)
	}
	if w, _ := s.loadWAF(ctx); !w.Sites[site.ID].Enabled || !w.Sites[site.ID].SQLi {
		t.Fatalf("WAF settings: %+v", w.Sites)
	}
	if ids, _ := st.UserSiteIDs(ctx, dev.ID); len(ids) != 1 || ids[0] != site.ID {
		t.Fatalf("user access: %v", ids)
	}
	scheds, _ := st.ListBackupSchedules(ctx)
	if len(scheds) != 2 {
		t.Fatalf("backup schedules: %d", len(scheds))
	}
	for _, b := range scheds {
		if (b.Kind == "site" && (b.TargetID != site.ID || b.Format != "zip" || b.Keep != 5)) || (b.Kind == "database" && b.TargetID != db.ID) {
			t.Fatalf("schedule: %+v", b)
		}
	}
	// Running it again changes nothing; edits made since are kept.
	_ = st.SetSettings(ctx, map[string]string{wafSettingKey: `{"sites":{"` + site.ID + `":{"enabled":true,"mode":"log"}}}`})
	s.fullRestoreDone(ctx, raw)
	if list, _ := st.ListSites(ctx, nil); len(list) != 1 {
		t.Fatalf("duplicated: %d", len(list))
	}
	if c, _ := st.ListCrons(ctx, nil); len(c) != 1 {
		t.Fatalf("cron duplicated: %d", len(c))
	}
	if sc, _ := st.ListBackupSchedules(ctx); len(sc) != 2 {
		t.Fatalf("schedules duplicated: %d", len(sc))
	}
	if w, _ := s.loadWAF(ctx); w.Sites[site.ID].Mode != "log" {
		t.Fatalf("existing WAF settings overwritten: %+v", w.Sites[site.ID])
	}
}

func TestFullRestoreOldBackupWithoutRecords(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	sealer, _ := secure.LoadSealer(dir)
	s := &Server{store: st, sealer: sealer, settings: newSettingsCache(st)}
	ctx := context.Background()
	raw, _ := json.Marshal(map[string]any{
		"sites":     []spec.FullSite{{Domain: "old.com", User: "kp5bda567e097e", Flat: true}},
		"databases": []spec.FullDB{{Engine: "mysql", Name: "old_db", User: "old_user"}},
	})
	s.fullRestoreDone(ctx, raw)
	list, _ := st.ListSites(ctx, nil)
	if len(list) != 1 || list[0].SysUser != "kp5bda567e097e" || list[0].Type != "static" || list[0].DocRoot != "." || !list[0].Flat {
		t.Fatalf("sites: %+v", list)
	}
	dbs, _ := st.ListDatabases(ctx, nil)
	if len(dbs) != 1 || dbs[0].Name != "old_db" || dbs[0].Status != "active" {
		t.Fatalf("databases: %+v", dbs)
	}
}

// Backups made by 0.19.1 hold a database's row alone, not in a bundle.
func TestFullRestoreDatabaseRow0191(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	sealer, _ := secure.LoadSealer(dir)
	s := &Server{store: st, sealer: sealer, settings: newSettingsCache(st)}
	ctx := context.Background()
	row, _ := json.Marshal(map[string]any{"id": "01a25e14-0000-7000-8000-000000000001", "engine": "mysql", "name": "old_db", "username": "old_user", "note": "n", "status": "active", "created_at": 1})
	raw, _ := json.Marshal(map[string]any{"databases": []spec.FullDB{{Engine: "mysql", Name: "old_db", User: "old_user", Record: row}}})
	s.fullRestoreDone(ctx, raw)
	d, err := st.DatabaseByID(ctx, "01a25e14-0000-7000-8000-000000000001")
	if err != nil || d.Note != "n" {
		t.Fatalf("database: %+v %v", d, err)
	}
}

// A website backup may come from anyone: what reaches beyond the website's user only comes back
// when this panel wrote it.
func TestSiteRestoreDropsForeignRootSettings(t *testing.T) {
	for _, foreign := range []bool{false, true} {
		p := newTestPanel(t, auth.RoleAdmin)
		s, st := p.s, p.st
		ctx := context.Background()
		site := &store.Site{Domain: "a.com", Type: "static", Enabled: true, UploadMB: 64}
		if err := st.CreateSite(ctx, site); err != nil {
			t.Fatal(err)
		}
		site.DockerAccess = true
		_ = st.UpdateSite(ctx, site)
		_ = st.SetSiteNginx(ctx, site.ID, "server { root /; }")
		_ = st.SetSiteSnippet(ctx, site.ID, "location /x { alias /root/; }")
		j := spec.FullBackupJob{Sites: []spec.FullSite{{Domain: "a.com", User: site.SysUser}}}
		maker := s
		if foreign {
			other, _ := secure.LoadSealer(t.TempDir())
			maker = &Server{store: st, sealer: other}
		}
		maker.panelRows(ctx, &j, []string{site.ID}, nil)
		_ = st.DeleteSite(ctx, site.ID)
		raw, _ := json.Marshal(map[string]any{"sites": j.Sites, "domain": "a.com", "cert": true})
		if err := s.fullRestoreDone(ctx, raw); err != nil {
			t.Fatal(err)
		}
		got, err := st.SiteByID(ctx, site.ID)
		if err != nil {
			t.Fatal(err)
		}
		if kept := got.NginxConf != "" && got.NginxSnippet != "" && got.DockerAccess; kept == foreign {
			t.Errorf("foreign %v: nginx %q, snippet %q, docker %v", foreign, got.NginxConf, got.NginxSnippet, got.DockerAccess)
		}
	}
}
