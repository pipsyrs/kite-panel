package agent

import (
	"context"
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
)

func TestSecurityChecks(t *testing.T) {
	db := Listener{Proto: "tcp", Address: "0.0.0.0", Port: 3306, Process: "mariadbd", Public: true}
	good := securityState{UFW: UFWStatus{Installed: true, Active: true, Incoming: "deny"}, SSH: SSHStatus{SSHConfig: spec.SSHConfig{PermitRootLogin: "no", MaxAuthTries: 3}},
		Fail2ban: F2BStatus{Installed: true, Running: true, Jails: []Jail{{Name: "sshd"}}}, Listeners: []Listener{db}, Unattended: true}
	failed := func(s securityState, h hostFacts) (out []string) {
		for _, c := range securityChecks(s, h) {
			if c.Title == "" || c.Risk == "" || c.Hint == "" || c.OK && (c.Fix != "" || c.Detail != "") {
				t.Errorf("%+v", c)
			}
			if !c.OK {
				out = append(out, c.ID)
			}
		}
		return out
	}
	if f := failed(good, hostFacts{}); len(f) != 0 {
		t.Fatalf("%v", f)
	}
	open := good
	open.UFW.Rules = []UFWRule{{To: "3306/tcp", Action: "ALLOW IN", From: "Anywhere"}}
	if f := failed(open, hostFacts{}); !slices.Equal(f, []string{"databases"}) {
		t.Fatalf("a rule opens the database: %v", f)
	}
	open.UFW.Rules[0].From = "203.0.113.7"
	if f := failed(open, hostFacts{}); len(f) != 0 {
		t.Fatalf("allowed for one address only: %v", f)
	}
	docker := good
	docker.Listeners = []Listener{{Port: 6379, Process: "docker-proxy", Public: true}}
	if f := failed(docker, hostFacts{}); !slices.Equal(f, []string{"databases"}) {
		t.Fatalf("Docker goes around UFW: %v", f)
	}
	bad := securityState{SSH: SSHStatus{SSHConfig: spec.SSHConfig{PermitRootLogin: "yes", PasswordAuth: true, MaxAuthTries: 6}}, PendingUpdates: 2, RebootRequired: true}
	if f := failed(bad, hostFacts{Kernel: []string{"x"}, Perms: []string{"x"}, Root: []string{"x"}, Password: []string{"x"}}); len(f) != 12 {
		t.Fatalf("%d %v", len(f), f)
	}
	none := bad
	none.NoSSH = true
	for _, c := range securityChecks(none, hostFacts{}) {
		if c.Area == "ssh" {
			t.Errorf("%s is checked without an SSH server", c.ID)
		}
	}
	for _, c := range securityChecks(bad, hostFacts{}) {
		if (c.ID == "firewall" || c.ID == "fail2ban") && c.Fix != "" {
			t.Errorf("%s cannot be repaired while it is not installed", c.ID)
		}
	}
}

func TestRiskyAccounts(t *testing.T) {
	root, empty := riskyAccounts("root:x:0:0::/root:/bin/bash\ntoor:x:0:0::/root:/bin/sh\nbob:x:1000:1000::/home/bob:/bin/bash\nsvc:x:99:99::/:/usr/sbin/nologin\nold::1001:1001::/:/bin/sh\n",
		"root:$6$x:1::::::\nbob::1::::::\nsvc::1::::::\nold:!:1::::::\n")
	if !slices.Equal(root, []string{"toor"}) || !slices.Equal(empty, []string{"old", "bob"}) {
		t.Fatal(root, empty)
	}
}

func TestLoosePerms(t *testing.T) {
	root := t.TempDir()
	putAt(t, root, "/etc/passwd", "x", 0o644)
	putAt(t, root, "/etc/shadow", "x", 0o644)
	putAt(t, root, "/etc/cron.d/job", "x", 0o666)
	putAt(t, root, "/usr/local/bin/ok", "x", 0o755)
	_ = os.Symlink(root+"/etc/passwd", root+"/usr/local/bin/link")
	got := loosePerms(root)
	if len(got) != 2 || !strings.HasSuffix(got[0].path, "/etc/cron.d/job") {
		t.Fatalf("%+v", got)
	}
	for _, p := range got {
		if err := p.tighten(func(string) {}); err != nil {
			t.Fatal(err)
		}
	}
	a, _ := os.Stat(root + "/etc/cron.d/job")
	b, _ := os.Stat(root + "/etc/shadow")
	if len(loosePerms(root)) != 0 || a.Mode().Perm() != 0o664 || b.Mode().Perm() != 0o640 {
		t.Fatal(a.Mode(), b.Mode())
	}
	// A link put there meanwhile is not followed.
	if err := (loosePerm{root + "/usr/local/bin/link", 0o002}).tighten(func(string) {}); err == nil {
		t.Fatal("followed a link")
	}
}

func TestParseAutoUpgrade(t *testing.T) {
	for conf, want := range map[string]bool{"APT::Periodic::Unattended-Upgrade \"1\";": true, "APT::Periodic::Unattended-Upgrade \"0\";": false, "": false} {
		if parseAutoUpgrade(conf) != want {
			t.Errorf("%q", conf)
		}
	}
}

func TestSiteSoftware(t *testing.T) {
	root := t.TempDir()
	putAt(t, root, "/public/wp-includes/version.php", "<?php\n$wp_version = '6.4.1';", 0o644)
	putAt(t, root, "/public/wp-content/plugins/contact-form-7/wp-contact-form-7.php", "<?php\n/*\n * Plugin Name: Contact Form 7\n * Version: 5.3.1\n */", 0o644)
	putAt(t, root, "/public/wp-content/plugins/evil/evil.php", "<?php\n/*\nPlugin Name: E\nVersion: 1'; DROP\n*/", 0o644)
	putAt(t, root, "/public/wp-content/themes/x/style.css", "/*\nTheme Name: X\nVersion: 2.0\n*/", 0o644)
	putAt(t, root, "/public/wp-config.php", "<?php\ndefine( 'WP_DEBUG', true );", 0o646)
	putAt(t, root, "/public/dump.sql.gz", "x", 0o644)
	putAt(t, root, "/public/wp-config.php.bak", "x", 0o644)
	putAt(t, root, "/public/info.php", "<?php phpinfo();", 0o644)
	putAt(t, root, "/public/index.php", "x", 0o644)
	putAt(t, root, "/app/artisan", "x", 0o644)
	putAt(t, root, "/app/.env", "APP_DEBUG=true\n", 0o644)
	putAt(t, root, "/app/composer.lock", `{"packages":[{"name":"laravel/framework","version":"v8.0.0"},{"name":"x/dev","version":"dev-main"}]}`, 0o644)
	outside := t.TempDir()
	putAt(t, outside, "/composer.lock", `{"packages":[{"name":"secret/pkg","version":"1.0"}]}`, 0o644)
	_ = os.MkdirAll(root+"/link", 0o755)
	_ = os.Symlink(outside+"/composer.lock", root+"/link/composer.lock")

	// Reading must not wait for a pipe the website's user made.
	_ = os.MkdirAll(root+"/pipe", 0o755)
	_ = syscall.Mkfifo(root+"/pipe/composer.lock", 0o644)

	r, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	got := readSoftware(context.Background(), siteFS{r.FS(), r}, "public")
	items, issues := map[string]string{}, []string{}
	for _, i := range got.Items {
		items[i.Kind+" "+i.Name] = i.Version
	}
	for _, i := range got.Issues {
		issues = append(issues, i.Kind+" "+i.Path)
	}
	slices.Sort(issues)
	if len(items) != 5 || items["wordpress WordPress"] != "6.4.1" || items["plugin contact-form-7"] != "5.3.1" || items["plugin evil"] != "" || items["theme x"] != "2.0" || items["composer laravel/framework"] != "8.0.0" {
		t.Errorf("%v", items)
	}
	if want := []string{"debug app/.env", "debug public/wp-config.php", "exposed public/dump.sql.gz", "exposed public/wp-config.php.bak", "phpinfo public/info.php", "writable public/wp-config.php"}; !slices.Equal(issues, want) {
		t.Errorf("%q", issues)
	}
}

// The dry-run agent can be repaired too, so the page can be tried without a server.
func TestFakeSecurityFix(t *testing.T) {
	f := &fakeSecurity{ssh: SSHStatus{SSHConfig: spec.SSHConfig{MaxAuthTries: 6}}, host: hostFacts{Kernel: []string{"x"}}}
	f.apply(spec.SecurityJob{Op: "fix", Fixes: []string{"ssh_tries", "kernel"}})
	out, _ := f.handle(protocol.ReqSecurityRisks, secReq{})
	for _, c := range out.([]spec.SecCheck) {
		if (c.ID == "ssh_tries" || c.ID == "kernel") && !c.OK {
			t.Errorf("%s", c.ID)
		}
	}
}
