package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
)

func installFor(app string) spec.SiteInstall {
	return spec.SiteInstall{App: app, Title: `Ana's "shop" $HOME`, DBPort: 3307, AdminUser: "ana", AdminEmail: "ana@example.com", AdminPassword: "WpSecret12345678", SSL: true,
		Site:     spec.Site{ID: "11111111-1111-1111-1111-111111111111", User: "kp1", Domain: "shop.test", PHPVersion: "8.4", UploadMB: 64, Enabled: true},
		Database: spec.Database{Engine: "mysql", Name: "shop_test", User: "shop_test", Password: "DbSecret12345678"}}
}

// Every step is announced, in order, and no password reaches the job log.
func TestSiteInstallDryRun(t *testing.T) {
	for app, steps := range map[string][]string{
		"wordpress": {"==> [1/5] Download WordPress", "==> [2/5] Website shop.test", "==> [3/5] SSL certificate", "==> [4/5] Database shop_test", "==> [5/5] Set up WordPress"},
		"laravel":   {"==> [1/5] Website shop.test", "==> [2/5] SSL certificate", "==> [3/5] Database shop_test", "==> [4/5] Download Laravel", "==> [5/5] Set up Laravel"},
	} {
		var log []string
		e := NewExecutor(OSInfo{}, true, func(l string) { log = append(log, l) })
		raw, _ := json.Marshal(installFor(app))
		data, err := e.Do(context.Background(), protocol.Job{Action: spec.ActionSiteInstall, Payload: raw})
		if err != nil {
			t.Fatalf("%s: %v", app, err)
		}
		var out spec.SiteInstallResult
		if json.Unmarshal(data, &out) != nil || !out.Site || !out.Database || out.Expires == 0 || out.Untouched {
			t.Errorf("%s: result %s", app, data)
		}
		all := strings.Join(log, "\n")
		at := -1
		for _, want := range append(steps, "opening the website", "is ready: https://shop.test") {
			i := strings.Index(all, want)
			if i <= at {
				t.Fatalf("%s: %q missing or out of order", app, want)
			}
			at = i
		}
		// Visitors get 503 until the end.
		if before, after, _ := strings.Cut(all, "opening the website"); strings.Contains(before, "index index.php") || !strings.Contains(before, "return 503") || !strings.Contains(after, "index index.php") {
			t.Errorf("%s: the website was open during the installation", app)
		}
		if strings.Contains(all, "WpSecret") || strings.Contains(all, "DbSecret") {
			t.Errorf("%s: a password is in the log", app)
		}
	}
}

func TestRenderWPConfig(t *testing.T) {
	d := installFor("wordpress").Database
	a, err := renderWPConfig(d)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := renderWPConfig(d)
	for _, want := range []string{"define( 'DB_NAME', 'shop_test' );", "define( 'DB_PASSWORD', 'DbSecret12345678' );", "define( 'NONCE_SALT', '", "wp-settings.php"} {
		if !strings.Contains(a, want) {
			t.Errorf("missing %s", want)
		}
	}
	if a == b {
		t.Error("two websites share their keys")
	}
	d.Password = "x');system('id"
	if _, err := renderWPConfig(d); err == nil {
		t.Error("a quote reached wp-config.php")
	}
}

func TestLaravelEnv(t *testing.T) {
	example := "APP_NAME=Laravel\nAPP_ENV=local\nAPP_KEY=\nAPP_DEBUG=true\nAPP_URL=http://localhost\n\nDB_CONNECTION=sqlite\n# DB_HOST=127.0.0.1\n# DB_PORT=3306\n# DB_DATABASE=laravel\n# DB_USERNAME=root\n\nSESSION_DRIVER=database\n"
	i := installFor("laravel")
	i.Site.SSL = true
	got := laravelEnv(example, i)
	want := `APP_NAME="Ana's \"shop\" \$HOME"
APP_ENV=production
APP_KEY=
APP_DEBUG=false
APP_URL=https://shop.test

DB_CONNECTION=mysql
DB_HOST=localhost
DB_PORT=3307
DB_DATABASE=shop_test
DB_USERNAME=shop_test

SESSION_DRIVER=database
DB_PASSWORD="DbSecret12345678"
`
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	i.Database.Engine = "postgresql"
	if got := laravelEnv(example, i); !strings.Contains(got, "DB_CONNECTION=pgsql\nDB_HOST=127.0.0.1\n") {
		t.Errorf("postgresql:\n%s", got)
	}
}

// A folder with files is refused, and cleaning up never leaves the website folder.
func TestInstallFolder(t *testing.T) {
	outside, base := t.TempDir(), t.TempDir()
	keep := filepath.Join(outside, "keep")
	if err := os.WriteFile(keep, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := folderEmpty(base); err != nil {
		t.Fatal(err)
	}
	if err := folderEmpty(base + "/missing"); err != nil {
		t.Fatal(err)
	}
	_ = os.MkdirAll(base+"/wp-admin/css", 0o755)
	_ = os.WriteFile(base+"/wp-admin/css/a.css", nil, 0o644)
	_ = os.Symlink(outside, base+"/link")
	_ = os.Symlink(keep, base+"/.env.example")
	if folderEmpty(base) == nil {
		t.Error("a folder with files was accepted")
	}
	if s, err := readInside(base, ".env.example", 100); err == nil {
		t.Errorf("read through a link out of the folder: %q", s)
	}
	e := NewExecutor(OSInfo{}, false, func(string) {})
	if err := e.emptyFolder(base); err != nil {
		t.Fatal(err)
	}
	if err := folderEmpty(base); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Error("the cleanup followed a link out of the folder")
	}
}
