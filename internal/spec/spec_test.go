package spec

import (
	"fmt"
	"strings"
	"testing"
)

func TestDomain(t *testing.T) {
	ok := []string{"example.com", "www.example.co.id", "a-b.example.org", "xn--bcher-kva.example"}
	bad := []string{"localhost", "-a.com", "a..com", "exa mple.com", "example.com;", "ex$ample.com", "a.c", "example.123", "*.example.com", "example.com/x"}
	for _, d := range ok {
		if !ValidDomain(d) {
			t.Errorf("%s should be valid", d)
		}
	}
	for _, d := range bad {
		if ValidDomain(d) {
			t.Errorf("%s should be invalid", d)
		}
	}
}

func TestSiteValidate(t *testing.T) {
	s := Site{ID: tid(1), User: "kp1", Domain: "Example.COM.", Aliases: []string{"www.example.com", "example.com", ""}, Type: "php", PHPVersion: "8.4", UploadMB: 64}
	s.Normalize()
	if err := s.Validate(); err != nil || s.Domain != "example.com" || len(s.Aliases) != 1 {
		t.Fatalf("normalize/validate: %v %+v", err, s)
	}
	for _, p := range []string{"http://10.0.0.1:80", "http://127.0.0.1:80;", "https://127.0.0.1:3000", "http://127.0.0.1:3000/a b", "http://127.0.0.1:99999"} {
		x := Site{ID: tid(1), User: "kp1", Domain: "a.com", Type: "proxy", ProxyURL: p, UploadMB: 1}
		x.Normalize()
		if x.Validate() == nil {
			t.Errorf("proxy %q accepted", p)
		}
	}
	x := Site{ID: tid(1), User: "kp1", Domain: "a.com", Type: "proxy", ProxyURL: "http://127.0.0.1:3000", UploadMB: 1}
	x.Normalize()
	if err := x.Validate(); err != nil {
		t.Fatal(err)
	}
	x.Email = "a@b.com>\nx"
	if x.Validate() == nil {
		t.Fatal("bad email accepted")
	}
}

func TestDatabase(t *testing.T) {
	d := Database{Engine: "mysql", Name: "shop", User: "shop_user", Password: "Abcdefgh1234!"}
	if err := d.Validate(true); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"short", "has'quote12345", `back\slash12345`, "space in pass12", "semi;colon12345"} {
		d.Password = p
		if d.Validate(true) == nil {
			t.Errorf("password %q accepted", p)
		}
	}
	d.Password = "Abcdefgh1234!"
	for _, n := range []string{"mysql", "a", "1abc", "a-b", "ab`c", "Upper"} {
		d.Name = n
		if d.Validate(true) == nil {
			t.Errorf("name %q accepted", n)
		}
	}
}

func TestCron(t *testing.T) {
	good := []string{"* * * * *", "*/5 * * * *", "0 3 * * 1-5", "@daily", "15,45 */2 1 * *"}
	bad := []string{"* * * *", "* * * * * *", "@every 5m", "* * * * mon", "* * * * *; rm"}
	for _, s := range good {
		if !ValidSchedule(s) {
			t.Errorf("%q should be valid", s)
		}
	}
	for _, s := range bad {
		if ValidSchedule(s) {
			t.Errorf("%q should be invalid", s)
		}
	}
	c := Cron{ID: tid(2), Schedule: "@hourly", Command: "php artisan schedule:run\n* * * * * root id", SiteID: ""}
	if c.Validate() == nil {
		t.Fatal("multi-line command accepted")
	}
	c = Cron{ID: tid(2), Schedule: "@hourly", Command: "php artisan schedule:run", SiteID: tid(3), SiteDomain: "a.com", SiteUser: "kp3"}
	if c.Validate() != nil || c.RunAs() != "kp3" || c.LogPath() != "/www/wwwroot/a.com/logs/cron-"+tid(2)+".log" {
		t.Fatalf("site cron: %+v", c)
	}
	c.SiteFlat = true
	if c.LogPath() != "/www/sitedata/a.com/logs/cron-"+tid(2)+".log" {
		t.Fatalf("flat site cron log: %s", c.LogPath())
	}
	if ValidDocRoot(".") != nil || ValidDocRoot("..") == nil || ValidDocRoot(".kp") == nil {
		t.Fatal("document root rules")
	}
}

// tid makes a fixed test id.
func tid(n int) string { return fmt.Sprintf("00000000-0000-7000-8000-%012d", n) }

// Websites made since the UUID ids run as kp<12 hex>; older ones as kp<number>.
func TestFSScopeSiteUsers(t *testing.T) {
	for _, owner := range []string{"kp12", "kp3f2a9c1d7e40"} {
		if err := (FSScope{Root: WebRoot + "/example.com", Owner: owner}).Validate(); err != nil {
			t.Errorf("%s: %v", owner, err)
		}
	}
	bad := []FSScope{
		{Root: WebRoot + "/example.com", Owner: "root"},
		{Root: WebRoot + "/example.com", Owner: "kp3f2a9c1d7e40aa"},
		{Root: WebRoot + "/example.com", Owner: "KP12"},
		{Root: "/etc", Owner: "kp12"},
		{Root: WebRoot + "/../etc", Owner: "kp12"},
		{Root: "/", Owner: "kp12"},
	}
	for _, s := range bad {
		if s.Validate() == nil {
			t.Errorf("%+v accepted", s)
		}
	}
}

func TestCleanJobValidate(t *testing.T) {
	ok := CleanJob{Items: []string{"tmp", "docker"}, KeepBackups: 3, LogMB: 100}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	scan := CleanJob{Scan: true, KeepBackups: 3, LogMB: 100}
	if err := scan.Validate(); err != nil || len(scan.Items) != len(CleanItems) {
		t.Fatalf("scan: %v %v", err, scan.Items)
	}
	for _, bad := range []CleanJob{
		{Items: nil, KeepBackups: 3, LogMB: 100},
		{Items: []string{"/etc"}, KeepBackups: 3, LogMB: 100},
		{Items: []string{"tmp", "tmp"}, KeepBackups: 3, LogMB: 100},
		{Items: []string{"tmp"}, KeepBackups: 0, LogMB: 100},
		{Items: []string{"tmp"}, KeepBackups: 3, LogMB: 0},
	} {
		if bad.Validate() == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}

func TestValidDocRoot(t *testing.T) {
	for p, ok := range map[string]bool{"public": true, "public_html": true, "app/web": true, "a.b/c-d_e": true,
		"": false, "..": false, "public/../logs": false, ".git": false, "logs": false, "tmp/x": false, "a b": false, "a//b": false} {
		if (ValidDocRoot(p) == nil) != ok {
			t.Errorf("%q: want ok=%v", p, ok)
		}
	}
}

func TestErrorPagesValidate(t *testing.T) {
	s := Site{ErrorPages: "custom", ErrorHTML: map[string]string{"404": "<p>x</p>", "418": "teapot"}}
	if validErrorPages(s.ErrorPages, s.ErrorHTML) == nil {
		t.Fatal("accepted an unknown status")
	}
	if validErrorPages("weird", nil) == nil {
		t.Fatal("accepted an unknown mode")
	}
	big := map[string]string{"404": strings.Repeat("x", MaxErrorPage+1)}
	if validErrorPages("custom", big) == nil {
		t.Fatal("accepted an oversized page")
	}
	if p := DefaultErrorPage(404); !strings.Contains(p, "404") || strings.Contains(strings.ToLower(p), "nginx") || strings.Contains(p, "KitePanel") {
		t.Fatal("default page is not neutral")
	}
	for _, c := range ErrorCodes {
		if p := DefaultErrorPage(c); strings.Contains(p, "<a ") || strings.Contains(p, "<button") || strings.Contains(p, "btn") {
			t.Errorf("%d: the default page has a button", c)
		}
	}
}

func TestSiteRuntimes(t *testing.T) {
	def := Runtimes{"php": "8.3", "nodejs": "22"}
	php := (&Site{Type: "php", PHPVersion: "8.1"}).Runtimes(def)
	if php["php"] != "8.1" || php["nodejs"] != "22" || def["php"] != "8.3" {
		t.Fatalf("php site: %v (defaults %v)", php, def)
	}
	node := (&Site{Type: "node", RuntimeVersion: "24"}).Runtimes(def)
	if node["nodejs"] != "24" || node["php"] != "8.3" {
		t.Fatalf("node site: %v", node)
	}
	if st := (&Site{Type: "static"}).Runtimes(nil); len(st) != 0 {
		t.Fatalf("static site: %v", st)
	}
	for _, bad := range []Runtimes{{"php": "7.4"}, {"ruby": "3.3"}, {"nodejs": "22; rm -rf /"}} {
		if bad.Validate() == nil {
			t.Errorf("accepted %v", bad)
		}
	}
}

func TestBackupFilesAndFormats(t *testing.T) {
	for f, ok := range map[string]bool{
		"a.com_20261210-101010.tar.gz": true, "a.com_20261210-101010-up.zip": true, "mysql-shop_20261210-101010-up.sql": true,
		"server_20261210-101010-up.tar": true, "a.com_20261210-101010.exe": false, "a.com_20261210-101010-up.tar.gz.sh": false, "../x_20261210-101010.zip": false,
	} {
		if ValidBackupFile(f) != ok {
			t.Errorf("%s: want %v", f, ok)
		}
	}
	if !UploadedBackup("a.com_20261210-101010-up.zip") || UploadedBackup("my-up.com_20261210-101010.zip") {
		t.Error("UploadedBackup")
	}
	site := BackupJob{Kind: "site", SiteUser: "kp1", Domain: "a.com"}
	cases := []struct {
		name string
		edit func(*BackupJob)
		ok   bool
	}{
		{"zip", func(b *BackupJob) { b.Format = "zip" }, true},
		{"rar", func(b *BackupJob) { b.Format = "rar" }, false},
		{"zip restore", func(b *BackupJob) { b.File = "a.com_20261210-101010-up.zip" }, true},
		{"sql into site", func(b *BackupJob) { b.File = "a.com_20261210-101010-up.sql" }, false},
		{"docroot", func(b *BackupJob) { b.File = "a.com_20261210-101010.zip"; b.Into, b.DocRoot = "docroot", "public" }, true},
		{"docroot escape", func(b *BackupJob) { b.File = "a.com_20261210-101010.zip"; b.Into, b.DocRoot = "docroot", "../x" }, false},
		{"into other", func(b *BackupJob) { b.File = "a.com_20261210-101010.zip"; b.Into = "root" }, false},
	}
	for _, c := range cases {
		b := site
		c.edit(&b)
		restore := b.File != ""
		if err := b.Validate(restore); (err == nil) != c.ok {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	db := BackupJob{Kind: "database", Engine: "postgresql", DBName: "shop", DBUser: "shop", File: "postgresql-shop_20261210-101010-up.sql"}
	if db.Validate(true) == nil {
		t.Error("database restore without its login accepted")
	}
	db.DBPassword, db.DBPort = "Abcdefgh1234!x", 5432
	if err := db.Validate(true); err != nil {
		t.Errorf("postgres sql: %v", err)
	}
	if db.Validate(false) == nil {
		t.Error("backup with a password accepted")
	}
	db.Format = "zip"
	if db.Validate(true) == nil {
		t.Error("format on a database accepted")
	}
}

func TestEveryDNSProviderHasAPlugin(t *testing.T) {
	for id := range DNSProviders {
		if p, ok := DNSPlugins[id]; !ok || p.TokenKey == "" || p.Propagation < 10 {
			t.Errorf("%s: no certbot plugin settings", id)
		}
	}
}
