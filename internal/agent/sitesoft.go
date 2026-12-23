package agent

import (
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
)

// What a website is built with (WordPress, its plugins and themes, Composer packages) and files
// that should not be there. Which versions are vulnerable is looked up by the panel.

const (
	softDepth   = 4    // folders below the website's own
	softFolders = 3000 // a website with more is read in part
)

// siteFS reads below one folder; links that lead out of it are refused.
type siteFS struct {
	fs.FS
	root *os.Root
}

func (f siteFS) read(name string, limit int64) []byte {
	// Never waits: a website's user can put a named pipe there.
	x, err := f.root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil
	}
	defer x.Close()
	if fi, err := x.Stat(); err != nil || !fi.Mode().IsRegular() {
		return nil
	}
	b, _ := io.ReadAll(io.LimitReader(x, limit))
	return b
}

func (r *RPC) siteSoftware(ctx context.Context, req protocol.Request) (any, error) {
	d := spec.NormalizeDomain(req.Domain)
	var q struct {
		DocRoot string `json:"doc_root"`
	}
	if err := params(req, &q); err != nil {
		return nil, err
	}
	if !spec.ValidDomain(d) || q.DocRoot != "" && spec.ValidDocRoot(q.DocRoot) != nil {
		return nil, userErr("invalid request")
	}
	root, err := os.OpenRoot(siteDiskPath(spec.SiteBase(d)))
	if err != nil {
		return protocol.SiteSoftware{Missing: true}, nil
	}
	defer root.Close()
	return readSoftware(ctx, siteFS{root.FS(), root}, q.DocRoot), nil
}

var (
	softWPRe      = regexp.MustCompile(`\$wp_version\s*=\s*['"]([0-9][\w.-]{0,30})['"]`)
	wpDebugRe     = regexp.MustCompile(`(?mi)^\s*define\s*\(\s*['"]WP_DEBUG['"]\s*,\s*(?:true|1)\s*\)`)
	wpHideRe      = regexp.MustCompile(`(?mi)^\s*define\s*\(\s*['"]WP_DEBUG_DISPLAY['"]\s*,\s*(?:false|0)\s*\)`)
	envDebugRe    = regexp.MustCompile(`(?mi)^\s*APP_DEBUG\s*=\s*["']?(?:true|1)\b`)
	softVersionRe = regexp.MustCompile(`^v?[0-9][\w.+-]{0,40}$`)
	softNameRe    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_./-]{0,120}$`)
	dumpNameRe    = regexp.MustCompile(`(?i)(?:\.sql(?:\.(?:gz|zip|bz2|xz|zst))?|^(?:.*(?:backup|dump|database|wwwroot|public_html).*|db|www|site)\.(?:zip|tar|tgz|tar\.gz|rar|7z))$`)
	copyNameRe    = regexp.MustCompile(`(?i)^(?:wp-config|configuration|config|settings|database)\.php[.~_-]?(?:bak|old|orig|save|txt|swp|copy|\d+)?$`)
)

func readSoftware(ctx context.Context, f siteFS, docRoot string) protocol.SiteSoftware {
	out := protocol.SiteSoftware{Items: []protocol.SoftItem{}, Issues: []protocol.SoftIssue{}}
	folders := 0
	_ = fs.WalkDir(f, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if ctx.Err() != nil || folders > softFolders {
			out.Partial = true
			return fs.SkipAll
		}
		if d.IsDir() {
			folders++
			n := d.Name()
			if p != "." && (strings.Count(p, "/") >= softDepth || n == "node_modules" || n == "vendor" || n == "wp-content" || n == "uploads" || n == ".git" || n == "logs" || n == "tmp") {
				return fs.SkipDir
			}
			return nil
		}
		switch dir := path.Dir(p); {
		case strings.HasSuffix("/"+p, "/wp-includes/version.php"):
			f.wordpress(path.Dir(dir), &out)
		case d.Name() == "composer.lock":
			f.composer(p, &out)
		case d.Name() == "artisan":
			if envDebugRe.Match(f.read(path.Join(dir, ".env"), 1<<20)) {
				out.Issues = append(out.Issues, protocol.SoftIssue{Kind: "debug", Level: "high", Path: path.Join(dir, ".env")})
			}
		}
		return nil
	})
	if docRoot != "" {
		f.exposed(docRoot, &out)
	}
	return out
}

func (f siteFS) wordpress(dir string, out *protocol.SiteSoftware) {
	m := softWPRe.FindSubmatch(f.read(path.Join(dir, "wp-includes/version.php"), 64<<10))
	if m == nil {
		return
	}
	out.Items = append(out.Items, protocol.SoftItem{Kind: "wordpress", Name: "WordPress", Version: string(m[1]), Path: dir})
	plugins := path.Join(dir, "wp-content/plugins")
	list, _ := fs.ReadDir(f, plugins)
	for _, d := range list {
		if !d.IsDir() || !softNameRe.MatchString(d.Name()) || len(out.Items) >= 3000 {
			continue
		}
		files, _ := fs.ReadDir(f, path.Join(plugins, d.Name()))
		for _, x := range files {
			if !strings.HasSuffix(x.Name(), ".php") {
				continue
			}
			name, version := softHeader(f.read(path.Join(plugins, d.Name(), x.Name()), 8<<10), "Plugin Name")
			if name != "" {
				out.Items = append(out.Items, protocol.SoftItem{Kind: "plugin", Name: d.Name(), Title: name, Version: version, Path: path.Join(plugins, d.Name())})
				break
			}
		}
	}
	themes := path.Join(dir, "wp-content/themes")
	list, _ = fs.ReadDir(f, themes)
	for _, d := range list {
		if !d.IsDir() || !softNameRe.MatchString(d.Name()) || len(out.Items) >= 3000 {
			continue
		}
		if name, version := softHeader(f.read(path.Join(themes, d.Name(), "style.css"), 8<<10), "Theme Name"); name != "" {
			out.Items = append(out.Items, protocol.SoftItem{Kind: "theme", Name: d.Name(), Title: name, Version: version, Path: path.Join(themes, d.Name())})
		}
	}
	for _, p := range []string{path.Join(dir, "wp-config.php"), path.Join(path.Dir(dir), "wp-config.php")} {
		conf := f.read(p, 1<<20)
		if conf == nil {
			continue
		}
		if wpDebugRe.Match(conf) && !wpHideRe.Match(conf) {
			out.Issues = append(out.Issues, protocol.SoftIssue{Kind: "debug", Level: "medium", Path: p})
		}
		if fi, err := fs.Stat(f, p); err == nil && fi.Mode()&0o002 != 0 {
			out.Issues = append(out.Issues, protocol.SoftIssue{Kind: "writable", Level: "medium", Path: p})
		}
		break
	}
}

// softHeader reads the comment WordPress takes names and versions from.
func softHeader(b []byte, field string) (name, version string) {
	for l := range strings.Lines(string(b)) {
		k, v, ok := strings.Cut(strings.TrimLeft(l, " \t/*#@"), ":")
		if !ok {
			continue
		}
		v = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(v), "*/"))
		switch {
		case strings.EqualFold(k, field) && name == "":
			name = clipTo(strings.ToValidUTF8(v, ""), 120)
		case strings.EqualFold(k, "Version") && version == "" && softVersionRe.MatchString(v):
			version = v
		}
	}
	return name, version
}

func (f siteFS) composer(p string, out *protocol.SiteSoftware) {
	var lock struct {
		Packages []struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"packages"`
	}
	if json.Unmarshal(f.read(p, 16<<20), &lock) != nil {
		return
	}
	for _, x := range lock.Packages {
		if softNameRe.MatchString(x.Name) && softVersionRe.MatchString(x.Version) && len(out.Items) < 3000 {
			out.Items = append(out.Items, protocol.SoftItem{Kind: "composer", Name: x.Name, Version: strings.TrimPrefix(x.Version, "v"), Path: p})
		}
	}
}

// exposed looks for files in the served folder that give data away.
func (f siteFS) exposed(docRoot string, out *protocol.SiteSoftware) {
	list, _ := fs.ReadDir(f, path.Clean(docRoot))
	for _, d := range list {
		if !d.Type().IsRegular() || len(out.Issues) >= 100 {
			continue
		}
		n, p := d.Name(), path.Join(docRoot, d.Name())
		switch {
		case dumpNameRe.MatchString(n), copyNameRe.MatchString(n) && !strings.HasSuffix(strings.ToLower(n), ".php"):
			out.Issues = append(out.Issues, protocol.SoftIssue{Kind: "exposed", Level: "high", Path: p})
		case slices.Contains([]string{"phpinfo.php", "info.php", "test.php", "i.php"}, strings.ToLower(n)) && strings.Contains(string(f.read(p, 64<<10)), "phpinfo("):
			out.Issues = append(out.Issues, protocol.SoftIssue{Kind: "phpinfo", Level: "low", Path: p})
		case strings.HasPrefix(strings.ToLower(n), "adminer") && strings.HasSuffix(n, ".php"):
			out.Issues = append(out.Issues, protocol.SoftIssue{Kind: "adminer", Level: "medium", Path: p})
		}
	}
}
