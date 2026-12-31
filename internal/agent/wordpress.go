package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/secure"
	"github.com/kitepanel/kitepanel/internal/spec"
)

// WordPress is managed with its own functions, run by PHP as the website's user: what a website
// answers is checked like any other outside input.

const (
	wpMaxAnswer = 8 << 20
	wpMark      = "\nKP-RESULT:"
	wpLoginTTL  = time.Minute
)

// findWP is the folder of a website's WordPress below its own: the served folder or one in it.
func findWP(domain, docRoot string) (protocol.WPFound, bool) {
	root, err := os.OpenRoot(siteDiskPath(spec.SiteBase(domain)))
	if err != nil {
		return protocol.WPFound{}, false
	}
	defer root.Close()
	f := siteFS{root.FS(), root}
	docRoot = path.Clean(docRoot)
	at := func(dir string) (protocol.WPFound, bool) {
		m := softWPRe.FindSubmatch(f.read(path.Join(dir, "wp-includes/version.php"), 64<<10))
		if m == nil {
			return protocol.WPFound{}, false
		}
		return protocol.WPFound{Dir: dir, Version: string(m[1])}, true
	}
	if w, ok := at(docRoot); ok {
		return w, true
	}
	list, _ := fs.ReadDir(f, docRoot)
	for i, d := range list {
		if i >= 200 {
			break
		}
		if d.IsDir() && spec.ValidWPFolder(d.Name()) {
			if w, ok := at(path.Join(docRoot, d.Name())); ok {
				return w, true
			}
		}
	}
	return protocol.WPFound{}, false
}

func (r *RPC) wpFind(_ context.Context, req protocol.Request) (any, error) {
	var q struct {
		Sites []struct {
			Domain  string `json:"domain"`
			DocRoot string `json:"doc_root"`
		} `json:"sites"`
	}
	if err := params(req, &q); err != nil {
		return nil, err
	}
	if len(q.Sites) > spec.MaxWPSites {
		return nil, userErr("too many websites")
	}
	out := map[string]protocol.WPFound{}
	for _, s := range q.Sites {
		if !spec.ValidDomain(s.Domain) || s.DocRoot != "" && spec.ValidDocRoot(s.DocRoot) != nil {
			return nil, userErr("invalid website")
		}
		if r.DryRun {
			out[s.Domain] = protocol.WPFound{Dir: ".", Version: fakeWP(s.Domain).Version}
		} else if w, ok := findWP(s.Domain, s.DocRoot); ok {
			out[s.Domain] = w
		}
	}
	return out, nil
}

// wpEnv is the environment of a script for one WordPress. Values travel in it because other
// users can read a command line, not an environment.
func wpEnv(s spec.WPSite, dir string, more ...string) []string {
	x := s.Site()
	env := append(commandEnv(x, x.Runtimes(nil)), "KP_DIR="+path.Join(spec.SiteBase(s.Domain), dir), "KP_HOST="+s.Domain)
	if s.SSL {
		env = append(env, "KP_HTTPS=1")
	}
	return append(env, more...)
}

func wpPHP(s spec.WPSite) string { return phpBinRoot + "/php" + s.PHPVersion }

// wpCall runs a script as the website's user and decodes what it reports with kp_done.
func wpCall(ctx context.Context, s spec.WPSite, script string, env []string, out any) error {
	cred, err := userCred(s.User)
	if err != nil {
		return err
	}
	c := exec.CommandContext(ctx, wpPHP(s), "-d", "display_errors=stderr", "-d", "memory_limit=512M", "-r", script)
	c.Env, c.Dir = env, "/"
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Credential: cred}
	c.Cancel = func() error { return syscall.Kill(-c.Process.Pid, syscall.SIGKILL) }
	c.WaitDelay = 2 * time.Second
	var stdout, stderr bytes.Buffer
	c.Stdout, c.Stderr = &limitBuf{b: &stdout, n: wpMaxAnswer}, &limitBuf{b: &stderr, n: 64 << 10}
	err = c.Run()
	if ctx.Err() != nil {
		return userErr("WordPress did not answer in time")
	}
	b := stdout.Bytes()
	if i := bytes.LastIndex(b, []byte(wpMark)); err == nil && i >= 0 {
		b = b[i+len(wpMark):]
		if j := bytes.IndexByte(b, '\n'); j >= 0 {
			b = b[:j]
		}
		if out == nil || json.Unmarshal(b, out) == nil {
			return nil
		}
		return userErr("WordPress gave an answer the panel cannot read")
	}
	return userErr("WordPress: " + wpReason(stderr.String()))
}

// wpReason picks the line that says what went wrong.
func wpReason(stderr string) string {
	var last string
	for l := range strings.Lines(stderr) {
		l = strings.TrimSpace(strings.ToValidUTF8(l, ""))
		if strings.Contains(l, "Fatal error") || strings.Contains(l, "Parse error") {
			last = l
			break
		}
		if l != "" && !strings.HasPrefix(l, "#") && !strings.Contains(l, "Warning: ") && !strings.Contains(l, "Deprecated: ") {
			last = l
		}
	}
	if last == "" {
		return "it stopped without a message"
	}
	return clipTo(last, 300)
}

// readWP asks a WordPress about itself. One that a plugin or theme breaks is loaded without them.
func readWP(ctx context.Context, s spec.WPSite, env ...string) (*protocol.WPInfo, error) {
	w, ok := findWP(s.Domain, s.DocRoot)
	if !ok {
		return nil, userErr("no WordPress found on this website")
	}
	if !fileExists(wpPHP(s)) {
		return nil, userErr("PHP " + s.PHPVersion + " is not installed")
	}
	env = wpEnv(s, w.Dir, env...)
	var i protocol.WPInfo
	first := wpCall(ctx, s, wpBootPHP+wpInfoPHP, env, &i)
	if first != nil {
		i = protocol.WPInfo{}
		if ctx.Err() != nil {
			return nil, first
		}
		if err := wpCall(ctx, s, wpBootPHP+wpInfoPHP, append(env, "KP_SAFE=1"), &i); err != nil {
			return nil, first
		}
		i.Broken = first.Error()
	}
	i.Dir, i.Version = w.Dir, w.Version
	cleanWP(&i)
	return &i, nil
}

var wpPrefixRe = regexp.MustCompile(`^[A-Za-z0-9_]{0,40}$`)

// cleanWP drops what is not in the form the panel works with.
func cleanWP(i *protocol.WPInfo) {
	version := func(v string) string {
		if softVersionRe.MatchString(v) {
			return v
		}
		return ""
	}
	i.New, i.Title, i.URL, i.DB = version(i.New), clipTo(i.Title, 200), clipTo(i.URL, 300), clipTo(i.DB, 64)
	if u, err := url.Parse(i.URL); err != nil || u.Scheme != "http" && u.Scheme != "https" {
		i.URL = ""
	}
	if !wpPrefixRe.MatchString(i.Prefix) {
		i.Prefix = ""
	}
	items := func(l []protocol.WPItem, ok func(string) bool) []protocol.WPItem {
		out := []protocol.WPItem{}
		for _, x := range l[:min(len(l), 1000)] {
			if ok(x.Name) {
				x.Title, x.Version, x.New, x.NeedsPHP = clipTo(x.Title, 200), clipTo(x.Version, 40), version(x.New), version(x.NeedsPHP)
				out = append(out, x)
			}
		}
		return out
	}
	i.Plugins, i.Themes = items(i.Plugins, spec.ValidWPPlugin), items(i.Themes, spec.ValidWPFolder)
	i.Admins = append([]protocol.WPAdmin{}, i.Admins[:min(len(i.Admins), 50)]...)
	for n := range i.Admins {
		i.Admins[n].Login = clipTo(i.Admins[n].Login, 60)
	}
	i.Tables = slices.DeleteFunc(append([]protocol.WPTable{}, i.Tables[:min(len(i.Tables), 2000)]...), func(t protocol.WPTable) bool { return !spec.ValidWPTable(t.Name) })
}

type wpReq struct {
	Site     spec.WPSite `json:"site"`
	Refresh  bool        `json:"refresh"` // ask wordpress.org for updates now
	User     int64       `json:"user"`
	Password string      `json:"password"`
}

func wpParams(req protocol.Request) (wpReq, error) {
	var q wpReq
	if err := params(req, &q); err != nil {
		return q, err
	}
	if q.Site.Validate() != nil || q.User < 0 {
		return q, userErr("invalid website")
	}
	return q, nil
}

func (r *RPC) wpInfo(ctx context.Context, req protocol.Request) (any, error) {
	q, err := wpParams(req)
	if err != nil {
		return nil, err
	}
	if r.DryRun {
		return fakeWP(q.Site.Domain), nil
	}
	if q.Refresh {
		return readWP(ctx, q.Site, "KP_REFRESH=1")
	}
	return readWP(ctx, q.Site)
}

// wpAdmin runs an administrator script, without the plugins and the theme.
func wpAdmin(ctx context.Context, q wpReq, script string, out any, env ...string) (string, error) {
	w, ok := findWP(q.Site.Domain, q.Site.DocRoot)
	if !ok {
		return "", userErr("no WordPress found on this website")
	}
	env = append(env, "KP_SAFE=1", "KP_USER="+strconv.FormatInt(q.User, 10))
	return w.Dir, wpCall(ctx, q.Site, wpBootPHP+wpAdminPHP+script, wpEnv(q.Site, w.Dir, env...), out)
}

func (r *RPC) wpPassword(ctx context.Context, req protocol.Request) (any, error) {
	q, err := wpParams(req)
	if err != nil {
		return nil, err
	}
	if !spec.ValidDBPassword(q.Password) {
		return nil, userErr("invalid password")
	}
	var a protocol.WPAdmin
	if r.DryRun {
		return protocol.WPAdmin{ID: 1, Login: "admin"}, nil
	}
	if _, err := wpAdmin(ctx, q, wpPasswordPHP, &a, "KP_PASS="+q.Password); err != nil {
		return nil, err
	}
	a.Login = clipTo(a.Login, 60)
	return a, nil
}

// wpLogin puts a page with a random name next to WordPress that signs one administrator in. It
// deletes itself when opened, works for a minute and only with the token in the address.
func (r *RPC) wpLogin(ctx context.Context, req protocol.Request) (any, error) {
	q, err := wpParams(req)
	if err != nil {
		return nil, err
	}
	if r.DryRun {
		return map[string]string{"url": siteURL(q.Site.Site()) + "/wp-admin/"}, nil
	}
	var a struct {
		ID  int64  `json:"id"`
		URL string `json:"url"`
	}
	dir, err := wpAdmin(ctx, q, wpLoginInfoPHP, &a)
	if err != nil {
		return nil, err
	}
	base := spec.SiteBase(q.Site.Domain)
	pruneWPLogins(base, dir, time.Now())
	token := secure.Token(32)
	name := spec.WPLoginFile + hex.EncodeToString([]byte(secure.Token(12))) + ".php"
	rel := path.Join(dir, name)
	// 0640: nginx opens a file before it hands it to PHP. It holds the token only as a hash.
	e := &Executor{Log: func(string) {}}
	if err := e.writeOwned(base, rel, []byte(wpLoginPage(a.ID, token, time.Now().Add(wpLoginTTL))), 0o640, q.Site.User); err != nil {
		return nil, err
	}
	time.AfterFunc(2*wpLoginTTL, func() { // nobody opened it
		if root, err := os.OpenRoot(base); err == nil {
			_ = root.Remove(rel)
			root.Close()
		}
	})
	return map[string]string{"url": wpAddress(q.Site, dir, a.URL) + "/" + name + "?t=" + url.QueryEscape(token)}, nil
}

// wpAddress is where a WordPress is served. The address it gives itself counts only when it is
// one of the website's own, so a sign-on never leads elsewhere.
func wpAddress(s spec.WPSite, dir, own string) string {
	u, err := url.Parse(own)
	hosts := append([]string{s.Domain}, s.Aliases...)
	if err == nil && u.User == nil && slices.ContainsFunc(hosts, func(h string) bool { return u.Host == h || u.Host == "www."+h }) {
		scheme := "http"
		if s.SSL || u.Scheme == "https" {
			scheme = "https"
		}
		return scheme + "://" + u.Host + strings.TrimRight((&url.URL{Path: path.Clean("/" + u.Path)}).EscapedPath(), "/")
	}
	rel, err := filepath.Rel(path.Clean(s.DocRoot), dir)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return siteURL(s.Site())
	}
	return siteURL(s.Site()) + "/" + rel
}

func pruneWPLogins(base, dir string, now time.Time) {
	root, err := os.OpenRoot(base)
	if err != nil {
		return
	}
	defer root.Close()
	list, _ := fs.ReadDir(root.FS(), dir)
	for _, d := range list {
		if fi, err := d.Info(); err == nil && d.Type().IsRegular() && strings.HasPrefix(d.Name(), spec.WPLoginFile) && now.Sub(fi.ModTime()) > 2*wpLoginTTL {
			_ = root.Remove(path.Join(dir, d.Name()))
		}
	}
}

func wpLoginPage(user int64, token string, until time.Time) string {
	sum := sha256.Sum256([]byte(token))
	return strings.NewReplacer("%USER%", strconv.FormatInt(user, 10), "%HASH%", hex.EncodeToString(sum[:]), "%UNTIL%", strconv.FormatInt(until.Unix(), 10)).Replace(wpLoginPagePHP)
}

// --- Changes ---

// WPChange updates, installs, turns on or off, or deletes plugins, themes and WordPress itself.
func (e *Executor) WPChange(ctx context.Context, c spec.WPChange) (json.RawMessage, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	var res protocol.WPResult
	err := e.wpChange(ctx, c, &res)
	b, _ := json.Marshal(res)
	return b, err
}

func (e *Executor) wpChange(ctx context.Context, c spec.WPChange, res *protocol.WPResult) error {
	if e.DryRun {
		e.startSteps(len(c.Ops))
		for _, o := range c.Ops {
			e.beginStep(o.Title())
		}
		res.Info = fakeWP(c.Site.Domain)
		return nil
	}
	before, err := readWP(ctx, c.Site)
	if err != nil {
		return err
	}
	if err := e.wpBackup(ctx, c.Backup, before.DB, res); err != nil {
		return err
	}
	cred, err := userCred(c.Site.User)
	if err != nil {
		return err
	}
	e.startSteps(len(c.Ops) + 1)
	run := func(script string, env ...string) error {
		if before.Broken != "" {
			env = append(env, "KP_SAFE=1")
		}
		return e.cmdEnvAs(ctx, wpEnv(c.Site, before.Dir, env...), cred, wpPHP(c.Site), "-d", "display_errors=stderr", "-d", "log_errors=0", "-d", "memory_limit=512M", "-r", wpBootPHP+script)
	}
	if before.Broken != "" {
		e.Log("NOTE: this WordPress does not load with its plugins and theme, so it is changed without them: " + before.Broken)
	}
	var failed []string
	refresh := "KP_FLUSH=1"
	for _, o := range c.Ops {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		e.beginStep(o.Title())
		err := run(wpOpPHP, "KP_DO="+o.Do, "KP_KIND="+o.Kind, "KP_NAME="+o.Name, "KP_ACTIVATE="+map[bool]string{true: "1"}[o.Activate])
		if err == nil && o.Kind == "core" { // the new version finishes its own update
			err = run(wpDatabasePHP)
		}
		if o.Do != "activate" && o.Do != "deactivate" {
			refresh = "KP_REFRESH=1"
		}
		if err != nil {
			if errors.Is(err, errStopped) || ctx.Err() != nil {
				return err
			}
			e.Log("ERROR: " + o.Title() + " did not work")
			failed = append(failed, o.Title())
			e.wpEndMaintenance(c.Site.Domain, before.Dir)
		}
	}
	e.beginStep("Checking the website")
	after, err := readWP(ctx, c.Site, refresh)
	if err != nil {
		return wpUndoHint("WordPress does not load any more: "+err.Error(), res.Backup)
	}
	res.Info = after
	if after.Broken != "" && before.Broken == "" {
		return wpUndoHint("a plugin or theme breaks WordPress now: "+after.Broken, res.Backup)
	}
	if len(failed) > 0 {
		return fmt.Errorf("%d of %d did not work (see log): %s", len(failed), len(c.Ops), clipTo(strings.Join(failed, ", "), 300))
	}
	return nil
}

func wpUndoHint(msg, backup string) error {
	if backup != "" {
		msg += ". Turn it off in WP Toolkit, or restore the backup made before: " + backup
	}
	return errors.New(msg)
}

// wpEndMaintenance removes the "briefly unavailable" note an interrupted update leaves behind.
func (e *Executor) wpEndMaintenance(domain, dir string) {
	if root, err := os.OpenRoot(spec.SiteBase(domain)); err == nil {
		_ = root.Remove(path.Join(dir, ".maintenance"))
		root.Close()
	}
}

// wpBackup makes the backup before a change. One that misses the files or the database WordPress
// uses is no way back, so nothing is changed then.
func (e *Executor) wpBackup(ctx context.Context, b *spec.FullBackupJob, db string, res *protocol.WPResult) error {
	if b == nil {
		return nil
	}
	if !slices.ContainsFunc(b.Databases, func(d spec.FullDB) bool { return d.Engine == "mysql" && d.Name == db }) {
		return fmt.Errorf("nothing was changed: the database %s of this WordPress is not in the panel, or belongs to another website, so it cannot be backed up first", clipTo(db, 64))
	}
	raw, err := e.FullBackup(ctx, *b)
	if err != nil {
		return fmt.Errorf("nothing was changed: the backup failed: %w", err)
	}
	if missed := partsMissed(raw); missed != "" {
		return errors.New("nothing was changed: the backup is incomplete: " + missed)
	}
	var made struct {
		File string `json:"file"`
	}
	_ = json.Unmarshal(raw, &made)
	res.Backup = made.File
	return nil
}

// fakeWP is what the dry-run agent answers.
func fakeWP(domain string) *protocol.WPInfo {
	return &protocol.WPInfo{Dir: ".", Version: "6.8", New: "7.2", URL: "https://" + domain, Title: "Demo " + domain, Prefix: "wp_", DB: "demo",
		Plugins: []protocol.WPItem{{Name: "akismet/akismet.php", Title: "Akismet Anti-spam", Version: "5.3", New: "5.5", Active: true}, {Name: "hello.php", Title: "Hello Dolly", Version: "1.7.2"}},
		Themes:  []protocol.WPItem{{Name: "twentytwentyfive", Title: "Twenty Twenty-Five", Version: "1.2", Active: true}},
		Admins:  []protocol.WPAdmin{{ID: 1, Login: "admin"}},
		Tables:  []protocol.WPTable{{Name: "options", Rows: 150, Bytes: 1 << 20}, {Name: "posts", Rows: 40, Bytes: 1 << 20}}}
}
