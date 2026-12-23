package agent

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kitepanel/kitepanel/internal/catalog"
	"github.com/kitepanel/kitepanel/internal/spec"
)

func testPaths(t *testing.T, dir, domain string) SitePaths {
	p := SitePaths{Base: filepath.Join(dir, "www", domain), LogDir: filepath.Join(dir, "log", domain), ACME: filepath.Join(dir, "acme"),
		CertDir: filepath.Join(dir, "cert", domain), FPMSock: filepath.Join(dir, "php-"+domain+".sock"), Errors: filepath.Join(dir, "errors", "default")}
	for _, d := range []string{p.Base + "/public", p.LogDir, p.ACME, p.CertDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: domain}, NotBefore: time.Now(), NotAfter: time.Now().Add(time.Hour), DNSNames: []string{domain}}
	der, _ := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	kb, _ := x509.MarshalECPrivateKey(key)
	os.WriteFile(p.CertDir+"/fullchain.pem", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644)
	os.WriteFile(p.CertDir+"/cert.pem", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644)
	os.WriteFile(p.CertDir+"/privkey.pem", pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb}), 0o600)
	return p
}

// TestVhostNginx renders every site variant and validates it with the real nginx binary when present.
func TestVhostNginx(t *testing.T) {
	dir := t.TempDir()
	sites := []spec.Site{
		{ID: tid(1), User: "kp1", Domain: "php.example.com", Aliases: []string{"www.php.example.com"}, Type: "php", PHPVersion: "8.4", Preset: "laravel", Enabled: true, UploadMB: 64},
		{ID: tid(2), User: "kp2", Domain: "wp.example.com", Type: "php", PHPVersion: "8.3", Preset: "wordpress", Enabled: true, UploadMB: 128, SSL: true, ForceHTTPS: true},
		{ID: tid(3), User: "kp3", Domain: "static.example.com", Type: "static", Enabled: true, UploadMB: 1, SSL: true},
		{ID: tid(4), User: "kp4", Domain: "app.example.com", Type: "proxy", ProxyURL: "http://127.0.0.1:3000", Enabled: true, UploadMB: 10, SSL: true, ForceHTTPS: true},
		{ID: tid(5), User: "kp5", Domain: "off.example.com", Type: "static", Enabled: false, UploadMB: 1},
		{ID: tid(6), User: "kp6", Domain: "custom.example.com", Type: "static", Enabled: true, UploadMB: 1, DocRoot: "public_html/site", ErrorPages: "custom", ErrorHTML: map[string]string{"404": "<h1>gone</h1>"}},
		{ID: tid(7), User: "kp7", Domain: "noerr.example.com", Type: "php", PHPVersion: "8.4", Enabled: true, UploadMB: 1, ErrorPages: "off"},
	}
	var confs []string
	for _, s := range sites {
		s.Normalize()
		if err := s.Validate(); err != nil {
			t.Fatal(err)
		}
		p := testPaths(t, dir, s.Domain)
		c := RenderVhost(s, p, s.SSL)
		f := filepath.Join(dir, "kp-"+s.Domain+".conf")
		os.WriteFile(f, []byte(c), 0o644)
		confs = append(confs, f)
		if s.ForceHTTPS && !strings.Contains(c, "return 301 https://") {
			t.Errorf("%s: missing redirect", s.Domain)
		}
		if !strings.Contains(c, "acme-challenge") {
			t.Errorf("%s: missing ACME location", s.Domain)
		}
		if s.Type == "php" && !strings.Contains(RenderFPMPool(s, p, "www-data"), "open_basedir] = "+p.Base+"/") {
			t.Errorf("%s: pool not jailed", s.Domain)
		}
	}
	nginx, err := exec.LookPath("nginx")
	if err != nil {
		t.Skip("nginx not installed; rendered configs not validated")
	}
	params := "/etc/nginx/fastcgi_params"
	if _, err := os.Stat(params); err != nil {
		t.Skip("fastcgi_params missing")
	}
	main := "pid " + dir + "/nginx.pid;\nerror_log stderr;\nevents {}\nhttp {\n  access_log off;\n" + tempPaths(dir) + "  include " + dir + "/maps.conf;\n"
	os.WriteFile(dir+"/maps.conf", []byte(NginxMaps), 0o644)
	for _, c := range confs {
		main += "  include " + c + ";\n"
	}
	main += "}\n"
	os.WriteFile(dir+"/nginx.conf", []byte(main), 0o644)
	// Vhosts include fastcgi_params relative to the main config's directory, as in /etc/nginx.
	if b, err := os.ReadFile(params); err == nil {
		os.WriteFile(dir+"/fastcgi_params", b, 0o644)
	}
	out, err := exec.Command(nginx, "-t", "-q", "-p", dir, "-c", dir+"/nginx.conf", "-e", "stderr").CombinedOutput()
	if err != nil {
		t.Fatalf("nginx -t failed: %v\n%s", err, out)
	}
}

func TestRenderCron(t *testing.T) {
	out := RenderCron([]spec.Cron{
		{ID: tid(1), Schedule: "*/5 * * * *", Command: "date +%s", Enabled: true},
		{ID: tid(2), SiteID: tid(7), SiteDomain: "a.com", SiteUser: "kp7", Schedule: "@daily", Command: "php artisan schedule:run", Enabled: true},
		{ID: tid(3), Schedule: "@hourly", Command: "echo off", Enabled: false},
	})
	if !strings.Contains(out, `*/5 * * * * root cd /root && ( date +\%s ) >> /var/log/kitepanel/cron/`+tid(1)+`.log 2>&1`) {
		t.Errorf("system job wrong:\n%s", out)
	}
	if !strings.Contains(out, "@daily kp7 cd /www/wwwroot/a.com && ( php artisan schedule:run ) >> /www/wwwroot/a.com/logs/cron-"+tid(2)+".log 2>&1") {
		t.Errorf("site job wrong:\n%s", out)
	}
	if strings.Contains(out, "echo off") {
		t.Error("disabled job rendered")
	}
}

func TestAppConfigRender(t *testing.T) {
	php := catalog.Default.App("php").Config
	vals, err := php.Normalize(map[string]string{"memory_limit": "512M", "date.timezone": "Asia/Jakarta"})
	if err != nil {
		t.Fatal(err)
	}
	out, _ := php.Render(vals)
	if !strings.Contains(out, "memory_limit = 512M") || !strings.Contains(out, "date.timezone = Asia/Jakarta") || !strings.Contains(out, "display_errors = Off") {
		t.Errorf("php ini:\n%s", out)
	}
	for _, bad := range []map[string]string{{"memory_limit": "512M\nextension=evil.so"}, {"memory_limit": "-1"}, {"evil": "1"}, {"date.timezone": "UTC;x"}} {
		if _, err := php.Normalize(bad); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
	my := catalog.Default.App("mariadb").Config
	v, _ := my.Normalize(nil)
	out, _ = my.Render(v)
	if !strings.HasPrefix(strings.SplitN(out, "\n", 2)[1], "[mysqld]") || !strings.Contains(out, "bind-address = 127.0.0.1") {
		t.Errorf("cnf:\n%s", out)
	}
	ng := catalog.Default.App("nginx").Config
	v, _ = ng.Normalize(nil)
	out, _ = ng.Render(v)
	if !strings.Contains(out, "server_tokens off;") {
		t.Errorf("nginx:\n%s", out)
	}
}

func TestRemoveAllGuard(t *testing.T) {
	e := &Executor{DryRun: true, Log: func(string) {}}
	for _, p := range []string{"/www/wwwroot", "/www/wwwroot/", "/www/wwwroot/a.com/../..", "/etc", "/www/wwwroot/a.com/public", "/var/log/kitepanel/sites"} {
		if e.removeAll(p) == nil {
			t.Errorf("removeAll(%q) allowed", p)
		}
	}
	if e.removeAll("/www/wwwroot/a.com") != nil || e.removeAll("/var/log/kitepanel/sites/a.com") != nil {
		t.Error("site dirs refused")
	}
}

func TestRedact(t *testing.T) {
	if got := redactPassword("CREATE USER 'a'@'localhost' IDENTIFIED BY 'Secret12345!';"); strings.Contains(got, "Secret") {
		t.Fatal(got)
	}
	if got := redactPassword(`ALTER ROLE "a" PASSWORD 'Secret12345!';`); strings.Contains(got, "Secret") {
		t.Fatal(got)
	}
}

func tempPaths(dir string) string {
	out := ""
	for _, k := range []string{"client_body", "proxy", "fastcgi", "uwsgi", "scgi"} {
		out += "  " + k + "_temp_path " + dir + "/" + k + ";\n"
	}
	return out
}

func TestAppSiteRender(t *testing.T) {
	s := spec.Site{ID: tid(7), User: "kp7", Domain: "api.example.com", Type: "node", RuntimeVersion: "24", AppPort: 3001,
		AppCommand: "npm start", Enabled: true, UploadMB: 10, Env: map[string]string{"DB_URL": `a"b\c`, "TOKEN": "x y"}}
	s.Normalize()
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	if s.ProxyURL != "http://127.0.0.1:3001" {
		t.Fatal(s.ProxyURL)
	}
	unit := RenderAppUnit(s, "/var/log/kitepanel/sites/api.example.com")
	for _, want := range []string{"User=kp7", "Environment=PORT=3001", "ProtectSystem=full", "NoNewPrivileges=true",
		"ExecStart=/etc/kitepanel/apps/api.example.com.sh", "/opt/kitepanel/runtimes/node/24/bin"} {
		if !strings.Contains(unit, want) {
			t.Errorf("unit missing %q", want)
		}
	}
	if env := RenderAppEnv(s.Env); !strings.Contains(env, `DB_URL="a\"b\\c"`) || !strings.Contains(env, `TOKEN="x y"`) {
		t.Errorf("env escaping: %s", env)
	}
	if !strings.Contains(RenderVhost(s, DefaultSitePaths(s.Domain), false), "proxy_pass http://127.0.0.1:3001;") {
		t.Error("vhost does not proxy to the app port")
	}
	bad := s
	bad.Env = map[string]string{"PORT": "1"}
	if bad.Validate() == nil {
		t.Error("reserved env accepted")
	}
	bad = s
	bad.Env = map[string]string{"A": "x\nB=y"}
	if bad.Validate() == nil {
		t.Error("multi-line env accepted")
	}
	bad = s
	bad.AppPort = 80
	if bad.Validate() == nil {
		t.Error("privileged port accepted")
	}
	for _, k := range []string{"LD_PRELOAD", "LD_LIBRARY_PATH", "LD_AUDIT", "GCONV_PATH", "GLIBC_TUNABLES"} {
		bad = s
		bad.Env = map[string]string{k: "/www/wwwroot/x/evil.so"}
		if bad.Validate() == nil {
			t.Errorf("%s accepted: it would load code into the build", k)
		}
	}
}

// A build must never start as root: a root process honours LD_PRELOAD from the user's env.
func TestUserCredRefusesRoot(t *testing.T) {
	if _, err := userCred("root"); err == nil {
		t.Fatal("root accepted as a website user")
	}
	if _, err := userCred("no-such-user-kp"); err == nil {
		t.Fatal("unknown user accepted")
	}
}

func TestNginxMapsBlocksForeignSymlinks(t *testing.T) {
	if !strings.Contains(NginxMaps, "disable_symlinks if_not_owner;") {
		t.Fatal("nginx would follow a site user's link into another website")
	}
}

func TestScanBackPaging(t *testing.T) {
	path := t.TempDir() + "/a.log"
	var b strings.Builder
	for i := 1; i <= 5000; i++ {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	os.WriteFile(path, []byte(b.String()), 0o644)
	var got []string
	before := int64(0)
	for page := 0; page < 100; page++ {
		n := 0
		next, err := scanBack(path, before, func(l []byte, _ int64) bool { got = append(got, string(l)); n++; return n < 700 })
		if err != nil {
			t.Fatal(err)
		}
		if next == 0 {
			break
		}
		before = next
	}
	if len(got) != 5000 || got[0] != "line 5000" || got[4999] != "line 1" {
		t.Fatalf("got %d lines, first %q last %q", len(got), got[0], got[len(got)-1])
	}
	for i := 1; i < len(got); i++ {
		if got[i-1] == got[i] {
			t.Fatalf("duplicate at %d: %s", i, got[i])
		}
	}
}

func TestParseAccess(t *testing.T) {
	e, ok := parseAccess(`203.0.113.9 - - [08/Dec/2026:10:00:01 +0700] "GET /wp-login.php?x=1 HTTP/1.1" 404 153 "-" "curl/8.5"`)
	if !ok || e.IP != "203.0.113.9" || e.Method != "GET" || e.Path != "/wp-login.php?x=1" || e.Status != 404 || e.Bytes != 153 || e.UA != "curl/8.5" || e.Time == 0 {
		t.Fatalf("%+v", e)
	}
	if !statusMatch("4xx", 404) || statusMatch("5xx", 404) || !statusMatch("404", 404) {
		t.Fatal("status filter")
	}
	er := parseNginxError(`2026/12/08 10:00:00 [error] 12#12: *5 open() "/x" failed (2: No such file), client: 198.51.100.4, server: a.com, request: "GET /x HTTP/1.1"`)
	if er.Level != "error" || er.IP != "198.51.100.4" {
		t.Fatalf("%+v", er)
	}
}

// tid makes a fixed test id.
func tid(n int) string { return fmt.Sprintf("00000000-0000-7000-8000-%012d", n) }

// PHP-FPM 8.5 rejects "#" comments in pool files ("value is NULL for a ZEND_INI_PARSER_ENTRY").
func TestFPMPoolsHaveNoHashComments(t *testing.T) {
	s := spec.Site{Domain: "a.com", User: "kp1", Type: "php", PHPVersion: "8.5", UploadMB: 64}
	for name, conf := range map[string]string{
		"site":  RenderFPMPool(s, DefaultSitePaths(s.Domain), "www-data"),
		"tools": RenderToolsPool("www-data"),
		"mail":  RenderMailPool("www-data"),
	} {
		for _, l := range strings.Split(conf, "\n") {
			if strings.HasPrefix(strings.TrimSpace(l), "#") {
				t.Errorf("%s pool has a # comment: %q", name, l)
			}
		}
	}
}

// nginx's own errors get the site's pages; the website's own responses never do.
func TestVhostErrorPages(t *testing.T) {
	p := DefaultSitePaths("a.example.com")
	base := spec.Site{ID: tid(1), User: "kp1", Domain: "a.example.com", Type: "php", PHPVersion: "8.4", Enabled: true, UploadMB: 1}
	for _, tc := range []struct {
		mode, dir string
	}{{"", spec.ErrorPageRoot + "/default"}, {"custom", spec.ErrorPageRoot + "/sites/a.example.com"}, {"off", ""}} {
		s := base
		s.ErrorPages = tc.mode
		s.Normalize()
		c := RenderVhost(s, p, false)
		if strings.Contains(c, "intercept_errors") {
			t.Fatalf("%q: website errors must not be intercepted", tc.mode)
		}
		has := strings.Contains(c, "error_page 404 /_kp_errors/404.html;")
		if has != (tc.dir != "") || (tc.dir != "" && !strings.Contains(c, "alias "+tc.dir+"/;")) {
			t.Fatalf("%q: wrong error pages:\n%s", tc.mode, c)
		}
	}
	s := base
	s.DocRoot = "public_html"
	s.Normalize()
	if !strings.Contains(RenderVhost(s, p, false), "root "+p.Base+"/public_html;") {
		t.Fatal("document root not used")
	}
	s.NginxConf = "server { listen 80; }\n"
	if SiteVhost(s, p, false) != s.NginxConf {
		t.Fatal("custom nginx config not used")
	}
}

// Flat websites serve their own folder and keep the panel's data in /www/sitedata/<domain>.
func TestFlatSiteLayout(t *testing.T) {
	s := spec.Site{ID: tid(1), User: "kp1", Domain: "a.example.com", Type: "php", PHPVersion: "8.4", Enabled: true, UploadMB: 1, DocRoot: ".", Flat: true}
	s.Normalize()
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	p := SitePathsFor(s)
	base := spec.SiteBase(s.Domain)
	data := spec.SiteDataRoot + "/" + s.Domain
	if p.Data != data {
		t.Fatalf("data dir %q", p.Data)
	}
	if !strings.Contains(RenderVhost(s, p, false), "root "+base+";") {
		t.Fatal("flat website does not serve its own folder")
	}
	pool := RenderFPMPool(s, p, "www-data")
	for _, want := range []string{"session.save_path] = " + data + "/tmp", "error_log] = " + data + "/logs/php-error.log", "open_basedir] = " + base + "/:" + data + "/tmp/\n"} {
		if !strings.Contains(pool, want) {
			t.Errorf("pool lacks %q", want)
		}
	}
	app := spec.Site{ID: tid(2), User: "kp2", Domain: "b.example.com", Type: "go", RuntimeVersion: "1.23", AppPort: 3001, Flat: true}
	if appDir(app) != spec.SiteBase(app.Domain) || !strings.Contains(RenderAppUnit(app, "/x"), "WorkingDirectory="+spec.SiteBase(app.Domain)+"\n") {
		t.Fatal("flat app does not run in the website folder")
	}
	if !slices.Contains(appEnv(app), "GOPATH="+spec.SiteDataRoot+"/"+app.Domain+"/go") {
		t.Fatal("Go folders must stay out of the website folder")
	}
	legacy := app
	legacy.Flat = false
	if appDir(legacy) != spec.SiteBase(app.Domain)+"/app" || SitePathsFor(legacy).Data != spec.SiteBase(app.Domain) {
		t.Fatal("existing websites must keep their layout")
	}
}

// TestFlatSiteFolderStaysEmpty: a new website gets no public/ (not even Laravel) and the
// starter page goes into the website folder itself.
func TestFlatSiteFolderStaysEmpty(t *testing.T) {
	var log []string
	e := &Executor{DryRun: true, Log: func(s string) { log = append(log, s) }}
	s := spec.Site{ID: tid(1), User: "kp1", Domain: "l.example.com", Type: "php", PHPVersion: "8.4", Preset: "laravel", DocRoot: "public", Flat: true}
	p := SitePathsFor(s)
	if err := e.ensureSiteDirs(s, p); err != nil {
		t.Fatal(err)
	}
	if err := e.ensureDocRoot(t.Context(), s, p); err != nil {
		t.Fatal(err)
	}
	if err := e.writeStarterPage(s, p); err != nil {
		t.Fatal(err)
	}
	all := strings.Join(log, "\n")
	if strings.Contains(all, p.Base+"/public") || strings.Contains(all, "mkdir "+p.Base+"/") {
		t.Fatalf("public/ was created:\n%s", all)
	}
	if !strings.Contains(all, "write "+p.Base+"/index.html") {
		t.Fatalf("starter page not in the website folder:\n%s", all)
	}
}

// TestSiteDataOutsideWebsite: a flat website's data folder is created under /www/sitedata.
func TestSiteDataOutsideWebsite(t *testing.T) {
	var log []string
	e := &Executor{DryRun: true, Log: func(s string) { log = append(log, s) }}
	if err := e.ensureSiteData("a.com", "kp1"); err != nil {
		t.Fatal(err)
	}
	all := strings.Join(log, "\n")
	for _, want := range []string{"mkdir " + spec.SiteDataRoot + " (711, root)", "mkdir " + spec.SiteDataRoot + "/a.com/tmp (700, kp1)"} {
		if !strings.Contains(all, want) {
			t.Errorf("missing %q in\n%s", want, all)
		}
	}
	if strings.Contains(all, spec.WebRoot) {
		t.Errorf("data must stay out of the website folder:\n%s", all)
	}
}

// TestStarterPageWritten runs a whole dry-run website creation with the starter page asked
// for, decoded from the JSON the controller sends.
func TestStarterPageWritten(t *testing.T) {
	var s spec.Site
	raw := `{"id":"` + tid(9) + `","user":"kp9","domain":"starter.example.com","type":"php","preset":"default","php_version":"8.4","enabled":true,"upload_mb":64,"doc_root":".","flat":true,"starter_page":true}`
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		t.Fatal(err)
	}
	var log []string
	e := &Executor{DryRun: true, Log: func(s string) { log = append(log, s) }}
	if _, err := e.SiteApply(t.Context(), s, false); err != nil {
		t.Fatal(err)
	}
	all := strings.Join(log, "\n")
	if !strings.Contains(all, "write "+spec.SiteBase(s.Domain)+"/index.html") {
		t.Fatalf("starter page not written:\n%s", all)
	}
}

// Runs only as root with KP_TEST_SITE_USER set (on a test server): the build shell must
// already be the site user, so the user's environment never reaches a root process.
func TestBuildShellRunsAsSiteUser(t *testing.T) {
	name := os.Getenv("KP_TEST_SITE_USER")
	if os.Geteuid() != 0 || name == "" {
		t.Skip("needs root and KP_TEST_SITE_USER")
	}
	cred, err := userCred(name)
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	e := NewExecutor(OSInfo{}, false, func(l string) { lines = append(lines, l) })
	env := []string{"PATH=/usr/bin:/bin", "LD_PRELOAD=/nonexistent/evil.so"}
	if err := e.cmdEnvAs(context.Background(), env, cred, "/bin/sh", "-c", `echo "uid=$(id -u) euid=$(id -u)"`); err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("uid=%d", cred.Uid)
	if !slices.ContainsFunc(lines, func(l string) bool { return strings.Contains(l, want) }) {
		t.Fatalf("shell did not run as %s: %q", name, lines)
	}
}
