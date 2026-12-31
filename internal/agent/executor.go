package agent

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/kitepanel/kitepanel/internal/catalog"
	"github.com/kitepanel/kitepanel/internal/protocol"
)

// Executor runs catalog recipes. Only steps from the embedded catalog are executed;
// the controller can choose app, version and options but never commands or paths.
type Executor struct {
	OS     OSInfo
	DryRun bool
	Log    func(string)
	http   *http.Client
	added  []string // apt sources and keys created by this run, removed again if an install fails
	steps  jobSteps
}

func NewExecutor(osInfo OSInfo, dryRun bool, log func(string)) *Executor {
	return &Executor{OS: osInfo, DryRun: dryRun, Log: log, http: &http.Client{Timeout: 10 * time.Minute}}
}

var (
	pkgRe      = regexp.MustCompile(`^[a-z0-9][a-z0-9.+*-]{0,80}$`)
	keyringRe  = regexp.MustCompile(`^[a-z0-9-]+\.(asc|gpg)$`)
	sourceRe   = regexp.MustCompile(`^[a-z0-9-]+$`)
	serviceRe  = regexp.MustCompile(`^[a-z0-9.@-]+$`)
	allowedDir = []string{"/opt/kitepanel/", "/usr/local/bin/"}
)

func (e *Executor) Run(ctx context.Context, job protocol.Job) error {
	app := catalog.Default.App(job.App)
	if app == nil {
		return errors.New("unknown app")
	}
	if err := app.Validate(job.Version, job.Options); err != nil {
		return err
	}
	if !e.OS.Supported() && !e.DryRun {
		return fmt.Errorf("unsupported OS %q: only Ubuntu and Debian are supported", e.OS.ID)
	}
	env := catalog.Env{Distro: e.OS.ID, Codename: e.OS.Codename, Arch: DpkgArch(), Version: job.Version}
	steps, err := app.Plan(job.Action, env, job.Options)
	if err != nil {
		return err
	}
	if job.Action == catalog.ActionInstall {
		if err := preflight(ctx, app); err != nil {
			return err
		}
		if app.ID == "mysql" {
			if err := mysqlOtherBranch(ctx, job.Version); err != nil {
				return err
			}
		}
	}
	if e.DryRun {
		e.Log("[dry-run] no changes will be made on this host")
	}
	if job.Action == catalog.ActionRemove {
		return e.remove(ctx, app, env, steps, job.Purge)
	}
	if job.Action == catalog.ActionInstall {
		e.stopOrphans(ctx, app, job.Version) // before a port is picked: they still hold it
	}
	needUpdate := true
	port := 0
	// PostgreSQL needs nothing: pg_createcluster already picks a free port for a new cluster.
	if job.Action == catalog.ActionInstall && app.Config != nil && (app.Config.Format == "cnf" || app.Config.Format == "redis") {
		port = e.pickPort(ctx, app)
	}
	if err := e.runSteps(steps, job.Action == catalog.ActionInstall, func(st catalog.Step) error {
		// MySQL/MariaDB start during their install, so their port goes in first; other
		// servers get it once their config folder exists, before the service step starts them.
		if port > 0 && st.Op == "apt_install" && app.Config.Format == "cnf" {
			if err := e.setPort(app, env, port); err != nil {
				return err
			}
		}
		if err := e.step(ctx, app, env, st, &needUpdate); err != nil {
			return err
		}
		if port > 0 && st.Op == "apt_install" && app.Config.Format == "redis" {
			if err := e.setPort(app, env, port); err != nil {
				return err
			}
			_ = e.cmd(ctx, "systemctl", "restart", app.Service)
		}
		return nil
	}); err != nil {
		return err
	}
	if p := appPort(app, job.Version); p > 0 && !e.DryRun {
		e.Log(fmt.Sprintf("%s listens on port %d", app.Name, p))
	}
	if app.ID == "mysql" && job.Action == catalog.ActionInstall {
		e.secureMySQLRoot(ctx)
	}
	if job.Action == catalog.ActionUpdate {
		e.restartWebs(ctx, app.ID)
	}
	return nil
}

// runSteps runs a recipe. A failed install takes back the repositories it added, unless its
// packages were already installed: they need that repository for their updates.
func (e *Executor) runSteps(steps []catalog.Step, install bool, do func(catalog.Step) error) error {
	for i, st := range steps {
		e.Log(fmt.Sprintf("==> [%d/%d] %s", i+1, len(steps), describe(st)))
		if err := do(st); err != nil {
			if install {
				e.removeAdded()
			}
			return fmt.Errorf("step %d (%s): %w", i+1, st.Op, err)
		}
		if st.Op == "apt_install" {
			e.added = nil
		}
	}
	e.Log("==> done")
	return nil
}

func describe(s catalog.Step) string {
	switch {
	case s.URL != "":
		return s.Op + " " + s.URL
	case len(s.Packages) > 0:
		return s.Op + " " + strings.Join(s.Packages, " ")
	case s.Name != "":
		return s.Op + " " + s.Action + " " + s.Name
	case s.Path != "":
		return s.Op + " " + s.Path
	}
	return s.Op
}

func (e *Executor) step(ctx context.Context, app *catalog.App, env catalog.Env, s catalog.Step, needUpdate *bool) error {
	switch s.Op {
	case "apt_key":
		if !keyringRe.MatchString(s.Keyring) {
			return errors.New("invalid keyring name")
		}
		data, err := e.fetch(ctx, s.URL, 1<<20)
		if err != nil {
			return err
		}
		*needUpdate = true
		return e.writeAptFile("/etc/apt/keyrings/"+s.Keyring, data)
	case "apt_source":
		if !sourceRe.MatchString(s.File) || strings.ContainsAny(s.Line, "\n\r") {
			return errors.New("invalid apt source")
		}
		*needUpdate = true
		own := "/etc/apt/sources.list.d/kitepanel-" + s.File + ".list"
		// apt refuses the same repository twice with different keys: keep one set up by hand.
		if uri, suite := aptLineRepo(s.Line); uri != "" {
			if f := aptRepoDefined(aptRoot, uri, suite, own); f != "" {
				e.Log("using the " + uri + " " + suite + " repository already set up in " + f)
				return nil
			}
		}
		return e.writeAptFile(own, []byte(s.Line+"\n"))
	case "apt_install", "apt_upgrade", "apt_remove":
		pkgs, err := e.packages(ctx, s.Packages, s.Op != "apt_install")
		if err != nil {
			return err
		}
		if len(pkgs) == 0 {
			e.Log("nothing to do")
			return nil
		}
		if s.Op != "apt_remove" && *needUpdate {
			if err := e.cmd(ctx, "apt-get", "update"); err != nil {
				return err
			}
			*needUpdate = false
		}
		switch s.Op {
		case "apt_install":
			if err := e.checkInstallable(ctx, app, env, pkgs); err != nil {
				return err
			}
			if err := e.clearForeignData(app.ID); err != nil {
				return err
			}
			return e.cmd(ctx, "apt-get", append([]string{"install", "-y", "--no-install-recommends"}, pkgs...)...)
		case "apt_upgrade":
			return e.cmd(ctx, "apt-get", append([]string{"install", "-y", "--only-upgrade"}, pkgs...)...)
		default:
			return e.cmd(ctx, "apt-get", append([]string{"remove", "-y"}, pkgs...)...)
		}
	case "service":
		if !serviceRe.MatchString(s.Name) {
			return errors.New("invalid service name")
		}
		switch s.Action {
		case "enable":
			return e.cmd(ctx, "systemctl", "enable", "--now", s.Name)
		case "disable":
			return e.cmd(ctx, "systemctl", "disable", "--now", s.Name)
		case "reload":
			return e.cmd(ctx, "systemctl", "reload-or-restart", s.Name)
		case "restart":
			return e.cmd(ctx, "systemctl", "restart", s.Name)
		}
		return errors.New("invalid service action")
	case "download":
		return e.download(ctx, s)
	case "node_dist":
		return e.nodeDist(ctx, env)
	case "go_dist":
		return e.goDist(ctx, env)
	case "pgadmin":
		return e.pgAdminStep(ctx, s.Action)
	case "pureftpd":
		return e.pureFTPdSetup(ctx, pureDefaultP)
	case "mailserver":
		return e.mailStep(ctx, s.Action)
	case "roundcube":
		return e.roundcubeStep(ctx, s.Action)
	case "exec":
		if len(s.Args) == 0 || !strings.HasPrefix(s.Args[0], "/opt/kitepanel/bin/") {
			return errors.New("exec is limited to /opt/kitepanel/bin")
		}
		return e.cmd(ctx, s.Args[0], s.Args[1:]...)
	case "remove_dir", "remove_file":
		if !safePath(s.Path) {
			return errors.New("path outside KitePanel directories")
		}
		if e.DryRun {
			e.Log("would remove " + s.Path)
			return nil
		}
		return os.RemoveAll(s.Path)
	}
	return fmt.Errorf("unknown op %q", s.Op)
}

func safePath(p string) bool {
	clean := filepath.Clean(p)
	if clean != p || !filepath.IsAbs(p) {
		return false
	}
	for _, d := range allowedDir {
		if strings.HasPrefix(clean+"/", d) && clean+"/" != d {
			return true
		}
	}
	return false
}

// packages validates names and expands globs (e.g. php8.3-*) against installed packages.
func (e *Executor) packages(ctx context.Context, in []string, installedOnly bool) ([]string, error) {
	var out []string
	for _, p := range in {
		if !pkgRe.MatchString(p) {
			return nil, fmt.Errorf("invalid package name %q", p)
		}
		if !strings.Contains(p, "*") {
			if installedOnly && !dpkgInstalled(ctx, p) {
				continue
			}
			out = append(out, p)
			continue
		}
		res, _ := exec.CommandContext(ctx, "dpkg-query", "-W", "-f=${Package} ${db:Status-Abbrev}\n", p).Output()
		for _, line := range strings.Split(string(res), "\n") {
			fs := strings.Fields(line)
			if len(fs) == 2 && strings.HasPrefix(fs[1], "ii") {
				out = append(out, fs[0])
			}
		}
	}
	return out, nil
}

func dpkgInstalled(ctx context.Context, pkg string) bool {
	out, err := exec.CommandContext(ctx, "dpkg-query", "-W", "-f=${db:Status-Abbrev}", pkg).Output()
	return err == nil && strings.HasPrefix(string(out), "ii")
}

// dpkgFlags answer dpkg's conffile prompts without a terminal: keep a changed config file,
// but reinstall one that was deleted (a missing mariadb.cnf breaks the server).
var dpkgFlags = []string{"--force-confdef", "--force-confold", "--force-confmiss"}

// dpkgKeepConfig passes dpkgFlags through apt-get.
var dpkgKeepConfig = func() []string {
	out := []string{}
	for _, f := range dpkgFlags {
		out = append(out, "-o", "Dpkg::Options::="+f)
	}
	return out
}()

// outputGrace is how long output is still read after a command has exited.
var outputGrace = 15 * time.Second

func (e *Executor) cmd(ctx context.Context, name string, args ...string) error {
	if name == "apt-get" {
		args = append(slices.Clone(dpkgKeepConfig), args...)
	}
	e.Log("$ " + name + " " + strings.Join(args, " "))
	if e.DryRun {
		return nil
	}
	return e.cmdEnv(ctx, append(os.Environ(), "DEBIAN_FRONTEND=noninteractive", "NEEDRESTART_MODE=a", "LC_ALL=C"), name, args...)
}

// cmdEnv runs a command with exactly env, streaming output into the job log.
func (e *Executor) cmdEnv(ctx context.Context, env []string, name string, args ...string) error {
	return e.cmdEnvAs(ctx, env, nil, name, args...)
}

// userCred is the uid, gid and groups of a local user, to start a process as that user.
func userCred(name string) (*syscall.Credential, error) {
	u, err := user.Lookup(name)
	if err != nil {
		return nil, fmt.Errorf("user %s not found", name)
	}
	uid, err1 := strconv.ParseUint(u.Uid, 10, 32)
	gid, err2 := strconv.ParseUint(u.Gid, 10, 32)
	if err1 != nil || err2 != nil || uid == 0 {
		return nil, fmt.Errorf("user %s is not a website user", name)
	}
	c := &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid)}
	ids, _ := u.GroupIds()
	for _, g := range ids {
		if n, err := strconv.ParseUint(g, 10, 32); err == nil {
			c.Groups = append(c.Groups, uint32(n))
		}
	}
	return c, nil
}

// cmdEnvAs is cmdEnv started directly as cred's user (nil: as root).
func (e *Executor) cmdEnvAs(ctx context.Context, env []string, cred *syscall.Credential, name string, args ...string) error {
	return e.cmdInputAs(ctx, env, cred, nil, name, args...)
}

// cmdInputAs is cmdEnvAs with a file as the command's input (nil: none).
func (e *Executor) cmdInputAs(ctx context.Context, env []string, cred *syscall.Credential, in *os.File, name string, args ...string) error {
	if e.DryRun {
		return nil
	}
	ctl := jobCtlFrom(ctx)
	if ctl != nil {
		if err := ctl.waitResumed(ctx); err != nil {
			return err
		}
	}
	c := exec.CommandContext(ctx, name, args...)
	c.Env = env
	if in != nil { // a nil *os.File in Stdin would not be nil
		c.Stdin = in
	}
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Credential: cred}
	var force *time.Timer
	c.Cancel = func() error {
		force = killGroup(c.Process.Pid)
		return nil
	}
	// A real pipe (not io.Pipe): Wait returns when the command exits, even if a daemon started
	// by a package script inherited the pipe. The pipe stays open and drained, so that daemon
	// never gets SIGPIPE; only waiting for its output stops after outputGrace.
	pr, pw, err := os.Pipe()
	if err != nil {
		return err
	}
	c.Stdout, c.Stderr = pw, pw
	err = c.Start()
	pw.Close() // the child holds its own copy
	if err != nil {
		pr.Close()
		return err
	}
	if ctl != nil {
		ctl.add(c.Process.Pid)
		defer ctl.remove(c.Process.Pid)
	}
	done := make(chan struct{})
	go func() {
		defer pr.Close()
		sc := bufio.NewScanner(pr)
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		for sc.Scan() {
			e.Log(sc.Text())
		}
		close(done)
		_, _ = io.Copy(io.Discard, pr) // after an over-long line: keep draining so writers never block
	}()
	err = c.Wait()
	if force != nil {
		force.Stop()
	}
	select {
	case <-done:
	case <-time.After(outputGrace):
		e.Log("(a background process keeps the output open; not waiting for it)")
	}
	if ctl != nil && ctl.Stopped() {
		return errStopped
	}
	return err
}

// writeAptFile writes an apt source or key and remembers it when it is new.
// aptRoot is /etc/apt (a variable for tests).
var aptRoot = "/etc/apt"

// aptLineRepo returns the URI and suite of a one-line "deb [options] URI suite ..." source.
func aptLineRepo(line string) (uri, suite string) {
	f := strings.Fields(line)
	if len(f) == 0 || f[0] != "deb" {
		return "", ""
	}
	f = f[1:]
	if len(f) > 0 && strings.HasPrefix(f[0], "[") {
		for len(f) > 0 && !strings.HasSuffix(f[0], "]") {
			f = f[1:]
		}
		if len(f) > 0 {
			f = f[1:]
		}
	}
	if len(f) < 2 {
		return "", ""
	}
	return strings.TrimSuffix(f[0], "/"), f[1]
}

// aptRepoDefined returns the file (other than skip) that already enables uri with suite,
// in one-line (.list) or deb822 (.sources) format.
func aptRepoDefined(root, uri, suite, skip string) string {
	files, _ := filepath.Glob(root + "/sources.list.d/*.list")
	more, _ := filepath.Glob(root + "/sources.list.d/*.sources")
	files = append(append([]string{root + "/sources.list"}, files...), more...)
	for _, f := range files {
		if f == skip {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		if strings.HasSuffix(f, ".sources") {
			for _, st := range strings.Split(string(b), "\n\n") {
				fields := map[string][]string{}
				for _, l := range strings.Split(st, "\n") {
					if k, v, ok := strings.Cut(l, ":"); ok && !strings.HasPrefix(strings.TrimSpace(l), "#") {
						fields[strings.ToLower(strings.TrimSpace(k))] = strings.Fields(v)
					}
				}
				if slices.Contains(fields["enabled"], "no") || !slices.Contains(fields["types"], "deb") {
					continue
				}
				hasURI := slices.ContainsFunc(fields["uris"], func(u string) bool { return strings.TrimSuffix(u, "/") == uri })
				if hasURI && slices.Contains(fields["suites"], suite) {
					return f
				}
			}
			continue
		}
		for _, l := range strings.Split(string(b), "\n") {
			if u, su := aptLineRepo(strings.TrimSpace(l)); u == uri && su == suite {
				return f
			}
		}
	}
	return ""
}

func (e *Executor) writeAptFile(path string, data []byte) error {
	_, err := os.Stat(path)
	isNew := errors.Is(err, os.ErrNotExist)
	if err := e.writeFile(path, data, 0o644); err != nil {
		return err
	}
	if isNew {
		e.added = append(e.added, path)
	}
	return nil
}

// removeAdded takes back the sources and keys of a failed install: a broken repository
// would otherwise make every later apt-get update, and so every install, fail.
func (e *Executor) removeAdded() {
	for _, p := range slices.Backward(e.added) {
		e.Log("remove " + p + " (added by this failed install)")
		if !e.DryRun {
			_ = os.Remove(p)
		}
	}
	e.added = nil
}

func (e *Executor) writeFile(path string, data []byte, mode os.FileMode) error {
	e.Log(fmt.Sprintf("write %s (%d bytes)", path, len(data)))
	if e.DryRun {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// fetchWaits are the pauses before a download is tried again; a server that asks for more
// than maxFetchWait is not waited for.
var fetchWaits = []time.Duration{3 * time.Second, 10 * time.Second}

const maxFetchWait = 30 * time.Second

// httpError is an answer other than 200.
type httpError struct {
	url  string
	code int
	wait time.Duration // Retry-After, 0 = not given
}

func (e *httpError) Error() string { return fmt.Sprintf("GET %s: HTTP %d", e.url, e.code) }

// temporary reports whether the same request may work a little later.
func (e *httpError) temporary() bool {
	switch e.code {
	case http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	}
	return false
}

func retryAfter(h string) time.Duration {
	if n, err := strconv.Atoi(h); err == nil {
		return time.Duration(min(max(n, 0), 86400)) * time.Second
	}
	if at, err := http.ParseTime(h); err == nil {
		return max(time.Until(at), 0)
	}
	return 0
}

// fetch downloads into memory. A server that is busy or limits requests is asked again.
func (e *Executor) fetch(ctx context.Context, url string, max int64) ([]byte, error) {
	for n := 0; ; n++ {
		b, err := e.fetchOnce(ctx, url, max)
		var he *httpError
		if err == nil || !errors.As(err, &he) || !he.temporary() || n >= len(fetchWaits) || he.wait > maxFetchWait {
			return b, err
		}
		wait := fetchWaits[n]
		if he.wait > wait {
			wait = he.wait
		}
		e.Log(fmt.Sprintf("%s, trying again in %s", err, wait.Round(time.Second)))
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(wait):
		}
	}
}

func (e *Executor) fetchOnce(ctx context.Context, url string, max int64) ([]byte, error) {
	if !strings.HasPrefix(url, "https://") {
		return nil, errors.New("only https downloads are allowed")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "KitePanel-Agent")
	res, err := e.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, &httpError{url: url, code: res.StatusCode, wait: retryAfter(res.Header.Get("Retry-After"))}
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, max+1))
	if int64(len(b)) > max {
		return nil, errors.New("download exceeds size limit")
	}
	return b, err
}

// download fetches a file, verifies it against the upstream SHA-256 and installs it.
func (e *Executor) download(ctx context.Context, s catalog.Step) error {
	if !safePath(s.Dest) {
		return errors.New("destination outside KitePanel directories")
	}
	sumFile, err := e.fetch(ctx, s.SHA256URL, 64*1024)
	if err != nil {
		return err
	}
	want := strings.ToLower(strings.Fields(string(sumFile) + " x")[0])
	if len(want) != 64 {
		return errors.New("malformed checksum file")
	}
	if e.DryRun {
		e.Log("would download " + s.URL + " (sha256 " + want[:16] + "…) to " + s.Dest)
		return nil
	}
	data, err := e.fetch(ctx, s.URL, 512<<20)
	if err != nil {
		return err
	}
	got := sha256.Sum256(data)
	if hex.EncodeToString(got[:]) != want {
		return errors.New("SHA-256 mismatch: download rejected")
	}
	e.Log("checksum OK " + want[:16] + "…")
	if !s.Extract {
		mode := os.FileMode(0o644)
		if m, err := strconv.ParseUint(s.Mode, 8, 32); err == nil {
			mode = os.FileMode(m)
		}
		return e.writeFile(s.Dest, data, mode)
	}
	return e.extractTarGz(data, s.Dest, s.Strip)
}

// extractTarGz unpacks into dest, rejecting entries that escape it.
func (e *Executor) extractTarGz(data []byte, dest string, strip int) error {
	e.Log("extract to " + dest)
	if e.DryRun {
		return nil
	}
	tmp := dest + ".tmp-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		parts := strings.Split(strings.Trim(h.Name, "/"), "/")
		if len(parts) <= strip {
			continue
		}
		rel := filepath.Clean(strings.Join(parts[strip:], "/"))
		if rel == "." || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
			return fmt.Errorf("unsafe path in archive: %s", h.Name)
		}
		target := filepath.Join(tmp, rel)
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(h.Mode)&0o755|0o644)
			if err != nil {
				return err
			}
			if _, err := io.Copy(f, io.LimitReader(tr, 1<<30)); err != nil {
				f.Close()
				return err
			}
			f.Close()
		case tar.TypeSymlink:
			// Only relative links that stay inside the tree.
			if filepath.IsAbs(h.Linkname) || strings.HasPrefix(filepath.Clean(filepath.Join(filepath.Dir(rel), h.Linkname)), "..") {
				return fmt.Errorf("unsafe symlink in archive: %s", h.Name)
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			if err := os.Symlink(h.Linkname, target); err != nil {
				return err
			}
		}
	}
	// Merge into dest (dest may already contain other files, e.g. /opt/kitepanel/bin).
	entries, err := os.ReadDir(tmp)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}
	for _, en := range entries {
		to := filepath.Join(dest, en.Name())
		_ = os.RemoveAll(to)
		if err := os.Rename(filepath.Join(tmp, en.Name()), to); err != nil {
			return err
		}
	}
	return nil
}

// nodeDist installs the newest release of a Node.js major from nodejs.org, verified via SHASUMS256.
func (e *Executor) nodeDist(ctx context.Context, env catalog.Env) error {
	idx, err := e.fetch(ctx, "https://nodejs.org/dist/index.json", 8<<20)
	if err != nil {
		return err
	}
	var rels []struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(idx, &rels); err != nil {
		return err
	}
	i := slices.IndexFunc(rels, func(r struct {
		Version string `json:"version"`
	}) bool {
		return strings.HasPrefix(r.Version, "v"+env.Version+".")
	})
	if i < 0 {
		return fmt.Errorf("no Node.js %s release found", env.Version)
	}
	ver := rels[i].Version
	file := fmt.Sprintf("node-%s-linux-%s.tar.gz", ver, env.NodeArch())
	sums, err := e.fetch(ctx, "https://nodejs.org/dist/"+ver+"/SHASUMS256.txt", 1<<20)
	if err != nil {
		return err
	}
	want := ""
	for _, line := range strings.Split(string(sums), "\n") {
		if fs := strings.Fields(line); len(fs) == 2 && fs[1] == file {
			want = fs[0]
		}
	}
	if want == "" {
		return errors.New("checksum not published for " + file)
	}
	e.Log("Node.js " + ver)
	if e.DryRun {
		e.Log("would download " + file + " (sha256 " + want[:16] + "…)")
		return nil
	}
	data, err := e.fetch(ctx, "https://nodejs.org/dist/"+ver+"/"+file, 200<<20)
	if err != nil {
		return err
	}
	got := sha256.Sum256(data)
	if hex.EncodeToString(got[:]) != want {
		return errors.New("SHA-256 mismatch: download rejected")
	}
	e.Log("checksum OK " + want[:16] + "…")
	dest := "/opt/kitepanel/runtimes/node/" + env.Version
	if !e.DryRun {
		_ = os.RemoveAll(dest)
	}
	return e.extractTarGz(data, dest, 1)
}

// goDist installs the newest Go release of a minor branch from go.dev, verified by SHA-256.
func (e *Executor) goDist(ctx context.Context, env catalog.Env) error {
	idx, err := e.fetch(ctx, "https://go.dev/dl/?mode=json&include=all", 16<<20)
	if err != nil {
		return err
	}
	var rels []struct {
		Version string `json:"version"`
		Stable  bool   `json:"stable"`
		Files   []struct {
			Filename string `json:"filename"`
			OS       string `json:"os"`
			Arch     string `json:"arch"`
			SHA256   string `json:"sha256"`
			Kind     string `json:"kind"`
		} `json:"files"`
	}
	if err := json.Unmarshal(idx, &rels); err != nil {
		return err
	}
	branch := "go" + env.Version
	for _, r := range rels {
		if !r.Stable || (r.Version != branch && !strings.HasPrefix(r.Version, branch+".")) {
			continue
		}
		for _, f := range r.Files {
			if f.OS != "linux" || f.Arch != env.Arch || f.Kind != "archive" || len(f.SHA256) != 64 || !goFileRe.MatchString(f.Filename) {
				continue
			}
			e.Log("Go " + strings.TrimPrefix(r.Version, "go"))
			if e.DryRun {
				e.Log("would download " + f.Filename + " (sha256 " + f.SHA256[:16] + "…)")
				return nil
			}
			data, err := e.fetch(ctx, "https://go.dev/dl/"+f.Filename, 300<<20)
			if err != nil {
				return err
			}
			got := sha256.Sum256(data)
			if hex.EncodeToString(got[:]) != f.SHA256 {
				return errors.New("SHA-256 mismatch: download rejected")
			}
			e.Log("checksum OK " + f.SHA256[:16] + "…")
			dest := "/opt/kitepanel/runtimes/go/" + env.Version
			_ = os.RemoveAll(dest)
			return e.extractTarGz(data, dest, 1)
		}
	}
	return fmt.Errorf("no Go %s release found for linux/%s", env.Version, env.Arch)
}

var goFileRe = regexp.MustCompile(`^go[0-9.]+\.linux-(amd64|arm64)\.tar\.gz$`)
