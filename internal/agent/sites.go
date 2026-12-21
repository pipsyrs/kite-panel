package agent

import (
	"bufio"
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kitepanel/kitepanel/internal/spec"
)

const (
	nginxConfDir  = "/etc/nginx/conf.d"
	nginxMapsConf = nginxConfDir + "/kitepanel-00-maps.conf"
)

// ensureNginxMaps brings the shared http-level file up to date when the agent starts, so
// existing websites get fixes to it (such as the symlink rule) without being saved again.
// The old file comes back if nginx rejects the new one.
func ensureNginxMaps(ctx context.Context) {
	old, err := os.ReadFile(nginxMapsConf)
	if err != nil || string(old) == NginxMaps {
		return // no website yet (written with the first one), or already current
	}
	if os.WriteFile(nginxMapsConf, []byte(NginxMaps), 0o644) != nil {
		return
	}
	if out, err := output(ctx, "nginx", "-t"); err != nil {
		_ = os.WriteFile(nginxMapsConf, old, 0o644)
		slog.Warn("nginx rejected the shared config update; kept the old one", "err", strings.TrimSpace(out))
		return
	}
	_, _ = output(ctx, "systemctl", "reload", "nginx")
}

var userNameRe = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)

func vhostPath(domain string) string { return nginxConfDir + "/kp-" + domain + ".conf" }

func poolPath(version, domain string) string {
	return "/etc/php/" + version + "/fpm/pool.d/kp-" + domain + ".conf"
}

// nginxUser reads the worker user from nginx.conf (nginx.org packages use "nginx", Debian "www-data").
func nginxUser() string {
	f, err := os.Open("/etc/nginx/nginx.conf")
	if err != nil {
		return "www-data"
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fs := strings.Fields(strings.TrimSuffix(strings.TrimSpace(sc.Text()), ";"))
		if len(fs) >= 2 && fs[0] == "user" && userNameRe.MatchString(fs[1]) {
			return fs[1]
		}
	}
	return "www-data"
}

// SiteApply creates or updates everything a website needs; with issue=true it also obtains
// a Let's Encrypt certificate first. Returns {"ssl_expires_at": unix} when a certificate exists.
func (e *Executor) SiteApply(ctx context.Context, s spec.Site, issue bool) (json.RawMessage, error) {
	s.Normalize()
	if err := s.Validate(); err != nil {
		return nil, err
	}
	p := SitePathsFor(s)
	if !e.DryRun {
		if _, err := exec.LookPath("nginx"); err != nil {
			return nil, errors.New("nginx is not installed: install it from the App Store")
		}
		if s.Type == "php" {
			if _, err := os.Stat("/usr/sbin/php-fpm" + s.PHPVersion); err != nil {
				return nil, fmt.Errorf("PHP %s is not installed: install it from the App Store", s.PHPVersion)
			}
		}
		if err := checkNginx(); err != nil {
			return nil, err
		}
		if err := checkWeb(s); err != nil {
			return nil, err
		}
		if issue {
			if _, err := exec.LookPath("certbot"); err != nil {
				return nil, errors.New("certbot is not installed: install it from the App Store")
			}
		}
	}
	nu := nginxUser()
	home := p.Base
	if p.Flat {
		home = p.Data // shell history and dotfiles stay out of the website folder
	}
	if err := e.ensureSiteUser(ctx, s.User, home, nu); err != nil {
		return nil, err
	}
	e.applyDockerAccess(ctx, s)
	fresh := !fileExists(p.Base)
	if err := e.ensureSiteDirs(s, p); err != nil {
		return nil, err
	}
	// The starter page is asked for only when the website is created; the folder may already
	// exist (files kept from a deleted website), so only an index file of the user's stops it.
	if s.StarterPage && (s.Type == "php" || s.Type == "static") && docRoot(s) == "." {
		if fileExists(p.Base+"/index.html") || fileExists(p.Base+"/index.php") {
			e.Log("starter page skipped: the website folder already has an index file")
		} else if err := e.writeStarterPage(s, p); err != nil {
			return nil, err
		}
	}
	if s.IsApp() {
		// Flat websites get the sample app only when asked; older ones when app/ is new.
		sample := fresh && s.StarterPage
		if !s.Flat {
			sample = fresh || !fileExists(appDir(s))
		}
		if err := e.applyApp(ctx, s, p, sample); err != nil {
			return nil, err
		}
	} else {
		e.removeApp(ctx, s.Domain)
	}
	if s.IsCompose() {
		if err := e.applyCompose(ctx, s, p, s.StarterPage); err != nil {
			return nil, err
		}
	} else {
		e.removeCompose(ctx, s.Domain)
	}
	if err := e.writeFile(nginxMapsConf, []byte(NginxMaps), 0o644); err != nil {
		return nil, err
	}
	if err := e.applyPool(ctx, s, p, nu); err != nil {
		return nil, err
	}

	certOK := e.DryRun || fileExists(p.CertDir+"/fullchain.pem")
	// Before the vhost sends it requests; again once a certificate is there.
	if err := e.applyWeb(ctx, s, p, s.SSL && certOK); err != nil {
		return nil, err
	}
	if issue {
		// Make sure the challenge path is served (keeping HTTPS if a certificate already exists).
		if err := e.applyVhost(ctx, s, p, s.SSL && certOK); err != nil {
			return nil, err
		}
		if err := e.issueCert(ctx, s, p); err != nil {
			return nil, err
		}
		certOK = true
		if err := e.applyWeb(ctx, s, p, s.SSL); err != nil {
			return nil, err
		}
	}
	if s.SSL && !certOK {
		return nil, errors.New("no certificate for this domain yet: issue SSL first")
	}
	if err := e.applyVhost(ctx, s, p, s.SSL && certOK); err != nil {
		return nil, err
	}
	if !s.UsesWeb() { // after the vhost: nginx no longer sends it requests
		e.removeWeb(ctx, s.Domain)
	}
	out := map[string]any{}
	if exp := certExpiry(p.CertDir + "/cert.pem"); exp > 0 {
		out["ssl_expires_at"] = exp
	} else if e.DryRun && (issue || s.SSL) {
		out["ssl_expires_at"] = time.Now().AddDate(0, 0, 90).Unix()
	}
	b, _ := json.Marshal(out)
	return b, nil
}

// dockerMember returns the docker group id when u belongs to it.
func dockerMember(u *user.User) (uint32, bool) {
	g, err := user.LookupGroup("docker")
	if err != nil {
		return 0, false
	}
	ids, _ := u.GroupIds()
	if !slices.Contains(ids, g.Gid) {
		return 0, false
	}
	n, err := strconv.ParseUint(g.Gid, 10, 32)
	return uint32(n), err == nil && n != 0
}

// applyDockerAccess adds the website user to the docker group, or takes it out.
// Docker access is root access to the server, so it is off unless a Docker admin turned it on.
func (e *Executor) applyDockerAccess(ctx context.Context, s spec.Site) {
	if _, err := user.LookupGroup("docker"); err != nil {
		if s.DockerAccess {
			e.Log("Docker is not installed: Docker access applies once it is installed and the website is saved again")
		}
		return
	}
	member := false
	if u, err := user.Lookup(s.User); err == nil {
		_, member = dockerMember(u)
	}
	switch {
	case s.DockerAccess && (!member || e.DryRun):
		if err := e.cmd(ctx, "gpasswd", "-a", s.User, "docker"); err != nil {
			e.Log("could not give " + s.User + " Docker access: " + err.Error())
		}
	case !s.DockerAccess && member:
		if err := e.cmd(ctx, "gpasswd", "-d", s.User, "docker"); err != nil {
			e.Log("could not remove Docker access of " + s.User + ": " + err.Error())
		}
	}
}

func (e *Executor) ensureSiteUser(ctx context.Context, name, home, nginxUser string) error {
	if u, err := user.Lookup(name); err != nil {
		// userdel keeps a group that still has members (nginx): reuse it.
		group := []string{"--user-group"}
		if _, err := user.LookupGroup(name); err == nil {
			group = []string{"--gid", name}
		}
		args := append([]string{"--system"}, group...)
		args = append(args, "--home-dir", home, "--no-create-home", "--shell", "/usr/sbin/nologin", name)
		if err := e.cmd(ctx, "useradd", args...); err != nil {
			return err
		}
	} else if u.HomeDir != home {
		// Best effort: usermod refuses while the user runs processes (an app); the next save retries.
		if err := e.cmd(ctx, "usermod", "--home", home, name); err != nil {
			e.Log("home folder of " + name + " not changed: " + err.Error())
		}
	}
	// Let nginx read the site's files through group membership (home is 0750).
	return e.cmd(ctx, "usermod", "-aG", name, nginxUser)
}

func (e *Executor) ensureSiteDirs(s spec.Site, p SitePaths) error {
	owner := s.User
	dirs := []struct {
		path  string
		mode  os.FileMode
		owner string
	}{
		{spec.WebRoot, 0o755, "root"}, {spec.SiteLogRoot, 0o750, "root"},
		{p.Base, 0o750, owner}, {p.LogDir, 0o750, "root"}, {p.ACME, 0o755, "root"},
	}
	if p.Flat {
		if err := e.ensureSiteData(s.Domain, owner); err != nil {
			return err
		}
	} else {
		dirs = append(dirs, []struct {
			path  string
			mode  os.FileMode
			owner string
		}{{p.Data + "/logs", 0o750, owner}, {p.Data + "/tmp", 0o700, owner}}...)
		dirs = append(dirs, struct {
			path  string
			mode  os.FileMode
			owner string
		}{p.Base + "/public", 0o755, owner})
	}
	// A flat website's folder stays empty: the panel's data is in /www/sitedata/<domain>.
	for _, d := range dirs {
		if err := e.mkdirOwned(d.path, d.mode, d.owner); err != nil {
			return err
		}
	}
	return e.ensureLogrotate()
}

// ensureSiteData creates a flat website's data folder, moving the .kp folder of
// 0.11.0-0.11.1 there first so the website folder is left empty.
func (e *Executor) ensureSiteData(domain, owner string) error {
	data := spec.SiteDataDir(domain, true)
	if err := e.mkdirOwned(spec.SiteDataRoot, 0o711, "root"); err != nil {
		return err
	}
	old := spec.SiteBase(domain) + "/" + spec.FlatDataDir
	// Lstat: a symlink named .kp is the user's, not ours.
	if fi, err := os.Lstat(old); err == nil && fi.IsDir() && !fileExists(data) {
		e.Log("move " + old + " to " + data)
		if !e.DryRun {
			if err := os.Rename(old, data); err != nil {
				e.Log("not moved: " + err.Error())
			} else if fi, err := os.Lstat(data); err == nil && !fi.IsDir() {
				// Swapped by the website user after the check: never use it as our folder.
				if err := os.Remove(data); err != nil {
					return err
				}
			}
		}
	}
	for _, d := range []struct {
		path string
		mode os.FileMode
	}{{data, 0o750}, {data + "/logs", 0o750}, {data + "/tmp", 0o700}} {
		if err := e.mkdirOwned(d.path, d.mode, owner); err != nil {
			return err
		}
	}
	return nil
}

// writeStarterPage puts index.html in a new website's folder to show that it works.
func (e *Executor) writeStarterPage(s spec.Site, p SitePaths) error {
	return e.writeOwned(p.Base, "index.html", []byte(PlaceholderPage(s.Domain)), 0o644, s.User)
}

// applyPool writes the site's PHP-FPM pool (or removes it) and drops pools left in other PHP versions.
func (e *Executor) applyPool(ctx context.Context, s spec.Site, p SitePaths, nginxUser string) error {
	stale, _ := filepath.Glob("/etc/php/*/fpm/pool.d/kp-" + s.Domain + ".conf")
	for _, f := range stale {
		v := filepath.Base(filepath.Dir(filepath.Dir(filepath.Dir(f))))
		if s.Type == "php" && v == s.PHPVersion {
			continue
		}
		if err := e.removeFile(f); err != nil {
			return err
		}
		_ = e.cmd(ctx, "systemctl", "reload", "php"+v+"-fpm")
	}
	if s.Type != "php" {
		return nil
	}
	path := poolPath(s.PHPVersion, s.Domain)
	return e.applyFPM(ctx, s.PHPVersion, path, []byte(RenderFPMPool(s, p, nginxUser)), "reload")
}

// fpmGrace is how long a reload lets running requests finish. All websites of a PHP version
// share the reload, and new requests wait meanwhile, so one slow page must not hold it up long.
const fpmGrace = 5 * time.Second

var fpmGraceRe = regexp.MustCompile(`(?m)^\s*process_control_timeout\s*=`)

// applyFPM installs a pool and returns when PHP-FPM runs with it.
func (e *Executor) applyFPM(ctx context.Context, version, path string, data []byte, reload string) error {
	// Without it a reload cuts every running request of every website: visitors get a 502.
	dir := "/etc/php/" + version + "/fpm"
	main, _ := os.ReadFile(dir + "/php-fpm.conf")
	global := dir + "/pool.d/kp-global.conf"
	switch own := fpmGraceRe.Match(main); { // the admin's own value in php-fpm.conf wins
	case own:
		if err := e.removeFile(global); err != nil && !os.IsNotExist(err) {
			return err
		}
	case !fileExists(global):
		conf := iniHeader + fmt.Sprintf("[global]\nprocess_control_timeout = %ds\n", int(fpmGrace.Seconds()))
		if err := e.writeFile(global, []byte(conf), 0o644); err != nil {
			return err
		}
	}
	pid := "/run/php/php" + version + "-fpm.pid"
	before, _ := os.Stat(pid)
	if err := e.withRollback(ctx, path, data, 0o644, []string{"php-fpm" + version, "-t"}, []string{"systemctl", reload, "php" + version + "-fpm"}); err != nil {
		return err
	}
	if before != nil && !e.DryRun {
		waitRewritten(ctx, pid, before, 2*fpmGrace+2*time.Second)
	}
	return nil
}

// waitRewritten waits until a file is written anew: systemctl returns before PHP-FPM has
// reloaded, and PHP-FPM writes its pid file again when it has.
func waitRewritten(ctx context.Context, path string, before os.FileInfo, limit time.Duration) bool {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	for {
		if now, err := os.Stat(path); err == nil && now.Size() > 0 && !now.ModTime().Equal(before.ModTime()) {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func (e *Executor) applyVhost(ctx context.Context, s spec.Site, p SitePaths, withSSL bool) error {
	if err := e.ensureErrorPages(s, p); err != nil {
		return err
	}
	if err := e.ensureDocRoot(ctx, s, p); err != nil {
		return err
	}
	if err := e.applyHtpasswd(s); err != nil {
		return err
	}
	conf := SiteVhost(s, p, withSSL)
	undo, err := e.writeSnippet(s)
	if err != nil {
		return err
	}
	if err := e.withRollback(ctx, vhostPath(s.Domain), []byte(conf), vhostMode(s), []string{"nginx", "-t"}, []string{"systemctl", "reload", "nginx"}); err != nil {
		undo()
		if s.NginxSnippet != "" && s.NginxConf == "" {
			return fmt.Errorf("%w: check the nginx snippet", err)
		}
		return err
	}
	return nil
}

// writeSnippet writes (or removes) the website's nginx snippet before its server blocks are
// tested; undo puts the previous one back when the test fails.
func (e *Executor) writeSnippet(s spec.Site) (undo func(), err error) {
	path := snippetPath(s.Domain)
	prev, prevErr := os.ReadFile(path)
	undo = func() {
		if e.DryRun {
			return
		}
		if prevErr == nil {
			_ = os.WriteFile(path, prev, 0o640)
		} else {
			_ = os.Remove(path)
		}
	}
	if s.NginxSnippet == "" {
		if prevErr == nil {
			err = e.removeFile(path)
		}
		return undo, err
	}
	body := managedHeader + "# Snippet of " + s.Domain + ", included by its server blocks.\n" + strings.TrimRight(s.NginxSnippet, "\n") + "\n"
	return undo, e.writeFile(path, []byte(body), 0o640)
}

// withRollback writes a config file, validates it and applies it; on failure the previous
// content is restored so a bad change never leaves the service broken.
func (e *Executor) withRollback(ctx context.Context, path string, data []byte, mode os.FileMode, test, apply []string) error {
	if e.DryRun {
		e.Log("--- " + path + " ---")
		for _, l := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
			e.Log(l)
		}
		e.Log("--- end ---")
	}
	prev, prevErr := os.ReadFile(path)
	if err := e.writeFile(path, data, mode); err != nil {
		return err
	}
	restore := func() {
		if e.DryRun {
			return
		}
		if prevErr == nil {
			_ = os.WriteFile(path, prev, mode)
		} else {
			_ = os.Remove(path)
		}
	}
	if len(test) > 0 {
		if err := e.cmd(ctx, test[0], test[1:]...); err != nil {
			e.logFPMReason(ctx, test[0])
			restore()
			return fmt.Errorf("configuration test failed, previous config restored (%s)", strings.Join(test, " "))
		}
	}
	if len(apply) > 0 {
		if err := e.cmd(ctx, apply[0], apply[1:]...); err != nil {
			if apply[0] == "systemctl" {
				e.logJournal(ctx, apply[len(apply)-1])
			}
			restore()
			_ = e.cmd(ctx, apply[0], apply[1:]...)
			return fmt.Errorf("%s failed, previous config restored", strings.Join(apply, " "))
		}
	}
	return nil
}

// logFPMReason re-runs the PHP-FPM test with errors sent to stderr, so the job log shows the
// cause: "php-fpm -t" alone prints only "FPM initialization failed".
func (e *Executor) logFPMReason(ctx context.Context, bin string) {
	v, ok := strings.CutPrefix(bin, "php-fpm")
	if !ok || v == "" || e.DryRun {
		return
	}
	dir, err := os.MkdirTemp("", "kp-fpmtest-")
	if err != nil {
		return
	}
	defer os.RemoveAll(dir)
	conf := "[global]\nerror_log = /proc/self/fd/2\ninclude = /etc/php/" + v + "/fpm/pool.d/*.conf\n"
	if os.WriteFile(dir+"/fpm.conf", []byte(conf), 0o600) != nil {
		return
	}
	_ = e.cmd(ctx, bin, "-t", "-y", dir+"/fpm.conf")
}

// dnsCredDir holds certbot DNS plugin credentials (root only); renewals read them again.
const dnsCredDir = "/etc/letsencrypt/kitepanel-dns"

// dnsChallenge installs the provider's certbot plugin and writes its credentials file.
func (e *Executor) dnsChallenge(ctx context.Context, s spec.Site) ([]string, error) {
	if err := s.DNS.Validate(); err != nil {
		return nil, err
	}
	prov := s.DNS.Provider
	pkg := "python3-certbot-dns-" + prov
	if _, ok := dpkgInstalledSet(ctx)[pkg]; !ok {
		if err := e.cmd(ctx, "apt-get", "install", "-y", "-q", pkg); err != nil {
			return nil, fmt.Errorf("could not install %s", pkg)
		}
	}
	plug := spec.DNSPlugins[prov]
	key := plug.TokenKey
	cred := dnsCredDir + "/" + s.Domain + ".ini"
	e.Log("write " + cred + " (API token, 0600)")
	if !e.DryRun {
		if err := os.MkdirAll(dnsCredDir, 0o700); err != nil {
			return nil, err
		}
		if err := os.WriteFile(cred+".tmp", []byte("# Managed by KitePanel.\n"+key+" = "+s.DNS.Token+"\n"), 0o600); err != nil {
			return nil, err
		}
		if err := os.Rename(cred+".tmp", cred); err != nil {
			return nil, err
		}
	}
	return []string{"--dns-" + prov, "--dns-" + prov + "-credentials", cred, "--dns-" + prov + "-propagation-seconds", strconv.Itoa(plug.Propagation)}, nil
}

func (e *Executor) issueCert(ctx context.Context, s spec.Site, p SitePaths) error {
	auth := []string{"--webroot", "-w", p.ACME}
	if s.DNS != nil {
		a, err := e.dnsChallenge(ctx, s)
		if err != nil {
			return err
		}
		auth = a
	} else if s.Wildcard {
		return errors.New("wildcard certificates need the DNS challenge")
	}
	args := append([]string{"certonly"}, auth...)
	args = append(args, "--cert-name", s.Domain, "--non-interactive", "--agree-tos",
		"--keep-until-expiring", "--expand", "--deploy-hook", "systemctl reload nginx")
	if s.Email != "" {
		args = append(args, "-m", s.Email)
	} else {
		args = append(args, "--register-unsafely-without-email")
	}
	for _, n := range s.Names() {
		args = append(args, "-d", n)
	}
	if err := e.cmd(ctx, "certbot", args...); err != nil {
		if s.DNS != nil {
			return errors.New("certificate request failed: check that the API token can edit DNS records of " + s.Domain)
		}
		return errors.New("certificate request failed: check that every domain points to this server and port 80 is reachable")
	}
	return nil
}

// etcRoot is where certbot and other services keep their settings; tests point it elsewhere.
var etcRoot = "/etc"

// removeCert deletes a deleted website's certificate and DNS API token: it could no longer be
// renewed, and the token can edit the whole zone. A certificate made outside KitePanel, or that
// another service (mail, the panel itself) uses too, stays.
func (e *Executor) removeCert(ctx context.Context, domain string) {
	conf, _ := os.ReadFile(etcRoot + "/letsencrypt/renewal/" + domain + ".conf")
	if !strings.Contains(string(conf), dnsCredDir+"/") && !strings.Contains(string(conf), spec.ACMERoot) && !e.DryRun {
		return
	}
	if used, _ := output(ctx, "grep", "-rlsF", "--exclude-dir=letsencrypt", "/etc/letsencrypt/live/"+domain+"/", etcRoot); strings.TrimSpace(used) != "" && !e.DryRun {
		e.Log("certificate kept, it is also used in: " + strings.Join(strings.Fields(used), ", "))
		return
	}
	if err := e.cmd(ctx, "certbot", "delete", "--cert-name", domain, "--non-interactive"); err != nil {
		e.Log("certificate not removed: " + err.Error())
	}
	_ = e.removeFile(dnsCredDir + "/" + domain + ".ini")
}

// SiteDelete removes the vhost and pool; with deleteFiles also the files, logs and Linux user.
func (e *Executor) SiteDelete(ctx context.Context, d spec.SiteDelete) error {
	s := d.Site
	s.Normalize()
	if err := s.Validate(); err != nil {
		return err
	}
	p := SitePathsFor(s)
	e.removeApp(ctx, s.Domain)
	e.removeCompose(ctx, s.Domain)
	// A stale WAF file would be included by a future site with this name.
	_ = e.removeFile(wafSiteConf(s.Domain))
	_ = e.removeErrorPages(filepath.Dir(p.Errors), s.Domain)
	_ = e.removeFile(htpasswdPath(s.Domain))
	e.removeDeployKey(s.Domain)
	if err := e.removeFile(vhostPath(s.Domain)); err != nil {
		return err
	}
	_ = e.removeFile(snippetPath(s.Domain)) // after the server blocks that include it
	_ = e.cmd(ctx, "systemctl", "reload", "nginx")
	e.removeWeb(ctx, s.Domain)
	pools, _ := filepath.Glob("/etc/php/*/fpm/pool.d/kp-" + s.Domain + ".conf")
	for _, f := range pools {
		v := filepath.Base(filepath.Dir(filepath.Dir(filepath.Dir(f))))
		_ = e.removeFile(f)
		_ = e.cmd(ctx, "systemctl", "reload", "php"+v+"-fpm")
	}
	if !d.DeleteFiles {
		e.Log("files kept in " + p.Base)
		return nil
	}
	if _, err := user.Lookup(s.User); err == nil && s.User != "" {
		// A request or SFTP session still open would write files again and keep the user.
		_ = e.cmd(ctx, "pkill", "-KILL", "-u", s.User)
	}
	e.removeCert(ctx, s.Domain)
	dirs := []string{p.Base, p.LogDir}
	if p.Data != p.Base {
		dirs = append(dirs, p.Data)
	}
	for _, dir := range dirs {
		if err := e.removeAll(dir); err != nil {
			return err
		}
	}
	if _, err := user.Lookup(s.User); err == nil || e.DryRun {
		// nginx is a member of the site's group; without this userdel keeps the group.
		_ = e.cmd(ctx, "gpasswd", "--delete", nginxUser(), s.User)
		_ = e.cmd(ctx, "userdel", s.User)
	}
	return nil
}

// --- small filesystem helpers (dry-run aware) ---

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

func (e *Executor) removeFile(path string) error {
	if _, err := os.Lstat(path); err != nil && !e.DryRun { // Lstat: a dangling link is removed too
		return nil
	}
	e.Log("remove " + path)
	if e.DryRun {
		return nil
	}
	return os.Remove(path)
}

// removeAll deletes only website folders (files, logs, data, deploy key) under the KitePanel-managed roots.
func (e *Executor) removeAll(path string) error {
	clean := filepath.Clean(path)
	ok := false
	for _, root := range []string{spec.WebRoot + "/", spec.SiteLogRoot + "/", spec.SiteDataRoot + "/", gitKeyRoot + "/"} {
		rest, found := strings.CutPrefix(clean+"/", root)
		if found && rest != "" && !strings.Contains(strings.TrimSuffix(rest, "/"), "/") {
			ok = true
		}
	}
	if !ok || clean != path {
		return errors.New("refusing to delete " + path)
	}
	e.Log("remove -r " + path)
	if e.DryRun {
		return nil
	}
	return os.RemoveAll(path)
}

func certExpiry(path string) int64 {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	block, _ := pem.Decode(b)
	if block == nil {
		return 0
	}
	c, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return 0
	}
	return c.NotAfter.Unix()
}

// ensureDocRoot creates a missing document root as the website user, so a symlink the
// user placed in the path can never make root create or chown a folder elsewhere.
// A flat website's folder is left as the user made it (Laravel's public/ comes with the project).
func (e *Executor) ensureDocRoot(ctx context.Context, s spec.Site, p SitePaths) error {
	dir := docRootPath(s, p)
	if s.Flat || s.Type != "php" && s.Type != "static" || fileExists(dir) {
		return nil
	}
	return e.cmd(ctx, "runuser", "-u", s.User, "--", "mkdir", "-p", "--", dir)
}
