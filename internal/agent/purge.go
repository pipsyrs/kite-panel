package agent

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kitepanel/kitepanel/internal/catalog"
	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
)

// Removing an app with purge leaves nothing behind: its packages go with their settings and
// the dependencies only they needed, then its data folders, repository and key.

// purgeRoot is "/" (a variable for tests).
var purgeRoot = ""

// purgeable limits what a catalog entry may delete to one program's own folders.
var purgeable = regexp.MustCompile(`^(/etc|/var/lib|/var/log|/var/cache)/[a-z0-9][^/]*(/[^/]+)*$|^/usr/local/lsws$`)

// purgePackages removes pkgs with their settings, and what only they had pulled in.
// Packages that were unused before stay: they are not this app's.
func (e *Executor) purgePackages(ctx context.Context, patterns []string) error {
	if e.DryRun {
		return e.cmd(ctx, "apt-get", append([]string{"purge", "-y"}, patterns...)...)
	}
	pkgs, err := knownPackages(ctx, patterns)
	if err != nil {
		return err
	}
	if len(pkgs) == 0 {
		e.Log("nothing to do")
		return nil
	}
	before := autoremovable(ctx)
	if out, err := output(ctx, "apt-get", append([]string{"-s", "purge", "--auto-remove"}, pkgs...)...); err == nil {
		for _, p := range simulatedRemovals(out) {
			if !slices.Contains(before, p) && !slices.Contains(pkgs, p) {
				pkgs = append(pkgs, p)
			}
		}
	}
	return e.cmd(ctx, "apt-get", append([]string{"purge", "-y"}, pkgs...)...)
}

// simulatedRemovals lists the packages "apt-get -s" would remove or purge.
func simulatedRemovals(out string) []string {
	var pkgs []string
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		if f := strings.Fields(sc.Text()); len(f) > 1 && (f[0] == "Remv" || f[0] == "Purg") && !strings.HasPrefix(f[1], "-") {
			pkgs = append(pkgs, f[1])
		}
	}
	return pkgs
}

// knownPackages expands patterns to the packages dpkg still holds anything of: installed
// ones, and removed ones whose settings were left behind.
func knownPackages(ctx context.Context, patterns []string) ([]string, error) {
	var out []string
	for _, p := range patterns {
		if !pkgRe.MatchString(p) {
			return nil, fmt.Errorf("invalid package name %q", p)
		}
		res, _ := output(ctx, "dpkg-query", "-W", "-f=${Package} ${db:Status-Abbrev}\n", p) // fails when none matches
		for _, l := range strings.Split(res, "\n") {
			f := strings.Fields(l)
			if len(f) >= 2 && len(f[1]) >= 2 && f[1][1] != 'n' && pkgRe.MatchString(f[0]) && !slices.Contains(out, f[0]) {
				out = append(out, f[0])
			}
		}
	}
	return out, nil
}

// websitesUse reports whether websites still need an app's /etc files: their nginx and PHP
// configs, or certificates. Deleting those would break every website at the next reload.
func websitesUse(appID, version string) bool {
	switch appID {
	case "nginx":
		m, _ := filepath.Glob(purgeRoot + nginxConfDir + "/kp-*.conf")
		return len(m) > 0
	case "php":
		m, _ := filepath.Glob(purgeRoot + poolPath(version, "*"))
		return slices.ContainsFunc(m, func(f string) bool { return filepath.Base(f) != filepath.Base(pmaPool(version)) })
	case "certbot":
		for _, g := range []string{nginxConfDir + "/*.conf", "/etc/nginx/sites-enabled/*"} {
			m, _ := filepath.Glob(purgeRoot + g)
			for _, f := range m {
				if b, err := os.ReadFile(f); err == nil && strings.Contains(string(b), "/etc/letsencrypt/") {
					return true
				}
			}
		}
	}
	return false
}

// purgeData deletes the folders an app leaves behind. keepEtc spares its /etc files.
func (e *Executor) purgeData(ctx context.Context, app *catalog.App, version string, keepEtc bool) error {
	var failed []string
	for _, p := range app.Data {
		p = catalog.Env{Version: version}.Expand(p)
		if !purgeable.MatchString(p) || filepath.Clean(p) != p {
			return fmt.Errorf("refusing to delete %q", p)
		}
		if keepEtc && strings.HasPrefix(p, "/etc/") {
			e.Log("keep " + p + ": websites on this server still use it")
			continue
		}
		if e.DryRun {
			e.Log("would delete " + p)
			continue
		}
		found, _ := filepath.Glob(purgeRoot + p)
		for _, f := range found {
			if err := e.purgePath(ctx, f); err != nil {
				failed = append(failed, err.Error())
			}
		}
	}
	if len(failed) > 0 {
		return errors.New("the packages are removed, but not all files: " + strings.Join(failed, "; "))
	}
	return nil
}

// purgePath deletes one file or folder. Files of packages that stay installed are kept.
func (e *Executor) purgePath(ctx context.Context, path string) error {
	if path == mysqlDataDir && dirInUse(path) {
		return errors.New(path + " is still used by a running database server")
	}
	if m := mountBelow(path); m != "" {
		return errors.New(m + " is still mounted: unmount it, then delete " + path)
	}
	fi, err := os.Lstat(path)
	if err != nil {
		return nil
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		to, _ := os.Readlink(path)
		e.Log("delete " + path + " (a link; its target " + to + " is kept)")
		return os.Remove(path)
	}
	e.Log("delete " + path)
	if isMount(path) { // a disk of its own: empty it, the mount itself stays
		entries, err := os.ReadDir(path)
		for _, en := range entries {
			err = errors.Join(err, os.RemoveAll(filepath.Join(path, en.Name())))
		}
		return err
	}
	return removeExcept(path, packageFiles(ctx, path))
}

// removeExcept deletes path except the files in keep (which holds their folders too).
func removeExcept(path string, keep map[string]bool) error {
	if !keep[path] {
		return os.RemoveAll(path)
	}
	fi, err := os.Lstat(path)
	if err != nil || !fi.IsDir() {
		return nil
	}
	entries, err := os.ReadDir(path)
	for _, en := range entries {
		p := filepath.Join(path, en.Name())
		// my.cnf belongs to the alternatives system, not to a package's file list.
		if en.Type()&fs.ModeSymlink != 0 {
			if to, _ := os.Readlink(p); strings.HasPrefix(to, "/etc/alternatives/") {
				continue
			}
		}
		err = errors.Join(err, removeExcept(p, keep))
	}
	return err
}

// packageFiles returns what installed packages own in dir, with every folder above it.
var packageFiles = func(ctx context.Context, dir string) map[string]bool {
	out, _ := output(ctx, "dpkg-query", "-S", dir, dir+"/*") // fails when nothing matches
	return ownedPaths(out, dir, dpkgInstalledSet(ctx))
}

// ownedPaths reads "pkg[:arch][, pkg]: path" lines of dpkg-query -S.
func ownedPaths(out, dir string, installed map[string]string) map[string]bool {
	keep := map[string]bool{}
	for _, l := range strings.Split(out, "\n") {
		pkgs, path, ok := strings.Cut(l, ": ")
		if !ok || (path != dir && !strings.HasPrefix(path, dir+"/")) {
			continue
		}
		if !slices.ContainsFunc(strings.Split(pkgs, ", "), func(p string) bool {
			p, _, _ = strings.Cut(p, ":")
			return installed[p] != ""
		}) {
			continue
		}
		for p := path; len(p) >= len(dir); p = filepath.Dir(p) {
			keep[p] = true
		}
	}
	return keep
}

// purgeRepos drops the apt repositories and keys an app's install added, unless another
// version of it is still installed or another source needs the key.
func (e *Executor) purgeRepos(ctx context.Context, app *catalog.App, env catalog.Env) {
	if app.Multi && slices.ContainsFunc(installedApps(ctx), func(a protocol.InstalledApp) bool { return a.ID == app.ID && a.Version != env.Version }) {
		return
	}
	steps, err := app.Plan(catalog.ActionInstall, env, nil)
	if err != nil {
		return
	}
	del := func(p string) {
		if _, err := os.Lstat(p); err == nil && !e.DryRun {
			e.Log("delete " + p)
			_ = os.Remove(p)
		}
	}
	for _, s := range steps {
		if s.Op == "apt_source" && sourceRe.MatchString(s.File) {
			del(aptRoot + "/sources.list.d/kitepanel-" + s.File + ".list")
		}
	}
	for _, s := range steps {
		if s.Op == "apt_key" && keyringRe.MatchString(s.Keyring) && !keyringUsed(s.Keyring) {
			del(aptRoot + "/keyrings/" + s.Keyring)
		}
	}
}

func keyringUsed(name string) bool {
	files, _ := filepath.Glob(aptRoot + "/sources.list.d/*")
	for _, f := range append(files, aptRoot+"/sources.list") {
		if b, err := os.ReadFile(f); err == nil && strings.Contains(string(b), "/keyrings/"+name) {
			return true
		}
	}
	return false
}

// moveAside renames a leftover data folder, so a new server starts empty and nothing is lost.
func (e *Executor) moveAside(dir, owner string) error {
	if dirInUse(dir) {
		return fmt.Errorf("a running %[1]s server still uses %[2]s: back up its databases, then remove it with sudo apt-get purge '%[3]s-*'",
			owner, dir, map[string]string{"MariaDB": "mariadb", "MySQL": "mysql-community"}[owner])
	}
	to := dir + "." + strings.ToLower(owner) + "-" + time.Now().Format("20060102-150405") + ".bak"
	if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() || isMount(dir) {
		return fmt.Errorf("%s still holds %s data, which cannot be opened after the switch, and it is a link or a disk of its own: "+
			"move its files away, then install again", dir, owner)
	}
	e.Log("==> " + dir + " still holds data of a removed " + owner + " server: moving it to " + to)
	if e.DryRun {
		return nil
	}
	return os.Rename(dir, to)
}

// dirInUse reports whether a process works in dir: database servers change into their data folder.
func dirInUse(dir string) bool {
	want, err := os.Stat(dir)
	if err != nil {
		return false
	}
	entries, _ := os.ReadDir(procRoot)
	for _, d := range entries {
		if _, err := strconv.Atoi(d.Name()); err != nil {
			continue
		}
		if fi, err := os.Stat(filepath.Join(procRoot, d.Name(), "cwd")); err == nil && os.SameFile(want, fi) {
			return true
		}
	}
	return false
}

func mountPoints() []string {
	b, _ := os.ReadFile(filepath.Join(procRoot, "self", "mountinfo"))
	var out []string
	for _, l := range strings.Split(string(b), "\n") {
		if f := strings.Fields(l); len(f) > 4 {
			out = append(out, strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`).Replace(f[4]))
		}
	}
	return out
}

func isMount(path string) bool { return slices.Contains(mountPoints(), path) }

// mountBelow returns a mount inside path: deleting through it would reach another disk or folder.
func mountBelow(path string) string {
	for _, m := range mountPoints() {
		if strings.HasPrefix(m, path+"/") {
			return m
		}
	}
	return ""
}

// remove stops an app and runs its remove recipe; with purge it then deletes everything the
// app left on the server.
func (e *Executor) remove(ctx context.Context, app *catalog.App, env catalog.Env, steps []catalog.Step, purge bool) error {
	inUse := websitesUse(app.ID, env.Version)
	needUpdate := false
	// Package scripts stop the service through policy-rc.d, which containers and some VPS
	// images set to refuse: the program would keep running on its deleted files.
	if units := stopUnits(app, env.Version); len(units) > 0 {
		_ = e.cmd(ctx, "systemctl", append([]string{"stop"}, units...)...)
		if !e.DryRun {
			for _, u := range unitStates(ctx, units) {
				if u.running() {
					return fmt.Errorf("%s does not stop, so nothing was removed: check its log, then try again", u.ID)
				}
			}
		}
	}
	if err := e.runSteps(steps, false, func(st catalog.Step) error {
		// A purge would take the configs websites still use with it.
		if st.Op == "apt_remove" && purge && !inUse {
			return e.purgePackages(ctx, st.Packages)
		}
		return e.step(ctx, app, env, st, &needUpdate)
	}); err != nil {
		if app.Service != "" { // still installed (apt locked, job stopped): bring it back
			cctx, cancel := cleanupContext(ctx)
			defer cancel()
			_ = e.cmd(cctx, "systemctl", "start", env.Expand(app.Service))
		}
		return err
	}
	if !purge {
		return nil
	}
	// The packages are gone: cancelling now must not leave the rest half deleted.
	ctx = context.WithoutCancel(ctx)
	e.Log("==> deleting settings, data and logs of " + app.Name)
	err := e.purgeData(ctx, app, env.Version, inUse)
	e.purgeRepos(ctx, app, env)
	return err
}

// stopUnits lists the systemd units that must not outlive an app's packages.
func stopUnits(app *catalog.App, version string) []string {
	switch app.ID {
	case "postgresql": // its service covers every version: stop only this one's clusters
		return []string{"postgresql@" + version + "-*"}
	case spec.MailApp:
		return mailServices
	case "docker": // the socket would start it again
		return []string{"docker.socket", "docker", "containerd"}
	}
	if app.Service == "" {
		return nil
	}
	return []string{catalog.Env{Version: version}.Expand(app.Service)}
}

// unitState is what systemd knows about one unit.
type unitState struct {
	ID, Load, Active, PID string
}

func (u unitState) running() bool {
	return u.Active == "active" || u.Active == "reloading" || u.Active == "deactivating"
}

// orphan reports a unit that still runs although its unit file or program was deleted.
func (u unitState) orphan() bool {
	if !u.running() {
		return false
	}
	exe, _ := os.Readlink(filepath.Join(procRoot, u.PID, "exe"))
	return u.Load == "not-found" || u.PID != "0" && strings.HasSuffix(exe, " (deleted)")
}

// unitStates asks systemd about units; tests replace it.
var unitStates = func(ctx context.Context, units []string) []unitState {
	out, _ := output(ctx, "systemctl", append([]string{"show", "-p", "Id,LoadState,ActiveState,MainPID"}, units...)...)
	return parseUnits(out)
}

func parseUnits(out string) []unitState {
	var list []unitState
	for _, block := range strings.Split(out, "\n\n") {
		u := unitState{PID: "0"}
		for _, l := range strings.Split(block, "\n") {
			k, v, _ := strings.Cut(strings.TrimSpace(l), "=")
			switch k {
			case "Id":
				u.ID = v
			case "LoadState":
				u.Load = v
			case "ActiveState":
				u.Active = v
			case "MainPID":
				u.PID = v
			}
		}
		if u.ID != "" {
			list = append(list, u)
		}
	}
	return list
}

// stopOrphans stops what an earlier removal left running: an old server of this app or of
// one it conflicts with would hold the port and the data of the new one.
func (e *Executor) stopOrphans(ctx context.Context, app *catalog.App, version string) {
	if e.DryRun {
		return
	}
	units := stopUnits(app, version)
	for _, c := range catalog.Default.Apps {
		// Nginx needs ports 80 and 443, which a web server of an older version held itself.
		if slices.Contains(app.Conflicts, c.ID) || app.ID == "nginx" && c.PerSite {
			units = append(units, stopUnits(c, c.Versions[0])...)
		}
	}
	if len(units) == 0 {
		return
	}
	for _, u := range unitStates(ctx, units) {
		if u.orphan() {
			e.Log("==> " + u.ID + " was removed but is still running: stopping it")
			_ = e.cmd(ctx, "systemctl", "stop", u.ID)
		}
	}
}
