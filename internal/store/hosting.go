package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
)

// Websites

type Site struct {
	ID         string   `json:"id"`
	Domain     string   `json:"domain"`
	Aliases    []string `json:"aliases"`
	Type       string   `json:"type"`
	Preset     string   `json:"preset"`
	PHPVersion string   `json:"php_version"`
	ProxyURL   string   `json:"proxy_url"`
	// App websites (node, python, go)
	RuntimeVersion string            `json:"runtime_version"`
	AppPort        int               `json:"app_port"`
	AppCommand     string            `json:"app_command"`
	AppBuild       string            `json:"app_build"`
	AppEnvSealed   string            `json:"-"`   // encrypted JSON map
	Env            map[string]string `json:"env"` // filled by the API layer
	SSL            bool              `json:"ssl"`
	ForceHTTPS     bool              `json:"force_https"`
	Enabled        bool              `json:"enabled"`
	UploadMB       int               `json:"upload_mb"`
	Note           string            `json:"note"`
	Status         string            `json:"status"` // pending | active | error
	SSLExpiresAt   *int64            `json:"ssl_expires_at"`
	Wildcard       bool              `json:"wildcard"`
	SSLDNS         string            `json:"ssl_dns"`  // DNS account used for the certificate; "" = HTTP
	SysUser        string            `json:"sys_user"` // Linux user the website runs as
	ErrorPages     string            `json:"error_pages"`
	ErrorHTML      map[string]string `json:"-"` // custom error pages, served by their own endpoint
	DocRoot        string            `json:"doc_root"`
	NginxConf      string            `json:"-"`
	NginxCustom    bool              `json:"nginx_custom"`
	WebServer      string            `json:"web_server"` // nginx | apache | caddy (behind nginx)
	WebPort        int               `json:"web_port"`
	WebConf        string            `json:"-"`
	WebCustom      bool              `json:"web_custom"`
	Flat           bool              `json:"flat"`          // files in the website folder itself, panel data in /www/sitedata
	DockerAccess   bool              `json:"docker_access"` // the site user is in the docker group
	Extras         string            `json:"-"`             // JSON spec.SiteExtras, served by its own endpoint
	Git            string            `json:"-"`             // JSON Git deploy settings
	NginxSnippet   string            `json:"-"`             // directives included in the generated server blocks
	HasSnippet     bool              `json:"nginx_snippet"`
	DiskQuotaMB    int               `json:"disk_quota_mb"` // 0 = no quota; exceeding it raises an alert
	Service        string            `json:"-"`             // panel feature the website belongs to ("mcp"); hidden from the lists
	CreatedAt      int64             `json:"created_at"`
}

const siteCols = `id, domain, aliases, type, preset, php_version, proxy_url, runtime_version, app_port, app_command, app_build, app_env, ssl, force_https, enabled, upload_mb, note, status, ssl_expires_at, created_at, wildcard, ssl_dns, sys_user, error_pages, error_html, doc_root, nginx_conf, flat, docker_access, extras, git, web_server, web_port, web_conf, nginx_snippet, disk_quota_mb, service`

func scanSite(row interface{ Scan(...any) error }) (*Site, error) {
	x := &Site{}
	var aliases string
	var exp sql.NullInt64
	var errHTML string
	err := row.Scan(&x.ID, &x.Domain, &aliases, &x.Type, &x.Preset, &x.PHPVersion, &x.ProxyURL,
		&x.RuntimeVersion, &x.AppPort, &x.AppCommand, &x.AppBuild, &x.AppEnvSealed, &x.SSL, &x.ForceHTTPS, &x.Enabled,
		&x.UploadMB, &x.Note, &x.Status, &exp, &x.CreatedAt, &x.Wildcard, &x.SSLDNS, &x.SysUser, &x.ErrorPages, &errHTML, &x.DocRoot, &x.NginxConf, &x.Flat, &x.DockerAccess, &x.Extras, &x.Git, &x.WebServer, &x.WebPort, &x.WebConf, &x.NginxSnippet, &x.DiskQuotaMB, &x.Service)
	if err != nil {
		return nil, notFound(err)
	}
	if json.Unmarshal([]byte(aliases), &x.Aliases) != nil || x.Aliases == nil {
		x.Aliases = []string{}
	}
	if errHTML != "" {
		_ = json.Unmarshal([]byte(errHTML), &x.ErrorHTML)
	}
	x.NginxCustom, x.WebCustom, x.HasSnippet = x.NginxConf != "", x.WebConf != "", x.NginxSnippet != ""
	if exp.Valid {
		x.SSLExpiresAt = &exp.Int64
	}
	return x, nil
}

// ListSites returns all websites, or only ids in allow when allow is non-nil.
func (s *Store) ListSites(ctx context.Context, allow []string) ([]*Site, error) {
	q := `SELECT ` + siteCols + ` FROM sites`
	args := []any{}
	if allow != nil {
		q += ` WHERE id IN (SELECT value FROM json_each(?))`
		args = append(args, idsJSON(allow))
	}
	rows, err := s.DB.QueryContext(ctx, q+` ORDER BY domain`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Site{}
	for rows.Next() {
		x, err := scanSite(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func (s *Store) SiteByID(ctx context.Context, id string) (*Site, error) {
	return scanSite(s.DB.QueryRowContext(ctx, `SELECT `+siteCols+` FROM sites WHERE id=?`, id))
}

func (s *Store) SiteByDomain(ctx context.Context, domain string) (*Site, error) {
	return scanSite(s.DB.QueryRowContext(ctx, `SELECT `+siteCols+` FROM sites WHERE domain=?`, domain))
}

// PortTaken returns the domain of another website whose app or web server uses a port.
func (s *Store) PortTaken(ctx context.Context, port int, exceptID string) (string, error) {
	var d string
	err := s.DB.QueryRowContext(ctx, `SELECT domain FROM sites WHERE (app_port=? OR web_port=?) AND id<>? LIMIT 1`, port, port, exceptID).Scan(&d)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return d, err
}

// DomainTaken reports whether a hostname is already the domain or an alias of another site,
// or falls under another site's wildcard (*.domain): nginx prefers an exact name, so such an
// alias would take that subdomain over from its website.
func (s *Store) DomainTaken(ctx context.Context, names []string, exceptID string) (string, error) {
	sites, err := s.ListSites(ctx, nil)
	if err != nil {
		return "", err
	}
	for _, x := range sites {
		if x.ID == exceptID {
			continue
		}
		for _, n := range names {
			if n == x.Domain || contains(x.Aliases, n) {
				return n, nil
			}
			if x.Wildcard && (n == "*."+x.Domain || strings.HasSuffix(n, "."+x.Domain)) {
				return n, nil
			}
		}
	}
	return "", nil
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func (s *Store) CreateSite(ctx context.Context, x *Site) error {
	al, _ := json.Marshal(x.Aliases)
	x.ID = NewID()
	x.SysUser = SysUserFor(x.ID)
	if x.DocRoot == "" {
		x.DocRoot = "public"
	}
	if x.WebServer == "" {
		x.WebServer = "nginx"
	}
	_, err := s.DB.ExecContext(ctx, `INSERT INTO sites(id, sys_user, domain, aliases, type, preset, php_version, proxy_url, runtime_version, app_port, app_command, app_build, app_env,
		ssl, force_https, enabled, upload_mb, note, status, created_at, doc_root, flat, web_server, web_port, service)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, x.ID, x.SysUser, x.Domain, string(al), x.Type, x.Preset, x.PHPVersion, x.ProxyURL,
		x.RuntimeVersion, x.AppPort, x.AppCommand, x.AppBuild, x.AppEnvSealed, x.SSL, x.ForceHTTPS, x.Enabled,
		x.UploadMB, x.Note, "pending", now(), x.DocRoot, x.Flat, x.WebServer, x.WebPort, x.Service)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return ErrConflict
		}
		return err
	}
	x.Status, x.CreatedAt = "pending", now()
	return nil
}

func (s *Store) UpdateSite(ctx context.Context, x *Site) error {
	al, _ := json.Marshal(x.Aliases)
	_, err := s.DB.ExecContext(ctx, `UPDATE sites SET aliases=?, type=?, preset=?, php_version=?, proxy_url=?, runtime_version=?, app_port=?, app_command=?, app_build=?, app_env=?,
		ssl=?, force_https=?, enabled=?, upload_mb=?, note=?, doc_root=?, docker_access=?, web_server=?, web_port=?, web_conf=?, status='pending' WHERE id=?`,
		string(al), x.Type, x.Preset, x.PHPVersion, x.ProxyURL, x.RuntimeVersion, x.AppPort, x.AppCommand, x.AppBuild, x.AppEnvSealed, x.SSL, x.ForceHTTPS, x.Enabled, x.UploadMB, x.Note, x.DocRoot, x.DockerAccess, x.WebServer, x.WebPort, x.WebConf, x.ID)
	return err
}

// SetSiteGit stores the website's Git deploy settings.
func (s *Store) SetSiteGit(ctx context.Context, id, git string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE sites SET git=? WHERE id=?`, git, id)
	return err
}

func (s *Store) SetSiteExtras(ctx context.Context, id, extras string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE sites SET extras=?, status='pending' WHERE id=?`, extras, id)
	return err
}

func (s *Store) SetSiteErrorPages(ctx context.Context, id, mode string, pages map[string]string) error {
	b := []byte("")
	if len(pages) > 0 {
		b, _ = json.Marshal(pages)
	}
	_, err := s.DB.ExecContext(ctx, `UPDATE sites SET error_pages=?, error_html=?, status='pending' WHERE id=?`, mode, string(b), id)
	return err
}

// SetSiteNginx stores an admin's own nginx config ("" = generated) and marks the site pending.
func (s *Store) SetSiteNginx(ctx context.Context, id, conf string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE sites SET nginx_conf=?, status='pending' WHERE id=?`, conf, id)
	return err
}

// SetSiteSnippet stores the nginx directives added to a website ("" = none) and marks it pending.
func (s *Store) SetSiteSnippet(ctx context.Context, id, snippet string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE sites SET nginx_snippet=?, status='pending' WHERE id=?`, snippet, id)
	return err
}

// SetSiteQuota stores a website's disk quota in MB (0 = none).
func (s *Store) SetSiteQuota(ctx context.Context, id string, mb int) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE sites SET disk_quota_mb=? WHERE id=?`, mb, id)
	return err
}

// SetSiteWebConf stores a website's own web server config ("" = generated) and marks it pending.
func (s *Store) SetSiteWebConf(ctx context.Context, id, conf string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE sites SET web_conf=?, status='pending' WHERE id=?`, conf, id)
	return err
}

func (s *Store) SetSiteStatus(ctx context.Context, id string, status string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE sites SET status=? WHERE id=?`, status, id)
	return err
}

// SettleSite sets the outcome of a change; a website that is being deleted stays so.
func (s *Store) SettleSite(ctx context.Context, id string, status string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE sites SET status=? WHERE id=? AND status<>'deleting'`, status, id)
	return err
}

// FailPendingSite marks a website as broken when nothing has set it up yet; one that was set
// up before keeps its status.
func (s *Store) FailPendingSite(ctx context.Context, id string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE sites SET status='error' WHERE id=? AND status='pending'`, id)
	return err
}

func (s *Store) SetSiteSSL(ctx context.Context, id string, ssl bool, expires *int64) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE sites SET ssl=?, ssl_expires_at=COALESCE(?, ssl_expires_at) WHERE id=?`, ssl, expires, id)
	return err
}

// SetSiteCertMode records how the certificate is obtained (wildcard needs a DNS account).
func (s *Store) SetSiteCertMode(ctx context.Context, id string, wildcard bool, dns string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE sites SET wildcard=?, ssl_dns=? WHERE id=?`, wildcard, dns, id)
	return err
}

func (s *Store) DeleteSite(ctx context.Context, id string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM sites WHERE id=?`, id)
	return err
}

// Databases

type Database struct {
	ID        string  `json:"id"`
	Engine    string  `json:"engine"`
	Name      string  `json:"name"`
	Username  string  `json:"username"`
	SiteID    *string `json:"site_id"`
	Note      string  `json:"note"`
	Status    string  `json:"status"` // pending | active | error
	CreatedAt int64   `json:"created_at"`
	// HasPassword: the panel holds the password (older databases do not until it is reset).
	HasPassword bool `json:"has_password"`
}

func scanDB(row interface{ Scan(...any) error }) (*Database, error) {
	d := &Database{}
	var site sql.NullString
	if err := row.Scan(&d.ID, &d.Engine, &d.Name, &d.Username, &site, &d.Note, &d.Status, &d.CreatedAt, &d.HasPassword); err != nil {
		return nil, notFound(err)
	}
	if site.Valid {
		d.SiteID = &site.String
	}
	return d, nil
}

const dbCols = `id, engine, name, username, site_id, note, status, created_at, password_sealed != ''`

// ListDatabases returns all databases, or only those of the given websites when allowSites != nil.
func (s *Store) ListDatabases(ctx context.Context, allowSites []string) ([]*Database, error) {
	q := `SELECT ` + dbCols + ` FROM databases`
	args := []any{}
	if allowSites != nil {
		q += ` WHERE site_id IN (SELECT value FROM json_each(?))`
		args = append(args, idsJSON(allowSites))
	}
	rows, err := s.DB.QueryContext(ctx, q+` ORDER BY engine, name`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Database{}
	for rows.Next() {
		d, err := scanDB(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) DatabaseByID(ctx context.Context, id string) (*Database, error) {
	return scanDB(s.DB.QueryRowContext(ctx, `SELECT `+dbCols+` FROM databases WHERE id=?`, id))
}

func (s *Store) CreateDatabase(ctx context.Context, d *Database) error {
	d.ID = NewID()
	_, err := s.DB.ExecContext(ctx, `INSERT INTO databases(id, engine, name, username, site_id, note, status, created_at) VALUES(?,?,?,?,?,?,?,?)`,
		d.ID, d.Engine, d.Name, d.Username, d.SiteID, d.Note, "pending", now())
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return ErrConflict
		}
		return err
	}
	d.Status, d.CreatedAt = "pending", now()
	return nil
}

func (s *Store) SetDatabaseStatus(ctx context.Context, id string, status string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE databases SET status=? WHERE id=?`, status, id)
	return err
}

// SetDatabasePasswordPending keeps a sealed password until the server confirms it.
func (s *Store) SetDatabasePasswordPending(ctx context.Context, id, sealed string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE databases SET password_pending=? WHERE id=?`, sealed, id)
	return err
}

// SettleDatabasePassword makes the pending password current when the change worked, and
// drops it otherwise (the old one is still the valid one).
func (s *Store) SettleDatabasePassword(ctx context.Context, id string, ok bool) error {
	q := `UPDATE databases SET password_pending='' WHERE id=? AND password_pending!=''`
	if ok {
		q = `UPDATE databases SET password_sealed=password_pending, password_pending='' WHERE id=? AND password_pending!=''`
	}
	_, err := s.DB.ExecContext(ctx, q, id)
	return err
}

// DatabasePasswordPending returns the sealed password the server has not confirmed, "" if none.
func (s *Store) DatabasePasswordPending(ctx context.Context, id string) (string, error) {
	var sealed string
	err := s.DB.QueryRowContext(ctx, `SELECT password_pending FROM databases WHERE id=?`, id).Scan(&sealed)
	return sealed, notFound(err)
}

// DatabasePassword returns the sealed password, "" when the panel does not hold it.
func (s *Store) DatabasePassword(ctx context.Context, id string) (string, error) {
	var sealed string
	err := s.DB.QueryRowContext(ctx, `SELECT password_sealed FROM databases WHERE id=?`, id).Scan(&sealed)
	return sealed, notFound(err)
}

// DroppedDatabase is the login a deleted database had.
type DroppedDatabase struct {
	Username       string
	PasswordSealed string
	Domain         string // of its website, "" for none
}

// KeepDatabaseLogin remembers the login of a database about to be deleted, for a year.
func (s *Store) KeepDatabaseLogin(ctx context.Context, id string) error {
	if _, err := s.DB.ExecContext(ctx, `DELETE FROM dropped_databases WHERE dropped_at < ?`, now()-365*86400); err != nil {
		return err
	}
	_, err := s.DB.ExecContext(ctx, `INSERT OR REPLACE INTO dropped_databases(engine, name, username, password_sealed, domain, dropped_at)
		SELECT d.engine, d.name, d.username, d.password_sealed, COALESCE(s.domain,''), ? FROM databases d LEFT JOIN sites s ON s.id=d.site_id WHERE d.id=?`, now(), id)
	return err
}

func (s *Store) DroppedDatabaseLogin(ctx context.Context, engine, name string) (*DroppedDatabase, error) {
	d := &DroppedDatabase{}
	err := s.DB.QueryRowContext(ctx, `SELECT username, password_sealed, domain FROM dropped_databases WHERE engine=? AND name=?`, engine, name).
		Scan(&d.Username, &d.PasswordSealed, &d.Domain)
	if err != nil {
		return nil, notFound(err)
	}
	return d, nil
}

// SetDatabaseLogin records the login a restore gave a database; sealed is "" when unknown.
func (s *Store) SetDatabaseLogin(ctx context.Context, engine, name, username, sealed string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE databases SET username=?, password_sealed=?, password_pending='' WHERE engine=? AND name=?`, username, sealed, engine, name)
	return err
}

func (s *Store) DeleteDatabase(ctx context.Context, id string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM databases WHERE id=?`, id)
	return err
}

// Cron jobs

type Cron struct {
	ID         string  `json:"id"`
	SiteID     *string `json:"site_id"`
	SiteDomain string  `json:"site_domain"`
	SiteUser   string  `json:"-"`
	SiteFlat   bool    `json:"-"`
	Name       string  `json:"name"`
	Schedule   string  `json:"schedule"`
	Command    string  `json:"command"`
	Enabled    bool    `json:"enabled"`
	CreatedAt  int64   `json:"created_at"`
}

// ListCrons returns all jobs (system included), or only those of the given websites.
func (s *Store) ListCrons(ctx context.Context, allowSites []string) ([]*Cron, error) {
	q := `SELECT c.id, c.site_id, COALESCE(s.domain,''), COALESCE(s.sys_user,''), COALESCE(s.flat,0), c.name, c.schedule, c.command, c.enabled, c.created_at FROM crons c LEFT JOIN sites s ON s.id=c.site_id`
	args := []any{}
	if allowSites != nil {
		q += ` WHERE c.site_id IN (SELECT value FROM json_each(?))`
		args = append(args, idsJSON(allowSites))
	}
	rows, err := s.DB.QueryContext(ctx, q+` ORDER BY c.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Cron{}
	for rows.Next() {
		c := &Cron{}
		var site sql.NullString
		if err := rows.Scan(&c.ID, &site, &c.SiteDomain, &c.SiteUser, &c.SiteFlat, &c.Name, &c.Schedule, &c.Command, &c.Enabled, &c.CreatedAt); err != nil {
			return nil, err
		}
		if site.Valid {
			c.SiteID = &site.String
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) CronByID(ctx context.Context, id string) (*Cron, error) {
	list, err := s.ListCrons(ctx, nil)
	if err != nil {
		return nil, err
	}
	for _, c := range list {
		if c.ID == id {
			return c, nil
		}
	}
	return nil, ErrNotFound
}

func (s *Store) SaveCron(ctx context.Context, c *Cron) error {
	if c.ID == "" {
		id := NewID()
		if _, err := s.DB.ExecContext(ctx, `INSERT INTO crons(id, site_id, name, schedule, command, enabled, created_at) VALUES(?,?,?,?,?,?,?)`,
			id, c.SiteID, c.Name, c.Schedule, c.Command, c.Enabled, now()); err != nil {
			return err
		}
		c.ID = id
		c.CreatedAt = now()
		return nil
	}
	_, err := s.DB.ExecContext(ctx, `UPDATE crons SET site_id=?, name=?, schedule=?, command=?, enabled=? WHERE id=?`,
		c.SiteID, c.Name, c.Schedule, c.Command, c.Enabled, c.ID)
	return err
}

func (s *Store) DeleteCron(ctx context.Context, id string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM crons WHERE id=?`, id)
	return err
}

// App settings

func (s *Store) AppConfig(ctx context.Context, app, version string) (map[string]string, error) {
	var raw string
	err := s.DB.QueryRowContext(ctx, `SELECT vals FROM app_configs WHERE app_id=? AND version=?`, app, version).Scan(&raw)
	out := map[string]string{}
	if err == sql.ErrNoRows {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(raw), &out)
	return out, nil
}

func (s *Store) SetAppConfig(ctx context.Context, app, version string, vals map[string]string) error {
	b, _ := json.Marshal(vals)
	_, err := s.DB.ExecContext(ctx, `INSERT INTO app_configs(app_id, version, vals) VALUES(?,?,?) ON CONFLICT(app_id, version) DO UPDATE SET vals=excluded.vals`, app, version, string(b))
	return err
}
