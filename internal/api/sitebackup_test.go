package api

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/kitepanel/kitepanel/internal/auth"
	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
	"github.com/kitepanel/kitepanel/internal/store"
)

var testApps = []store.InstalledApp{{ID: "nginx", Version: "1.24"}, {ID: "mariadb", Version: "11", Port: 3307}, {ID: "php", Version: "8.3"}, {ID: "php", Version: "8.4"}}

func addSite(t *testing.T, p *testPanel, x *store.Site) *store.Site {
	t.Helper()
	x.Enabled, x.UploadMB, x.Flat = true, 64, true
	if x.DocRoot == "" {
		x.DocRoot = "."
	}
	if err := p.st.CreateSite(context.Background(), x); err != nil {
		t.Fatal(err)
	}
	_ = p.st.SettleSite(context.Background(), x.ID, "active")
	x, _ = p.st.SiteByID(context.Background(), x.ID)
	return x
}

func addDB(t *testing.T, p *testPanel, name, user, pw string, site *string) *store.Database {
	t.Helper()
	ctx := context.Background()
	d := &store.Database{Engine: "mysql", Name: name, Username: user, SiteID: site}
	if err := p.st.CreateDatabase(ctx, d); err != nil {
		t.Fatal(err)
	}
	_ = p.st.SetDatabasePasswordPending(ctx, d.ID, p.s.sealer.Seal(pw))
	_ = p.st.SettleDatabasePassword(ctx, d.ID, true)
	_ = p.st.SetDatabaseStatus(ctx, d.ID, "active")
	return d
}

// finish ends the job a request started, as the agent would.
func finish(t *testing.T, p *testPanel, out map[string]any, res protocol.JobResult) {
	t.Helper()
	id, _ := out["id"].(string)
	j, err := p.st.JobByID(context.Background(), id)
	if err != nil {
		t.Fatalf("job %q: %v", id, err)
	}
	p.s.onJobDone(context.Background(), j, res)
}

func payload[T any](t *testing.T, j protocol.Job) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(j.Payload, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func dbNamed(t *testing.T, p *testPanel, name string) *store.Database {
	t.Helper()
	all, err := p.st.ListDatabases(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range all {
		if d.Name == name {
			return d
		}
	}
	return nil
}

// An upload names no kind: a panel backup stays in the panel, anything else goes to the agent.
func TestUploadNeedsOnlyTheFile(t *testing.T) {
	p := newTestPanel(t, auth.RoleAdmin)
	p.s.cfg.DataDir = t.TempDir()
	var asked []map[string]any
	answeringAgent(t, p, func(r protocol.Request) protocol.Response {
		var q map[string]any
		_ = json.Unmarshal(r.Params, &q)
		asked = append(asked, q)
		return protocol.Response{Data: json.RawMessage(`{"ok":true,"file":"mysql-shop_20260101-000000-up.sql","kind":"database"}`)}
	})
	p.login("")
	var arch bytes.Buffer
	gz := gzip.NewWriter(&arch)
	tw := tar.NewWriter(gz)
	for _, n := range []string{"kitepanel.db", "secret.key"} {
		_ = tw.WriteHeader(&tar.Header{Name: n, Mode: 0o600, Size: 3, Typeflag: tar.TypeReg})
		_, _ = tw.Write([]byte("abc"))
	}
	tw.Close()
	gz.Close()
	b, cut, id := arch.Bytes(), arch.Len()-10, strings.Repeat("ab", 16)
	up := func(id string, off, size int, done string, data []byte) (int, string) {
		w := p.doRaw("POST", fmt.Sprintf("/api/backups/upload?name=x&id=%s&offset=%d&size=%d&done=%s", id, off, size, done), "application/octet-stream", data)
		return w.Code, w.Body.String()
	}
	if c, body := up(id, 0, len(b), "0", b[:cut]); c != 200 {
		t.Fatal(c, body)
	}
	if c, body := up(id, cut, len(b), "1", b[cut:]); c != 200 || !strings.Contains(body, `"kind":"panel"`) {
		t.Fatal(c, body)
	}
	if len(asked) != 0 || len(p.s.listPanelBackups()) != 1 {
		t.Fatalf("panel backup: agent asked %v, kept %v", asked, p.s.listPanelBackups())
	}
	if c, body := up(strings.Repeat("cd", 16), 0, 5, "1", []byte("-- hi")); c != 200 || !strings.Contains(body, `"kind":"database"`) {
		t.Fatal(c, body)
	}
	if len(asked) != 1 || asked[0]["name"] != "x" || asked[0]["kind"] != "" {
		t.Fatalf("agent asked %v", asked)
	}
}

// A database deleted in the panel comes back with its old login and website.
func TestRestoreDeletedDatabaseKeepsLogin(t *testing.T) {
	ctx := context.Background()
	p := newTestPanel(t, auth.RoleAdmin)
	jobs := fakeAgent(t, p, testApps...)
	p.login("")
	x := addSite(t, p, &store.Site{Domain: "shop.test", Type: "php", PHPVersion: "8.3"})
	d := addDB(t, p, "shop", "shop_user", "Old-Pass-123456", &x.ID)
	if w, _ := p.do("DELETE", "/api/databases/"+d.ID, nil); w.Code >= 300 {
		t.Fatalf("delete: %d %s", w.Code, w.Body)
	}
	nextJob(t, jobs, spec.ActionDBDelete)
	_ = p.st.DeleteDatabase(ctx, d.ID)

	_, info := p.do("GET", "/api/backups/login?name=mysql-shop", nil)
	if info["source"] != "panel" || info["username"] != "shop_user" || info["domain"] != "shop.test" || strings.Contains(fmt.Sprint(info), "Old-Pass") {
		t.Fatalf("login: %v", info)
	}
	body := map[string]any{"kind": "database", "name": "mysql-shop", "file": "mysql-shop_20260101-000000-up.sql.gz"}
	w, out := p.do("POST", "/api/backups/restore", body)
	if w.Code != 202 {
		t.Fatalf("restore: %d %s", w.Code, w.Body)
	}
	b := payload[spec.BackupJob](t, nextJob(t, jobs, spec.ActionRestore))
	if !b.Create || b.DBName != "shop" || b.DBUser != "shop_user" || b.DBPassword != "Old-Pass-123456" || b.DBPort != 3307 {
		t.Fatalf("job %+v", b)
	}
	if strings.Contains(w.Body.String(), "Old-Pass") {
		t.Fatal("the answer holds the password")
	}
	if w, _ := p.do("POST", "/api/backups/restore", body); w.Code != 409 {
		t.Fatalf("second click: %d", w.Code)
	}
	finish(t, p, out, protocol.JobResult{OK: true})
	got := dbNamed(t, p, "shop")
	if got == nil || got.Status != "active" || !got.HasPassword || got.SiteID == nil || *got.SiteID != x.ID {
		t.Fatalf("record %+v", got)
	}
}

// One deleted before the panel kept logins gets the login its website is set up with.
func TestRestoreDatabaseUsesWebsiteLogin(t *testing.T) {
	p := newTestPanel(t, auth.RoleAdmin)
	found := `[{"domain":"shop.test","user":"wpuser","password":"From-Config-1234"}]`
	jobs := answeringAgent(t, p, func(r protocol.Request) protocol.Response { return protocol.Response{Data: json.RawMessage(found)} }, testApps...)
	p.login("")
	x := addSite(t, p, &store.Site{Domain: "shop.test", Type: "php", PHPVersion: "8.3"})
	body := map[string]any{"kind": "database", "name": "mysql-shop", "file": "mysql-shop_20260101-000000-up.sql"}
	w, out := p.do("POST", "/api/backups/restore", body)
	if w.Code != 202 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	b := payload[spec.BackupJob](t, nextJob(t, jobs, spec.ActionRestore))
	if b.DBUser != "wpuser" || b.DBPassword != "From-Config-1234" {
		t.Fatalf("job %+v", b)
	}
	if d := dbNamed(t, p, "shop"); d == nil || d.SiteID == nil || *d.SiteID != x.ID {
		t.Fatalf("not linked: %+v", d)
	}
	// Nothing was created: the record goes and the name is free again.
	finish(t, p, out, protocol.JobResult{Error: "failed"})
	if d := dbNamed(t, p, "shop"); d != nil {
		t.Fatalf("left behind: %+v", d)
	}
	// Websites that disagree: a new login, never a guess.
	found = `[{"domain":"a.test","user":"one","password":"From-Config-1234"},{"domain":"b.test","user":"two","password":"From-Config-1234"}]`
	body["file"] = "mysql-shop_20260102-000000-up.sql"
	if w, _ := p.do("POST", "/api/backups/restore", body); w.Code != 202 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if b := payload[spec.BackupJob](t, nextJob(t, jobs, spec.ActionRestore)); b.DBUser != "shop" || len(b.DBPassword) < 16 {
		t.Fatalf("job %+v", b)
	}
}

func TestSiteBackupInclude(t *testing.T) {
	ctx := context.Background()
	p := newTestPanel(t, auth.RoleAdmin)
	jobs := fakeAgent(t, p, testApps...)
	p.login("")
	x := addSite(t, p, &store.Site{Domain: "shop.test", Type: "php", PHPVersion: "8.3"})
	other := addSite(t, p, &store.Site{Domain: "other.test", Type: "static"})
	addDB(t, p, "shop", "shop", "Old-Pass-123456", &x.ID)
	loose := addDB(t, p, "loose", "loose", "Old-Pass-123456", nil)
	foreign := addDB(t, p, "foreign", "foreign", "Old-Pass-123456", &other.ID)
	run := func(inc any) (int, map[string]any) {
		w, out := p.do("POST", "/api/backups", map[string]any{"kind": "site", "target_id": x.ID, "include": inc})
		return w.Code, out
	}
	c, out := run(map[string]any{"databases": true, "more": []string{loose.ID}, "ssl": true})
	if c != 202 {
		t.Fatal(c, out)
	}
	j := payload[spec.FullBackupJob](t, nextJob(t, jobs, spec.ActionSiteBackup))
	if len(j.Databases) != 2 || j.Cert || j.Domain != "shop.test" {
		t.Fatalf("job %+v", j)
	}
	var rec siteBundle
	if json.Unmarshal(j.Sites[0].Record, &rec) != nil || rec.Site["domain"] != "shop.test" {
		t.Fatalf("no row to make the website again from: %s", j.Sites[0].Record)
	}
	finish(t, p, out, protocol.JobResult{OK: true})
	_ = p.st.FinishJob(ctx, out["id"].(string), true, "")
	if c, out := run(map[string]any{"more": []string{foreign.ID}}); c != 422 {
		t.Fatal("another website's database:", c, out)
	}
	if c, out := run(nil); c != 202 {
		t.Fatal(c, out)
	}
	nextJob(t, jobs, spec.ActionBackup) // files alone, as before
}

// A deleted website comes back from its backup with the settings it had, then asks for its
// certificate again.
func TestSiteRestoreBringsWebsiteBack(t *testing.T) {
	ctx := context.Background()
	p := newTestPanel(t, auth.RoleAdmin)
	jobs := fakeAgent(t, p, testApps...)
	p.login("")
	x := addSite(t, p, &store.Site{Domain: "shop.test", Type: "php", PHPVersion: "8.3"})
	exp := int64(2000000000)
	_ = p.st.SetSiteSSL(ctx, x.ID, true, &exp)
	d := addDB(t, p, "shop", "shop", "Old-Pass-123456", &x.ID)
	if w, out := p.do("POST", "/api/backups", map[string]any{"kind": "site", "target_id": x.ID, "include": map[string]any{"databases": true, "settings": true}}); w.Code != 202 {
		t.Fatal(w.Code, out)
	}
	made := payload[spec.FullBackupJob](t, nextJob(t, jobs, spec.ActionSiteBackup))
	_ = p.st.DeleteDatabase(ctx, d.ID)
	if err := p.st.DeleteSite(ctx, x.ID); err != nil {
		t.Fatal(err)
	}
	w, out := p.do("POST", "/api/backups/restore", map[string]any{"kind": "site", "name": "shop.test", "file": "shop.test_20260101-000000.tar"})
	if w.Code != 202 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	j := payload[spec.FullBackupJob](t, nextJob(t, jobs, spec.ActionSiteRestore))
	if len(j.Sites) != 0 || len(j.Parts) != 2 {
		t.Fatalf("job %+v", j)
	}
	data, _ := json.Marshal(map[string]any{"domain": "shop.test", "sites": made.Sites, "databases": made.Databases, "cert": false})
	finish(t, p, out, protocol.JobResult{OK: true, Data: data})
	back, err := p.st.SiteByDomain(ctx, "shop.test")
	if err != nil || back.ID != x.ID || back.PHPVersion != "8.3" || back.SSL {
		t.Fatalf("website %+v %v", back, err)
	}
	if d := dbNamed(t, p, "shop"); d == nil || d.Status != "active" || !d.HasPassword || d.SiteID == nil || *d.SiteID != x.ID {
		t.Fatalf("database %+v", d)
	}
	nextJob(t, jobs, spec.ActionSiteApply)
	list, _ := p.st.ListJobs(ctx, nil, "", spec.ActionSiteApply, false, 10)
	finish(t, p, map[string]any{"id": list[0].ID}, protocol.JobResult{OK: true})
	if s := payload[spec.Site](t, nextJob(t, jobs, spec.ActionSiteSSL)); s.Domain != "shop.test" || !s.SSL {
		t.Fatalf("certificate %+v", s)
	}
}

// Website files whose website is gone: it is made first, then restored into, then serves the
// folder its pages are in.
func TestRestoreFilesOfMissingSite(t *testing.T) {
	ctx := context.Background()
	p := newTestPanel(t, auth.RoleAdmin)
	jobs := fakeAgent(t, p, testApps...)
	p.login("")
	if w, _ := p.do("POST", "/api/backups/restore", map[string]any{"kind": "site", "name": "website", "file": "website_20260101-000000-up.zip"}); w.Code != 422 {
		t.Fatalf("no domain: %d", w.Code)
	}
	w, out := p.do("POST", "/api/backups/restore", map[string]any{"kind": "site", "name": "blog.test", "file": "blog.test_20260101-000000-up.zip"})
	if w.Code != 202 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	nextJob(t, jobs, spec.ActionSiteApply)
	x, err := p.st.SiteByDomain(ctx, "blog.test")
	if err != nil || x.Type != "php" || x.PHPVersion != "8.4" {
		t.Fatalf("%+v %v", x, err)
	}
	finish(t, p, out, protocol.JobResult{OK: true})
	if b := payload[spec.BackupJob](t, nextJob(t, jobs, spec.ActionRestore)); b.Domain != "blog.test" || b.SiteUser != x.SysUser || b.File != "blog.test_20260101-000000-up.zip" {
		t.Fatalf("job %+v", b)
	}
	list, _ := p.st.ListJobs(ctx, nil, "", spec.ActionRestore, false, 10)
	finish(t, p, map[string]any{"id": list[0].ID}, protocol.JobResult{OK: true, Data: json.RawMessage(`{"doc_root":"public"}`)})
	if s := payload[spec.Site](t, nextJob(t, jobs, spec.ActionSiteApply)); s.DocRoot != "public" {
		t.Fatalf("serves %q", s.DocRoot)
	}
}

func TestScheduleKeepsInclude(t *testing.T) {
	ctx := context.Background()
	p := newTestPanel(t, auth.RoleAdmin)
	jobs := fakeAgent(t, p, testApps...)
	p.login("")
	x := addSite(t, p, &store.Site{Domain: "shop.test", Type: "php", PHPVersion: "8.3"})
	sch := map[string]any{"kind": "site", "target_id": x.ID, "frequency": "daily", "hour": 3, "keep": 7, "enabled": true, "include": map[string]any{"databases": true, "settings": true}}
	if w, _ := p.do("PUT", "/api/backups/schedules", sch); w.Code >= 300 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	list, err := p.st.ListBackupSchedules(ctx)
	if err != nil || len(list) != 1 || list[0].Include == nil || !list[0].Include.Databases || !list[0].Include.Settings || list[0].Include.SSL {
		t.Fatalf("%+v %v", list, err)
	}
	if _, err := p.s.startBackup(ctx, nil, "site", x.ID, 7, "", list[0].Include); err != nil {
		t.Fatal(err)
	}
	if j := payload[spec.FullBackupJob](t, nextJob(t, jobs, spec.ActionSiteBackup)); j.Keep != 7 {
		t.Fatalf("job %+v", j)
	}
	sch["kind"], sch["target_id"] = "panel", ""
	if w, _ := p.do("PUT", "/api/backups/schedules", sch); w.Code != 422 {
		t.Fatalf("include on a panel backup: %d", w.Code)
	}
}

// Another website cannot claim a deleted database by naming it in its configuration.
func TestRestoreDatabaseAsksOnlyItsWebsite(t *testing.T) {
	ctx := context.Background()
	p := newTestPanel(t, auth.RoleAdmin)
	var asked string
	answeringAgent(t, p, func(r protocol.Request) protocol.Response {
		asked = string(r.Params)
		return protocol.Response{Data: json.RawMessage(`[]`)}
	}, testApps...)
	p.login("")
	x := addSite(t, p, &store.Site{Domain: "shop.test", Type: "php", PHPVersion: "8.3"})
	addSite(t, p, &store.Site{Domain: "evil.test", Type: "php", PHPVersion: "8.3"})
	d := &store.Database{Engine: "mysql", Name: "shop", Username: "shop", SiteID: &x.ID} // no password kept
	if err := p.st.CreateDatabase(ctx, d); err != nil {
		t.Fatal(err)
	}
	_ = p.st.KeepDatabaseLogin(ctx, d.ID)
	_ = p.st.DeleteDatabase(ctx, d.ID)
	if w, info := p.do("GET", "/api/backups/login?name=mysql-shop", nil); w.Code != 200 || info["source"] != "" {
		t.Fatal(w.Code, info)
	}
	if !strings.Contains(asked, "shop.test") || strings.Contains(asked, "evil.test") {
		t.Fatalf("asked %s", asked)
	}
}
