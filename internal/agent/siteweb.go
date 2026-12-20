package agent

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kitepanel/kitepanel/internal/catalog"
	"github.com/kitepanel/kitepanel/internal/spec"
)

// A website that chose Apache or Caddy runs its own process of it behind nginx, as the
// website's Linux user: it can read nothing of other websites, and its config (also a custom
// one) is never run or tested as root.

const (
	webConfRoot = "/var/lib/kite-agent/web"
	webKeyFile  = "/var/lib/kite-agent/web.key"
	webTokenHdr = "X-KP-Token"
)

func webUnitName(domain string) string { return "kp-web-" + domain + ".service" }
func webUnitPath(domain string) string { return "/etc/systemd/system/" + webUnitName(domain) }
func webConfDir(domain string) string  { return webConfRoot + "/" + domain }
func webConfPath(domain string) string { return webConfDir(domain) + "/server.conf" }
func webRunDir(domain string) string   { return "kp-web-" + domain } // below /run

// webEngine is how one web server is started and tested with a config file.
type webEngine struct {
	bin  string
	run  func(conf string) []string
	test func(conf string) []string
	conf func(s spec.Site, p SitePaths, ssl bool) string
}

var webEngines = map[string]webEngine{
	"apache": {
		bin:  "/usr/sbin/apache2",
		run:  func(c string) []string { return []string{"-f", c, "-DFOREGROUND"} },
		test: func(c string) []string { return []string{"-t", "-f", c} },
		conf: renderApache,
	},
	"caddy": {
		bin:  "/usr/bin/caddy",
		run:  func(c string) []string { return []string{"run", "--adapter", "caddyfile", "--config", c} },
		test: func(c string) []string { return []string{"validate", "--adapter", "caddyfile", "--config", c} },
		conf: renderCaddy,
	},
}

var webKeyMu sync.Mutex

// webToken is the password nginx sends with every request to a website's own web server.
// Other local users (another website's PHP) could otherwise reach its port directly, past the
// WAF, password protection and maintenance mode. Each website has its own: its user may know it.
func webToken(domain string) string {
	webKeyMu.Lock()
	defer webKeyMu.Unlock()
	key, err := os.ReadFile(webKeyFile)
	if err != nil || len(key) < 32 {
		key = make([]byte, 32)
		_, _ = rand.Read(key)
		if os.WriteFile(webKeyFile, key, 0o600) != nil {
			return "" // dry-run as a normal user
		}
	}
	m := hmac.New(sha256.New, key)
	m.Write([]byte(domain))
	return hex.EncodeToString(m.Sum(nil))[:32]
}

// SiteWebConf is the config of a website's own web server: the user's own, or the generated one.
func SiteWebConf(s spec.Site, p SitePaths, ssl bool) string {
	if s.WebConf != "" {
		return s.WebConf
	}
	return webEngines[s.WebServer].conf(s, p, ssl)
}

// apacheModules cover what .htaccess files of common PHP apps use; all come with apache2.
var apacheModules = []string{"mpm_event", "authn_core", "authn_file", "authz_core", "authz_host", "authz_user", "auth_basic",
	"access_compat", "alias", "autoindex", "deflate", "dir", "env", "expires", "filter", "headers", "mime", "negotiation",
	"proxy", "proxy_fcgi", "proxy_http", "remoteip", "rewrite", "setenvif"}

func renderApache(s spec.Site, p SitePaths, ssl bool) string {
	var b strings.Builder
	root := docRootPath(s, p)
	scheme, port := "http", 80
	if ssl {
		scheme, port = "https", 443
	}
	b.WriteString(managedHeader)
	fmt.Fprintf(&b, "# Apache for %s. It runs as %s behind nginx.\n\nServerRoot /usr/lib/apache2\nDefaultRuntimeDir /run/%s\nPidFile /run/%[3]s/apache.pid\nListen 127.0.0.1:%d\n", s.Domain, s.User, webRunDir(s.Domain), s.WebPort)
	fmt.Fprintf(&b, "ServerName %s://%s:%d\nServerTokens Prod\nServerSignature Off\nTraceEnable Off\n", scheme, s.Domain, port)
	b.WriteString("LogLevel warn\nErrorLog \"||/bin/cat\"\n\n")
	for _, m := range apacheModules {
		fmt.Fprintf(&b, "LoadModule %s_module modules/mod_%[1]s.so\n", m)
	}
	fmt.Fprintf(&b, `
StartServers 1
ServerLimit 4
ThreadsPerChild 25
MaxRequestWorkers 100
MinSpareThreads 5
MaxSpareThreads 50
Timeout %[1]d
ProxyTimeout %[1]d
LimitRequestBody 0

TypesConfig /etc/mime.types
AccessFileName .htaccess
DirectoryIndex %[2]s

# The visitor's address and HTTPS as nginx saw them
RemoteIPHeader X-Real-IP
RemoteIPInternalProxy 127.0.0.1
SetEnvIf X-Forwarded-Proto "^https$" HTTPS=on

<Directory />
    AllowOverride None
    Require all denied
</Directory>

DocumentRoot "%[3]s"
<Directory "%[3]s">
    Options FollowSymLinks
    AllowOverride All
    Require all granted
`, fastcgiTimeout(s), map[bool]string{true: "index.php index.html", false: "index.html index.htm"}[s.Type == "php"], root)
	if s.Type == "php" {
		b.WriteString("    FallbackResource /index.php\n    CGIPassAuth On\n")
	}
	b.WriteString("</Directory>\n<FilesMatch \"^\\.ht\">\n    Require all denied\n</FilesMatch>\n")
	if s.Type == "php" {
		fmt.Fprintf(&b, `
# PHP %s through this website's own PHP-FPM pool
<FilesMatch "\.php$">
    SetHandler "proxy:unix:%s|fcgi://localhost"
</FilesMatch>
ProxyFCGISetEnvIf "true" REQUEST_SCHEME "%%{HTTP:X-Forwarded-Proto}"
ProxyFCGISetEnvIf "true" SERVER_PORT "%%{HTTP:X-Forwarded-Port}"
`, s.PHPVersion, p.FPMSock)
	}
	fmt.Fprintf(&b, "\n# Only nginx knows this token: requests that skip it (and the WAF) are refused\n<If \"%%{HTTP:%s} != '%s'\">\n    Require all denied\n</If>\nRequestHeader unset %[1]s\n", webTokenHdr, p.WebToken)
	return b.String()
}

func renderCaddy(s spec.Site, p SitePaths, _ bool) string {
	var b strings.Builder
	b.WriteString(managedHeader)
	// "route" keeps the order: the token check must come before anything answers.
	fmt.Fprintf(&b, `# Caddy for %s. It runs as %s behind nginx.
{
	admin off
	auto_https off
	persist_config off
	log {
		output stderr
		level WARN
	}
	servers {
		trusted_proxies static 127.0.0.1/32
		client_ip_headers X-Real-IP
	}
}

http://:%d {
	bind 127.0.0.1
	root * "%s"

	route {
		# Only nginx knows this token: requests that skip it (and the WAF) are refused
		@direct not header %s %s
		respond @direct 403
		request_header -%[5]s

`, s.Domain, s.User, s.WebPort, docRootPath(s, p), webTokenHdr, p.WebToken)
	if s.Type == "php" {
		b.WriteString(`		# Folders with an index.html, as relative links in it expect
		@folder {
			not path */
			file {path}/index.html
		}
		redir @folder {path}/{?query} 308

`)
		// Two blocks: PHP apps read HTTPS differently when it is empty, "off" or missing.
		for _, tls := range []bool{true, false} {
			open, env := "\t\t@tls header X-Forwarded-Proto https\n\t\thandle @tls {\n", "\t\t\t\tenv HTTPS on\n\t\t\t\tenv REQUEST_SCHEME https\n"
			if !tls {
				open, env = "\t\thandle {\n", ""
			}
			fmt.Fprintf(&b, `%s			# PHP %s through this website's own PHP-FPM pool
			php_fastcgi "unix/%s" {
				try_files {path} {path}/index.php {path}/index.html index.php
				resolve_root_symlink
				env REMOTE_ADDR {client_ip}
				env SERVER_PORT {header.X-Forwarded-Port}
%s				read_timeout %ds
				capture_stderr
			}
			file_server
		}
`, open, s.PHPVersion, p.FPMSock, env, fastcgiTimeout(s))
		}
	} else {
		b.WriteString("\t\tfile_server {\n\t\t\tindex index.html index.htm\n\t\t}\n")
	}
	b.WriteString("\t}\n}\n")
	return b.String()
}

// RenderWebUnit is the systemd unit of a website's own web server.
func RenderWebUnit(s spec.Site, logDir string) string {
	w := webEngines[s.WebServer]
	var b strings.Builder
	b.WriteString(managedHeader)
	fmt.Fprintf(&b, "[Unit]\nDescription=KitePanel %s for %s\nAfter=network.target\n\n[Service]\nType=simple\n", spec.WebServers[s.WebServer], s.Domain)
	fmt.Fprintf(&b, "User=%[1]s\nGroup=%[1]s\nRuntimeDirectory=%[2]s\nRuntimeDirectoryMode=0700\nEnvironment=HOME=/run/%[2]s\nEnvironment=LANG=C.UTF-8\n", s.User, webRunDir(s.Domain))
	fmt.Fprintf(&b, "ExecStart=%s %s\n", w.bin, strings.Join(w.run(webConfPath(s.Domain)), " "))
	b.WriteString("Restart=on-failure\nRestartSec=3\nKillMode=mixed\nTimeoutStopSec=20\nLimitNOFILE=65536\n")
	fmt.Fprintf(&b, "StandardOutput=append:%[1]s/app.log\nStandardError=append:%[1]s/app.log\n", logDir)
	b.WriteString("NoNewPrivileges=true\nPrivateTmp=true\nProtectSystem=full\nProtectHome=true\nProtectKernelTunables=true\nProtectKernelModules=true\nProtectControlGroups=true\nRestrictSUIDSGID=true\nLockPersonality=true\n")
	b.WriteString("\n[Install]\nWantedBy=multi-user.target\n")
	return b.String()
}

// webProxy sends a website's requests to its own web server (nginx server-level lines).
func webProxy(b *strings.Builder, s spec.Site, p SitePaths, pages bool) {
	if s.Type == "php" && s.Preset == "wordpress" {
		// With /… after it too: this server would still run the file.
		b.WriteString("    location ~ ^/xmlrpc\\.php(/|$) {\n        deny all;\n    }\n")
	}
	intercept := ""
	if pages && s.Type == "static" { // as when nginx serves the files itself
		intercept = "        proxy_intercept_errors on;\n"
	}
	t := fastcgiTimeout(s) + 5 // the web server gives up first and answers itself
	fmt.Fprintf(b, `    location / {
        proxy_pass http://127.0.0.1:%d;
        proxy_http_version 1.1;
        proxy_set_header Host $http_host;
        proxy_set_header Connection "";
        proxy_set_header Proxy "";
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_set_header X-Forwarded-Port $server_port;
        proxy_set_header %s "%s";
        proxy_read_timeout %ds;
        proxy_send_timeout %ds;
%s    }
`, s.WebPort, webTokenHdr, p.WebToken, t, t, intercept)
}

// vhostMode keeps a config with a token from other local users; nginx reads it as root.
func vhostMode(s spec.Site) os.FileMode {
	if s.UsesWeb() {
		return 0o600
	}
	return 0o644
}

// checkWeb reports a web server that is chosen but not installed.
func checkWeb(s spec.Site) error {
	if s.UsesWeb() && !fileExists(webEngines[s.WebServer].bin) {
		return fmt.Errorf("%s is not installed: install it from the App Store", spec.WebServers[s.WebServer])
	}
	return nil
}

// applyWeb writes the config and unit of a website's own web server and (re)starts it when
// something changed. The previous ones come back if the new ones do not work.
func (e *Executor) applyWeb(ctx context.Context, s spec.Site, p SitePaths, ssl bool) error {
	if !s.UsesWeb() {
		return nil
	}
	conf, unit := webConfPath(s.Domain), webUnitPath(s.Domain)
	if !s.Enabled {
		if fileExists(unit) {
			return e.cmd(ctx, "systemctl", "disable", "--now", webUnitName(s.Domain))
		}
		return nil
	}
	if p.WebToken == "" && !e.DryRun { // an empty one would let everybody in
		return errors.New("could not create the key for the website's web server")
	}
	for _, d := range []string{webConfRoot, webConfDir(s.Domain)} {
		if err := e.mkdirOwned(d, 0o755, "root"); err != nil {
			return err
		}
	}
	newConf, newUnit := []byte(SiteWebConf(s, p, ssl)), []byte(RenderWebUnit(s, p.LogDir))
	oldConf, confErr := os.ReadFile(conf)
	oldUnit, unitErr := os.ReadFile(unit)
	if !e.DryRun && bytes.Equal(oldConf, newConf) && bytes.Equal(oldUnit, newUnit) {
		if a, en := serviceState(ctx, webUnitName(s.Domain)); a == "active" && en == "enabled" {
			return nil
		}
	}
	if err := e.installWebConf(ctx, s, conf, newConf); err != nil {
		return err
	}
	err := e.writeFile(unit, newUnit, 0o644)
	if err == nil {
		err = e.startWeb(ctx, s)
	}
	if err == nil || e.DryRun {
		return err
	}
	e.logAppTail(p.LogDir)
	if confErr != nil || unitErr != nil { // it had none: the website keeps its former server
		e.removeWeb(ctx, s.Domain)
		return err
	}
	e.Log("restoring the previous web server config")
	_ = writeGroupFile(conf, oldConf, s.User)
	_ = e.writeFile(unit, oldUnit, 0o644)
	_ = e.cmd(ctx, "systemctl", "daemon-reload")
	_ = e.cmd(ctx, "systemctl", "restart", webUnitName(s.Domain))
	return err
}

// installWebConf tests the new config as the website's user, then puts it in place.
func (e *Executor) installWebConf(ctx context.Context, s spec.Site, path string, data []byte) error {
	e.Log(fmt.Sprintf("write %s (%d bytes)", path, len(data)))
	w := webEngines[s.WebServer]
	tmp := path + ".new"
	args := w.test(tmp)
	e.Log("$ (as " + s.User + ") " + w.bin + " " + strings.Join(args, " "))
	if e.DryRun {
		for _, l := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
			e.Log("  " + l)
		}
		return nil
	}
	cred, err := userCred(s.User)
	if err != nil {
		return err
	}
	if err := writeGroupFile(tmp, data, s.User); err != nil {
		return err
	}
	// Both look for a home folder; nothing is kept there.
	home, err := os.MkdirTemp("", "kp-webtest-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(home)
	_ = os.Chown(home, int(cred.Uid), int(cred.Gid))
	undo, err := makeRunDir("/run/"+webRunDir(s.Domain), int(cred.Uid), int(cred.Gid))
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := e.cmdEnvAs(ctx, []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "HOME=" + home, "LANG=C.UTF-8"}, cred, w.bin, args...); err != nil {
		_ = os.Remove(tmp)
		undo()
		return fmt.Errorf("the %s config is not valid, so nothing was changed: the job log shows why", spec.WebServers[s.WebServer])
	}
	return os.Rename(tmp, path)
}

// makeRunDir creates a web server's folder below /run: Apache refuses a config that names a
// missing one, and systemd has it only while the unit runs (it takes this one over at the start).
// undo removes it again if it is new.
func makeRunDir(dir string, uid, gid int) (undo func(), err error) {
	if err := os.Mkdir(dir, 0o700); os.IsExist(err) {
		return func() {}, nil
	} else if err != nil {
		return nil, err
	}
	if err := os.Chown(dir, uid, gid); err != nil {
		_ = os.Remove(dir)
		return nil, err
	}
	return func() { _ = os.Remove(dir) }, nil
}

// writeGroupFile writes a root-owned file only root and the website's user can read.
func writeGroupFile(path string, data []byte, siteUser string) error {
	_, gid, err := lookupIDs(siteUser)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o640); err != nil {
		return err
	}
	if err := errors.Join(os.Chmod(tmp, 0o640), os.Chown(tmp, 0, gid)); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

func (e *Executor) startWeb(ctx context.Context, s spec.Site) error {
	unit, name := webUnitName(s.Domain), spec.WebServers[s.WebServer]
	if err := e.cmd(ctx, "systemctl", "daemon-reload"); err != nil {
		return err
	}
	if err := e.cmd(ctx, "systemctl", "enable", unit); err != nil {
		return err
	}
	if err := e.cmd(ctx, "systemctl", "stop", unit); err != nil {
		return err
	}
	if e.DryRun {
		return e.cmd(ctx, "systemctl", "start", unit)
	}
	if portOpen(s.WebPort) {
		return fmt.Errorf("port %d on 127.0.0.1 is used by another program: choose Nginx, save, then choose %s again to get another port", s.WebPort, name)
	}
	if err := e.cmd(ctx, "systemctl", "start", unit); err != nil {
		return fmt.Errorf("%s did not start", name)
	}
	for range 50 {
		if portOpen(s.WebPort) {
			if a, _ := serviceState(ctx, unit); a == "active" {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	return fmt.Errorf("%s did not start: the job log shows why", name)
}

func portOpen(port int) bool {
	c, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(port), time.Second)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

// logAppTail shows the end of the website's app log, where the web server says what is wrong.
func (e *Executor) logAppTail(logDir string) {
	if text, err := tailFile(logDir+"/app.log", 15, 64*1024); err == nil {
		for _, l := range tail(text, 15) {
			e.Log("  " + l)
		}
	}
}

// removeWeb stops and deletes a website's own web server.
func (e *Executor) removeWeb(ctx context.Context, domain string) {
	if !fileExists(webUnitPath(domain)) && !fileExists(webConfDir(domain)) {
		return
	}
	_ = e.cmd(ctx, "systemctl", "disable", "--now", webUnitName(domain))
	_ = e.removeFile(webUnitPath(domain))
	if dir := webConfDir(domain); spec.ValidDomain(domain) && fileExists(dir) {
		e.Log("remove -r " + dir)
		if !e.DryRun {
			_ = os.RemoveAll(dir)
		}
	}
	_ = e.cmd(ctx, "systemctl", "daemon-reload")
}

// restartWebs loads an updated Apache or Caddy into the websites that run it.
func (e *Executor) restartWebs(ctx context.Context, engine string) {
	w, ok := webEngines[engine]
	if !ok {
		return
	}
	units, _ := filepath.Glob(webUnitPath("*"))
	for _, u := range units {
		if b, err := os.ReadFile(u); err == nil && bytes.Contains(b, []byte("\nExecStart="+w.bin+" ")) {
			_ = e.cmd(ctx, "systemctl", "try-restart", filepath.Base(u))
		}
	}
}

// standaloneWeb names a web server of the App Store that still runs on its own (installed by
// an older version, which did not run it per website) and so holds ports 80 and 443.
func standaloneWeb(ctx context.Context) string {
	for _, app := range catalog.Default.Apps {
		if !app.PerSite {
			continue
		}
		for _, u := range unitStates(ctx, []string{app.Service}) {
			if u.running() && !u.orphan() { // stopOrphans stops a removed one
				return app.Name
			}
		}
	}
	return ""
}
