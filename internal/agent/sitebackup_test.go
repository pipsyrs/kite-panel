package agent

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kitepanel/kitepanel/internal/spec"
)

func siteJob() spec.FullBackupJob {
	return spec.FullBackupJob{Domain: "a.com", Sites: []spec.FullSite{{Domain: "a.com", User: "kp1", Record: json.RawMessage(`{"site":{}}`)}},
		Databases: []spec.FullDB{{Engine: "mysql", Name: "shop", User: "shop"}}, Settings: true}
}

func TestSiteBackupRoundTripDryRun(t *testing.T) {
	base := backupSandbox(t)
	ctx := context.Background()
	var log []string
	e := NewExecutor(OSInfo{ID: "ubuntu"}, true, func(l string) { log = append(log, l) })
	raw, err := e.FullBackup(ctx, siteJob())
	if err != nil {
		t.Fatal(err)
	}
	var made struct {
		File string `json:"file"`
	}
	json.Unmarshal(raw, &made)
	if !strings.HasPrefix(made.File, "a.com_") || !strings.HasSuffix(made.File, ".tar") || !fileExists(filepath.Join(base, "site", "a.com", made.File)) {
		t.Fatalf("file %q", made.File)
	}
	list := backupList(true)
	if len(list) != 1 || list[0].Kind != "site" || list[0].Contents == nil || !slices.Equal(list[0].Contents.Databases, []string{"shop"}) || !list[0].Contents.Settings || list[0].Contents.SSL {
		t.Fatalf("listed %+v", list)
	}
	for _, l := range log {
		if strings.Contains(l, "Server configs") {
			t.Error("a website backup holds the server's configs")
		}
	}

	// The website was made again since: its files go to the new user.
	restore := spec.FullBackupJob{Domain: "a.com", File: made.File, Parts: []string{"sites", "databases"},
		Sites: []spec.FullSite{{Domain: "a.com", User: "kp2"}}, Databases: []spec.FullDB{{Engine: "mysql", Name: "shop", User: "other"}}}
	raw, err = e.FullRestore(ctx, restore)
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Domain    string          `json:"domain"`
		Sites     []spec.FullSite `json:"sites"`
		Databases []spec.FullDB   `json:"databases"`
		Warnings  []string        `json:"warnings"`
		Logins    []string        `json:"logins"`
	}
	json.Unmarshal(raw, &out)
	if out.Domain != "a.com" || len(out.Sites) != 1 || out.Sites[0].User != "kp2" || len(out.Databases) != 1 || out.Databases[0].User != "shop" || !slices.Equal(out.Logins, []string{"mysql-shop"}) || len(out.Warnings) != 0 {
		t.Fatalf("restored %+v", out)
	}

	restore.Parts = []string{"databases"}
	raw, err = e.FullRestore(ctx, restore)
	out.Sites, out.Logins = nil, nil
	if json.Unmarshal(raw, &out); err != nil || len(out.Sites) != 0 || len(out.Logins) != 0 || out.Databases[0].User != "other" {
		t.Fatalf("only the databases were asked for: %+v %v", out, err)
	}
	for _, p := range []string{"configs", "panel", "mail"} {
		restore.Parts = []string{p}
		if _, err := e.FullRestore(ctx, restore); err == nil {
			t.Errorf("part %s accepted", p)
		}
	}
	// Neither another website's backup nor a full one passes for this website's.
	other := filepath.Join(base, "site", "b.com")
	os.MkdirAll(other, 0o700)
	b, _ := os.ReadFile(filepath.Join(base, "site", "a.com", made.File))
	os.WriteFile(filepath.Join(other, "b.com_20261224-101010.tar"), b, 0o600)
	if _, err := e.FullRestore(ctx, spec.FullBackupJob{Domain: "b.com", File: "b.com_20261224-101010.tar", Parts: []string{"sites"}}); err == nil || !strings.Contains(err.Error(), "another target") {
		t.Errorf("backup of another website restored: %v", err)
	}
	os.MkdirAll(filepath.Join(base, "full", "server"), 0o700)
	os.WriteFile(filepath.Join(base, "full", "server", "server_20261224-101010.tar"), b, 0o600)
	if _, err := e.FullRestore(ctx, spec.FullBackupJob{File: "server_20261224-101010.tar", Parts: []string{"sites"}}); err == nil {
		t.Error("website backup restored as a full one")
	}
}

func TestRestoreIntoNewDatabaseDryRun(t *testing.T) {
	base := backupSandbox(t)
	dir := filepath.Join(base, "database", "mysql-shop")
	os.MkdirAll(dir, 0o700)
	const f = "mysql-shop_20261224-101010.sql.gz"
	os.WriteFile(filepath.Join(dir, f), []byte(gzBytes("CREATE TABLE t (id int);\n")), 0o600)
	var log []string
	e := NewExecutor(OSInfo{ID: "ubuntu"}, true, func(l string) { log = append(log, l) })
	b := spec.BackupJob{Kind: "database", Engine: "mysql", DBName: "shop_2", DBUser: "shop_2", DBPassword: "Abcdefgh12345", DBPort: 3306, File: f, From: "mysql-shop", Create: true}
	if err := e.Restore(context.Background(), b); err != nil {
		t.Fatal(err)
	}
	all := strings.Join(log, "\n")
	if strings.Contains(all, b.DBPassword) {
		t.Error("the password is in the log")
	}
	if list := listBackupDir(filepath.Join(base, "database", "mysql-shop_2"), "mysql-shop_2"); len(list) != 0 {
		t.Errorf("safety copy of a new database: %v", list)
	}
	for _, from := range []string{"../full", "postgresql-shop", ".upload", "a/b"} {
		b.From = from
		if b.Validate(true) == nil {
			t.Errorf("folder %q accepted", from)
		}
	}
}

func TestSiteCertRoundTrip(t *testing.T) {
	old := etcRoot
	t.Cleanup(func() { etcRoot = old })
	etcRoot = t.TempDir()
	write := func(p, s string) {
		os.MkdirAll(filepath.Dir(filepath.Join(etcRoot, p)), 0o755)
		os.WriteFile(filepath.Join(etcRoot, p), []byte(s), 0o600)
	}
	write("letsencrypt/archive/a.com/fullchain1.pem", "chain")
	write("letsencrypt/renewal/a.com.conf", "[renewalparams]\nauthenticator = webroot\naccount = 0123456789abcdef0123456789abcdef\nserver = https://acme.test/directory\npre_hook = touch /tmp/x\nrenew_hook = systemctl reload nginx\n")
	write("letsencrypt/archive/b.com/fullchain1.pem", "other")
	os.MkdirAll(certDir("a.com"), 0o755)
	os.Symlink("../../archive/a.com/fullchain1.pem", certDir("a.com")+"/fullchain.pem")
	ctx := context.Background()
	e := NewExecutor(OSInfo{ID: "ubuntu"}, false, func(string) {})
	dst := filepath.Join(t.TempDir(), certMember)
	if ok, err := e.backupCert(ctx, "a.com", dst); !ok || err != nil {
		t.Fatalf("%v %v", ok, err)
	}
	if ok, _ := e.backupCert(ctx, "none.com", dst+"2"); ok {
		t.Fatal("a certificate that does not exist")
	}
	data, _ := os.ReadFile(dst)

	etcRoot = t.TempDir()
	mine := strings.Repeat("ab", 16)
	os.MkdirAll(etcRoot+"/letsencrypt/accounts/acme.test/directory/"+mine, 0o700)
	var warned []string
	warn := func(s string) { warned = append(warned, s) }
	if err := e.restoreCert(ctx, "a.com", bytes.NewReader(data), warn); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(certDir("a.com") + "/fullchain.pem"); string(b) != "chain" || fileExists(etcRoot+"/letsencrypt/archive/b.com") {
		t.Fatalf("restored %q", b)
	}
	if b, _ := os.ReadFile(etcRoot + "/letsencrypt/renewal/a.com.conf"); strings.Contains(string(b), "touch") || !strings.Contains(string(b), "renew_hook = systemctl reload nginx") {
		t.Errorf("hooks: %q", b)
	}
	if b, _ := os.ReadFile(etcRoot + "/letsencrypt/renewal/a.com.conf"); !strings.Contains(string(b), "account = "+mine+"\n") || len(warned) != 0 {
		t.Errorf("does not renew with this server's account: %q %v", b, warned)
	}
	write("letsencrypt/archive/a.com/fullchain1.pem", "newer")
	_ = e.restoreCert(ctx, "a.com", bytes.NewReader(data), warn)
	if b, _ := os.ReadFile(certDir("a.com") + "/fullchain.pem"); string(b) != "newer" {
		t.Error("the certificate in use was replaced")
	}
	if err := e.restoreCert(ctx, "c.com", bytes.NewReader(data), warn); err == nil {
		t.Error("another website's certificate accepted")
	}
}

// Certbot runs the hooks of a renewal file as root, whatever way they are written.
func TestCleanRenewal(t *testing.T) {
	good := "version = 2.9.0\narchive_dir = /etc/letsencrypt/archive/a.com\ncert = /etc/letsencrypt/live/a.com/cert.pem\n[renewalparams]\n" +
		"account = 0123456789abcdef0123456789abcdef\nauthenticator = webroot\nwebroot_path = " + spec.ACMERoot + ",\nserver = https://acme.test/directory\n" +
		"key_type = ecdsa\nrenew_hook = systemctl reload nginx\n[[webroot_map]]\na.com = " + spec.ACMERoot + "\n"
	if out, ok := cleanRenewal([]byte("# comment\n"+good), "a.com"); string(out) != good || !ok {
		t.Errorf("changed a KitePanel one: %v %q", ok, out)
	}
	for _, bad := range []string{
		"pre_hook = touch /x", "\"pre_hook\" = touch /x", "'post_hook' = touch /x", "\v pre_hook = touch /x", "renew_hook = touch /x",
		"key_type = ecdsa\rpre_hook = touch /x", "version = 1\u2028pre_hook = touch /x", "manual_auth_hook = touch /x", "authenticator = manual",
		"webroot_path = /etc/cron.d", "[[x]]", "cert = /etc/letsencrypt/live/b.com/cert.pem", "a.com = /etc",
	} {
		if out, ok := cleanRenewal([]byte(bad+"\n"), "a.com"); len(out) != 0 || ok {
			t.Errorf("%q: kept %q", bad, out)
		}
	}
}

func TestCertAllowed(t *testing.T) {
	for _, h := range []tar.Header{
		{Name: "letsencrypt/live/a.com/../b.com/x", Typeflag: tar.TypeReg},
		{Name: "letsencrypt/live/a.com.evil/x", Typeflag: tar.TypeReg},
		{Name: "../etc/passwd", Typeflag: tar.TypeReg},
		{Name: "letsencrypt/live/a.com/x", Typeflag: tar.TypeSymlink, Linkname: "../../../passwd"},
		{Name: "letsencrypt/live/a.com/x", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"},
		{Name: "letsencrypt/live/a.com/x", Typeflag: tar.TypeLink, Linkname: "letsencrypt/live/a.com/y"},
		{Name: "letsencrypt/renewal-hooks/deploy/x", Typeflag: tar.TypeReg},
	} {
		if certAllowed(&h, "a.com") {
			t.Errorf("accepted %s -> %s", h.Name, h.Linkname)
		}
	}
}

// A restored file cannot take over a login that belongs to something else on the server.
func TestAsOnServerKeepsForeignLogins(t *testing.T) {
	for _, tc := range []struct {
		user   string
		exists bool
		back   bool
	}{
		{"old", false, true},
		{"now", true, true}, // its own login
		{"old", true, false},
		{"root", false, false},
		{"other", false, false}, // of another database in the panel
	} {
		m := &fullManifest{Sites: []spec.FullSite{{Domain: "a.com", User: "kp1"}}, Databases: []spec.FullDB{{Engine: "mysql", Name: "shop", User: tc.user}}}
		j := &spec.FullBackupJob{Domain: "a.com", Parts: spec.SiteParts, Databases: []spec.FullDB{{Engine: "mysql", Name: "shop", User: "now"}, {Engine: "mysql", Name: "x", User: "other"}}}
		back := asOnServer(m, j, func(string, string) bool { return tc.exists }, func(string) {})
		if _, ok := back["mysql-shop"]; ok != tc.back {
			t.Errorf("%s (exists %v): login given back %v", tc.user, tc.exists, ok)
		}
		if !tc.back && m.Databases[0].User != "now" {
			t.Errorf("%s: imports as %s", tc.user, m.Databases[0].User)
		}
	}
}
