package agent

import (
	"context"
	"encoding/json"
	"net/url"
	"path"
	"slices"
	"strings"

	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
)

// dbLogins looks in the configuration of websites (WordPress, .env) for the login they have for a
// database, so one restored without its login comes back with the one its website uses.
func (r *RPC) dbLogins(ctx context.Context, req protocol.Request) (any, error) {
	var q struct {
		Engine string `json:"engine"`
		Name   string `json:"name"`
		Sites  []struct {
			Domain  string `json:"domain"`
			DocRoot string `json:"doc_root"`
		} `json:"sites"`
	}
	if err := params(req, &q); err != nil {
		return nil, err
	}
	out := []protocol.DBLogin{}
	for _, x := range q.Sites {
		if ctx.Err() != nil {
			break
		}
		if !spec.ValidDomain(x.Domain) || x.DocRoot != "" && spec.ValidDocRoot(x.DocRoot) != nil {
			return nil, userErr("invalid request")
		}
		for _, d := range configLogins(siteDiskPath(spec.SiteBase(x.Domain)), x.DocRoot) {
			if d.Engine == q.Engine && d.Name == q.Name && d.Validate(true) == nil {
				out = append(out, protocol.DBLogin{Domain: x.Domain, User: d.User, Password: d.Password})
				break
			}
		}
	}
	return out, nil
}

func configLogins(base, docRoot string) []spec.Database {
	dirs := []string{"."}
	for _, d := range []string{path.Clean(docRoot), path.Dir(path.Clean(docRoot))} {
		if !slices.Contains(dirs, d) {
			dirs = append(dirs, d)
		}
	}
	var out []spec.Database
	for _, d := range dirs {
		if cfg, err := readInside(base, path.Join(d, "wp-config.php"), 1<<20); err == nil {
			out = append(out, spec.Database{Engine: "mysql", Name: wpDefine(cfg, "DB_NAME"), User: wpDefine(cfg, "DB_USER"), Password: wpDefine(cfg, "DB_PASSWORD")})
		}
		env, err := readInside(base, path.Join(d, ".env"), 1<<20)
		if err != nil {
			continue
		}
		out = append(out, spec.Database{Engine: envEngine(envValue(env, "DB_CONNECTION")), Name: envValue(env, "DB_DATABASE"),
			User: envValue(env, "DB_USERNAME"), Password: envValue(env, "DB_PASSWORD")})
		if u, err := url.Parse(envValue(env, "DATABASE_URL")); err == nil && u.User != nil {
			pw, _ := u.User.Password()
			out = append(out, spec.Database{Engine: envEngine(u.Scheme), Name: strings.TrimPrefix(u.Path, "/"), User: u.User.Username(), Password: pw})
		}
	}
	return out
}

func envEngine(s string) string {
	if strings.HasPrefix(s, "postgres") || strings.HasPrefix(s, "pgsql") {
		return "postgresql"
	}
	return "mysql"
}

// servedFolder tells the panel where the pages of a restored website are when that is not its own
// folder: a website made for an archive starts without knowing.
func servedFolder(b spec.BackupJob) json.RawMessage {
	if b.Kind != "site" {
		return nil
	}
	base := siteDiskPath(spec.SiteBase(b.Domain))
	has := func(dir string) bool {
		return fileExistsInside(base, path.Join(dir, "index.php")) || fileExistsInside(base, path.Join(dir, "index.html"))
	}
	if has(".") || !has("public") {
		return nil
	}
	return json.RawMessage(`{"doc_root":"public"}`)
}
