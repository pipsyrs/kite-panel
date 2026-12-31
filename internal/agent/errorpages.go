package agent

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"

	"github.com/kitepanel/kitepanel/internal/spec"
)

// ensureErrorPages writes the neutral default pages and, for a custom site, its own folder
// (custom pages, the default for the rest). Everything is root-owned and world-readable:
// nginx workers read the files, nobody else writes them.
func (e *Executor) ensureErrorPages(s spec.Site, p SitePaths) error {
	if p.Errors == "" {
		return nil
	}
	root := filepath.Dir(p.Errors)
	for _, d := range []string{root, p.Errors} {
		if err := e.mkdirOwned(d, 0o755, "root"); err != nil {
			return err
		}
	}
	for _, c := range spec.ErrorCodes {
		if err := e.writeIfChanged(filepath.Join(p.Errors, strconv.Itoa(c)+".html"), []byte(spec.DefaultErrorPage(c))); err != nil {
			return err
		}
	}
	siteDir := filepath.Join(root, "sites", s.Domain)
	if s.ErrorPages != spec.ErrorPagesCustom {
		return e.removeErrorPages(root, s.Domain)
	}
	for _, d := range []string{filepath.Join(root, "sites"), siteDir} {
		if err := e.mkdirOwned(d, 0o755, "root"); err != nil {
			return err
		}
	}
	for _, c := range spec.ErrorCodes {
		body, ok := s.ErrorHTML[strconv.Itoa(c)]
		if !ok {
			body = spec.DefaultErrorPage(c)
		}
		if err := e.writeIfChanged(filepath.Join(siteDir, strconv.Itoa(c)+".html"), []byte(body)); err != nil {
			return err
		}
	}
	return nil
}

// refreshErrorPages brings the default pages already on the server up to date after an update,
// also where a website with its own pages uses them for the rest. Its own pages stay.
func refreshErrorPages(root string) {
	for _, c := range spec.ErrorCodes {
		name, page := strconv.Itoa(c)+".html", []byte(spec.DefaultErrorPage(c))
		def := filepath.Join(root, "default", name)
		old, err := os.ReadFile(def)
		if err != nil || bytes.Equal(old, page) {
			continue
		}
		used, _ := filepath.Glob(filepath.Join(root, "sites", "*", name))
		for _, f := range append(used, def) { // the default last: it tells which pages are old
			if cur, err := os.ReadFile(f); err != nil || !bytes.Equal(cur, old) {
				continue
			}
			err := os.WriteFile(f+".tmp", page, 0o644)
			if err == nil {
				err = os.Rename(f+".tmp", f)
			}
			if err != nil {
				slog.Warn("error page not updated", "file", f, "err", err)
				return
			}
		}
	}
}

func (e *Executor) writeIfChanged(path string, data []byte) error {
	if cur, err := os.ReadFile(path); err == nil && bytes.Equal(cur, data) {
		return nil
	}
	return e.writeFile(path, data, 0o644)
}

// removeErrorPages drops a site's custom folder; domain is validated by spec.Site.
func (e *Executor) removeErrorPages(root, domain string) error {
	dir := filepath.Join(root, "sites", domain)
	if !spec.ValidDomain(domain) || filepath.Dir(dir) != filepath.Join(root, "sites") || !fileExists(dir) {
		return nil
	}
	e.Log("remove -r " + dir)
	if e.DryRun {
		return nil
	}
	return os.RemoveAll(dir)
}
