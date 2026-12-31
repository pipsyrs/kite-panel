package agent

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
)

// Backups are root-only files in /www/backup/<kind>/<name>/<name>_<YYYYmmdd-HHMMSS>.<ext>.
// Website archives are created as root (read-only) but always extracted and swapped in as
// the website's own user, so a crafted archive or a symlink race cannot touch other files.

// backupRoot is spec.BackupRoot; tests point it at a temporary folder.
var backupRoot = spec.BackupRoot

// backupBase is /www/backup, or inside the files sandbox in development.
func (e *Executor) backupBase() string {
	return backupBaseRPC(e.DryRun)
}

func backupBaseRPC(dry bool) string {
	if dry && fsSandbox != "" {
		return filepath.Join(fsSandbox, spec.BackupRoot)
	}
	return backupRoot
}

func backupExt(b spec.BackupJob) string {
	switch {
	case b.Kind == "site" && b.Format == "zip":
		return ".zip"
	case b.Kind == "site":
		return ".tar.gz"
	case b.Engine == "mysql":
		return ".sql.gz"
	}
	return ".dump"
}

// uniqueBackupName is <name>_<now><ext>, a second later while that file exists: two backups
// in the same second must not replace each other (a restore makes a safety copy first).
func uniqueBackupName(dir, name, ext string) string {
	for t := time.Now(); ; t = t.Add(time.Second) {
		n := name + "_" + t.Format("20060102-150405") + ext
		if _, err := os.Lstat(filepath.Join(dir, n)); errors.Is(err, os.ErrNotExist) {
			return n
		}
	}
}

// Backup writes one backup and prunes old ones. It returns {"file","size"}.
func (e *Executor) Backup(ctx context.Context, b spec.BackupJob) (json.RawMessage, error) {
	if err := b.Validate(false); err != nil {
		return nil, err
	}
	dir := filepath.Join(e.backupBase(), b.Kind, b.Name())
	if err := os.MkdirAll(dir, 0o700); err != nil && !e.DryRun {
		return nil, err
	}
	_ = os.Chmod(e.backupBase(), 0o700)
	name := uniqueBackupName(dir, b.Name(), backupExt(b))
	final := filepath.Join(dir, name)
	part := final + ".part"
	if e.steps.total == 0 { // not the safety copy of a restore
		total := 1
		if b.Remote != nil {
			total++
		}
		e.startSteps(total)
		e.beginStep(stepTarget(b))
	}
	var err error
	switch {
	case e.DryRun:
		e.Log("would write " + final)
		if fsSandbox != "" {
			err = os.WriteFile(final, []byte("dry-run backup of "+b.Name()+"\n"), 0o600)
		}
	case b.Kind == "site":
		err = e.backupSite(ctx, b, part)
	default:
		err = e.backupDatabase(ctx, b, part)
	}
	if err == nil {
		err = ctx.Err() // cancelled at the last moment
	}
	if err == nil && !e.DryRun {
		err = os.Rename(part, final)
	}
	if err != nil {
		_ = os.Remove(part)
		return nil, err
	}
	var size int64
	if fi, err := os.Stat(final); err == nil {
		size = fi.Size()
	}
	e.Log(fmt.Sprintf("backup %s (%d bytes)", final, size))
	if b.Keep > 0 {
		e.pruneBackups(dir, b.Name(), b.Keep)
	}
	if b.Remote != nil {
		e.beginStep(stepUpload)
	}
	if err := e.uploadOffsite(ctx, b.Remote, b.Kind, b.Name(), final); err != nil {
		return nil, offsiteErr(err)
	}
	out, _ := json.Marshal(map[string]any{"file": name, "size": size, "offsite": b.Remote != nil})
	return out, nil
}

func stepTarget(b spec.BackupJob) string {
	if b.Kind == "site" {
		return "Website " + b.Domain
	}
	return "Database " + b.DBName
}

func (e *Executor) backupSite(ctx context.Context, b spec.BackupJob, part string) error {
	if b.Format == "zip" {
		return e.zipSite(ctx, b.SiteUser, spec.SiteBase(b.Domain), part)
	}
	return e.tarSite(ctx, spec.SiteBase(b.Domain), part)
}

// agentExe is this binary; its archive-zip/unzip commands run as a website's user.
var agentExe = func() string {
	if p, err := os.Executable(); err == nil {
		return p
	}
	return "/opt/kitepanel/bin/kite-agent"
}

// zipSite writes a zip of the website folder, read as the website's user.
func (e *Executor) zipSite(ctx context.Context, user, base, part string) error {
	if !fileExists(base) {
		return errors.New("the website folder does not exist")
	}
	f, err := os.OpenFile(part, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	c := groupCommand(ctx, "runuser", "-u", user, "--", agentExe(), "archive-zip", base)
	e.Log("$ " + strings.Join(c.Args, " ") + " > " + part)
	var stderr bytes.Buffer
	c.Stdout, c.Stderr = f, &stderr
	err = c.Run()
	e.logOutput(stderr.String())
	if err != nil {
		return errors.New("could not create the zip archive")
	}
	return f.Sync()
}

func (e *Executor) tarSite(ctx context.Context, base, part string) error {
	return e.tarDir(ctx, base, part, "./tmp", "./.kp/tmp")
}

// tarDir archives dir without the given ./paths.
func (e *Executor) tarDir(ctx context.Context, base, part string, exclude ...string) error {
	if !fileExists(base) {
		return errors.New("the website folder does not exist")
	}
	args := []string{"--create", "--gzip", "--file", part}
	for _, x := range exclude {
		args = append(args, "--exclude="+x)
	}
	args = append(args, "--warning=no-file-changed", "-C", base, ".")
	e.Log("$ tar " + strings.Join(args, " "))
	size := tarSize(ctx, base, exclude)
	args = append([]string{fmt.Sprintf("--checkpoint=%d", tarCheckpoint), "--checkpoint-action=echo=" + tarMark + "%u"}, args...)
	c := groupCommand(ctx, "tar", args...)
	out := tarOutput{onBytes: func(n int64) { e.stepDone(n, size) }}
	c.Stdout, c.Stderr = &out, &out
	err := c.Run()
	e.logOutput(out.String())
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() == 1 {
		return os.Chmod(part, 0o600) // files changed while reading: the archive is still usable
	}
	if err != nil {
		return errors.New("could not create the archive")
	}
	return os.Chmod(part, 0o600)
}

func (e *Executor) backupDatabase(ctx context.Context, b spec.BackupJob, part string) error {
	f, err := os.OpenFile(part, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	var c *exec.Cmd
	var w io.Writer = f
	var gz *gzip.Writer
	if b.Engine == "mysql" {
		c = groupCommand(ctx, mysqlDumpCLI(), "--protocol=socket", "-uroot", "--single-transaction", "--quick", "--routines", "--triggers", "--events", "--default-character-set=utf8mb4", b.DBName)
		gz = gzip.NewWriter(f)
		w = gz
	} else {
		c = groupCommand(ctx, "runuser", "-u", "postgres", "--", "pg_dump", "-Fc", "--no-password", b.DBName)
	}
	e.Log("$ " + strings.Join(c.Args, " ") + " > " + part)
	var stderr bytes.Buffer
	c.Stdout, c.Stderr = w, &stderr
	if err := c.Run(); err != nil {
		e.logOutput(stderr.String())
		return errors.New("database dump failed")
	}
	if gz != nil {
		if err := gz.Close(); err != nil {
			return err
		}
	}
	return f.Sync()
}

func (e *Executor) logOutput(s string) {
	for _, l := range strings.Split(strings.TrimSpace(s), "\n") {
		if l != "" {
			e.Log(l)
		}
	}
}

// pruneBackups keeps the newest keep backups of one target.
func (e *Executor) pruneBackups(dir, name string, keep int) {
	list := slices.DeleteFunc(listBackupDir(dir, name), spec.UploadedBackup) // uploads are kept
	sort.Slice(list, func(i, j int) bool { return list[i] > list[j] })       // timestamped names sort by age
	for _, f := range list[min(keep, len(list)):] {
		e.Log("prune " + f)
		_ = os.Remove(filepath.Join(dir, f))
	}
}

func listBackupDir(dir, name string) []string {
	ents, _ := os.ReadDir(dir)
	out := []string{}
	for _, en := range ents {
		if en.Type().IsRegular() && spec.ValidBackupFile(en.Name()) && strings.HasPrefix(en.Name(), name+"_") {
			out = append(out, en.Name())
		}
	}
	return out
}

// Restore replaces a website's files or a database's contents with a backup.
func (e *Executor) Restore(ctx context.Context, b spec.BackupJob) error {
	if err := b.Validate(true); err != nil {
		return err
	}
	if !strings.HasPrefix(b.File, b.Folder()+"_") {
		return errors.New("this backup belongs to another target")
	}
	path := filepath.Join(e.backupBase(), b.Kind, b.Folder(), b.File)
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return errors.New("backup file not found")
	}
	if b.Create {
		e.startSteps(1)
		e.beginStep(stepTarget(b))
		return e.restoreNewDatabase(ctx, b, path)
	}
	e.startSteps(2)
	e.beginStep("Saving the current contents first")
	if e.DryRun {
		e.beginStep(stepTarget(b))
		e.Log("would restore " + path)
		return nil
	}
	if b.Kind == "site" {
		return e.restoreSite(ctx, b, path)
	}
	return e.restoreDatabase(ctx, b, path)
}

func (e *Executor) asSite(ctx context.Context, site string, stdin io.Reader, args ...string) error {
	full := append([]string{"-u", site, "--"}, args...)
	e.Log("$ runuser " + strings.Join(full, " "))
	c := exec.CommandContext(ctx, "runuser", full...)
	c.Stdin = stdin
	var out bytes.Buffer
	c.Stdout, c.Stderr = &out, &out
	err := c.Run()
	e.logOutput(out.String())
	return err
}

func (e *Executor) restoreSite(ctx context.Context, b spec.BackupJob, path string) error {
	site := b.SiteUser
	base := spec.SiteBase(b.Domain)
	if !fileExists(base) {
		return errors.New("the website folder does not exist: save the website first")
	}
	// Safety copy of the current files first.
	pre := spec.BackupJob{Kind: "site", SiteUser: b.SiteUser, Domain: b.Domain}
	if _, err := e.Backup(ctx, pre); err != nil {
		return fmt.Errorf("could not back up the current files first: %w", err)
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	e.beginStep(stepTarget(b))
	extract := e.tarExtract(ctx, site, e.stepFile(f))
	if strings.HasSuffix(path, ".zip") {
		extract = e.zipExtract(ctx, site, f)
	}
	target := base
	if b.Into == "docroot" && b.DocRoot != "." {
		target = base + "/" + b.DocRoot
	}
	return e.restoreInto(ctx, site, base, target, b.Into == "docroot", extract)
}

// restoreSiteFiles extracts a gzip tar of a website folder as the website's user and swaps it in.
func (e *Executor) restoreSiteFiles(ctx context.Context, site, base string, f io.Reader) error {
	return e.restoreInto(ctx, site, base, base, false, e.tarExtract(ctx, site, f))
}

type extractFunc func(stageDir string) error

func (e *Executor) tarExtract(ctx context.Context, site string, f io.Reader) extractFunc {
	return func(stageDir string) error {
		return e.asSite(ctx, site, f, "tar", "--extract", "--gzip", "--file", "-", "--no-same-owner", "--preserve-permissions", "-C", stageDir)
	}
}

// zipExtract unpacks a zip as the website's user; the open file is handed over as stdin.
func (e *Executor) zipExtract(ctx context.Context, site string, f *os.File) extractFunc {
	return func(stageDir string) error {
		return e.asSite(ctx, site, f, agentExe(), "archive-unzip", stageDir)
	}
}

// restoreInto extracts an archive next to target (as the website's user) and swaps it in.
// files marks an archive from elsewhere restored into the document root: a single top
// folder (site.com/, public_html/) is unwrapped, and the panel's own folders are kept.
func (e *Executor) restoreInto(ctx context.Context, site, base, target string, files bool, extract extractFunc) error {
	stage := ".kp-restore-" + time.Now().Format("20060102150405")
	stageDir := base + "/" + stage
	if err := e.asSite(ctx, site, nil, "mkdir", "-m", "0700", "--", stageDir); err != nil {
		return errors.New("could not prepare the restore folder")
	}
	cleanup := func() { _ = e.asSite(context.WithoutCancel(ctx), site, nil, "rm", "-rf", "--", stageDir) }
	if err := extract(stageDir); err != nil {
		cleanup()
		return errors.New("could not extract the backup: the current files were not changed")
	}
	src := stageDir
	if files {
		if ents, _ := os.ReadDir(stageDir); len(ents) == 1 && ents[0].IsDir() {
			src = stageDir + "/" + ents[0].Name()
			e.Log("using the contents of the archive's top folder " + ents[0].Name() + "/")
		}
	}
	// Folders the panel keeps in the website folder are never replaced by files from elsewhere.
	kept := func(n string) bool {
		if n == stage {
			return true
		}
		if target != base {
			return false
		}
		return n == "tmp" || files && (n == "logs" || n == spec.FlatDataDir)
	}
	if target != base {
		if err := e.asSite(ctx, site, nil, "mkdir", "-p", "--", target); err != nil {
			cleanup()
			return errors.New("could not create the document root")
		}
	}
	// Swap: remove current entries, then move the restored ones in.
	ents, err := os.ReadDir(target)
	if err != nil {
		cleanup()
		return err
	}
	for _, en := range ents {
		if n := en.Name(); !kept(n) {
			if err := e.asSite(ctx, site, nil, "rm", "-rf", "--", target+"/"+n); err != nil {
				cleanup()
				return errors.New("could not remove " + n + "; a copy of the previous files is in the backups")
			}
		}
	}
	restored, _ := os.ReadDir(src)
	for _, en := range restored {
		if n := en.Name(); !kept(n) {
			if err := e.asSite(ctx, site, nil, "mv", "-T", "--", src+"/"+n, target+"/"+n); err != nil {
				cleanup()
				return errors.New("could not move " + n + " into place; a copy of the previous files is in the backups")
			}
		}
	}
	cleanup()
	return nil
}

func (e *Executor) restoreDatabase(ctx context.Context, b spec.BackupJob, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	login := loginOf(b)
	if err := e.checkLogin(ctx, login); err != nil {
		return err
	}
	// Safety copy of the current contents first, as for websites.
	prev, err := e.safetyCopy(ctx, b)
	if err != nil {
		return fmt.Errorf("could not back up the current contents first: %w", err)
	}
	e.beginStep(stepTarget(b))
	dump := e.stepFile(f)
	load := func(ctx context.Context, r io.Reader, name string) error { return e.importOwned(ctx, login, r, name) }
	if spec.UploadedBackup(path) {
		return load(ctx, dump, path) // may hold only some tables: the others stay
	}
	return e.replaceDatabase(ctx, b, dump, path, prev, load)
}

// safetyCopy backs up what a database holds now and returns the file.
func (e *Executor) safetyCopy(ctx context.Context, b spec.BackupJob) (string, error) {
	raw, err := e.Backup(ctx, spec.BackupJob{Kind: "database", Engine: b.Engine, DBName: b.DBName, DBUser: b.DBUser})
	if err != nil {
		return "", err
	}
	var made struct {
		File string `json:"file"`
	}
	if err := json.Unmarshal(raw, &made); err != nil {
		return "", err
	}
	return filepath.Join(e.backupBase(), "database", b.Name(), made.File), nil
}

// restoreNewDatabase creates a database with its login and loads the backup into it. Both are
// removed again when that fails, so it can simply be tried once more.
func (e *Executor) restoreNewDatabase(ctx context.Context, b spec.BackupJob, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	d := spec.Database{Engine: b.Engine, Name: b.DBName, User: b.DBUser, Password: b.DBPassword}
	if err := e.Database(ctx, spec.ActionDBCreate, d); err != nil {
		return err
	}
	if err := e.importOwned(ctx, loginOf(b), e.stepFile(f), path); err != nil {
		cctx, cancel := cleanupContext(ctx)
		defer cancel()
		if derr := e.Database(cctx, spec.ActionDBDelete, d); derr != nil {
			e.Log("the new database could not be removed: " + derr.Error())
		}
		return err
	}
	return nil
}

// loadFunc imports a dump into a database.
type loadFunc func(ctx context.Context, r io.Reader, name string) error

// replaceDatabase imports a backup made by KitePanel into an emptied database, so tables made
// after it do not stay. When the import fails, the contents saved in prev (a dump made here a
// moment ago) are put back as they were.
func (e *Executor) replaceDatabase(ctx context.Context, b spec.BackupJob, r io.Reader, name, prev string, load loadFunc) error {
	if err := e.emptyDatabase(ctx, b); err != nil {
		return err
	}
	err := load(ctx, r, name)
	if err == nil {
		return nil
	}
	e.Log("putting the previous contents back")
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Hour) // also after a stopped job
	defer cancel()
	f, oerr := os.Open(prev)
	if oerr != nil {
		return err
	}
	defer f.Close()
	if e.emptyDatabase(cctx, b) != nil || e.importSuperuser(cctx, b, f, prev) != nil {
		return errors.New("the import failed and the previous contents could not be put back; see the log above")
	}
	return errors.New("the import failed, so the previous contents were put back; see the log above")
}

var charsetRe = regexp.MustCompile(`^[a-z0-9_]{1,64}$`)

// emptyDatabase drops and recreates a database; its user and their rights stay.
func (e *Executor) emptyDatabase(ctx context.Context, b spec.BackupJob) error {
	name, args := dbClient(b.Engine)
	if b.Engine == "postgresql" {
		return e.sqlExec(ctx, name, args, []string{
			fmt.Sprintf(`DROP DATABASE IF EXISTS "%s" WITH (FORCE);`, b.DBName),
			fmt.Sprintf(`CREATE DATABASE "%s" OWNER "%s" ENCODING 'UTF8';`, b.DBName, b.DBUser),
			fmt.Sprintf(`REVOKE ALL ON DATABASE "%s" FROM PUBLIC;`, b.DBName),
		})
	}
	charset, collation := "utf8mb4", "utf8mb4_unicode_ci"
	out, err := dbQuery(ctx, b.Engine, fmt.Sprintf("SELECT DEFAULT_CHARACTER_SET_NAME, DEFAULT_COLLATION_NAME FROM information_schema.SCHEMATA WHERE SCHEMA_NAME='%s'", b.DBName))
	if f := strings.Fields(out); err == nil && len(f) == 2 && charsetRe.MatchString(f[0]) && charsetRe.MatchString(f[1]) {
		charset, collation = f[0], f[1]
	}
	return e.sqlExec(ctx, name, args, []string{
		fmt.Sprintf("DROP DATABASE IF EXISTS `%s`;", b.DBName),
		fmt.Sprintf("CREATE DATABASE `%s` CHARACTER SET %s COLLATE %s;", b.DBName, charset, collation),
	})
}

// mysqlImport loads a dump as the database superuser. Binary mode turns off the client's own
// commands: a "\! command" hidden in a dump would run as root on the server.
func mysqlImport(ctx context.Context, db string, dump io.Reader) *exec.Cmd {
	c := exec.CommandContext(ctx, mysqlCLI(), "--protocol=socket", "-uroot", "--binary-mode", "--default-character-set=utf8mb4", db)
	c.Stdin = skipSandboxLine(dump)
	return c
}

// skipSandboxLine drops the "enable the sandbox mode" command mariadb-dump writes first:
// some clients refuse it in binary mode, which already does its work.
func skipSandboxLine(r io.Reader) io.Reader {
	const mark = `/*M!999999\-`
	br := bufio.NewReader(r)
	if head, _ := br.Peek(len(mark)); string(head) == mark {
		if _, err := br.ReadSlice('\n'); err != nil {
			return br // not the short line it should be: the client reports the rest
		}
	}
	return br
}

// importSuperuser loads a dump as the database superuser; the file name says its type:
// .sql.gz, .sql or .dump (PostgreSQL custom format). Only for dumps KitePanel made: full
// server restores and putting contents back. Everything else goes through importOwned.
func (e *Executor) importSuperuser(ctx context.Context, b spec.BackupJob, r io.Reader, name string) error {
	if strings.HasSuffix(name, ".gz") {
		gz, err := gzip.NewReader(r)
		if err != nil {
			return errors.New("the backup is not a valid gzip file")
		}
		r = gz
	}
	var c *exec.Cmd
	switch {
	case b.Engine == "mysql":
		c = mysqlImport(ctx, b.DBName, r)
	case strings.HasSuffix(name, ".dump"):
		c = exec.CommandContext(ctx, "runuser", "-u", "postgres", "--", "pg_restore", "--clean", "--if-exists", "--no-owner",
			"--no-privileges", "--role="+b.DBUser, "--single-transaction", "-d", b.DBName)
	default:
		// A plain SQL dump: objects it creates belong to the database's own user.
		c = exec.CommandContext(ctx, "runuser", "-u", "postgres", "--", "psql", "-X", "-q", "-v", "ON_ERROR_STOP=1", "--single-transaction", "-d", b.DBName)
		r = io.MultiReader(strings.NewReader("SET ROLE \""+b.DBUser+"\";\n"), r)
	}
	if c.Stdin == nil {
		c.Stdin = r
	}
	e.Log("$ " + strings.Join(c.Args, " ") + " < " + name)
	var out bytes.Buffer
	c.Stdout, c.Stderr = &out, &out
	err := c.Run()
	e.logOutput(out.String())
	if err != nil {
		return errors.New("restore failed; see the log above")
	}
	return nil
}

// --- RPC: list and delete ---

type BackupFile struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
	File string `json:"file"`
	Path string `json:"path"` // as seen by the file manager
	Size int64  `json:"size"`
	Time int64  `json:"time"`
	// Contents of a website backup that holds more than files.
	Contents *spec.BackupContents `json:"contents,omitempty"`
}

func backupList(dry bool) []BackupFile {
	root := backupBaseRPC(dry)
	out := []BackupFile{}
	for _, kind := range []string{"site", "database", "full"} {
		names, _ := os.ReadDir(filepath.Join(root, kind))
		for _, n := range names {
			if !n.IsDir() {
				continue
			}
			dir := filepath.Join(root, kind, n.Name())
			for _, f := range listBackupDir(dir, n.Name()) {
				fi, err := os.Lstat(filepath.Join(dir, f))
				if err != nil {
					continue
				}
				b := BackupFile{Kind: kind, Name: n.Name(), File: f, Size: fi.Size(), Time: fi.ModTime().Unix(),
					Path: spec.BackupRoot + "/" + kind + "/" + n.Name() + "/" + f}
				if kind == "site" && strings.HasSuffix(f, spec.SiteBackupExt) {
					b.Contents = siteContents(filepath.Join(dir, f), fi)
				}
				out = append(out, b)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Time > out[j].Time })
	return out
}

func (r *RPC) backupList(_ context.Context, _ protocol.Request) (any, error) {
	return backupList(r.DryRun), nil
}

func (r *RPC) backupDelete(_ context.Context, req protocol.Request) (any, error) {
	var q struct {
		Kind string `json:"kind"`
		Name string `json:"name"`
		File string `json:"file"`
	}
	if err := params(req, &q); err != nil {
		return nil, err
	}
	if (q.Kind != "site" && q.Kind != "database" && q.Kind != "full") || !spec.ValidBackupFile(q.File) || !strings.HasPrefix(q.File, q.Name+"_") ||
		strings.ContainsAny(q.Name, "/\\") || q.Name == "" || q.Name == "." || q.Name == ".." {
		return nil, userErr("invalid backup")
	}
	p := filepath.Join(backupBaseRPC(r.DryRun), q.Kind, q.Name, q.File)
	if fi, err := os.Lstat(p); err != nil || !fi.Mode().IsRegular() {
		return nil, userErr("backup not found")
	}
	if err := os.Remove(p); err != nil {
		return nil, userErr("could not delete the backup")
	}
	return map[string]bool{"ok": true}, nil
}
