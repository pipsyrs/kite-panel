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
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/kitepanel/kitepanel/internal/spec"
)

// Website copies (staging): the files are read as the original website's user and written as
// the copy's, so nothing the original's user could not read ends up in the copy.

// SiteClone creates the copy with its certificate, files and databases. A failed copy leaves an
// empty website behind: its files and databases are removed again.
func (e *Executor) SiteClone(ctx context.Context, c spec.SiteClone) (json.RawMessage, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	var done spec.SiteCloneResult
	err := e.siteClone(ctx, c, &done)
	b, _ := json.Marshal(done)
	return b, err
}

func (e *Executor) siteClone(ctx context.Context, c spec.SiteClone, done *spec.SiteCloneResult) error {
	if err := folderEmpty(spec.SiteBase(c.Site.Domain)); err != nil && !e.DryRun {
		return err
	}
	if !e.DryRun {
		if fi, err := os.Lstat(spec.SiteBase(c.From.Domain)); err != nil || !fi.IsDir() {
			return errors.New("the original website's folder is missing")
		}
	}
	steps := 4 + len(c.Databases)
	if c.SSL {
		steps++
	}
	e.startSteps(steps)
	e.beginStep("Website " + c.Site.Domain)
	closed := func(s spec.Site) spec.Site { s.Enabled = false; return s }
	if _, err := e.SiteApply(ctx, closed(c.Site), false); err != nil {
		return err
	}
	if c.SSL {
		e.beginStep("SSL certificate")
		s := c.Site
		s.SSL = true
		if raw, err := e.SiteApply(ctx, closed(s), true); err == nil {
			c.Site = s
			_ = json.Unmarshal(raw, done)
		} else if ctx.Err() == nil {
			e.Log("no certificate yet, going on without: " + err.Error())
			e.Log("request it again in the website's SSL tab once its domain points to this server")
		}
	}
	err := e.cloneContent(ctx, c, done)
	if err == nil {
		e.beginStep("Opening the copy")
		if _, err = e.SiteApply(ctx, c.Site, false); err == nil {
			done.Site = true
			e.Log("==> the copy is ready: " + siteURL(c.Site))
			return nil
		}
	}
	e.undoClone(ctx, c, done, err)
	err = fmt.Errorf("the website was created, but the copy failed: %w", err)
	ctx, cancel := cleanupContext(ctx)
	defer cancel()
	if _, oerr := e.SiteApply(ctx, c.Site, false); oerr != nil {
		return errors.Join(err, fmt.Errorf("could not open the website: %w", oerr))
	}
	done.Site = true
	return err
}

func (e *Executor) cloneContent(ctx context.Context, c spec.SiteClone, done *spec.SiteCloneResult) error {
	e.beginStep("Files of " + c.From.Domain)
	if err := e.copySiteFiles(ctx, c.From, c.Site); err != nil {
		return err
	}
	for _, d := range c.Databases {
		e.beginStep("Database " + d.From.Name + " → " + d.To.Name)
		if err := e.Database(ctx, spec.ActionDBCreate, d.To); err != nil {
			return fmt.Errorf("could not create the database %s: %w", d.To.Name, err)
		}
		done.Databases = append(done.Databases, d.To.Name)
		if err := e.copyDatabase(ctx, d); err != nil {
			return err
		}
	}
	e.beginStep("Configuration")
	return e.cloneConfigure(ctx, c)
}

// undoClone removes the files and the databases of a failed copy.
func (e *Executor) undoClone(ctx context.Context, c spec.SiteClone, done *spec.SiteCloneResult, why error) {
	e.Log("ERROR: " + why.Error())
	e.Log("removing the files and the databases of the failed copy")
	ctx, cancel := cleanupContext(ctx)
	defer cancel()
	for _, d := range c.Databases {
		if !slices.Contains(done.Databases, d.To.Name) {
			continue
		}
		if err := e.Database(ctx, spec.ActionDBDelete, d.To); err != nil {
			e.Log("could not remove the database " + d.To.Name + ": " + err.Error())
		} else {
			done.Databases = slices.DeleteFunc(done.Databases, func(n string) bool { return n == d.To.Name })
		}
	}
	if err := e.emptyFolder(spec.SiteBase(c.Site.Domain)); err != nil {
		e.Log("could not remove the files: " + err.Error())
	}
}

var cloneEnv = []string{"PATH=/usr/local/bin:/usr/bin:/bin", "LC_ALL=C.UTF-8"}

// copySiteFiles streams the original's folder through tar: read as its user, written as the
// copy's user.
func (e *Executor) copySiteFiles(ctx context.Context, from, to spec.Site) error {
	src, dst := spec.SiteBase(from.Domain), spec.SiteBase(to.Domain)
	args := []string{"-C", src, "--one-file-system", "--ignore-failed-read", "--exclude=./.kp-restore-*"}
	if !from.Flat {
		args = append(args, "--exclude=./logs/*", "--exclude=./tmp/*") // the panel's, per website
	}
	args = append(args, "-cf", "-", ".")
	e.Log("$ tar " + strings.Join(args, " ") + " | tar -C " + dst + " -xpf -")
	if e.DryRun {
		return nil
	}
	fromCred, err := userCred(from.User)
	if err != nil {
		return err
	}
	toCred, err := userCred(to.User)
	if err != nil {
		return err
	}
	pr, pw, err := os.Pipe()
	if err != nil {
		return err
	}
	var stderr bytes.Buffer
	tar := exec.CommandContext(ctx, "tar", args...)
	tar.Env, tar.Dir = cloneEnv, "/"
	tar.Stdout, tar.Stderr = pw, &limitBuf{b: &stderr, n: 64 << 10}
	tar.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Credential: fromCred}
	if err := tar.Start(); err != nil {
		pr.Close()
		pw.Close()
		return err
	}
	pw.Close()
	xerr := e.cmdInputAs(ctx, cloneEnv, toCred, pr, "tar", "-C", dst, "--no-same-owner", "-xpf", "-")
	pr.Close()
	cerr := tar.Wait()
	e.logOutput(stderr.String())
	if xerr != nil {
		return errors.New("could not write the copy's files (see log)")
	}
	var ee *exec.ExitError
	if cerr != nil && !(errors.As(cerr, &ee) && ee.ExitCode() == 1) { // 1: files changed while read
		return errors.New("could not read the original's files (see log)")
	}
	return nil
}

// limitBuf keeps the first n bytes written to it.
type limitBuf struct {
	b *bytes.Buffer
	n int
}

func (l *limitBuf) Write(p []byte) (int, error) {
	if room := l.n - l.b.Len(); room > 0 {
		l.b.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

// copyDatabase streams a dump of the original into the new database. Routines and views keep
// working as the new database's own user.
func (e *Executor) copyDatabase(ctx context.Context, d spec.CloneDB) error {
	var dump *exec.Cmd
	name := ".sql"
	if d.From.Engine == "mysql" {
		dump = groupCommand(ctx, mysqlDumpCLI(), "--protocol=socket", "-uroot", "--single-transaction", "--quick", "--routines", "--triggers",
			"--events", "--default-character-set=utf8mb4", d.From.Name)
	} else {
		dump = groupCommand(ctx, "runuser", "-u", "postgres", "--", "pg_dump", "-Fc", "--no-owner", "--no-privileges", "--no-password", d.From.Name)
		name = ".dump"
	}
	e.Log("$ " + strings.Join(dump.Args, " ") + " | import into " + d.To.Name)
	if e.DryRun {
		return nil
	}
	pr, pw, err := os.Pipe()
	if err != nil {
		return err
	}
	var stderr bytes.Buffer
	dump.Stdout, dump.Stderr = pw, &limitBuf{b: &stderr, n: 64 << 10}
	if err := dump.Start(); err != nil {
		pr.Close()
		pw.Close()
		return err
	}
	pw.Close()
	var in io.Reader = pr
	if d.From.Engine == "mysql" {
		// DEFINER=`old`@`localhost` would run the copy's routines as the original's user.
		in = newReplaceReader(pr, []byte("DEFINER=`"+d.From.User+"`@"), []byte("DEFINER=`"+d.To.User+"`@"))
	}
	ierr := e.importDatabase(ctx, spec.BackupJob{Kind: "database", Engine: d.To.Engine, DBName: d.To.Name, DBUser: d.To.User}, in, name)
	_, _ = io.Copy(io.Discard, pr) // let the dump finish after an import error
	pr.Close()
	derr := dump.Wait()
	e.logOutput(stderr.String())
	if derr != nil {
		return fmt.Errorf("could not read the database %s (see log)", d.From.Name)
	}
	if ierr != nil {
		return fmt.Errorf("could not copy into the database %s (see log)", d.To.Name)
	}
	return nil
}

// replaceReader replaces old with new in a stream, also across reads.
type replaceReader struct {
	r        io.Reader
	old, new []byte
	in, out  []byte
	buf      []byte
	eof      bool
}

func newReplaceReader(r io.Reader, old, new []byte) *replaceReader {
	return &replaceReader{r: r, old: old, new: new}
}

func (x *replaceReader) Read(p []byte) (int, error) {
	for len(x.out) == 0 {
		if x.eof {
			if len(x.in) == 0 {
				return 0, io.EOF
			}
			x.out, x.in = x.in, nil
			break
		}
		if x.buf == nil {
			x.buf = make([]byte, 64<<10)
		}
		n, err := x.r.Read(x.buf)
		x.in = append(x.in, x.buf[:n]...)
		if err == io.EOF {
			x.eof = true
		} else if err != nil {
			return 0, err
		}
		// Replace every whole match, then hold back a tail that may start one.
		var out []byte
		in := x.in
		for i := bytes.Index(in, x.old); i >= 0; i = bytes.Index(in, x.old) {
			out = append(append(out, in[:i]...), x.new...)
			in = in[i+len(x.old):]
		}
		keep := min(len(x.old)-1, len(in))
		if x.eof {
			keep = 0
		}
		x.out = append(out, in[:len(in)-keep]...)
		x.in = append([]byte(nil), in[len(in)-keep:]...)
	}
	n := copy(p, x.out)
	x.out = x.out[n:]
	return n, nil
}

// cloneConfigure points a WordPress or Laravel copy at its own databases and address.
func (e *Executor) cloneConfigure(ctx context.Context, c spec.SiteClone) error {
	base := spec.SiteBase(c.Site.Domain)
	if e.DryRun {
		return nil
	}
	if cfg, err := readInside(base, "wp-config.php", 1<<20); err == nil {
		return e.cloneWordPress(ctx, c, cfg)
	}
	if env, err := readInside(base, ".env", 1<<20); err == nil && fileExistsInside(base, "artisan") {
		return e.cloneLaravel(ctx, c, env)
	}
	if len(c.Databases) > 0 {
		e.Log("NOTE: no WordPress or Laravel found: point the copy's own configuration at its new database(s)")
	}
	return nil
}

func fileExistsInside(base, rel string) bool {
	root, err := os.OpenRoot(base)
	if err != nil {
		return false
	}
	defer root.Close()
	fi, err := root.Lstat(rel)
	return err == nil && fi.Mode().IsRegular()
}

// cloneDBFor is the copied database that replaces name.
func cloneDBFor(c spec.SiteClone, name string) (spec.CloneDB, bool) {
	i := slices.IndexFunc(c.Databases, func(d spec.CloneDB) bool { return d.From.Name == name })
	if i < 0 {
		return spec.CloneDB{}, false
	}
	return c.Databases[i], true
}

var wpDefineRe = regexp.MustCompile(`define\(\s*['"](DB_NAME|DB_USER|DB_PASSWORD)['"]\s*,\s*('(?:[^'\\]|\\.)*'|"(?:[^"\\]|\\.)*")\s*\)`)

// wpDefine reads a define( 'DB_…', '…' ) value.
func wpDefine(cfg, key string) string {
	for _, m := range wpDefineRe.FindAllStringSubmatch(cfg, -1) {
		if m[1] == key {
			return m[2][1 : len(m[2])-1]
		}
	}
	return ""
}

// rewriteWPConfig sets the database and replaces the original's address.
func rewriteWPConfig(cfg string, d spec.CloneDB, from, to string) string {
	vals := map[string]string{"DB_NAME": d.To.Name, "DB_USER": d.To.User, "DB_PASSWORD": d.To.Password}
	cfg = wpDefineRe.ReplaceAllStringFunc(cfg, func(m string) string {
		key := wpDefineRe.FindStringSubmatch(m)[1]
		return "define( '" + key + "', '" + vals[key] + "' )" // validated: no quotes or backslashes
	})
	return strings.NewReplacer("//"+from, "//"+to, "//www."+from, "//"+to).Replace(cfg)
}

func (e *Executor) cloneWordPress(ctx context.Context, c spec.SiteClone, cfg string) error {
	base := spec.SiteBase(c.Site.Domain)
	d, ok := cloneDBFor(c, wpDefine(cfg, "DB_NAME"))
	if !ok {
		e.Log("NOTE: WordPress uses a database that was not copied; the copy shares it with the original")
		return nil
	}
	e.Log("WordPress: using " + d.To.Name + " and " + siteURL(c.Site))
	if err := e.writeOwned(base, "wp-config.php", []byte(rewriteWPConfig(cfg, d, c.From.Domain, c.Site.Domain)), 0o640, c.Site.User); err != nil {
		return err
	}
	if c.From.Domain == c.Site.Domain { // an import: the address stays
		return nil
	}
	cred, err := userCred(c.Site.User)
	if err != nil {
		return err
	}
	pairs, _ := json.Marshal(urlPairs(c.From.Domain, siteURL(c.Site)))
	env := append(slices.Clone(cloneEnv), "KP_DB_NAME="+d.To.Name, "KP_DB_USER="+d.To.User, "KP_DB_PASS="+d.To.Password, "KP_PAIRS="+string(pairs))
	f, err := scriptFile(wpReplacePHP)
	if err != nil {
		return err
	}
	defer f.Close()
	e.Log("$ php (replace " + c.From.Domain + " with " + c.Site.Domain + " in the database)")
	if err := e.cmdInputAs(ctx, env, cred, f, phpBinRoot+"/php"+c.Site.PHPVersion, "-d", "display_errors=stderr"); err != nil {
		return errors.New("could not change the address in the WordPress database (see log)")
	}
	return nil
}

// urlPairs maps the original's addresses, also JSON-escaped, to the copy's.
func urlPairs(from, to string) map[string]string {
	jsonTo := strings.ReplaceAll(to, "/", `\/`)
	out := map[string]string{}
	for _, scheme := range []string{"https", "http"} {
		for _, host := range []string{from, "www." + from} {
			out[scheme+"://"+host] = to
			out[scheme+`:\/\/`+host] = jsonTo
		}
	}
	return out
}

// scriptFile hands a script to php on its input; nothing is written to disk.
func scriptFile(src string) (*os.File, error) {
	pr, pw, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	go func() {
		_, _ = io.WriteString(pw, src)
		pw.Close()
	}()
	return pr, nil
}

// wpReplaceFuncs replace addresses, unpacking PHP-serialized values so their lengths stay
// right. Objects are left alone: their classes are not loaded.
const wpReplaceFuncs = `
function kp_has($v, $pairs) { foreach ($pairs as $k => $_) { if (strpos($v, $k) !== false) return true; } return false; }
function kp_fix($v, $pairs) {
    if (!is_string($v) || !kp_has($v, $pairs)) return $v;
    if (preg_match('/^(a|s|i|d|b|O|C|N):/', $v)) {
        $u = @unserialize($v, ['allowed_classes' => false]);
        if ($u !== false && !is_string($u)) return serialize(kp_walk($u, $pairs));
        if (is_string($u)) return serialize(kp_fix($u, $pairs));
    }
    return strtr($v, $pairs);
}
function kp_walk($d, $pairs) {
    if (is_string($d)) return kp_fix($d, $pairs);
    if (is_array($d)) { foreach ($d as $k => $x) $d[$k] = kp_walk($x, $pairs); }
    return $d;
}
`

// wpReplacePHP replaces addresses in every text column of the copy's database.
const wpReplacePHP = `<?php
mysqli_report(MYSQLI_REPORT_ERROR | MYSQLI_REPORT_STRICT);
$pairs = json_decode(getenv('KP_PAIRS'), true);
$db = new mysqli('localhost', getenv('KP_DB_USER'), getenv('KP_DB_PASS'), getenv('KP_DB_NAME'));
$db->set_charset('utf8mb4');
` + wpReplaceFuncs + `$changed = 0;
$tables = $db->query("SHOW FULL TABLES WHERE Table_type = 'BASE TABLE'")->fetch_all();
foreach ($tables as $t) {
    $table = $t[0];
    $q = '` + "`" + `' . str_replace('` + "`" + `', '` + "``" + `', $table) . '` + "`" + `';
    $pk = []; $text = [];
    foreach ($db->query("SHOW COLUMNS FROM $q")->fetch_all(MYSQLI_ASSOC) as $c) {
        if ($c['Key'] === 'PRI') $pk[] = $c['Field'];
        if (preg_match('/char|text|json/i', $c['Type'])) $text[] = $c['Field'];
    }
    if (!$text) continue;
    if (!$pk) { fwrite(STDERR, "skipped $table: no primary key\n"); continue; }
    $col = function ($n) { return '` + "`" + `' . str_replace('` + "`" + `', '` + "``" + `', $n) . '` + "`" + `'; };
    $like = [];
    foreach ($text as $c) foreach ($pairs as $k => $_) $like[] = $col($c) . " LIKE '%" . $db->real_escape_string(addcslashes($k, '%_\\')) . "%'";
    $sel = implode(',', array_map($col, array_unique(array_merge($pk, $text))));
    $res = $db->query("SELECT $sel FROM $q WHERE " . implode(' OR ', $like));
    $rows = $res->fetch_all(MYSQLI_ASSOC);
    $res->free();
    foreach ($rows as $row) {
        $set = []; $vals = [];
        foreach ($text as $c) {
            $n = kp_fix($row[$c], $pairs);
            if ($n !== $row[$c]) { $set[] = $col($c) . ' = ?'; $vals[] = $n; }
        }
        if (!$set) continue;
        $where = [];
        foreach ($pk as $p) { $where[] = $col($p) . ' = ?'; $vals[] = $row[$p]; }
        $st = $db->prepare("UPDATE $q SET " . implode(', ', $set) . ' WHERE ' . implode(' AND ', $where));
        $st->bind_param(str_repeat('s', count($vals)), ...$vals);
        $st->execute();
        $changed += $st->affected_rows;
        $st->close();
    }
}
echo "WordPress: $changed rows now use the new address\n";
`

func (e *Executor) cloneLaravel(ctx context.Context, c spec.SiteClone, env string) error {
	base := spec.SiteBase(c.Site.Domain)
	set := [][2]string{{"APP_URL", siteURL(c.Site)}}
	d, ok := cloneDBFor(c, envValue(env, "DB_DATABASE"))
	if ok {
		set = append(set, [][2]string{{"DB_DATABASE", d.To.Name}, {"DB_USERNAME", d.To.User}, {"DB_PASSWORD", envQuote(d.To.Password)}}...)
		if d.Port > 0 && envValue(env, "DB_PORT") != "" {
			set = append(set, [2]string{"DB_PORT", strconv.Itoa(d.Port)})
		}
	} else if len(c.Databases) > 0 {
		e.Log("NOTE: Laravel uses a database that was not copied; the copy shares it with the original")
	}
	e.Log("Laravel: APP_URL " + siteURL(c.Site))
	if err := e.writeOwned(base, ".env", []byte(setEnvLines(env, set)), 0o600, c.Site.User); err != nil {
		return err
	}
	if !fileExistsInside(base, "bootstrap/cache/config.php") {
		return nil
	}
	cred, err := userCred(c.Site.User)
	if err != nil {
		return err
	}
	e.Log("$ php artisan config:cache")
	if err := e.cmdEnvAs(ctx, cloneEnv, cred, phpBinRoot+"/php"+c.Site.PHPVersion, base+"/artisan", "--no-ansi", "--no-interaction", "config:cache"); err != nil {
		return errors.New("php artisan config:cache failed (see log): the copy would use the original's settings")
	}
	return nil
}

// envValue reads KEY=value from a .env file, without quotes.
func envValue(env, key string) string {
	for _, l := range strings.Split(env, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(l), key+"="); ok {
			return strings.Trim(strings.TrimSpace(v), `"'`)
		}
	}
	return ""
}

// setEnvLines sets keys in a .env file, keeping everything else.
func setEnvLines(env string, set [][2]string) string {
	lines := strings.Split(strings.TrimRight(env, "\n"), "\n")
	for _, kv := range set {
		line := kv[0] + "=" + kv[1]
		at := slices.IndexFunc(lines, func(l string) bool { return strings.HasPrefix(strings.TrimSpace(l), kv[0]+"=") })
		if at < 0 {
			lines = append(lines, line)
		} else {
			lines[at] = line
		}
	}
	return strings.Join(lines, "\n") + "\n"
}
