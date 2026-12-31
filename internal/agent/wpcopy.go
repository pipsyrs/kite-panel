package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"path"
	"slices"
	"strings"

	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/secure"
	"github.com/kitepanel/kitepanel/internal/spec"
)

// WPCopy copies plugins, themes and tables of one WordPress into another. The original is only
// read as its own user, the target only written as its own.
func (e *Executor) WPCopy(ctx context.Context, c spec.WPCopy) (json.RawMessage, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	var res protocol.WPResult
	err := e.wpCopy(ctx, c, &res)
	b, _ := json.Marshal(res)
	return b, err
}

func (e *Executor) wpCopy(ctx context.Context, c spec.WPCopy, res *protocol.WPResult) error {
	steps := 1
	for _, l := range [][]string{c.Plugins, c.Themes, c.Tables} {
		if len(l) > 0 {
			steps++
		}
	}
	if e.DryRun {
		e.startSteps(1)
		e.beginStep("Copy " + c.From.Domain + " to " + c.To.Domain)
		res.Info = fakeWP(c.To.Domain)
		return nil
	}
	from, err := readWP(ctx, c.From)
	if err != nil {
		return errors.New(c.From.Domain + ": " + err.Error())
	}
	to, err := readWP(ctx, c.To)
	if err != nil {
		return errors.New(c.To.Domain + ": " + err.Error())
	}
	if from.Multisite || to.Multisite {
		return errors.New("a WordPress network (multisite) cannot be copied this way")
	}
	for _, t := range c.Tables {
		if !slices.ContainsFunc(from.Tables, func(x protocol.WPTable) bool { return x.Name == t }) {
			return errors.New("the original has no table " + t)
		}
	}
	if from.DB == to.DB && from.Prefix == to.Prefix && len(c.Tables) > 0 {
		return errors.New("both websites use the same tables")
	}
	if err := e.wpBackup(ctx, c.Backup, to.DB, res); err != nil {
		return err
	}
	e.startSteps(steps)
	if len(c.Plugins)+len(c.Themes) > 0 {
		if err := e.copyWPFolders(ctx, c, from.Dir, to.Dir); err != nil {
			return wpUndoHint(err.Error(), res.Backup)
		}
	}
	if len(c.Tables) > 0 {
		e.beginStep("Database tables")
		if err := e.copyWPTables(ctx, c, from, to); err != nil {
			return err // the target is as it was
		}
	}
	e.beginStep("Checking the website")
	after, err := readWP(ctx, c.To, "KP_REFRESH=1")
	if err != nil {
		return wpUndoHint("WordPress does not load any more: "+err.Error(), res.Backup)
	}
	res.Info = after
	if after.Broken != "" && to.Broken == "" {
		return wpUndoHint("a plugin or theme breaks WordPress now: "+after.Broken, res.Backup)
	}
	return nil
}

type wpPaths struct{ Plugins, Themes string }

// readWPPaths asks where plugins and themes are; only folders of the website itself count.
func readWPPaths(ctx context.Context, s spec.WPSite, dir string) (wpPaths, error) {
	var p wpPaths
	if err := wpCall(ctx, s, wpBootPHP+wpPathsPHP, wpEnv(s, dir, "KP_SAFE=1"), &p); err != nil {
		return p, err
	}
	for _, x := range []*string{&p.Plugins, &p.Themes} {
		*x = path.Clean(*x)
		if !strings.HasPrefix(*x, spec.SiteBase(s.Domain)+"/") {
			return p, errors.New("the plugins or themes of " + s.Domain + " are outside its folder")
		}
	}
	return p, nil
}

func (e *Executor) copyWPFolders(ctx context.Context, c spec.WPCopy, fromDir, toDir string) error {
	from, err := readWPPaths(ctx, c.From, fromDir)
	if err != nil {
		return err
	}
	to, err := readWPPaths(ctx, c.To, toDir)
	if err != nil {
		return err
	}
	if len(c.Plugins) > 0 {
		e.beginStep("Plugins")
		if err := e.replaceFolders(ctx, c, from.Plugins, to.Plugins, c.Plugins); err != nil {
			return err
		}
	}
	if len(c.Themes) > 0 {
		e.beginStep("Themes")
		return e.replaceFolders(ctx, c, from.Themes, to.Themes, c.Themes)
	}
	return nil
}

// replaceFolders copies names from src into dst. They are complete before the old ones go.
func (e *Executor) replaceFolders(ctx context.Context, c spec.WPCopy, src, dst string, names []string) error {
	cred, err := userCred(c.To.User)
	if err != nil {
		return err
	}
	as := func(ctx context.Context, args ...string) error {
		return e.cmdEnvAs(ctx, cloneEnv, cred, args[0], args[1:]...)
	}
	stage := dst + "/.kp-copy-" + secure.Token(9)
	if err := as(ctx, "mkdir", "-p", "--", stage+"/new", stage+"/old"); err != nil {
		return errors.New("could not write to the target's folder")
	}
	defer func() {
		ctx, cancel := cleanupContext(ctx)
		defer cancel()
		_ = as(ctx, "rm", "-rf", "--", stage)
	}()
	rerr, werr, err := e.pipeAs(ctx,
		pipeEnd{user: c.From.User, env: cloneEnv, args: append([]string{"tar", "-C", src, "--one-file-system", "-cf", "-", "--"}, names...)},
		pipeEnd{user: c.To.User, env: cloneEnv, args: []string{"tar", "-C", stage + "/new", "--no-same-owner", "-xpf", "-"}})
	switch {
	case err != nil:
		return err
	case rerr != nil && !tarChanged(rerr):
		return errors.New("could not read the original's files (see log)")
	case werr != nil:
		return errors.New("could not write the target's files (see log)")
	}
	for _, n := range names {
		e.Log(n)
		if fileExists(dst + "/" + n) {
			if err := as(ctx, "mv", "-T", "--", dst+"/"+n, stage+"/old/"+n); err != nil {
				return errors.New("could not replace " + n)
			}
		}
		if err := as(ctx, "mv", "-T", "--", stage+"/new/"+n, dst+"/"+n); err != nil {
			bctx, cancel := cleanupContext(ctx) // the old one comes back
			_ = as(bctx, "mv", "-T", "--", stage+"/old/"+n, dst+"/"+n)
			cancel()
			return errors.New("could not replace " + n)
		}
	}
	return nil
}

func (e *Executor) copyWPTables(ctx context.Context, c spec.WPCopy, from, to *protocol.WPInfo) error {
	names, _ := json.Marshal(c.Tables)
	pairs, _ := json.Marshal(wpPairs(c, from.URL, to.URL))
	php := func(s spec.WPSite, script string) []string {
		return []string{wpPHP(s), "-d", "display_errors=stderr", "-d", "memory_limit=1G", "-r", script}
	}
	rerr, werr, err := e.pipeAs(ctx,
		pipeEnd{user: c.From.User, env: wpEnv(c.From, from.Dir, "KP_TABLES="+string(names)), args: php(c.From, wpExportPHP)},
		pipeEnd{user: c.To.User, env: wpEnv(c.To, to.Dir, "KP_TABLES="+string(names), "KP_PAIRS="+string(pairs)), args: php(c.To, wpImportPHP)})
	if err != nil {
		return err
	}
	if err := errors.Join(werr, rerr); err != nil {
		if errors.Is(err, errStopped) {
			return errStopped
		}
		return errors.New("could not copy the database tables (see log): the target's tables were not changed")
	}
	return nil
}

// wpPairs maps the original's addresses to the target's.
func wpPairs(c spec.WPCopy, from, to string) map[string]string {
	at := siteURL(c.To.Site())
	if to != "" {
		at = strings.TrimRight(to, "/")
	}
	host := at
	if u, err := url.Parse(at); err == nil && u.Host != "" {
		host = u.Scheme + "://" + u.Host
	}
	out := urlPairs(c.From.Domain, host)
	u, err := url.Parse(from)
	if err != nil || u.Host == "" {
		return out
	}
	for k, v := range urlPairs(strings.TrimPrefix(u.Host, "www."), host) {
		out[k] = v
	}
	// Two WordPress in different folders: the whole address, which is longer, wins.
	if u.Path = strings.TrimRight(u.Path, "/"); at != host || u.Path != "" {
		esc := func(s string) string { return strings.ReplaceAll(s, "/", `\/`) }
		for _, scheme := range []string{"https", "http"} {
			k := scheme + "://" + u.Host + u.Path
			out[k], out[esc(k)] = at, esc(at)
		}
	}
	return out
}
