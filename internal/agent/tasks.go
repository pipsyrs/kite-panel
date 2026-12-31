package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"time"

	"github.com/kitepanel/kitepanel/internal/catalog"
	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
)

// Do executes any job; app.* recipes go through Run, everything else is a typed payload
// re-validated here so the agent never trusts the controller blindly.
func (e *Executor) Do(ctx context.Context, job protocol.Job) (json.RawMessage, error) {
	decode := func(v any) error {
		if err := json.Unmarshal(job.Payload, v); err != nil {
			return errors.New("invalid payload")
		}
		return nil
	}
	if e.DryRun && !strings.HasPrefix(job.Action, "app.") {
		e.Log("[dry-run] no changes will be made on this host")
	}
	switch job.Action {
	case catalog.ActionInstall, catalog.ActionUpdate, catalog.ActionRemove:
		if err := e.Run(ctx, job); err != nil || job.Action != catalog.ActionRemove || !job.Purge {
			return nil, err
		}
		return json.RawMessage(`{"purged":true}`), nil // older agents ignore purge: the panel must know
	case spec.ActionSiteApply, spec.ActionSiteSSL:
		var s spec.Site
		if err := decode(&s); err != nil {
			return nil, err
		}
		return e.SiteApply(ctx, s, job.Action == spec.ActionSiteSSL)
	case spec.ActionSiteInstall:
		var i spec.SiteInstall
		if err := decode(&i); err != nil {
			return nil, err
		}
		return e.SiteInstall(ctx, i)
	case spec.ActionSiteClone:
		var c spec.SiteClone
		if err := decode(&c); err != nil {
			return nil, err
		}
		return e.SiteClone(ctx, c)
	case spec.ActionWPChange:
		var c spec.WPChange
		if err := decode(&c); err != nil {
			return nil, err
		}
		return e.WPChange(ctx, c)
	case spec.ActionWPCopy:
		var c spec.WPCopy
		if err := decode(&c); err != nil {
			return nil, err
		}
		return e.WPCopy(ctx, c)
	case spec.ActionPleskImport:
		var p spec.PleskImport
		if err := decode(&p); err != nil {
			return nil, err
		}
		return e.PleskImport(ctx, p)
	case spec.ActionCpanelImport:
		var p spec.CpanelImport
		if err := decode(&p); err != nil {
			return nil, err
		}
		return e.CpanelImport(ctx, p)
	case spec.ActionSiteDelete:
		var d spec.SiteDelete
		if err := decode(&d); err != nil {
			return nil, err
		}
		return nil, e.SiteDelete(ctx, d)
	case spec.ActionSiteApp:
		var a spec.AppAction
		if err := decode(&a); err != nil {
			return nil, err
		}
		return nil, e.AppControl(ctx, a)
	case spec.ActionSiteBuild:
		var s spec.Site
		if err := decode(&s); err != nil {
			return nil, err
		}
		return nil, e.AppBuild(ctx, s)
	case spec.ActionWAF:
		var j spec.WAFJob
		if err := decode(&j); err != nil {
			return nil, err
		}
		return nil, e.WAFRun(ctx, j)
	case spec.ActionSecurity:
		var j spec.SecurityJob
		if err := decode(&j); err != nil {
			return nil, err
		}
		return nil, e.SecurityRun(ctx, j)
	case spec.ActionDocker:
		var j spec.DockerJob
		if err := decode(&j); err != nil {
			return nil, err
		}
		return nil, e.DockerRun(ctx, j)
	case spec.ActionCompress, spec.ActionExtract:
		var a spec.FilesArchive
		if err := decode(&a); err != nil {
			return nil, err
		}
		if job.Action == spec.ActionCompress {
			return nil, e.FilesCompress(ctx, a)
		}
		return nil, e.FilesExtract(ctx, a)
	case spec.ActionFTP:
		var j spec.FTPJob
		if err := decode(&j); err != nil {
			return nil, err
		}
		return nil, e.FTPAccountJob(ctx, j)
	case spec.ActionFullBackup, spec.ActionFullRestore, spec.ActionSiteBackup, spec.ActionSiteRestore:
		var j spec.FullBackupJob
		if err := decode(&j); err != nil {
			return nil, err
		}
		if one := job.Action == spec.ActionSiteBackup || job.Action == spec.ActionSiteRestore; one != (j.Domain != "") {
			return nil, errors.New("invalid backup")
		}
		if job.Action == spec.ActionFullRestore || job.Action == spec.ActionSiteRestore {
			return e.FullRestore(ctx, j)
		}
		return e.FullBackup(ctx, j)
	case spec.ActionRepair:
		var j spec.RepairJob
		if err := decode(&j); err != nil {
			return nil, err
		}
		return e.Repair(ctx, j)
	case spec.ActionClean:
		var j spec.CleanJob
		if err := decode(&j); err != nil {
			return nil, err
		}
		return e.Clean(ctx, j)
	case spec.ActionMailSync, spec.ActionMailCert:
		var j spec.MailJob
		if err := decode(&j); err != nil {
			return nil, err
		}
		if job.Action == spec.ActionMailCert {
			return nil, e.MailCert(ctx, j)
		}
		return nil, e.MailSync(ctx, j)
	case spec.ActionFTPServer:
		var f spec.FTPServer
		if err := decode(&f); err != nil {
			return nil, err
		}
		return nil, e.FTPServerSetup(ctx, f)
	case spec.ActionOffsiteFetch:
		var f spec.OffsiteFetch
		if err := decode(&f); err != nil {
			return nil, err
		}
		return e.OffsiteFetch(ctx, f)
	case spec.ActionBackup, spec.ActionRestore:
		var b spec.BackupJob
		if err := decode(&b); err != nil {
			return nil, err
		}
		if job.Action == spec.ActionRestore {
			if err := e.Restore(ctx, b); err != nil {
				return nil, err
			}
			return servedFolder(b), nil
		}
		return e.Backup(ctx, b)
	case spec.ActionDBCreate, spec.ActionDBDelete, spec.ActionDBPassword:
		var d spec.Database
		if err := decode(&d); err != nil {
			return nil, err
		}
		return nil, e.Database(ctx, job.Action, d)
	case spec.ActionDBGrants:
		var g spec.DBGrants
		if err := decode(&g); err != nil {
			return nil, err
		}
		return nil, e.FixDBGrants(ctx, g)
	case spec.ActionCronSync:
		var c spec.CronSync
		if err := decode(&c); err != nil {
			return nil, err
		}
		return nil, e.CronSync(ctx, c)
	case spec.ActionCronRun:
		var c spec.Cron
		if err := decode(&c); err != nil {
			return nil, err
		}
		return nil, e.CronRun(ctx, c)
	case spec.ActionAppConfig:
		var c spec.AppConfig
		if err := decode(&c); err != nil {
			return nil, err
		}
		return nil, e.AppConfig(ctx, c)
	case spec.ActionLogRetention:
		var l spec.LogRetention
		if err := decode(&l); err != nil {
			return nil, err
		}
		return nil, e.LogRetention(ctx, l)
	case spec.ActionDBTools:
		var t spec.DBTools
		if err := decode(&t); err != nil {
			return nil, err
		}
		return nil, e.DBToolsSync(ctx, t)
	case spec.ActionAppFile:
		var f spec.AppFile
		if err := decode(&f); err != nil {
			return nil, err
		}
		return nil, e.AppFileWrite(ctx, f)
	case spec.ActionGitDeploy:
		var g spec.GitDeploy
		if err := decode(&g); err != nil {
			return nil, err
		}
		return nil, e.GitDeploy(ctx, g)
	case spec.ActionAppOptions:
		var o spec.AppOptions
		if err := decode(&o); err != nil {
			return nil, err
		}
		return nil, e.AppOptions(ctx, o)
	case spec.ActionService:
		var s spec.Service
		if err := decode(&s); err != nil {
			return nil, err
		}
		return nil, e.ServiceControl(ctx, s)
	}
	return nil, fmt.Errorf(protocol.UnknownAction+" %q", job.Action)
}

// serviceName resolves an installed app's systemd unit from the catalog.
func serviceName(appID, version string) (string, error) {
	app := catalog.Default.App(appID)
	if app == nil || app.Service == "" {
		return "", errors.New("this app has no service")
	}
	if err := app.Validate(version, nil); err != nil {
		return "", err
	}
	name := catalog.Env{Version: version}.Expand(app.Service)
	if !serviceRe.MatchString(name) {
		return "", errors.New("invalid service name")
	}
	return name, nil
}

func (e *Executor) ServiceControl(ctx context.Context, s spec.Service) error {
	if err := s.Validate(); err != nil {
		return err
	}
	name, err := serviceName(s.App, s.Version)
	if err != nil {
		return err
	}
	if s.Op != "stop" {
		if err := myCnfConflict(s.App); err != nil {
			return err
		}
	}
	op := s.Op
	if op == "reload" {
		op = "reload-or-restart"
	}
	names := []string{name}
	if s.App == spec.MailApp {
		names = mailServices
	}
	for _, name := range names {
		if err := e.cmd(ctx, "systemctl", op, name); err != nil {
			e.logJournal(ctx, name)
			return fmt.Errorf("systemctl %s %s failed: the job log shows why", s.Op, name)
		}
		if s.Op == "start" {
			_ = e.cmd(ctx, "systemctl", "enable", name)
		} else if s.Op == "stop" {
			_ = e.cmd(ctx, "systemctl", "disable", name)
		}
	}
	return nil
}

// AppConfig writes the app's KitePanel override file, validates it and reloads/restarts the service.
func (e *Executor) AppConfig(ctx context.Context, c spec.AppConfig) error {
	app := catalog.Default.App(c.App)
	if app == nil || app.Config == nil {
		return errors.New("this app has no settings")
	}
	if err := app.Validate(c.Version, nil); err != nil {
		return err
	}
	if err := myCnfConflict(c.App); err != nil {
		return err
	}
	cfg := app.Config
	values, err := cfg.Normalize(c.Values)
	if err != nil {
		return err
	}
	body, err := cfg.Render(values)
	if err != nil {
		return err
	}
	env := catalog.Env{Version: c.Version}
	svc, err := serviceName(c.App, c.Version)
	if err != nil {
		return err
	}
	if cfg.Include != "" {
		if err := e.ensureInclude(env.Expand(cfg.Include), env.Expand(cfg.File)); err != nil {
			return err
		}
	}
	for _, f := range cfg.Also {
		if err := e.writeFile(env.Expand(f), []byte(body), 0o644); err != nil {
			return err
		}
	}
	var test []string
	for _, t := range cfg.Test {
		test = append(test, env.Expand(t))
	}
	apply := "reload-or-restart"
	if cfg.Apply == "restart" {
		apply = "restart"
	}
	return e.withRollback(ctx, env.Expand(cfg.File), []byte(body), 0o644, test, []string{"systemctl", apply, svc})
}

// ensureInclude appends an include directive (redis) once.
func (e *Executor) ensureInclude(mainFile, include string) error {
	line := "include " + include
	b, err := os.ReadFile(mainFile)
	if err != nil && !e.DryRun {
		return fmt.Errorf("%s not found: is the app installed?", mainFile)
	}
	for _, l := range strings.Split(string(b), "\n") {
		if strings.TrimSpace(l) == line {
			return nil
		}
	}
	e.Log("append \"" + line + "\" to " + mainFile)
	if e.DryRun {
		return nil
	}
	f, err := os.OpenFile(mainFile, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteString("\n# Added by KitePanel\n" + line + "\n")
	return err
}

// Database creates, drops or re-passwords a database and its user. SQL goes over stdin so
// passwords never appear in the process list; spec validation keeps identifiers and
// passwords free of quotes, so they can be embedded safely.
func (e *Executor) Database(ctx context.Context, action string, d spec.Database) error {
	if err := d.Validate(action != spec.ActionDBDelete); err != nil {
		return err
	}
	if d.Engine != "mysql" && d.Engine != "postgresql" {
		return errors.New("unknown engine")
	}
	if action == spec.ActionDBCreate {
		if err := e.dbNotTaken(ctx, d); err != nil {
			return err
		}
	}
	name, args := dbClient(d.Engine)
	err := e.sqlExec(ctx, name, args, dbStatements(action, d))
	if err != nil && action == spec.ActionDBCreate && !e.DryRun {
		// Neither existed before (dbNotTaken), so drop whatever a partial run left behind:
		// the name can then simply be used again.
		e.Log("cleaning up after the failed create")
		cctx, cancel := cleanupContext(ctx)
		defer cancel()
		_ = e.sqlExec(cctx, name, args, dbStatements(spec.ActionDBDelete, d))
	}
	return err
}

// cleanupContext outlives a job that was stopped or cut off, so its leftovers can still be removed.
func cleanupContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
}

// dbClient is the command that runs SQL as the database superuser over the local socket.
func dbClient(engine string) (string, []string) {
	if engine == "postgresql" {
		return "runuser", []string{"-u", "postgres", "--", "psql", "-v", "ON_ERROR_STOP=1", "-q"}
	}
	return mysqlCLI(), []string{"--protocol=socket", "-uroot"}
}

// mysqlGrant gives a user one database. "_" and "%" are wildcards in the database name of a
// GRANT (shop_1 would also match shopX1), so they are escaped.
func mysqlGrant(db, user string) string {
	return fmt.Sprintf("GRANT ALL PRIVILEGES ON `%s`.* TO '%s'@'localhost';", strings.NewReplacer("_", `\_`, "%", `\%`).Replace(db), user)
}

// FixDBGrants narrows the grants made before names were escaped: those also matched every
// other database whose name differs only where the name has an underscore.
func (e *Executor) FixDBGrants(ctx context.Context, g spec.DBGrants) error {
	if err := g.Validate(); err != nil {
		return err
	}
	if e.DryRun {
		e.Log("would re-grant databases with exact names")
		return nil
	}
	if mysqlCLI() == "" {
		e.Log("MySQL/MariaDB is not installed: nothing to do")
		return nil
	}
	var failed []string
	for _, d := range g.Databases {
		// Names are validated identifiers; "=" compares the stored pattern literally.
		out, err := dbQuery(ctx, "mysql", fmt.Sprintf("SELECT COUNT(*) FROM mysql.db WHERE Host='localhost' AND User='%s' AND Db='%s'", d.User, d.Name))
		if err != nil {
			return errors.New("cannot reach the database server: " + err.Error())
		}
		if !strings.Contains(d.Name, "_") || strings.TrimSpace(out) == "0" {
			continue
		}
		name, args := dbClient("mysql")
		// The exact grant goes in first, so the website never loses its access in between.
		if err := e.sqlExec(ctx, name, args, []string{mysqlGrant(d.Name, d.User),
			fmt.Sprintf("REVOKE ALL PRIVILEGES ON `%s`.* FROM '%s'@'localhost';", d.Name, d.User)}); err != nil {
			failed = append(failed, d.Name)
		}
	}
	if len(failed) > 0 {
		return errors.New("could not narrow the access of: " + strings.Join(failed, ", "))
	}
	return nil
}

func dbStatements(action string, d spec.Database) []string {
	var sql []string
	if d.Engine == "mysql" {
		u := fmt.Sprintf("'%s'@'localhost'", d.User)
		switch action {
		case spec.ActionDBCreate:
			sql = []string{
				fmt.Sprintf("CREATE DATABASE `%s` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;", d.Name),
				fmt.Sprintf("CREATE USER %s IDENTIFIED BY '%s';", u, d.Password),
				mysqlGrant(d.Name, d.User),
			}
		case spec.ActionDBPassword:
			sql = []string{fmt.Sprintf("ALTER USER %s IDENTIFIED BY '%s';", u, d.Password)}
		case spec.ActionDBDelete:
			sql = []string{fmt.Sprintf("DROP DATABASE IF EXISTS `%s`;", d.Name), fmt.Sprintf("DROP USER IF EXISTS %s;", u)}
		}
		return append(sql, "FLUSH PRIVILEGES;")
	}
	switch action {
	case spec.ActionDBCreate:
		sql = []string{
			fmt.Sprintf(`CREATE ROLE "%s" LOGIN PASSWORD '%s';`, d.User, d.Password),
			fmt.Sprintf(`CREATE DATABASE "%s" OWNER "%s" ENCODING 'UTF8';`, d.Name, d.User),
			fmt.Sprintf(`REVOKE ALL ON DATABASE "%s" FROM PUBLIC;`, d.Name),
		}
	case spec.ActionDBPassword:
		sql = []string{fmt.Sprintf(`ALTER ROLE "%s" PASSWORD '%s';`, d.User, d.Password)}
	case spec.ActionDBDelete:
		sql = []string{fmt.Sprintf(`DROP DATABASE IF EXISTS "%s" WITH (FORCE);`, d.Name), fmt.Sprintf(`DROP ROLE IF EXISTS "%s";`, d.User)}
	}
	return sql
}

// dbQuery runs one read-only query as the database superuser; tests replace it.
var dbQuery = func(ctx context.Context, engine, query string) (string, error) {
	if engine == "postgresql" {
		return sqlOut(ctx, "runuser", "-u", "postgres", "--", "psql", "-At", "-c", query)
	}
	return sqlOut(ctx, mysqlCLI(), "--protocol=socket", "-uroot", "-N", "-B", "-e", query)
}

// dbNotTaken refuses a create over a database or user that already exists on the server
// (made outside the panel): creating would fail half-way or hand that data to a new login.
func (e *Executor) dbNotTaken(ctx context.Context, d spec.Database) error {
	if e.DryRun {
		return nil
	}
	if d.Engine == "mysql" && mysqlCLI() == "" {
		return errors.New("MySQL/MariaDB client not found: is the database server installed? Check it in the App Store")
	}
	dbQ := fmt.Sprintf("SELECT COUNT(*) FROM information_schema.SCHEMATA WHERE SCHEMA_NAME='%s'", d.Name)
	userQ := fmt.Sprintf("SELECT COUNT(*) FROM mysql.user WHERE User='%s' AND Host='localhost'", d.User)
	if d.Engine == "postgresql" {
		dbQ = fmt.Sprintf("SELECT COUNT(*) FROM pg_database WHERE datname='%s'", d.Name)
		userQ = fmt.Sprintf("SELECT COUNT(*) FROM pg_roles WHERE rolname='%s'", d.User)
	}
	for _, q := range []struct{ sql, what, name string }{{dbQ, "database", d.Name}, {userQ, "user", d.User}} {
		out, err := dbQuery(ctx, d.Engine, q.sql)
		if err != nil {
			e.Log("database server: " + err.Error())
			return errors.New("cannot reach the database server: is it installed and running? Check it in the App Store")
		}
		if strings.TrimSpace(out) != "0" {
			return fmt.Errorf("a %s named %q already exists on the database server (created outside KitePanel): choose another name", q.what, q.name)
		}
	}
	return nil
}

func (e *Executor) sqlExec(ctx context.Context, name string, args, statements []string) error {
	e.Log("$ " + name + " " + strings.Join(args, " ") + "  (SQL via stdin, secrets hidden)")
	for _, st := range statements {
		e.Log("  " + redactPassword(st))
	}
	if e.DryRun {
		return nil
	}
	if name == "" || !haveCmd(name) {
		return errors.New("database client not found: is the database server installed? Check it in the App Store")
	}
	c := exec.CommandContext(ctx, name, args...)
	c.Stdin = strings.NewReader(strings.Join(statements, "\n") + "\n")
	var out bytes.Buffer
	c.Stdout, c.Stderr = &out, &out
	err := c.Run()
	for _, l := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if l != "" {
			e.Log(l)
		}
	}
	if err != nil {
		return errors.New("database command failed (see log)")
	}
	return nil
}

func redactPassword(sql string) string {
	for _, kw := range []string{"IDENTIFIED BY '", "PASSWORD '"} {
		if i := strings.Index(sql, kw); i >= 0 {
			j := strings.Index(sql[i+len(kw):], "'")
			if j >= 0 {
				sql = sql[:i+len(kw)] + "********" + sql[i+len(kw)+j:]
			}
		}
	}
	return sql
}

const (
	cronFile = "/etc/cron.d/kitepanel"
	// maxCronCommand: cron silently cuts a command at about 1000 characters.
	maxCronCommand = 900
)

// cronScriptDir holds the commands too long for a crontab line; tests point it elsewhere.
var cronScriptDir = "/var/lib/kite-agent/cron"

func cronScriptFile(id string) string { return cronScriptDir + "/" + id + ".sh" }

func cronDir(c spec.Cron) string {
	if c.SiteID != "" {
		return spec.SiteBase(c.SiteDomain)
	}
	return "/root"
}

// cronCommand is the job's crontab command; long says it runs from its script file.
func cronCommand(c spec.Cron) (cmd string, long bool) {
	to := " >> " + c.LogPath() + " 2>&1"
	// cron treats % as newline unless escaped.
	cmd = strings.ReplaceAll(cronScript(c, cronDir(c)), "%", `\%`) + to
	if len(cmd) > maxCronCommand {
		return "/bin/sh " + cronScriptFile(c.ID) + to, true
	}
	return cmd, false
}

// syncCronScripts writes the script files of long commands and removes the others.
func (e *Executor) syncCronScripts(entries []spec.Cron) error {
	keep := map[string]bool{}
	for _, c := range entries {
		if _, long := cronCommand(c); !long || !c.Enabled {
			continue
		}
		if len(keep) == 0 {
			if err := e.mkdirOwned(cronScriptDir, 0o711, "root"); err != nil {
				return err
			}
		}
		f := cronScriptFile(c.ID)
		keep[f] = true
		if err := e.writeFile(f, []byte(cronScript(c, cronDir(c))+"\n"), 0o600); err != nil {
			return err
		}
		if c.SiteID != "" {
			if err := e.shareWith(f, c.RunAs(), 0o640); err != nil {
				return err
			}
		}
	}
	old, _ := filepath.Glob(cronScriptDir + "/*.sh")
	for _, f := range old {
		if !keep[f] {
			_ = e.removeFile(f)
		}
	}
	return nil
}

// cronPath is runtimePath; tests replace it.
var cronPath = runtimePath

// cronScript is the shell line of a job: its runtimes' PATH, its folder, then the command.
func cronScript(c spec.Cron, dir string) string {
	script := "cd " + dir + " && ( " + c.Command + " )"
	if p := cronPath(c.Runtimes); len(c.Runtimes) > 0 || p != systemPath {
		script = "PATH=" + p + "; export PATH; " + script
	}
	return script
}

// RenderCron builds the /etc/cron.d file for validated entries.
func RenderCron(entries []spec.Cron) string {
	var b strings.Builder
	b.WriteString("# Managed by KitePanel (Cron page). Manual changes are overwritten.\n")
	b.WriteString("SHELL=/bin/sh\nPATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin:/opt/kitepanel/bin\n\n")
	for _, c := range entries {
		if !c.Enabled {
			continue
		}
		cmd, _ := cronCommand(c)
		fmt.Fprintf(&b, "# job %s\n%s %s %s\n", c.ID, c.Schedule, c.RunAs(), cmd)
	}
	return b.String()
}

func (e *Executor) CronSync(ctx context.Context, cs spec.CronSync) error {
	if len(cs.Entries) > 500 {
		return errors.New("too many cron jobs")
	}
	for i := range cs.Entries {
		c := &cs.Entries[i]
		if err := c.Validate(); err != nil {
			return fmt.Errorf("job %s: %w", c.ID, err)
		}
		if c.SiteID != "" && !e.DryRun {
			if _, err := user.Lookup(c.RunAs()); err != nil {
				return fmt.Errorf("job %s: website user missing; re-save the website first", c.ID)
			}
		}
		// The job's log folder must exist, or cron skips the job.
		if c.SiteID != "" && c.SiteFlat {
			if err := e.ensureSiteData(c.SiteDomain, c.RunAs()); err != nil {
				return fmt.Errorf("job %s: %w", c.ID, err)
			}
		}
	}
	if err := e.mkdirOwned(spec.CronLogRoot, 0o750, "root"); err != nil {
		return err
	}
	if err := e.syncCronScripts(cs.Entries); err != nil {
		return err
	}
	// Root only: commands may hold secrets of other websites.
	if err := e.writeFile(cronFile, []byte(RenderCron(cs.Entries)), 0o600); err != nil {
		return err
	}
	e.Log(fmt.Sprintf("%d job(s) scheduled", countEnabled(cs.Entries)))
	return nil
}

func countEnabled(cs []spec.Cron) int {
	n := 0
	for _, c := range cs {
		if c.Enabled {
			n++
		}
	}
	return n
}

// CronRun executes a job once, streaming its output into the job log.
func (e *Executor) CronRun(ctx context.Context, c spec.Cron) error {
	if err := c.Validate(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	script := cronScript(c, cronDir(c))
	if c.SiteID != "" {
		return e.cmd(ctx, "runuser", "-u", c.RunAs(), "--", "/bin/sh", "-c", script)
	}
	return e.cmd(ctx, "/bin/sh", "-c", script)
}

// tailFile returns the last n lines, reading at most maxBytes from the end.
func tailFile(path string, n int, maxBytes int64) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", err
	}
	off := max(st.Size()-maxBytes, 0)
	buf := make([]byte, st.Size()-off)
	// The file may shrink between Stat and the read (log rotation): keep what was read.
	got, err := f.ReadAt(buf, off)
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	buf = buf[:got]
	lines := strings.Split(strings.TrimRight(string(buf), "\n"), "\n")
	if off > 0 && len(lines) > 0 {
		lines = lines[1:] // first line is likely partial
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n"), nil
}
