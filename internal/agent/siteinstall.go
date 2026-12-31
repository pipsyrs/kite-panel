package agent

import (
	"context"
	"crypto/rand"
	"crypto/sha1" // the only checksum wordpress.org publishes for a release
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/kitepanel/kitepanel/internal/spec"
)

// One-click websites: WordPress and Laravel. Everything from the internet is unpacked and run
// as the website's user, never as root.

// installExtensions are the PHP extensions an application cannot run without.
var installExtensions = map[string][]string{
	"wordpress": {"mysqli", "curl", "mbstring", "xml"},
	"laravel":   {"curl", "mbstring", "xml", "zip"},
}

// SiteInstall creates a website with its certificate, database and application. When the
// application fails after the website was created, the empty website stays: its files and
// database are removed again.
func (e *Executor) SiteInstall(ctx context.Context, i spec.SiteInstall) (json.RawMessage, error) {
	if err := i.Validate(); err != nil {
		return nil, err
	}
	var done spec.SiteInstallResult
	err := e.siteInstall(ctx, i, &done)
	b, _ := json.Marshal(done)
	return b, err
}

func (e *Executor) siteInstall(ctx context.Context, i spec.SiteInstall, done *spec.SiteInstallResult) error {
	name, base := spec.InstallApps[i.App], spec.SiteBase(i.Site.Domain)
	done.Untouched = true
	// Files kept from a deleted website are somebody's data.
	if err := folderEmpty(base); err != nil && !e.DryRun {
		return err
	}
	if err := e.installReady(ctx, i); err != nil {
		return err
	}
	steps := 4
	if i.SSL {
		steps++
	}
	e.startSteps(steps)
	// Downloaded first: when wordpress.org refuses, nothing has been created yet.
	var archive *os.File
	if i.App == "wordpress" {
		e.beginStep("Download WordPress")
		if !e.DryRun {
			var err error
			if archive, err = e.fetchWordPress(ctx); err != nil {
				return fmt.Errorf("nothing was created: %w", err)
			}
			defer os.Remove(archive.Name())
			defer archive.Close()
		}
	}
	done.Untouched = false
	e.beginStep("Website " + i.Site.Domain)
	// Closed (503) until the application is set up: before that, WordPress offers its
	// installer to the first visitor, and bots follow new certificates within seconds.
	closed := func(s spec.Site) spec.Site { s.Enabled = false; return s }
	if _, err := e.SiteApply(ctx, closed(i.Site), false); err != nil {
		return err
	}
	if i.SSL {
		e.beginStep("SSL certificate")
		s := i.Site
		s.SSL = true
		if raw, err := e.SiteApply(ctx, closed(s), true); err == nil {
			i.Site = s
			_ = json.Unmarshal(raw, done)
		} else if ctx.Err() == nil {
			e.Log("no certificate yet, going on without: " + err.Error())
			e.Log("request it again in the website's SSL tab once its domain points to this server")
		}
	}
	err := e.installApp(ctx, i, archive, done)
	if err == nil {
		e.Log("opening the website")
		if _, err = e.SiteApply(ctx, i.Site, false); err == nil {
			done.Site = true
			e.Log("==> " + name + " is ready: " + siteURL(i.Site))
			return nil
		}
		// Kept, it would be a website nobody has the admin password of.
		e.undoInstall(ctx, i, done, err)
		return fmt.Errorf("%s was not installed: could not open the website: %w", name, err)
	}
	e.undoInstall(ctx, i, done, err)
	err = fmt.Errorf("the website was created, but %s was not installed: %w", name, err)
	ctx, cancel := cleanupContext(ctx)
	defer cancel()
	if _, oerr := e.SiteApply(ctx, i.Site, false); oerr != nil {
		return errors.Join(err, fmt.Errorf("could not open the website: %w", oerr))
	}
	done.Site = true
	return err
}

// installApp creates the database and installs the application.
func (e *Executor) installApp(ctx context.Context, i spec.SiteInstall, archive *os.File, done *spec.SiteInstallResult) error {
	e.beginStep("Database " + i.Database.Name)
	if err := e.Database(ctx, spec.ActionDBCreate, i.Database); err != nil {
		return fmt.Errorf("could not create the database: %w", err)
	}
	done.Database = true
	if i.App == "laravel" {
		return e.installLaravel(ctx, i)
	}
	return e.installWordPress(ctx, i, archive)
}

// undoInstall removes the files and the database of a failed installation. A database that
// this job did not create is not touched.
func (e *Executor) undoInstall(ctx context.Context, i spec.SiteInstall, done *spec.SiteInstallResult, why error) {
	e.Log("ERROR: " + why.Error())
	if !done.Database {
		return
	}
	e.Log("removing the files and the database of the failed installation")
	ctx, cancel := cleanupContext(ctx)
	defer cancel()
	if err := e.Database(ctx, spec.ActionDBDelete, i.Database); err != nil {
		e.Log("could not remove the database: " + err.Error())
	} else {
		done.Database = false
	}
	if err := e.emptyFolder(spec.SiteBase(i.Site.Domain)); err != nil {
		e.Log("could not remove the files: " + err.Error())
	}
}

func siteURL(s spec.Site) string {
	if s.SSL {
		return "https://" + s.Domain
	}
	return "http://" + s.Domain
}

// folderEmpty reports an error when dir holds anything (a missing folder is fine).
func folderEmpty(dir string) error {
	d, err := os.Open(dir)
	if os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	defer d.Close()
	if names, err := d.Readdirnames(1); len(names) > 0 || err != nil && err != io.EOF {
		return errors.New(dir + " is not empty: move or delete its files first")
	}
	return nil
}

// emptyFolder deletes what is in a website folder, never following a link out of it.
func (e *Executor) emptyFolder(base string) error {
	if e.DryRun {
		return nil
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return err
	}
	defer root.Close()
	d, err := root.Open(".")
	if err != nil {
		return err
	}
	names, err := d.Readdirnames(-1)
	d.Close()
	for _, n := range names {
		err = errors.Join(err, root.RemoveAll(n))
	}
	return err
}

// installReady checks the software the application needs before anything is created.
func (e *Executor) installReady(ctx context.Context, i spec.SiteInstall) error {
	if e.DryRun {
		return nil
	}
	v := i.Site.PHPVersion
	out, err := output(ctx, phpBinRoot+"/php"+v, "-m")
	if err != nil {
		return fmt.Errorf("PHP %s is not installed: install it from the App Store", v)
	}
	want := slices.Clone(installExtensions[i.App])
	if i.App == "laravel" {
		if !fileExists(composerBin) {
			return errors.New("Laravel needs Composer: install it from the App Store")
		}
		want = append(want, map[string]string{"mysql": "pdo_mysql", "postgresql": "pdo_pgsql"}[i.Database.Engine])
	}
	have := strings.Fields(strings.ToLower(out))
	var missing []string
	for _, x := range want {
		if !slices.Contains(have, x) {
			missing = append(missing, x)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("PHP %s lacks the extensions %s: add them in the App Store (PHP, Manage)", v, strings.Join(missing, ", "))
	}
	return nil
}

const composerBin = "/usr/local/bin/composer"

// WordPress

var wpVersionRe = regexp.MustCompile(`^[0-9]+\.[0-9]+(\.[0-9]+)?$`)

const maxWordPress = 200 << 20

func (e *Executor) installWordPress(ctx context.Context, i spec.SiteInstall, archive *os.File) error {
	base := spec.SiteBase(i.Site.Domain)
	e.beginStep("Set up WordPress")
	if e.DryRun {
		return nil
	}
	cred, err := userCred(i.Site.User)
	if err != nil {
		return err
	}
	env := commandEnv(i.Site, i.Site.Runtimes(nil))
	// The website user reads the archive through the open file, not through root's temp folder.
	if err := e.cmdInputAs(ctx, env, cred, archive, "tar", "-xzf", "-", "-C", base, "--strip-components=1", "--no-same-owner"); err != nil {
		return errors.New("could not unpack WordPress")
	}
	conf, err := renderWPConfig(i.Database)
	if err != nil {
		return err
	}
	if err := e.writeOwned(base, "wp-config.php", []byte(conf), 0o600, i.Site.User); err != nil {
		return err
	}
	// The installer is finished here: left open, the first visitor would become administrator.
	// Values travel in the environment, which other users cannot read (unlike the command line).
	env = append(env, "KP_DIR="+base, "KP_URL="+siteURL(i.Site), "KP_HOST="+i.Site.Domain, "KP_TITLE="+i.Title,
		"KP_USER="+i.AdminUser, "KP_EMAIL="+i.AdminEmail, "KP_PASS="+i.AdminPassword)
	if err := e.cmdEnvAs(ctx, env, cred, phpBinRoot+"/php"+i.Site.PHPVersion, "-d", "display_errors=stderr", "-r", wpInstallPHP); err != nil {
		return errors.New("the WordPress setup failed (see log)")
	}
	return nil
}

// wpHosts serve the same release files; the second is asked when the first one fails.
var wpHosts = []string{"https://downloads.wordpress.org/release/", "https://wordpress.org/"}

// fetchWordPress downloads the current release, checked against its published checksum.
func (e *Executor) fetchWordPress(ctx context.Context) (*os.File, error) {
	raw, err := e.fetch(ctx, "https://api.wordpress.org/core/version-check/1.7/", 1<<20)
	if err != nil {
		return nil, wpDownloadError(err)
	}
	var idx struct {
		Offers []struct {
			Version string `json:"version"`
		} `json:"offers"`
	}
	if json.Unmarshal(raw, &idx) != nil || len(idx.Offers) == 0 || !wpVersionRe.MatchString(idx.Offers[0].Version) {
		return nil, errors.New("wordpress.org did not say which version is current")
	}
	e.Log("WordPress " + idx.Offers[0].Version)
	var data []byte
	for _, host := range wpHosts {
		if data, err = e.fetchWPRelease(ctx, host+"wordpress-"+idx.Offers[0].Version+".tar.gz"); err == nil {
			break
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		e.Log(err.Error())
	}
	if err != nil {
		return nil, wpDownloadError(err)
	}
	e.Log("checksum OK")
	f, err := os.CreateTemp("", "kp-wordpress-")
	if err != nil {
		return nil, err
	}
	if _, err = f.Write(data); err == nil {
		_, err = f.Seek(0, io.SeekStart)
	}
	if err != nil {
		f.Close()
		_ = os.Remove(f.Name())
		return nil, err
	}
	return f, nil
}

func (e *Executor) fetchWPRelease(ctx context.Context, url string) ([]byte, error) {
	sum, err := e.fetch(ctx, url+".sha1", 1024)
	if err != nil {
		return nil, err
	}
	data, err := e.fetch(ctx, url, maxWordPress)
	if err != nil {
		return nil, err
	}
	if got := sha1.Sum(data); hex.EncodeToString(got[:]) != strings.TrimSpace(string(sum)) {
		return nil, errors.New("checksum mismatch: download rejected")
	}
	return data, nil
}

// wpDownloadError says what to do about a failed download.
func wpDownloadError(err error) error {
	var he *httpError
	if errors.As(err, &he) && he.code == http.StatusTooManyRequests {
		return fmt.Errorf("wordpress.org limits downloads from this server's IP address for now, try again in a few hours (%w)", err)
	}
	return fmt.Errorf("could not download WordPress: %w", err)
}

// wpInstallPHP does what WordPress's own install page does, without the welcome email.
const wpInstallPHP = `
define('WP_INSTALLING', true);
define('WP_SITEURL', getenv('KP_URL'));
$_SERVER['HTTP_HOST'] = $_SERVER['SERVER_NAME'] = getenv('KP_HOST');
$_SERVER['REQUEST_URI'] = '/'; $_SERVER['REQUEST_METHOD'] = 'GET'; $_SERVER['SERVER_PROTOCOL'] = 'HTTP/1.1';
function wp_new_blog_notification() {}
chdir(getenv('KP_DIR'));
require './wp-load.php';
require ABSPATH . 'wp-admin/includes/upgrade.php';
if (is_blog_installed()) { fwrite(STDERR, "WordPress is already installed\n"); exit(1); }
$r = wp_install(getenv('KP_TITLE'), getenv('KP_USER'), getenv('KP_EMAIL'), true, '', wp_slash(getenv('KP_PASS')));
if (is_wp_error($r) || empty($r['user_id']) || !is_blog_installed()) { fwrite(STDERR, "WordPress could not create its tables\n"); exit(1); }
// WordPress tests readable addresses over HTTP, but the website is still closed; every web server here supports them.
$wp_rewrite->set_permalink_structure('/%postname%/');
delete_option('rewrite_rules');
echo "WordPress is set up\n";
`

var wpKeys = []string{"AUTH_KEY", "SECURE_AUTH_KEY", "LOGGED_IN_KEY", "NONCE_KEY", "AUTH_SALT", "SECURE_AUTH_SALT", "LOGGED_IN_SALT", "NONCE_SALT"}

// renderWPConfig writes wp-config.php. Database names and passwords are validated and hold no
// quotes or backslashes, so they are safe inside single quotes.
func renderWPConfig(d spec.Database) (string, error) {
	if err := d.Validate(true); err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("<?php\n")
	for _, kv := range [][2]string{{"DB_NAME", d.Name}, {"DB_USER", d.User}, {"DB_PASSWORD", d.Password}, {"DB_HOST", "localhost"},
		{"DB_CHARSET", "utf8mb4"}, {"DB_COLLATE", ""}} {
		fmt.Fprintf(&b, "define( '%s', '%s' );\n", kv[0], kv[1])
	}
	b.WriteString("\n// Changing these signs everyone out.\n")
	for _, k := range wpKeys {
		key := make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return "", err
		}
		fmt.Fprintf(&b, "define( '%s', '%s' );\n", k, hex.EncodeToString(key))
	}
	b.WriteString(`
$table_prefix = 'wp_';

define( 'WP_DEBUG', false );

/* Add any custom values between this line and the "stop editing" line. */

/* That's all, stop editing! Happy publishing. */

if ( ! defined( 'ABSPATH' ) ) {
	define( 'ABSPATH', __DIR__ . '/' );
}

require_once ABSPATH . 'wp-settings.php';
`)
	return b.String(), nil
}

// Laravel

func (e *Executor) installLaravel(ctx context.Context, i spec.SiteInstall) error {
	base, php := spec.SiteBase(i.Site.Domain), phpBinRoot+"/php"+i.Site.PHPVersion
	e.beginStep("Download Laravel")
	if e.DryRun {
		e.beginStep("Set up Laravel")
		return nil
	}
	cred, err := userCred(i.Site.User)
	if err != nil {
		return err
	}
	if _, err := exec.LookPath("unzip"); err != nil {
		// Without it Composer still works, but packages lose their executable bits.
		_ = e.cmd(ctx, "apt-get", "install", "-y", "-q", "unzip")
	}
	env := append(commandEnv(i.Site, i.Site.Runtimes(nil)), "COMPOSER_NO_INTERACTION=1")
	// --no-scripts: they would first set the project up with SQLite; the steps below replace them.
	if err := e.cmdEnvAs(ctx, env, cred, php, composerBin, "create-project", "--prefer-dist", "--no-dev", "--no-scripts", "--no-progress",
		"--no-cache", "--no-ansi", "laravel/laravel", base); err != nil {
		return errors.New("Composer could not download Laravel (see log)")
	}

	e.beginStep("Set up Laravel")
	example, err := readInside(base, ".env.example", 64<<10)
	if err != nil {
		return errors.New("Laravel came without .env.example")
	}
	if err := e.writeOwned(base, ".env", []byte(laravelEnv(example, i)), 0o600, i.Site.User); err != nil {
		return err
	}
	for _, args := range [][]string{{"key:generate", "--force"}, {"package:discover"}, {"migrate", "--force"}} {
		e.Log("$ php artisan " + strings.Join(args, " "))
		if err := e.cmdEnvAs(ctx, env, cred, php, append([]string{base + "/artisan", "--no-ansi", "--no-interaction"}, args...)...); err != nil {
			return fmt.Errorf("php artisan %s failed (see log)", args[0])
		}
	}
	return nil
}

// readInside reads a small file of a website without following links out of its folder.
func readInside(base, rel string, limit int64) (string, error) {
	root, err := os.OpenRoot(base)
	if err != nil {
		return "", err
	}
	defer root.Close()
	f, err := root.OpenFile(rel, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return "", errors.New(rel + " is not a file")
	}
	b, err := io.ReadAll(io.LimitReader(f, limit))
	return string(b), err
}

// laravelEnv fills Laravel's .env.example in for production with the website's database.
func laravelEnv(example string, i spec.SiteInstall) string {
	set := [][2]string{{"APP_NAME", envQuote(i.Title)}, {"APP_ENV", "production"}, {"APP_DEBUG", "false"}, {"APP_URL", siteURL(i.Site)}}
	conn, host := "mysql", "localhost" // the socket, as the user is allowed from localhost only
	if i.Database.Engine == "postgresql" {
		conn, host = "pgsql", "127.0.0.1"
	}
	set = append(set, [][2]string{{"DB_CONNECTION", conn}, {"DB_HOST", host}, {"DB_PORT", strconv.Itoa(i.DBPort)},
		{"DB_DATABASE", i.Database.Name}, {"DB_USERNAME", i.Database.User}, {"DB_PASSWORD", envQuote(i.Database.Password)}}...)
	lines := strings.Split(strings.TrimRight(example, "\n"), "\n")
	for _, kv := range set {
		line := kv[0] + "=" + kv[1]
		at := slices.IndexFunc(lines, func(l string) bool { // "# DB_HOST=…" is a default to fill in
			return strings.HasPrefix(strings.TrimLeft(l, "# "), kv[0]+"=")
		})
		if at < 0 {
			lines = append(lines, line)
		} else {
			lines[at] = line
		}
	}
	return strings.Join(lines, "\n") + "\n"
}

// envQuote makes a value safe in a .env file: no variables, no escapes, one line.
func envQuote(v string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, `$`, `\$`).Replace(v) + `"`
}
