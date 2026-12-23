package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/kitepanel/kitepanel/internal/spec"
)

// App websites (Node.js, Python, Go) run as a systemd service under the site's Linux user;
// Nginx proxies to the app's local port.

const appConfDir = "/etc/kitepanel/apps"

func appUnitName(domain string) string { return "kp-app-" + domain + ".service" }
func appUnitPath(domain string) string { return "/etc/systemd/system/" + appUnitName(domain) }
func appScript(domain string) string   { return appConfDir + "/" + domain + ".sh" }
func appEnvFile(domain string) string  { return appConfDir + "/" + domain + ".env" }

// appDir is where the app's code lives: the website folder itself when flat, else app/.
func appDir(s spec.Site) string {
	if s.Flat {
		return spec.SiteBase(s.Domain)
	}
	return spec.SiteBase(s.Domain) + "/app"
}

// runtimeBin returns the bin directory of the runtime a site uses.
func runtimeBin(s spec.Site) string { return runtimeBinFor(spec.RuntimeApp[s.Type], s.RuntimeVersion) }

// appEnv is the environment every app process (service and build) gets.
func appEnv(s spec.Site) []string {
	dir := appDir(s)
	// HOME and Go's folders go to the hidden data folder so a flat website stays clean.
	home := spec.SiteDataDir(s.Domain, s.Flat)
	path := []string{}
	switch s.Type {
	case "node":
		path = append(path, dir+"/node_modules/.bin")
	case "python":
		path = append(path, dir+"/.venv/bin")
	case "go":
		path = append(path, home+"/go/bin")
	}
	path = append(path, runtimeBin(s), "/usr/local/bin", "/usr/bin", "/bin")
	env := []string{
		"PATH=" + strings.Join(path, ":"),
		"HOME=" + home,
		"USER=" + s.User,
		"PORT=" + strconv.Itoa(s.AppPort),
		"HOST=127.0.0.1",
		"LANG=C.UTF-8",
	}
	switch s.Type {
	case "node":
		env = append(env, "NODE_ENV=production")
	case "python":
		env = append(env, "PYTHONUNBUFFERED=1")
	case "go":
		env = append(env, "GOPATH="+home+"/go", "GOCACHE="+home+"/.cache/go-build", "GOTOOLCHAIN=local")
	}
	return env
}

// RenderAppUnit builds the hardened systemd unit for an app website.
func RenderAppUnit(s spec.Site, logDir string) string {
	var b strings.Builder
	b.WriteString(managedHeader)
	fmt.Fprintf(&b, "[Unit]\nDescription=KitePanel app %s\nAfter=network.target\n\n[Service]\nType=simple\n", s.Domain)
	fmt.Fprintf(&b, "User=%[1]s\nGroup=%[1]s\nWorkingDirectory=%[2]s\n", s.User, appDir(s))
	for _, e := range appEnv(s) {
		fmt.Fprintf(&b, "Environment=%s\n", e)
	}
	fmt.Fprintf(&b, "EnvironmentFile=-%s\nExecStart=%s\n", appEnvFile(s.Domain), appScript(s.Domain))
	b.WriteString("Restart=on-failure\nRestartSec=3\nKillMode=mixed\nTimeoutStopSec=20\n")
	fmt.Fprintf(&b, "StandardOutput=append:%[1]s/app.log\nStandardError=append:%[1]s/app.log\n", logDir)
	b.WriteString("NoNewPrivileges=true\nPrivateTmp=true\nProtectSystem=full\nProtectHome=true\nProtectKernelTunables=true\nProtectKernelModules=true\nProtectControlGroups=true\nRestrictSUIDSGID=true\nLockPersonality=true\n")
	b.WriteString("\n[Install]\nWantedBy=multi-user.target\n")
	return b.String()
}

// RenderAppScript is the start script; the command runs as the site user, never as root.
func RenderAppScript(s spec.Site) string {
	return "#!/bin/sh\n" + managedHeader + "cd " + appDir(s) + " || exit 1\n" + s.AppCommand + "\n"
}

// RenderAppEnv writes user variables in systemd EnvironmentFile syntax (double-quoted, escaped).
func RenderAppEnv(env map[string]string) string {
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(managedHeader)
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`)
	for _, k := range keys {
		fmt.Fprintf(&b, "%s=\"%s\"\n", k, r.Replace(env[k]))
	}
	return b.String()
}

// shareWith lets a website's group use a root-owned file; other websites cannot read it.
func (e *Executor) shareWith(path, user string, mode os.FileMode) error {
	if e.DryRun {
		return nil
	}
	_, gid, err := lookupIDs(user)
	if err != nil {
		return err
	}
	if err := os.Chown(path, -1, gid); err != nil {
		return err
	}
	return os.Chmod(path, mode)
}

// openDir lets other users pass through a root-owned folder, without listing it. What is
// secret inside has its own mode.
func openDir(dir string) {
	if fi, err := os.Stat(dir); err == nil && fi.Mode().Perm()&0o011 != 0o011 {
		_ = os.Chmod(dir, fi.Mode().Perm()|0o011)
	}
}

// openStateDir creates the agent's state folder before anything makes it with a closed mode:
// nginx reads ACME challenges and error pages in it, website users their web server's config.
func openStateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o711); err != nil {
		return err
	}
	openDir(dir)
	return nil
}

var unitUserRe = regexp.MustCompile(`(?m)^User=(\S+)$`)

// fixConfigModes tightens and opens what older versions wrote with the wrong mode.
func fixConfigModes(apps, units, cron string) {
	openDir(filepath.Dir(apps)) // closed by the installer up to 0.28.0, so apps could not start
	if _, err := os.Stat(cron); err == nil {
		_ = os.Chmod(cron, 0o600) // commands may hold secrets
	}
	if _, err := os.Stat(apps); err != nil {
		return
	}
	_ = os.Chmod(apps, 0o711)
	e := NewExecutor(OSInfo{}, false, func(string) {})
	scripts, _ := filepath.Glob(apps + "/*.sh")
	for _, f := range scripts {
		unit, err := os.ReadFile(units + "/" + appUnitName(strings.TrimSuffix(filepath.Base(f), ".sh")))
		if m := unitUserRe.FindSubmatch(unit); err == nil && m != nil {
			if err := e.shareWith(f, string(m[1]), 0o750); err != nil {
				slog.Warn("app start script mode", "file", f, "err", err)
			}
		}
	}
}

// applyApp writes and (re)starts the service, or stops it when the site is disabled.
// sample writes the sample app (and builds the Go one) first.
func (e *Executor) applyApp(ctx context.Context, s spec.Site, p SitePaths, sample bool) error {
	if !e.DryRun && !fileExists(runtimeBin(s)) {
		return fmt.Errorf("%s %s is not installed: install it from the App Store", spec.RuntimeApp[s.Type], s.RuntimeVersion)
	}
	owner := s.User
	if err := e.mkdirOwned(appDir(s), 0o750, owner); err != nil {
		return err
	}
	openDir(filepath.Dir(appConfDir))
	if err := e.mkdirOwned(appConfDir, 0o711, "root"); err != nil {
		return err
	}
	if sample {
		for name, body := range sampleApp(s) {
			rel := strings.TrimPrefix(appDir(s)+"/"+name, p.Base+"/")
			if err := e.writeOwned(p.Base, rel, []byte(body), 0o644, owner); err != nil {
				return err
			}
		}
		// Only the Go sample needs compiling; other builds run once the user uploads code.
		if s.Type == "go" && s.AppBuild != "" {
			if err := e.AppBuild(ctx, s); err != nil {
				return err
			}
		}
	}
	if err := e.writeFile(appEnvFile(s.Domain), []byte(RenderAppEnv(s.Env)), 0o600); err != nil {
		return err
	}
	if err := e.writeFile(appScript(s.Domain), []byte(RenderAppScript(s)), 0o700); err != nil {
		return err
	}
	if err := e.shareWith(appScript(s.Domain), s.User, 0o750); err != nil {
		return err
	}
	if err := e.writeFile(appUnitPath(s.Domain), []byte(RenderAppUnit(s, p.LogDir)), 0o644); err != nil {
		return err
	}
	if err := e.cmd(ctx, "systemctl", "daemon-reload"); err != nil {
		return err
	}
	unit := appUnitName(s.Domain)
	if !s.Enabled {
		return e.cmd(ctx, "systemctl", "disable", "--now", unit)
	}
	if err := e.cmd(ctx, "systemctl", "enable", unit); err != nil {
		return err
	}
	if err := e.cmd(ctx, "systemctl", "restart", unit); err != nil {
		return errors.New("the app failed to start: check the App log")
	}
	return nil
}

// removeApp stops and deletes an app service (site deleted or switched to another type).
func (e *Executor) removeApp(ctx context.Context, domain string) {
	if !fileExists(appUnitPath(domain)) && !e.DryRun {
		return
	}
	_ = e.cmd(ctx, "systemctl", "disable", "--now", appUnitName(domain))
	for _, f := range []string{appUnitPath(domain), appScript(domain), appEnvFile(domain)} {
		_ = e.removeFile(f)
	}
	_ = e.cmd(ctx, "systemctl", "daemon-reload")
}

// AppControl starts, stops or restarts an app website.
func (e *Executor) AppControl(ctx context.Context, a spec.AppAction) error {
	if err := a.Validate(); err != nil {
		return err
	}
	if a.Site.IsCompose() {
		return e.ComposeControl(ctx, a.Site, a.Op)
	}
	unit := appUnitName(a.Site.Domain)
	if a.Site.UsesWeb() {
		unit = webUnitName(a.Site.Domain)
	}
	if err := e.cmd(ctx, "systemctl", a.Op, unit); err != nil {
		return fmt.Errorf("systemctl %s failed: check the App log", a.Op)
	}
	return nil
}

// AppBuild runs the site's build command as the site user with the app environment.
func (e *Executor) AppBuild(ctx context.Context, s spec.Site) error {
	s.Normalize()
	if err := s.Validate(); err != nil {
		return err
	}
	if !s.IsApp() || s.AppBuild == "" {
		return errors.New("this website has no build command")
	}
	env := appEnv(s)
	for k, v := range s.Env {
		env = append(env, k+"="+v)
	}
	e.Log("$ (as " + s.User + " in app/) " + s.AppBuild)
	if e.DryRun {
		return nil
	}
	// The user's variables (LD_PRELOAD…) must never reach a process that starts as root, as
	// runuser does: the shell is started directly with the site user's ids.
	cred, err := userCred(s.User)
	if err != nil {
		return err
	}
	if err := e.cmdEnvAs(ctx, env, cred, "/bin/sh", "-c", "cd "+appDir(s)+" && "+s.AppBuild); err != nil {
		return errors.New("build failed (see log)")
	}
	return nil
}

// sampleApp is a minimal "it works" app so a new website answers right away.
func sampleApp(s spec.Site) map[string]string {
	page := PlaceholderPage(s.Domain)
	switch s.Type {
	case "node":
		return map[string]string{"server.js": "// Sample app created by KitePanel: replace it with your own.\nconst http = require('http')\nconst page = " + strconv.Quote(page) + "\n" +
			"http.createServer((req, res) => {\n  res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' })\n  res.end(page)\n}).listen(process.env.PORT, '127.0.0.1')\n"}
	case "python":
		return map[string]string{"app.py": "# Sample app created by KitePanel: replace it with your own.\nimport os\nfrom http.server import BaseHTTPRequestHandler, HTTPServer\n\nPAGE = " + strconv.Quote(page) + ".encode()\n\n\n" +
			"class Handler(BaseHTTPRequestHandler):\n    def do_GET(self):\n        self.send_response(200)\n        self.send_header('Content-Type', 'text/html; charset=utf-8')\n        self.end_headers()\n        self.wfile.write(PAGE)\n\n\n" +
			"HTTPServer(('127.0.0.1', int(os.environ['PORT'])), Handler).serve_forever()\n"}
	case "go":
		return map[string]string{
			"go.mod": "module app\n\ngo " + s.RuntimeVersion + "\n",
			"main.go": "// Sample app created by KitePanel: replace it with your own.\npackage main\n\nimport (\n\t\"net/http\"\n\t\"os\"\n)\n\nconst page = " + strconv.Quote(page) + "\n\n" +
				"func main() {\n\thttp.HandleFunc(\"/\", func(w http.ResponseWriter, r *http.Request) {\n\t\tw.Header().Set(\"Content-Type\", \"text/html; charset=utf-8\")\n\t\tw.Write([]byte(page))\n\t})\n\thttp.ListenAndServe(\"127.0.0.1:\"+os.Getenv(\"PORT\"), nil)\n}\n",
		}
	}
	return nil
}

var logrotatePath = "/etc/logrotate.d/kitepanel" // tests point this elsewhere

// logrotateConf keeps website logs for days (one file a day; maxage also clears older ones after the setting shrinks).
// nginx is reloaded, not reopened: workers run as nginx and cannot enter the root-only log folders, so on a
// reopen they kept writing to the rotated file, and lost every line once it was compressed. A reload makes
// the master (root) open the new files for fresh workers.
func logrotateConf(days int) string {
	return managedHeader + `/var/log/kitepanel/sites/*/access.log /var/log/kitepanel/sites/*/error.log /var/log/kitepanel/sites/*/waf.log /var/log/kitepanel/sites/*/perf.log {
    daily
    rotate ` + strconv.Itoa(days) + `
    maxage ` + strconv.Itoa(days) + `
    missingok
    notifempty
    compress
    delaycompress
    sharedscripts
    postrotate
        systemctl reload nginx >/dev/null 2>&1 || nginx -s reload >/dev/null 2>&1 || true
    endscript
}

/var/log/kitepanel/sites/*/app.log /var/log/kitepanel/cron/*.log {
    weekly
    rotate 8
    maxsize 50M
    missingok
    notifempty
    compress
    copytruncate
}
`
}

var logrotateDaysRe = regexp.MustCompile(`(?m)^\s*rotate (\d+)$`)

// logDays is the retention in the current file, so a template change keeps the admin's choice.
func logDays() int {
	b, _ := os.ReadFile(logrotatePath)
	if m := logrotateDaysRe.FindSubmatch(b); m != nil {
		if n, _ := strconv.Atoi(string(m[1])); (spec.LogRetention{Days: n}).Validate() == nil {
			return n
		}
	}
	return spec.DefaultLogDays
}

// ensureLogrotate keeps KitePanel logs from filling the disk.
func (e *Executor) ensureLogrotate() error {
	return e.writeLogrotate(logDays())
}

func (e *Executor) writeLogrotate(days int) error {
	_, err := e.updateLogrotate(days)
	return err
}

// updateLogrotate writes the file if it differs and reports whether it did.
func (e *Executor) updateLogrotate(days int) (bool, error) {
	conf := logrotateConf(days)
	if b, err := os.ReadFile(logrotatePath); err == nil && string(b) == conf {
		return false, nil
	}
	return true, e.writeFile(logrotatePath, []byte(conf), 0o644)
}

// LogRetention applies the website log retention chosen in Settings.
func (e *Executor) LogRetention(ctx context.Context, l spec.LogRetention) error {
	if err := l.Validate(); err != nil {
		return err
	}
	// Minimal images lack logrotate: without it the logs are never rotated and fill the disk.
	if _, err := exec.LookPath("logrotate"); err != nil && !e.DryRun {
		e.Log("logrotate is not installed: installing it")
		if err := e.cmd(ctx, "apt-get", "update"); err != nil {
			return err
		}
		if err := e.cmd(ctx, "apt-get", "install", "-y", "--no-install-recommends", "logrotate"); err != nil {
			return err
		}
	}
	changed, err := e.updateLogrotate(l.Days)
	if err != nil {
		return err
	}
	if changed {
		// Workers left on a rotated file by the old reopen move to the live files now, not at the next rotation.
		_ = e.cmd(ctx, "systemctl", "reload", "nginx")
	}
	e.Log(fmt.Sprintf("website logs are now kept for %d days; older rotated logs are removed at the next daily rotation", l.Days))
	return nil
}
