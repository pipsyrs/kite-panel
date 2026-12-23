package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

func TestNewIDSortsAndValidates(t *testing.T) {
	a, b := NewID(), NewID()
	if !ValidID(a) || !ValidID(b) || a == b {
		t.Fatalf("ids %q %q", a, b)
	}
	if u := SysUserFor(a); !strings.HasPrefix(u, "kp") || len(u) != 14 {
		t.Fatalf("sys user %q", u)
	}
	for _, bad := range []string{"", "1", "../x", strings.ToUpper(a), a + "0"} {
		if ValidID(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
}

// TestUpgradeToUUID builds a v0.5 database with numeric ids, then runs 006_uuid.sql.
func TestUpgradeToUUID(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "kitepanel.db")+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	old := &Store{DB: db}
	if _, err := db.Exec(`CREATE TABLE schema_migrations (name TEXT PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	files, _ := fs.Glob(migrations, "migrations/*.sql")
	sort.Strings(files)
	for _, f := range files {
		if strings.HasPrefix(filepath.Base(f), "006") {
			break
		}
		if err := old.runMigrations(ctx, migrations, []string{f}); err != nil {
			t.Fatal(err)
		}
	}
	seed := []string{
		`INSERT INTO users(id, username, password_hash, role, created_at) VALUES(1,'admin','x','owner',1700000000),(2,'dev','x','developer',1700000001)`,
		`INSERT INTO servers(id, name, secret_hash, created_at) VALUES(1,'local','h',1700000000)`,
		`INSERT INTO sites(id, domain, type, created_at) VALUES(7,'a.com','php',1700000000),(9,'b.com','static',1700000005)`,
		`INSERT INTO user_sites(user_id, site_id) VALUES(2,9)`,
		`INSERT INTO databases(id, engine, name, username, site_id, created_at) VALUES(3,'mysql','shop','shop',7,1700000000)`,
		`INSERT INTO crons(id, site_id, name, schedule, command, created_at) VALUES(4,7,'c','@daily','true',1700000000)`,
		`INSERT INTO ftp_accounts(id, site_id, username, created_at) VALUES(5,9,'bob',1700000000)`,
		`INSERT INTO jobs(id, server_id, user_id, site_id, action, params, status, created_at) VALUES(11,1,1,7,'site.apply','{"title":"x","id":7}','done',1700000000),(12,1,1,NULL,'app.install','{}','running',1700000001)`,
		`INSERT INTO api_keys(id, user_id, name, prefix, token_hash, site_ids, created_at) VALUES(1,2,'k','kp_','t','[9]',1700000000)`,
		`INSERT INTO backup_schedules(id, kind, target_id, frequency, hour, keep, created_at) VALUES(1,'site',7,'daily',3,7,1700000000),(2,'panel',0,'daily',4,7,1700000000)`,
		`INSERT INTO settings(key, value) VALUES('waf','{"sites":{"7":{"enabled":true}}}')`,
	}
	for _, q := range seed {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	db.Close()

	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	sites, err := s.ListSites(ctx, nil)
	if err != nil || len(sites) != 2 {
		t.Fatalf("sites %v %v", sites, err)
	}
	byDomain := map[string]*Site{}
	for _, x := range sites {
		if !ValidID(x.ID) {
			t.Errorf("site id %q", x.ID)
		}
		byDomain[x.Domain] = x
	}
	a := byDomain["a.com"]
	if a.SysUser != "kp7" || byDomain["b.com"].SysUser != "kp9" {
		t.Fatalf("linux users not kept: %q %q", a.SysUser, byDomain["b.com"].SysUser)
	}
	dev, err := s.UserByName(ctx, "dev")
	if err != nil {
		t.Fatal(err)
	}
	ids, _ := s.UserSiteIDs(ctx, dev.ID)
	if len(ids) != 1 || ids[0] != byDomain["b.com"].ID {
		t.Fatalf("user sites %v", ids)
	}
	dbs, _ := s.ListDatabases(ctx, nil)
	if len(dbs) != 1 || dbs[0].SiteID == nil || *dbs[0].SiteID != a.ID {
		t.Fatalf("databases %+v", dbs)
	}
	crons, _ := s.ListCrons(ctx, nil)
	if len(crons) != 1 || crons[0].SiteUser != "kp7" {
		t.Fatalf("crons %+v", crons)
	}
	ftp, _ := s.ListFTP(ctx, nil)
	if len(ftp) != 1 || ftp[0].SiteUser != "kp9" {
		t.Fatalf("ftp %+v", ftp)
	}
	keys, _ := s.ListAPIKeys(ctx, dev.ID)
	if len(keys) != 1 || len(keys[0].SiteIDs) != 1 || keys[0].SiteIDs[0] != byDomain["b.com"].ID {
		t.Fatalf("api keys %+v", keys)
	}
	scheds, _ := s.ListBackupSchedules(ctx)
	got := map[string]string{}
	for _, b := range scheds {
		got[b.Kind] = b.TargetID
	}
	if got["site"] != a.ID || got["panel"] != "" {
		t.Fatalf("schedules %v", got)
	}
	var running int
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM jobs WHERE status IN ('queued','running')`).Scan(&running)
	if running != 0 {
		t.Fatal("unfinished jobs survived the upgrade")
	}
	var waf string
	_ = s.DB.QueryRow(`SELECT value FROM settings WHERE key='waf'`).Scan(&waf)
	var w struct {
		Sites map[string]json.RawMessage `json:"sites"`
	}
	if json.Unmarshal([]byte(waf), &w) != nil || w.Sites[a.ID] == nil {
		t.Fatalf("waf settings not remapped: %s", waf)
	}

	// New rows get UUIDs and a fresh Linux user.
	x := &Site{Domain: "c.com", Type: "static", Aliases: []string{}}
	if err := s.CreateSite(ctx, x); err != nil {
		t.Fatal(err)
	}
	if !ValidID(x.ID) || x.SysUser != SysUserFor(x.ID) {
		t.Fatalf("new site %+v", x)
	}
	if got, _ := s.SiteByID(ctx, x.ID); got == nil || got.SysUser != x.SysUser {
		t.Fatal("new site not readable")
	}
}
