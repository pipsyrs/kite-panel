package agent

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/kitepanel/kitepanel/internal/spec"
)

// A full backup is one .tar.gz of parts, checked when it is made and read back in one pass:
//
//	manifest.json          what is inside, plus database users (password hashes only)
//	config.tar.gz          configs KitePanel manages (restored)
//	system-config.tar.gz   distro configs such as nginx.conf and php.ini (kept for reference only)
//	panel/panel_*.tar.gz   the panel's data (restored with `kitepanel restore`)
//	mail.tar.gz            mailboxes, DKIM keys and mail server settings
//	databases/<engine>-<name>.sql.gz|.dump
//	sites/<domain>.tar.gz  website folders, extracted as each website's own user
//	volumes/<name>.tar.gz  Docker volumes of Compose websites
//
// The backup of one website with more than its files (spec.ActionSiteBackup) has the same format,
// with cert.tar.gz instead of the configs, as a plain .tar next to the website's other backups.

const fullFormat = 1

// fullConfigGlobs are the files KitePanel writes; only these are ever restored.
var fullConfigGlobs = []string{
	"/etc/nginx/conf.d/kp-*.conf", "/etc/nginx/conf.d/kitepanel-*.conf", "/etc/nginx/conf.d/00-kitepanel-*.conf", "/etc/nginx/kitepanel",
	"/etc/php/*/fpm/pool.d/kp-*.conf",
	"/etc/letsencrypt",
	cronFile, cronScriptDir, "/etc/logrotate.d/kitepanel",
	"/etc/systemd/system/kp-app-*.service", "/etc/systemd/system/kp-web-*.service", "/etc/systemd/system/kp-pgadmin.service",
	webConfRoot, webKeyFile,
	"/etc/kitepanel/apps", "/etc/kitepanel/tools",
	"/etc/ssh/sshd_config.d/00-kitepanel.conf", "/etc/ssh/sshd_config.d/zz-kitepanel-sftp.conf",
	"/etc/fail2ban/jail.d/kitepanel.local",
	"/etc/pure-ftpd/conf", "/etc/pure-ftpd/pureftpd.passwd", "/etc/pure-ftpd/pureftpd.pdb", "/etc/ssl/private/pure-ftpd.pem",
	"/etc/ufw/user.rules", "/etc/ufw/user6.rules",
}

func init() { fullConfigGlobs = append(fullConfigGlobs, tuningGlobs()...) }

// fullSystemGlobs are distro configs saved for reference; restoring them across versions is unsafe.
var fullSystemGlobs = []string{
	"/etc/nginx/nginx.conf", "/etc/php/*/fpm/php.ini", "/etc/php/*/cli/php.ini", "/etc/php/*/fpm/php-fpm.conf",
	"/etc/mysql", "/etc/postgresql", "/etc/redis/redis.conf", "/etc/apache2", "/etc/caddy", "/etc/memcached.conf",
	"/etc/fail2ban/jail.local", "/etc/fail2ban/fail2ban.local", "/etc/supervisor", "/etc/docker/daemon.json",
}

type fullManifest struct {
	Format    int                   `json:"format"`
	Created   int64                 `json:"created"`
	Hostname  string                `json:"hostname"`
	Sites     []spec.FullSite       `json:"sites"`
	Databases []spec.FullDB         `json:"databases"`
	DBUsers   []dbUser              `json:"db_users"`
	Panel     string                `json:"panel,omitempty"`
	Logins    map[string][]ftpLogin `json:"logins,omitempty"` // SFTP/FTP logins by domain
	Apps      []fullApp             `json:"apps,omitempty"`   // App Store software installed at backup time
	Compose   []fullCompose         `json:"compose,omitempty"`
	Mail      *spec.FullMail        `json:"mail,omitempty"`
	Firewall  bool                  `json:"firewall,omitempty"` // UFW was on
	Configs   []string              `json:"configs"`
	Domain    string                `json:"domain,omitempty"` // set in the backup of one website
	Cert      bool                  `json:"cert,omitempty"`
	Settings  bool                  `json:"settings,omitempty"` // of one website: cron jobs, logins, WAF
	Warnings  []string              `json:"warnings,omitempty"`
}

// dbUser keeps a database login so it can be recreated with the same password.
type dbUser struct {
	Engine string `json:"engine"`
	User   string `json:"user"`
	Plugin string `json:"plugin,omitempty"` // mysql auth plugin
	Hash   string `json:"hash"`             // mysql: hex of authentication_string; postgres: rolpassword
}

func fullDir(base string, j *spec.FullBackupJob) string {
	return filepath.Join(base, j.Kind(), j.Name())
}

// FullBackup writes BackupRoot/full/server/server_<ts>.tar.gz, or with a domain
// BackupRoot/site/<domain>/<domain>_<ts>.tar, and returns {"file","size","warnings"}.
func (e *Executor) FullBackup(ctx context.Context, j spec.FullBackupJob) (json.RawMessage, error) {
	if err := j.Validate(false); err != nil {
		return nil, err
	}
	base := e.backupBase()
	dir := fullDir(base, &j)
	one := j.Domain != "" // a single website
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	_ = os.Chmod(base, 0o700)
	stage, err := os.MkdirTemp(base, ".full-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(stage)
	host, _ := os.Hostname()
	m := fullManifest{Format: fullFormat, Created: time.Now().Unix(), Hostname: host, Sites: []spec.FullSite{}, Databases: []spec.FullDB{}, DBUsers: []dbUser{}, Configs: []string{}, Domain: j.Domain, Settings: j.Settings}
	warn := func(msg string) {
		m.Warnings = append(m.Warnings, msg)
		e.Log("warning: " + msg)
	}
	names := []string{"manifest.json"}

	total := len(j.Databases) + len(j.Sites) + 2 // writing and checking the archive
	for _, more := range []bool{!one, j.PanelFile != "", j.Mail != nil, j.Remote != nil} {
		if more {
			total++
		}
	}
	e.startSteps(total)

	// Configs first: they are small.
	if !one {
		e.beginStep("Server configs")
	}
	if one {
		if j.Cert {
			if ok, err := e.backupCert(ctx, j.Domain, filepath.Join(stage, certMember)); err != nil {
				warn("SSL certificate: " + err.Error())
			} else if ok {
				m.Cert = true
				names = append(names, certMember)
			}
		}
	} else if e.DryRun {
		e.Log("would archive configs: " + strings.Join(fullConfigGlobs, " "))
	} else {
		if paths := existingPaths(fullConfigGlobs); len(paths) > 0 {
			if err := e.tarPaths(ctx, filepath.Join(stage, "config.tar.gz"), paths); err != nil {
				warn("configs: " + err.Error())
			} else {
				m.Configs = paths
				names = append(names, "config.tar.gz")
			}
		}
		if paths := existingPaths(fullSystemGlobs); len(paths) > 0 {
			if err := e.tarPaths(ctx, filepath.Join(stage, "system-config.tar.gz"), paths); err != nil {
				warn("system configs: " + err.Error())
			} else {
				names = append(names, "system-config.tar.gz")
			}
		}
	}

	if j.PanelFile != "" {
		e.beginStep("Panel data")
		_ = os.MkdirAll(filepath.Join(stage, "panel"), 0o700)
		dst := filepath.Join(stage, "panel", filepath.Base(j.PanelFile))
		if err := copyRegular(j.PanelFile, dst); err != nil {
			warn("panel data: " + err.Error())
		} else {
			m.Panel = "panel/" + filepath.Base(j.PanelFile)
			names = append(names, "panel")
		}
	}

	m.Firewall = !one && !e.DryRun && ufwStatus(ctx).Active

	if j.Mail != nil {
		e.beginStep("Mail")
		if err := e.backupMail(ctx, filepath.Join(stage, mailMember)); err != nil {
			warn("mail: " + err.Error())
		} else {
			m.Mail = j.Mail
			names = append(names, mailMember)
		}
	}

	if len(j.Databases) > 0 {
		_ = os.MkdirAll(filepath.Join(stage, "databases"), 0o700)
	}
	for _, d := range j.Databases {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		e.beginStep("Database " + d.Name)
		b := spec.BackupJob{Kind: "database", Engine: d.Engine, DBName: d.Name, DBUser: d.User}
		dst := filepath.Join(stage, "databases", b.Name()+backupExt(b))
		if e.DryRun {
			e.Log("would dump " + b.Name())
			_ = os.WriteFile(dst, []byte("dry-run dump\n"), 0o600)
		} else if err := e.backupDatabase(ctx, b, dst); err != nil {
			warn("database " + d.Name + ": " + err.Error())
			continue
		}
		if u, err := e.captureDBUser(ctx, d); err != nil {
			warn("database user " + d.User + ": " + err.Error())
		} else if u != nil {
			m.DBUsers = append(m.DBUsers, *u)
		}
		m.Databases = append(m.Databases, d)
	}
	if len(m.Databases) > 0 {
		names = append(names, "databases")
	}

	if len(j.Sites) > 0 {
		_ = os.MkdirAll(filepath.Join(stage, "sites"), 0o700)
	}
	hasData := false
	for _, s := range j.Sites {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		e.beginStep("Website " + s.Domain)
		dst := filepath.Join(stage, "sites", s.Domain+".tar.gz")
		if e.DryRun {
			e.Log("would archive " + spec.SiteBase(s.Domain))
			_ = os.WriteFile(dst, []byte("dry-run site\n"), 0o600)
		} else if err := e.tarSite(ctx, spec.SiteBase(s.Domain), dst); err != nil {
			warn("website " + s.Domain + ": " + err.Error())
			continue
		}
		m.Sites = append(m.Sites, s)
		// A flat website's home folder (SSH keys, git and tool settings) lives outside it.
		settings := !one || j.Settings
		if data := spec.SiteDataDir(s.Domain, s.Flat); settings && data != spec.SiteBase(s.Domain) && fileExists(data) && !e.DryRun {
			_ = os.MkdirAll(filepath.Join(stage, "sitedata"), 0o700)
			if err := e.tarDir(ctx, data, filepath.Join(stage, "sitedata", s.Domain+".tar.gz"), "./tmp", "./logs"); err != nil {
				warn("website " + s.Domain + " home folder: " + err.Error())
			} else {
				hasData = true
			}
		}
		if !one || j.Volumes {
			if c := e.backupCompose(ctx, s.Domain, filepath.Join(stage, "volumes"), warn); c != nil {
				m.Compose = append(m.Compose, *c)
			}
		}
		if l := captureLogins(s.Domain); settings && len(l) > 0 {
			if m.Logins == nil {
				m.Logins = map[string][]ftpLogin{}
			}
			m.Logins[s.Domain] = l
		}
	}
	if len(m.Sites) > 0 {
		names = append(names, "sites")
	}
	if hasData {
		names = append(names, "sitedata")
	}
	if fileExists(filepath.Join(stage, "volumes")) {
		names = append(names, "volumes")
	}
	m.Apps = backupApps(ctx)
	if one {
		if len(m.Sites) == 0 {
			return nil, errors.New("the website's files could not be backed up")
		}
		m.Apps = slices.DeleteFunc(m.Apps, func(a fullApp) bool {
			return !slices.Contains(j.Apps, a.ID) && !slices.Contains(j.Apps, a.ID+"@"+a.Version)
		})
	}

	mb, _ := json.MarshalIndent(m, "", "  ")
	if err := os.WriteFile(filepath.Join(stage, "manifest.json"), mb, 0o600); err != nil {
		return nil, err
	}
	name := uniqueBackupName(dir, j.Name(), j.Ext())
	final := filepath.Join(dir, name)
	part := final + ".part"
	defer os.Remove(part) // gone after the rename
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	e.beginStep("Writing the archive")
	if err := e.packFull(ctx, stage, part, names, !one); err != nil {
		return nil, err
	}
	e.beginStep(stepCheck)
	if _, err := e.checkFull(ctx, part); err != nil {
		return nil, fmt.Errorf("the new backup did not pass its check: %w", err)
	}
	if err := os.Rename(part, final); err != nil {
		return nil, err
	}
	var size int64
	if fi, err := os.Stat(final); err == nil {
		size = fi.Size()
	}
	e.Log(fmt.Sprintf("backup %s (%d bytes, %d websites, %d databases)", final, size, len(m.Sites), len(m.Databases)))
	if j.Keep > 0 {
		e.pruneBackups(dir, j.Name(), j.Keep)
	}
	if j.Remote != nil {
		e.beginStep(stepUpload)
	}
	if err := e.uploadOffsite(ctx, j.Remote, j.Kind(), j.Name(), final); err != nil {
		return nil, offsiteErr(err)
	}
	out, _ := json.Marshal(map[string]any{"file": name, "size": size, "warnings": m.Warnings, "offsite": j.Remote != nil})
	return out, nil
}

func existingPaths(globs []string) []string {
	var out []string
	for _, g := range globs {
		m, _ := filepath.Glob(g)
		for _, p := range m {
			if _, err := os.Lstat(p); err == nil && !slices.Contains(out, p) {
				out = append(out, p)
			}
		}
	}
	return out
}

// tarPaths archives absolute paths relative to / (so they extract back in place).
func (e *Executor) tarPaths(ctx context.Context, dst string, paths []string) error {
	rel := make([]string, len(paths))
	for i, p := range paths {
		rel[i] = strings.TrimPrefix(p, "/")
	}
	args := append([]string{"--create", "--gzip", "--file", dst, "--warning=no-file-changed", "-C", "/"}, rel...)
	c := groupCommand(ctx, "tar", args...)
	out, err := c.CombinedOutput()
	var ee *exec.ExitError
	if err != nil && !(errors.As(err, &ee) && ee.ExitCode() == 1) {
		e.logOutput(string(out))
		return errors.New("tar failed")
	}
	return os.Chmod(dst, 0o600)
}

func copyRegular(src, dst string) error {
	fi, err := os.Lstat(src)
	if err != nil || !fi.Mode().IsRegular() {
		return errors.New("file not found")
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// --- database users ---

var (
	authPluginRe = regexp.MustCompile(`^[a-z0-9_]{1,64}$`)
	hexRe        = regexp.MustCompile(`^[0-9A-Fa-f]{0,1000}$`)
	pgHashRe     = regexp.MustCompile(`^(SCRAM-SHA-256\$[0-9]+:[A-Za-z0-9+/=]+\$[A-Za-z0-9+/=]+:[A-Za-z0-9+/=]+|md5[0-9a-f]{32})$`)
)

func sqlOut(ctx context.Context, name string, args ...string) (string, error) {
	c := exec.CommandContext(ctx, name, args...)
	var out, errb bytes.Buffer
	c.Stdout, c.Stderr = &out, &errb
	if err := c.Run(); err != nil {
		return "", errors.New(strings.TrimSpace(errb.String()))
	}
	return strings.TrimSpace(out.String()), nil
}

// mysqlCLI is the MySQL/MariaDB client, or "" when none is installed. MariaDB 11 ships only
// "mariadb" unless its compatibility symlinks are installed.
func mysqlCLI() string {
	for _, c := range []string{"mysql", "mariadb"} {
		if haveCmd(c) {
			return c
		}
	}
	return ""
}

// mysqlDumpCLI is mysqldump or its MariaDB name.
func mysqlDumpCLI() string {
	if haveCmd("mysqldump") {
		return "mysqldump"
	}
	return "mariadb-dump"
}

// captureDBUser reads a database login's password hash (never the password).
func (e *Executor) captureDBUser(ctx context.Context, d spec.FullDB) (*dbUser, error) {
	if e.DryRun {
		return &dbUser{Engine: d.Engine, User: d.User}, nil
	}
	if d.Engine == "mysql" {
		// Identifiers are validated by spec (no quotes).
		out, err := sqlOut(ctx, mysqlCLI(), "--protocol=socket", "-uroot", "-N", "-B", "-e",
			fmt.Sprintf("SELECT plugin, HEX(authentication_string) FROM mysql.user WHERE user='%s' AND host='localhost'", d.User))
		if err != nil || out == "" {
			return nil, errors.New("not found")
		}
		f := strings.Fields(strings.SplitN(out, "\n", 2)[0])
		if len(f) != 2 || !authPluginRe.MatchString(f[0]) || !hexRe.MatchString(f[1]) {
			return nil, errors.New("unexpected format")
		}
		return &dbUser{Engine: "mysql", User: d.User, Plugin: f[0], Hash: f[1]}, nil
	}
	out, err := sqlOut(ctx, "runuser", "-u", "postgres", "--", "psql", "-At", "-c",
		fmt.Sprintf("SELECT rolpassword FROM pg_authid WHERE rolname='%s'", d.User))
	if err != nil || !pgHashRe.MatchString(out) {
		return nil, errors.New("not found")
	}
	return &dbUser{Engine: "postgresql", User: d.User, Hash: out}, nil
}

// ensureDatabase recreates a missing database and its user (same password hash) before an import.
func (e *Executor) ensureDatabase(ctx context.Context, d spec.FullDB, users []dbUser) error {
	var u *dbUser
	for i := range users {
		if users[i].Engine == d.Engine && users[i].User == d.User {
			u = &users[i]
		}
	}
	if d.Engine == "mysql" {
		var sql []string
		if u != nil && u.Hash != "" && authPluginRe.MatchString(u.Plugin) && hexRe.MatchString(u.Hash) {
			create, err := loginSQL("CREATE", *u, mysqlIsMariaDB(ctx))
			if err != nil {
				return err
			}
			sql = append(sql, create)
		}
		sql = append(sql,
			fmt.Sprintf("CREATE DATABASE IF NOT EXISTS `%s` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;", d.Name),
			mysqlGrant(d.Name, d.User), "FLUSH PRIVILEGES;")
		return e.sqlExec(ctx, mysqlCLI(), []string{"--protocol=socket", "-uroot"}, sql)
	}
	psql := []string{"-u", "postgres", "--", "psql", "-v", "ON_ERROR_STOP=1", "-q"}
	if e.DryRun {
		return nil
	}
	if out, _ := sqlOut(ctx, "runuser", "-u", "postgres", "--", "psql", "-At", "-c", fmt.Sprintf("SELECT 1 FROM pg_roles WHERE rolname='%s'", d.User)); out != "1" {
		if u == nil || !pgHashRe.MatchString(u.Hash) {
			return errors.New("the user " + d.User + " is missing and its password was not in the backup")
		}
		create, err := loginSQL("CREATE", *u, false)
		if err != nil {
			return err
		}
		if err := e.sqlExec(ctx, "runuser", psql, []string{create}); err != nil {
			return err
		}
	}
	if out, _ := sqlOut(ctx, "runuser", "-u", "postgres", "--", "psql", "-At", "-c", fmt.Sprintf("SELECT 1 FROM pg_database WHERE datname='%s'", d.Name)); out != "1" {
		return e.sqlExec(ctx, "runuser", psql, []string{
			fmt.Sprintf(`CREATE DATABASE "%s" OWNER "%s" ENCODING 'UTF8';`, d.Name, d.User),
			fmt.Sprintf(`REVOKE ALL ON DATABASE "%s" FROM PUBLIC;`, d.Name)})
	}
	return nil
}

// --- restore ---

// FullRestore restores the chosen parts of a full backup, or of one website's backup when the job
// has a domain, and returns {"restored","warnings"}.
func (e *Executor) FullRestore(ctx context.Context, j spec.FullBackupJob) (json.RawMessage, error) {
	if err := j.Validate(true); err != nil {
		return nil, err
	}
	p := filepath.Join(fullDir(e.backupBase(), &j), j.File)
	e.startSteps(restoreSteps(peekFull(p), j.Parts))
	e.beginStep(stepCheck) // before anything is changed
	if m, err := e.checkFull(ctx, p); err != nil {
		return nil, err
	} else if m.Domain != j.Domain || j.Domain != "" && (len(m.Sites) != 1 || m.Sites[0].Domain != j.Domain) {
		return nil, errors.New("this backup belongs to another target")
	}
	one := j.Domain != ""
	f, closer, err := openFull(p)
	if err != nil {
		return nil, err
	}
	defer closer.Close()
	want := func(part string) bool { return slices.Contains(j.Parts, part) }
	var restored, warnings []string
	var sites []spec.FullSite // restored, with the panel rows
	sftpRestored := false
	var dbs []spec.FullDB
	newLogins, logins := map[string]string{}, []string{} // one website: databases that get their login of the backup back
	var mail *spec.FullMail
	panelFile, panel := "", false
	warn := func(msg string) {
		warnings = append(warnings, msg)
		e.Log("warning: " + msg)
	}

	tr := tar.NewReader(f)
	var m *fullManifest
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, errFullDamaged
		}
		name := path.Clean(strings.TrimPrefix(h.Name, "./"))
		if h.Typeflag != tar.TypeReg {
			continue
		}
		if name == "manifest.json" {
			m = &fullManifest{}
			if err := json.NewDecoder(io.LimitReader(tr, 32<<20)).Decode(m); err != nil || m.Format != fullFormat {
				return nil, errNotFull
			}
			if one {
				newLogins = asOnServer(m, &j, func(engine, user string) bool { return e.dbUserExists(ctx, engine, user) }, warn)
			}
			// Software first, so configs, databases and websites find what they need.
			e.beginStep("Installing missing software")
			e.installMissingApps(ctx, m.Apps, warn)
			if want("sites") || want("configs") {
				// PHP pools and app units need the website users.
				for _, s := range m.Sites {
					if !spec.ValidSysUser(s.User) || !spec.ValidDomain(s.Domain) {
						return nil, errors.New("invalid website in manifest")
					}
					if err := e.ensureSiteUser(ctx, s.User, spec.SiteDataDir(s.Domain, s.Flat), nginxUser()); err != nil {
						warn("user " + s.User + ": " + err.Error())
					}
				}
			}
			continue
		}
		if m == nil {
			return nil, errNotFull
		}
		part := &stepReader{e: e, r: tr, size: h.Size}
		switch {
		case name == certMember && one && m.Cert && want("sites"):
			if err := e.restoreCert(ctx, j.Domain, tr, warn); err != nil {
				warn("SSL certificate: " + err.Error())
			}
		case name == "config.tar.gz" && want("configs"):
			e.beginStep("Server configs")
			if err := e.restoreConfigs(ctx, part, m.Apps, warn); err != nil {
				warn("configs: " + err.Error())
			} else {
				restored = append(restored, "configs")
			}
		case name == m.Panel && want("panel"):
			e.beginStep("Panel data")
			if panelFile, err = e.savePanelData(name, part); err != nil {
				warn("panel data: " + err.Error())
			}
		case name == mailMember && m.Mail != nil && want("mail"):
			e.beginStep("Mail")
			if err := e.restoreMail(ctx, part); err != nil {
				warn("mail: " + err.Error())
			} else {
				restored, mail = append(restored, "mail"), m.Mail
			}
		case strings.HasPrefix(name, "databases/") && want("databases"):
			d, ok := manifestDB(m, strings.TrimPrefix(name, "databases/"))
			if !ok {
				warn("skipped unknown file " + name)
				continue
			}
			e.beginStep("Database " + d.Name)
			if err := e.ensureDatabase(ctx, d, m.DBUsers); err != nil {
				warn("database " + d.Name + ": " + err.Error())
				continue
			}
			if e.DryRun {
				e.Log("would import " + d.Name)
			} else if err := e.replaceFullDatabase(ctx, spec.BackupJob{Kind: "database", Engine: d.Engine, DBName: d.Name, DBUser: d.User}, part, name, one && hasDB(j.Databases, d)); err != nil {
				warn("database " + d.Name + ": " + err.Error())
				continue
			}
			if old, ok := newLogins[dbKey(d)]; ok {
				if err := e.restoreDBLogin(ctx, d, m.DBUsers, old); err != nil {
					warn("login of the database " + d.Name + ": " + err.Error())
				} else {
					logins = append(logins, dbKey(d))
				}
			}
			restored = append(restored, "database "+d.Name)
			dbs = append(dbs, d)
		case strings.HasPrefix(name, "sitedata/") && want("sites"):
			domain := strings.TrimSuffix(strings.TrimPrefix(name, "sitedata/"), ".tar.gz")
			s, ok := manifestSite(m, domain)
			if !ok || !slices.ContainsFunc(sites, func(x spec.FullSite) bool { return x.Domain == domain }) {
				continue // only for websites restored above
			}
			if err := e.restoreSiteData(ctx, s, tr); err != nil {
				warn("website " + domain + " home folder: " + err.Error())
			}
		case strings.HasPrefix(name, "volumes/") && want("sites"):
			domain, v, ok := manifestVolume(m, name)
			if !ok || !slices.ContainsFunc(sites, func(x spec.FullSite) bool { return x.Domain == domain }) {
				continue // only for websites restored above
			}
			if err := e.restoreVolume(ctx, domain, v, tr); err != nil {
				warn("website " + domain + " volume " + v.Name + ": " + err.Error())
			} else {
				restored = append(restored, "volume "+v.Name)
			}
		case strings.HasPrefix(name, "sites/") && want("sites"):
			domain := strings.TrimSuffix(strings.TrimPrefix(name, "sites/"), ".tar.gz")
			s, ok := manifestSite(m, domain)
			if !ok {
				warn("skipped unknown file " + name)
				continue
			}
			e.beginStep("Website " + domain)
			if one && len(j.Sites) == 1 {
				if _, err := e.Backup(ctx, spec.BackupJob{Kind: "site", SiteUser: s.User, Domain: domain}); err != nil {
					warn("website " + domain + ": the current files could not be backed up first, so they were not changed: " + err.Error())
					continue
				}
			}
			if err := e.restoreFullSite(ctx, s, part); err != nil {
				warn("website " + domain + ": " + err.Error())
				continue
			}
			restored = append(restored, "website "+domain)
			sites = append(sites, s)
			if sftp, err := e.restoreLogins(ctx, s, m.Logins[domain]); err != nil {
				warn("website " + domain + " logins: " + err.Error())
			} else if sftp {
				sftpRestored = true
			}
		}
	}
	if m == nil {
		return nil, errNotFull
	}
	e.beginStep("Applying the restored settings")
	if sftpRestored {
		if err := e.syncSFTPFromSystem(ctx); err != nil {
			warn("SFTP config: " + err.Error())
		}
	}
	// One website: the panel applies its settings again when it is not there any more.
	if !one && (want("configs") || want("sites")) {
		e.reloadAfterRestore(ctx, &warnings)
	}
	if want("configs") && m.Firewall && !e.DryRun && !ufwStatus(ctx).Active {
		warn("the firewall was on when the backup was made and is off here: check its rules in Security, then turn it on")
	}
	e.startCompose(ctx, m, sites, warn)
	if panelFile != "" {
		if err := e.restorePanelSoon(ctx, panelFile); err != nil {
			warn("panel data: " + err.Error())
			_ = os.RemoveAll(filepath.Dir(panelFile))
		} else {
			restored, panel = append(restored, "panel data"), true
			e.beginStep(stepRestart)
			if want("sites") && !want("configs") {
				warn("server configs were not restored: save each website once to write them again")
			}
		}
	} else if m.Panel != "" && !want("panel") {
		e.Log("the panel's own data is in the backup too and was not restored")
	}
	out, _ := json.Marshal(map[string]any{"restored": restored, "warnings": warnings, "sites": sites, "databases": dbs, "mail": mail, "panel": panel,
		"domain": j.Domain, "logins": logins, "cert": one && (e.DryRun && m.Cert || fileExists(certDir(j.Domain)+"/fullchain.pem"))})
	return out, nil
}

// restoreSteps counts the steps of a full restore: check, missing software, the parts, apply.
func restoreSteps(m *fullManifest, parts []string) int {
	n := 3
	if m == nil {
		return n
	}
	for _, p := range parts {
		switch {
		case p == "configs" && len(m.Configs) > 0, p == "mail" && m.Mail != nil:
			n++
		case p == "panel" && m.Panel != "":
			n += 2 // and the restart
		case p == "databases":
			n += len(m.Databases)
		case p == "sites":
			n += len(m.Sites)
		}
	}
	return n
}

func manifestDB(m *fullManifest, file string) (spec.FullDB, bool) {
	for _, d := range m.Databases {
		b := spec.BackupJob{Kind: "database", Engine: d.Engine, DBName: d.Name}
		if file == b.Name()+backupExt(b) {
			db := spec.Database{Engine: d.Engine, Name: d.Name, User: d.User}
			return d, db.Validate(false) == nil
		}
	}
	return spec.FullDB{}, false
}

func manifestSite(m *fullManifest, domain string) (spec.FullSite, bool) {
	for _, s := range m.Sites {
		if s.Domain == domain {
			return s, spec.ValidDomain(s.Domain) && spec.ValidSysUser(s.User)
		}
	}
	return spec.FullSite{}, false
}

func (e *Executor) restoreFullSite(ctx context.Context, s spec.FullSite, r io.Reader) error {
	if e.DryRun {
		e.Log("would restore " + spec.SiteBase(s.Domain))
		return nil
	}
	if err := e.ensureSiteDirs(spec.Site{Domain: s.Domain, User: s.User, Type: "proxy", Flat: s.Flat}, SitePathsFor(spec.Site{Domain: s.Domain, Flat: s.Flat})); err != nil {
		return err
	}
	return e.restoreSiteFiles(ctx, s.User, spec.SiteBase(s.Domain), r)
}

// replaceFullDatabase imports a dump over the current contents, which come back if it fails. With
// keep they stay as a backup of their own.
func (e *Executor) replaceFullDatabase(ctx context.Context, b spec.BackupJob, r io.Reader, label string, keep bool) error {
	load := func(ctx context.Context, r io.Reader, name string) error { return e.importAsOwner(ctx, b, r, name) }
	const notSaved = "the current contents could not be saved first, so nothing was changed"
	if keep {
		prev, err := e.safetyCopy(ctx, b)
		if err != nil {
			return errors.New(notSaved)
		}
		return e.replaceDatabase(ctx, b, r, label, prev, load)
	}
	if b.Engine == "postgresql" { // keeps them in place
		return e.replacePostgres(ctx, b, r, label, load)
	}
	dir, err := os.MkdirTemp(e.backupBase(), ".db-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	prev := filepath.Join(dir, "previous"+backupExt(b))
	if err := e.backupDatabase(ctx, b, prev); err != nil {
		return errors.New(notSaved)
	}
	return e.replaceDatabase(ctx, b, r, label, prev, load)
}

// configAllowed reports whether a member of config.tar.gz may be written: only paths
// KitePanel manages, and symlinks only inside /etc/letsencrypt (live/ -> archive/).
func configAllowed(h *tar.Header) bool {
	name := path.Clean(strings.TrimPrefix(h.Name, "./"))
	if strings.HasPrefix(name, "/") || name == ".." || strings.HasPrefix(name, "../") {
		return false
	}
	ok := false
	for _, g := range fullConfigGlobs {
		g = strings.TrimPrefix(g, "/")
		if m, _ := path.Match(g, name); m || strings.HasPrefix(name, g+"/") {
			ok = true
			break
		}
		// a directory matched by a glob, e.g. etc/nginx/kitepanel/waf/x.conf
		if parts := strings.Split(name, "/"); len(parts) > 1 {
			for i := 1; i < len(parts); i++ {
				if m, _ := path.Match(g, strings.Join(parts[:i], "/")); m {
					ok = true
				}
			}
		}
	}
	if !ok {
		return false
	}
	switch h.Typeflag {
	case tar.TypeReg, tar.TypeDir:
		return true
	case tar.TypeSymlink:
		if !strings.HasPrefix(name, "etc/letsencrypt/") || path.IsAbs(h.Linkname) {
			return false
		}
		return strings.HasPrefix(path.Join(path.Dir(name), h.Linkname), "etc/letsencrypt/")
	}
	return false
}

// restoreConfigs checks every member of config.tar.gz, then extracts it over /. App settings
// are left out of that and applied one by one.
func (e *Executor) restoreConfigs(ctx context.Context, r io.Reader, apps []fullApp, warn func(string)) error {
	tmp, err := os.CreateTemp(e.backupBase(), ".config-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if _, err := io.Copy(tmp, io.LimitReader(r, 2<<30)); err != nil {
		return err
	}
	if _, err := tmp.Seek(0, 0); err != nil {
		return err
	}
	gz, err := gzip.NewReader(tmp)
	if err != nil {
		return errors.New("damaged config archive")
	}
	tr := tar.NewReader(gz)
	n := 0
	tuning := map[string][]byte{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return errors.New("damaged config archive")
		}
		if !configAllowed(h) {
			return fmt.Errorf("refusing %q: not a file KitePanel manages", h.Name)
		}
		if p := "/" + path.Clean(strings.TrimPrefix(h.Name, "./")); h.Typeflag == tar.TypeReg && isTuning(p) {
			if tuning[p], err = io.ReadAll(io.LimitReader(tr, 1<<20)); err != nil {
				return errors.New("damaged config archive")
			}
		}
		n++
	}
	if e.DryRun {
		e.Log(fmt.Sprintf("would restore %d config entries", n))
		return nil
	}
	args := []string{"--extract", "--gzip", "--file", tmp.Name(), "-C", "/"}
	if fileExists(webKeyFile) { // websites that are already here use it
		args = append(args, "--exclude="+strings.TrimPrefix(webKeyFile, "/"))
	}
	for p := range tuning {
		args = append(args, "--exclude="+strings.TrimPrefix(p, "/"))
	}
	err = e.cmd(ctx, "tar", args...)
	e.restoreTuning(ctx, tuning, apps, warn)
	fixConfigModes(appConfDir, "/etc/systemd/system", cronFile) // backups of older versions
	return err
}

// reloadAfterRestore tests and reloads what the restored configs affect.
func (e *Executor) reloadAfterRestore(ctx context.Context, warnings *[]string) {
	try := func(test, apply []string) {
		if !haveCmd(test[0]) && !e.DryRun {
			return
		}
		if err := e.cmd(ctx, test[0], test[1:]...); err != nil {
			*warnings = append(*warnings, strings.Join(test, " ")+" failed: fix the config, then run Repair")
			return
		}
		_ = e.cmd(ctx, apply[0], apply[1:]...)
	}
	_ = e.cmd(ctx, "systemctl", "daemon-reload")
	try([]string{"nginx", "-t"}, []string{"systemctl", "reload-or-restart", "nginx"})
	e.dropOrphanPools()
	pools, _ := filepath.Glob("/etc/php/*/fpm/pool.d/kp-*.conf")
	seen := map[string]bool{}
	for _, p := range pools {
		v := filepath.Base(filepath.Dir(filepath.Dir(filepath.Dir(p))))
		if !seen[v] {
			seen[v] = true
			try([]string{"php-fpm" + v, "-t"}, []string{"systemctl", "reload-or-restart", "php" + v + "-fpm"})
		}
	}
	if fileExists(sshDropIn) || fileExists(sftpDropIn) {
		try([]string{"sshd", "-t"}, []string{"systemctl", "try-reload-or-restart", "ssh"})
	}
	if !e.DryRun && ufwStatus(ctx).Active {
		_ = e.cmd(ctx, "ufw", "reload")
	}
	if fileExists(jailConfig) && haveCmd("fail2ban-client") {
		_ = e.cmd(ctx, "fail2ban-client", "reload")
	}
	units, _ := filepath.Glob("/etc/systemd/system/kp-app-*.service")
	webs, _ := filepath.Glob(webUnitPath("*"))
	for _, u := range append(units, webs...) {
		_ = e.cmd(ctx, "systemctl", "enable", "--now", filepath.Base(u))
	}
}

// partsMissed sums up the warnings of a full backup or restore that went through: the job is
// done, but its owner must know that something was left out.
func partsMissed(data json.RawMessage) string {
	var out struct {
		Warnings []string `json:"warnings"`
	}
	if json.Unmarshal(data, &out) != nil || len(out.Warnings) == 0 {
		return ""
	}
	return "not everything went through: " + strings.Join(out.Warnings, "; ")
}
