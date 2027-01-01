package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
	"github.com/kitepanel/kitepanel/internal/store"
)

// maxMoreDatabases is how many databases without a website one website's backup can hold.
const maxMoreDatabases = 50

// siteApps lists the software a website needs, as spec.FullBackupJob.Apps.
func siteApps(x *store.Site) []string {
	out := []string{"nginx"}
	switch {
	case x.Type == "php":
		out = append(out, "php@"+x.PHPVersion)
	case spec.RuntimeApp[x.Type] != "":
		out = append(out, spec.RuntimeApp[x.Type]+"@"+x.RuntimeVersion)
	case x.Type == "compose":
		out = append(out, "docker")
	}
	if spec.WebServers[x.WebServer] != "" {
		out = append(out, x.WebServer)
	}
	return out
}

// startSiteBackup backs up a website together with what include names, as one file.
func (s *Server) startSiteBackup(ctx context.Context, userID *string, id string, keep int, include *spec.BackupInclude) (*store.Job, error) {
	x, err := s.store.SiteByID(ctx, id)
	if err != nil || x.Service != "" {
		return nil, errors.New("website not found")
	}
	j, err := s.siteBackupJob(ctx, userID != nil, x, keep, include)
	if err != nil {
		return nil, err
	}
	j.Remote = s.offsiteRemote(ctx)
	return s.queueJobOnce(ctx, userID, &x.ID, spec.ActionSiteBackup, "Back up "+x.Domain, "", j, map[string]any{"kind": "site", "target": x.ID})
}

// siteBackupJob is what the agent needs to back up a website. With strict a database that is
// asked for but gone is an error; a schedule goes on without it.
func (s *Server) siteBackupJob(ctx context.Context, strict bool, x *store.Site, keep int, include *spec.BackupInclude) (*spec.FullBackupJob, error) {
	if len(include.More) > maxMoreDatabases {
		return nil, errors.New("too many databases")
	}
	j := spec.FullBackupJob{Domain: x.Domain, Sites: []spec.FullSite{{Domain: x.Domain, User: x.SysUser, Flat: x.Flat}}, Databases: []spec.FullDB{},
		Settings: include.Settings, Cert: include.SSL && x.SSL, Volumes: include.Volumes && x.Type == "compose", Apps: siteApps(x),
		Keep: keep}
	if j.Cert {
		j.Apps = append(j.Apps, "certbot")
	}
	dbs, err := s.store.ListDatabases(ctx, nil)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, d := range dbs {
		own := d.SiteID != nil && *d.SiteID == x.ID
		if d.Status != "active" || !(own && include.Databases) && !((own || d.SiteID == nil) && slices.Contains(include.More, d.ID)) {
			continue
		}
		j.Databases = append(j.Databases, spec.FullDB{Engine: d.Engine, Name: d.Name, User: d.Username})
		ids = append(ids, d.ID)
	}
	if strict {
		for _, m := range include.More {
			if !slices.Contains(ids, m) {
				return nil, errors.New("database not found")
			}
		}
	}
	for app, engine := range dbAppEngine {
		if slices.ContainsFunc(j.Databases, func(d spec.FullDB) bool { return d.Engine == engine }) {
			j.Apps = append(j.Apps, app)
		}
	}
	s.panelRows(ctx, &j, []string{x.ID}, ids)
	if !include.Settings { // the website's own row stays: a deleted website comes back with it
		var b siteBundle
		if err := json.Unmarshal(j.Sites[0].Record, &b); err != nil {
			return nil, err
		}
		j.Sites[0].Record, _ = json.Marshal(siteBundle{Site: b.Site, Seal: b.Seal})
	}
	if err := j.Validate(false); err != nil {
		return nil, err
	}
	return &j, nil
}

// restoreSiteBackup restores a website backup that holds more than files. A website or database
// that is gone comes back.
func (s *Server) restoreSiteBackup(w http.ResponseWriter, r *http.Request, domain, file string, parts []string) {
	ctx := r.Context()
	if len(parts) == 0 {
		parts = spec.SiteParts
	}
	j := spec.FullBackupJob{Domain: domain, File: file, Parts: parts}
	var site *string
	x, err := s.store.SiteByDomain(ctx, domain)
	switch {
	case err == nil && (x.Service != "" || x.Status != "active" && x.Status != "error"):
		writeErr(w, 409, "the website is busy: try again in a moment")
		return
	case err == nil:
		site = &x.ID
		j.Sites = []spec.FullSite{{Domain: x.Domain, User: x.SysUser, Flat: x.Flat}}
	case !isNotFound(err):
		internalErr(w, r, err)
		return
	}
	dbs, err := s.store.ListDatabases(ctx, nil)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	for _, d := range dbs {
		if d.Status == "active" {
			j.Databases = append(j.Databases, spec.FullDB{Engine: d.Engine, Name: d.Name, User: d.Username})
		}
	}
	if err := j.Validate(true); err != nil {
		writeErr(w, 422, err.Error())
		return
	}
	job, err := s.queueJobOnce(ctx, actorID(r), site, spec.ActionSiteRestore, "Restore "+domain+" from "+file, "", j, map[string]any{"kind": "site", "file": file})
	if err != nil {
		jobErr(w, r, err)
		return
	}
	s.audit(r, "backup.restore_requested", domain+" from "+file+" "+strings.Join(parts, ","))
	writeJSON(w, 202, job)
}

// siteThen is what follows once a website's settings are applied, kept in the job's params.
type siteThen struct {
	SSL     bool         `json:"ssl,omitempty"`     // ask for its certificate again
	Restore *siteArchive `json:"restore,omitempty"` // the website was made for this backup
}

type siteArchive struct {
	Name string `json:"name"` // the backup's folder
	File string `json:"file"`
}

func thenOf(j *store.Job) siteThen {
	var p struct {
		Then siteThen `json:"then"`
	}
	_ = json.Unmarshal([]byte(j.Params), &p)
	return p.Then
}

// siteApplied goes on with what was to follow a website's setup.
func (s *Server) siteApplied(ctx context.Context, j *store.Job, siteID string) {
	then := thenOf(j)
	if !then.SSL && then.Restore == nil {
		return
	}
	x, err := s.store.SiteByID(ctx, siteID)
	if err != nil {
		return
	}
	if then.SSL {
		if err := s.reissueSSL(ctx, j.UserID, x); err != nil {
			slog.Warn("restored website: certificate", "site", x.Domain, "err", err)
		}
	}
	if a := then.Restore; a != nil {
		b := spec.BackupJob{Kind: "site", SiteUser: x.SysUser, Domain: x.Domain, File: a.File}
		if a.Name != x.Domain {
			b.From = a.Name
		}
		if err = b.Validate(true); err == nil {
			_, err = s.queueJobMeta(ctx, j.UserID, &x.ID, spec.ActionRestore, "Restore "+x.Domain+" from "+a.File, "", b,
				map[string]any{"kind": "site", "target": x.ID, "file": a.File, "made": true})
		}
		if err != nil {
			slog.Error("restore into the new website", "site", x.Domain, "err", err)
		}
	}
}

// reissueSSL asks for a certificate the way the website had one before.
func (s *Server) reissueSSL(ctx context.Context, userID *string, x *store.Site) error {
	s.openEnv(x)
	sp := siteSpec(x)
	sp.SSL = true
	mode := certMode{}
	if x.SSLDNS != "" {
		auth, err := s.dnsAuth(ctx, x.SSLDNS)
		if err != nil || auth == nil {
			return errors.New("its DNS account is not in the panel")
		}
		sp.DNS = auth
		mode = certMode{Wildcard: x.Wildcard, DNS: x.SSLDNS}
	} else {
		sp.Wildcard = false
	}
	sp.Normalize()
	if err := sp.Validate(); err != nil {
		return err
	}
	job, err := s.queueJobMeta(ctx, userID, &x.ID, spec.ActionSiteSSL, "Issue SSL for "+x.Domain, "", sp, nil)
	if err == nil {
		pendingCerts.Store(job.ID, mode)
	}
	return err
}

// siteFilesRestored makes a website run with its restored files: an app starts again with them,
// and a website made for the archive serves the folder its pages are in.
func (s *Server) siteFilesRestored(ctx context.Context, j *store.Job, data json.RawMessage) {
	if j.SiteID == nil {
		return // came back with the backup and is set up after this
	}
	var p struct {
		Kind string `json:"kind"`
		Made bool   `json:"made"`
	}
	var out struct {
		DocRoot string `json:"doc_root"`
	}
	_ = json.Unmarshal([]byte(j.Params), &p)
	_ = json.Unmarshal(data, &out)
	x, err := s.store.SiteByID(ctx, *j.SiteID)
	if err != nil || p.Kind != "site" {
		return
	}
	s.openEnv(x)
	if p.Made && out.DocRoot != "" && spec.ValidDocRoot(out.DocRoot) == nil {
		x.DocRoot = out.DocRoot
		if err := s.store.UpdateSite(ctx, x); err != nil {
			slog.Error("restored website: document root", "site", x.Domain, "err", err)
			return
		}
	} else if spec.RuntimeApp[x.Type] == "" {
		return
	}
	if _, err := s.queueJob(ctx, nil, &x.ID, spec.ActionSiteApply, "Set up restored website "+x.Domain, "", siteSpec(x)); err != nil {
		_ = s.store.SettleSite(ctx, x.ID, "error")
	}
}

// restoreMissingSite restores an archive of website files whose website is gone: a PHP website is
// made for it first.
func (s *Server) restoreMissingSite(w http.ResponseWriter, r *http.Request, name, file string) {
	ctx := r.Context()
	b := spec.BackupJob{Kind: "site", SiteUser: "kp0", Domain: name, File: file}
	if err := b.Validate(true); err != nil || !spec.ValidBackupFolder("site", name) {
		writeErr(w, 422, "choose the website to restore into")
		return
	}
	sv, err := s.onlineHost(ctx)
	if err != nil {
		jobErr(w, r, err)
		return
	}
	x := &store.Site{Domain: name, Aliases: []string{}, Type: "php", PHPVersion: newestPHP(sv), Enabled: true, UploadMB: 64, DocRoot: ".", Flat: true,
		WebServer: spec.WebNginx, Note: "Made to restore " + file}
	if x.PHPVersion == "" {
		x.Type = "static"
	}
	if code, err := s.checkSite(ctx, x); err != nil {
		if code == 500 {
			internalErr(w, r, err)
		} else {
			writeErr(w, code, err.Error())
		}
		return
	}
	if err := s.store.CreateSite(ctx, x); err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeErr(w, 409, "a website with this domain already exists")
			return
		}
		internalErr(w, r, err)
		return
	}
	job, err := s.queueJobMeta(ctx, actorID(r), &x.ID, spec.ActionSiteApply, "Create website "+x.Domain, "", siteSpec(x),
		map[string]any{"then": siteThen{Restore: &siteArchive{Name: name, File: file}}})
	if err != nil {
		_ = s.store.DeleteSite(context.WithoutCancel(ctx), x.ID)
		jobErr(w, r, err)
		return
	}
	s.audit(r, "backup.restore_requested", "new website "+x.Domain+" from "+file)
	writeJSON(w, 202, job)
}

// oldLogin is the login a deleted database had.
type oldLogin struct {
	Source   string // panel | website
	User     string
	Password string
	Site     *store.Site
}

// findLogin looks for the login of a deleted database: the panel keeps those of databases it
// deleted, and the website that uses the database has it in its configuration. nil when there is
// none, or when websites disagree.
func (s *Server) findLogin(ctx context.Context, engine, name string) *oldLogin {
	was := "" // its website, when known: another one's configuration is not believed
	if d, err := s.store.DroppedDatabaseLogin(ctx, engine, name); err == nil {
		was = d.Domain
		if pw, err := s.sealer.Open(d.PasswordSealed); err == nil && pw != "" {
			l := &oldLogin{Source: "panel", User: d.Username, Password: pw}
			if x, err := s.store.SiteByDomain(ctx, d.Domain); err == nil {
				l.Site = x
			}
			return l
		}
	}
	sites, err := s.store.ListSites(ctx, nil)
	if err != nil {
		return nil
	}
	type where struct {
		Domain  string `json:"domain"`
		DocRoot string `json:"doc_root"`
	}
	ask := []where{}
	for _, x := range sites {
		if x.Service == "" && (was == "" || x.Domain == was) {
			ask = append(ask, where{x.Domain, x.DocRoot})
		}
	}
	data, code, _ := s.agentFS(ctx, protocol.ReqDBLogins, map[string]any{"engine": engine, "name": name, "sites": ask})
	var found []protocol.DBLogin
	if code != 0 || json.Unmarshal(data, &found) != nil || len(found) == 0 {
		return nil
	}
	for _, f := range found[1:] {
		if f.User != found[0].User || f.Password != found[0].Password {
			return nil
		}
	}
	l := &oldLogin{Source: "website", User: found[0].User, Password: found[0].Password}
	for _, x := range sites {
		if x.Domain == found[0].Domain {
			l.Site = x
		}
	}
	return l
}

// usableLogin is findLogin for a database that can be created with that login.
func (s *Server) usableLogin(ctx context.Context, engine, name string, all []*store.Database) *oldLogin {
	if slices.ContainsFunc(all, func(d *store.Database) bool { return d.Engine == engine && d.Name == name }) {
		return nil
	}
	l := s.findLogin(ctx, engine, name)
	if l == nil || slices.ContainsFunc(all, func(d *store.Database) bool { return d.Engine == engine && d.Username == l.User }) {
		return nil
	}
	if d := (spec.Database{Engine: engine, Name: name, User: l.User, Password: l.Password}); d.Validate(true) != nil {
		return nil
	}
	return l
}

// backupLogin tells, before a deleted database is restored, which login it comes back with.
func (s *Server) backupLogin(w http.ResponseWriter, r *http.Request) {
	folder := r.URL.Query().Get("name")
	if !spec.ValidBackupFolder("database", folder) {
		writeErr(w, 422, "invalid backup")
		return
	}
	all, err := s.store.ListDatabases(r.Context(), nil)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	engine, name, _ := strings.Cut(folder, "-")
	out := map[string]string{"source": "", "username": "", "domain": ""}
	if l := s.usableLogin(r.Context(), engine, name, all); l != nil {
		out["source"], out["username"] = l.Source, l.User
		if l.Site != nil {
			out["domain"] = l.Site.Domain
		}
	}
	writeJSON(w, 200, out)
}

// restoreNewDatabase restores a database backup whose database is gone: it is created again with
// the login it had, or a new one when nothing here knows it.
func (s *Server) restoreNewDatabase(w http.ResponseWriter, r *http.Request, folder, file string) {
	ctx := r.Context()
	engine, name, _ := strings.Cut(folder, "-")
	if !spec.ValidBackupFolder("database", folder) {
		writeErr(w, 422, "invalid backup")
		return
	}
	sv, err := s.onlineHost(ctx)
	if err != nil {
		jobErr(w, r, err)
		return
	}
	if !slices.ContainsFunc(sv.Apps, func(a store.InstalledApp) bool { return dbAppEngine[a.ID] == engine }) {
		writeErr(w, 409, "install the database server from the App Store first")
		return
	}
	open, err := s.store.ListJobs(ctx, nil, "", spec.ActionRestore, true, 100)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	for _, j := range open { // a second click must not create a second database
		var p struct {
			File string `json:"file"`
		}
		if json.Unmarshal([]byte(j.Params), &p) == nil && p.File == file {
			jobErr(w, r, errJobRunning)
			return
		}
	}
	all, err := s.store.ListDatabases(ctx, nil)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	var siteID *string
	login := s.usableLogin(ctx, engine, name, all)
	if login == nil {
		name = uniqueIdent(name, takenDBNames(all))
		login = &oldLogin{User: name, Password: randomPassword()}
	} else if login.Site != nil {
		siteID = &login.Site.ID
	}
	b := spec.BackupJob{Kind: "database", Engine: engine, DBName: name, DBUser: login.User, DBPassword: login.Password, DBPort: dbPort(sv, engine),
		File: file, Create: true}
	if folder != b.Name() {
		b.From = folder
	}
	if err := b.Validate(true); err != nil {
		writeErr(w, 422, err.Error())
		return
	}
	rec := &store.Database{Engine: engine, Name: name, Username: b.DBUser, SiteID: siteID}
	if err := s.store.CreateDatabase(ctx, rec); err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeErr(w, 409, "a database or user with this name already exists")
			return
		}
		internalErr(w, r, err)
		return
	}
	drop := func() { _ = s.store.DeleteDatabase(context.WithoutCancel(ctx), rec.ID) }
	// Pending first: the job may finish before this handler returns.
	if err := s.store.SetDatabasePasswordPending(ctx, rec.ID, s.sealer.Seal(b.DBPassword)); err != nil {
		drop()
		internalErr(w, r, err)
		return
	}
	job, err := s.queueJobMeta(ctx, actorID(r), siteID, spec.ActionRestore, "Restore database "+name+" from "+file, "", b,
		map[string]any{"kind": "database", "target": rec.ID, "file": file, "created": rec.ID})
	if err != nil {
		drop()
		jobErr(w, r, err)
		return
	}
	s.audit(r, "backup.restore_requested", "new database "+name+" from "+file)
	writeJSON(w, 202, job)
}
