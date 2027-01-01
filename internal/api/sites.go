package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/kitepanel/kitepanel/internal/auth"
	"github.com/kitepanel/kitepanel/internal/catalog"
	"github.com/kitepanel/kitepanel/internal/hub"
	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
	"github.com/kitepanel/kitepanel/internal/store"
)

// errConflict marks queueJob failures that are the user's to fix (HTTP 409).
type errConflict struct{ msg string }

func (e errConflict) Error() string { return e.msg }

func conflict(msg string) error { return errConflict{msg} }

// onlineHost returns the managed host when its agent is connected.
func (s *Server) onlineHost(ctx context.Context) (*store.Server, error) {
	sv, ok := s.local(ctx)
	if !ok {
		return nil, conflict("no server agent is enrolled: run the installer first")
	}
	if !sv.Online {
		return nil, conflict("the server agent is offline")
	}
	return sv, nil
}

func hasApp(sv *store.Server, id, version string) bool {
	return slices.ContainsFunc(sv.Apps, func(a store.InstalledApp) bool {
		return a.ID == id && (version == "" || a.Version == version)
	})
}

// queueJob records a job and sends it to the agent. title is what Activity shows;
// ref is the id of the record the job acts on (databases), 0 if none.
func (s *Server) queueJob(ctx context.Context, userID, siteID *string, action, title string, ref string, payload any) (*store.Job, error) {
	return s.queueJobMeta(ctx, userID, siteID, action, title, ref, payload, nil)
}

// queueJobMeta is queueJob with extra fields kept in the job's params for onJobDone.
func (s *Server) queueJobMeta(ctx context.Context, userID, siteID *string, action, title string, ref string, payload any, extra map[string]any) (*store.Job, error) {
	sv, err := s.onlineHost(ctx)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	meta := map[string]any{"title": title}
	for k, v := range extra {
		meta[k] = v
	}
	if ref != "" {
		meta["id"] = ref
	}
	params, _ := json.Marshal(meta)
	job := &store.Job{ServerID: sv.ID, SiteID: siteID, UserID: userID, Action: action, Params: string(params)}
	if err := s.store.CreateJob(ctx, job); err != nil {
		return nil, err
	}
	if err := s.hub.Dispatch(sv.ID, job.ID, protocol.Job{Action: action, Payload: raw}); err != nil {
		_ = s.store.FinishJob(ctx, job.ID, false, err.Error())
		return nil, conflict(err.Error())
	}
	s.hub.Broadcast(hub.JobEvent("job.created", job, job))
	return job, nil
}

var errJobRunning = conflict("this task is already running")

// queueJobOnce is queueJobMeta for a task a user starts by hand: it is refused while the same
// task (action, website, ref and extra) is unfinished. Automatic tasks (no user) always queue:
// a push during a deploy must still be deployed.
func (s *Server) queueJobOnce(ctx context.Context, userID, siteID *string, action, title string, ref string, payload any, extra map[string]any) (*store.Job, error) {
	if userID == nil {
		return s.queueJobMeta(ctx, nil, siteID, action, title, ref, payload, extra)
	}
	want := map[string]any{}
	for k, v := range extra {
		want[k] = v
	}
	if ref != "" {
		want["id"] = ref
	}
	raw, err := json.Marshal(want)
	if err != nil {
		return nil, err
	}
	s.onceMu.Lock() // two clicks at once: the second one must see the first one's job
	defer s.onceMu.Unlock()
	site := ""
	if siteID != nil {
		site = *siteID
	}
	open, err := s.store.ListJobs(ctx, nil, site, action, true, 100)
	if err != nil {
		return nil, err
	}
	for _, j := range open {
		if (j.SiteID == nil) == (siteID == nil) && jobTarget(j.Params) == string(raw) {
			return nil, errJobRunning
		}
	}
	return s.queueJobMeta(ctx, userID, siteID, action, title, ref, payload, extra)
}

// jobTarget is what a job works on: its params without the title.
func jobTarget(params string) string {
	m := map[string]any{}
	_ = json.Unmarshal([]byte(params), &m)
	delete(m, "title")
	b, _ := json.Marshal(m)
	return string(b)
}

// jobErr writes the right status for a queueJob error.
func jobErr(w http.ResponseWriter, r *http.Request, err error) {
	var c errConflict
	if errors.As(err, &c) {
		writeErr(w, 409, c.msg)
		return
	}
	internalErr(w, r, err)
}

func actorID(r *http.Request) *string { return &userFrom(r.Context()).ID }

// Websites

type siteInput struct {
	Domain     string   `json:"domain"`
	Aliases    []string `json:"aliases"`
	Type       string   `json:"type"`
	Preset     string   `json:"preset"`
	PHPVersion string   `json:"php_version"`
	ProxyURL   string   `json:"proxy_url"`
	// App websites
	RuntimeVersion string            `json:"runtime_version"`
	AppPort        int               `json:"app_port"`
	AppCommand     string            `json:"app_command"`
	AppBuild       string            `json:"app_build"`
	Env            map[string]string `json:"env"`
	SSL            bool              `json:"ssl"`
	ForceHTTPS     bool              `json:"force_https"`
	Enabled        bool              `json:"enabled"`
	UploadMB       int               `json:"upload_mb"`
	Note           string            `json:"note"`
	DocRoot        string            `json:"doc_root"`
	StarterPage    bool              `json:"starter_page"`
	DockerAccess   *bool             `json:"docker_access"`
	WebServer      string            `json:"web_server"` // "" keeps the current one
}

func siteSpec(x *store.Site) spec.Site {
	return spec.Site{ID: x.ID, Domain: x.Domain, Aliases: x.Aliases, Type: x.Type, Preset: x.Preset, PHPVersion: x.PHPVersion,
		ProxyURL: x.ProxyURL, SSL: x.SSL, ForceHTTPS: x.ForceHTTPS, Enabled: x.Enabled, UploadMB: x.UploadMB,
		RuntimeVersion: x.RuntimeVersion, AppPort: x.AppPort, AppCommand: x.AppCommand, AppBuild: x.AppBuild, Env: x.Env, Wildcard: x.Wildcard, User: x.SysUser,
		ErrorPages: x.ErrorPages, ErrorHTML: x.ErrorHTML, DocRoot: x.DocRoot, NginxConf: x.NginxConf, Flat: x.Flat, DockerAccess: x.DockerAccess, Extras: siteExtras(x),
		WebServer: x.WebServer, WebPort: x.WebPort, WebConf: x.WebConf, NginxSnippet: x.NginxSnippet}
}

// App environment variables may hold secrets, so they are encrypted at rest.
func (s *Server) sealEnv(x *store.Site) {
	x.AppEnvSealed = ""
	if len(x.Env) > 0 {
		b, _ := json.Marshal(x.Env)
		x.AppEnvSealed = s.sealer.Seal(string(b))
	}
}

func (s *Server) openEnv(x *store.Site) {
	x.Env = map[string]string{}
	if x.AppEnvSealed == "" {
		return
	}
	if plain, err := s.sealer.Open(x.AppEnvSealed); err == nil {
		_ = json.Unmarshal([]byte(plain), &x.Env)
	} else {
		slog.Error("cannot decrypt app environment", "site", x.ID)
	}
}

// checkSite validates input against the spec and the software installed on the host.
func (s *Server) checkSite(ctx context.Context, x *store.Site) (int, error) {
	sp := siteSpec(x)
	sp.Normalize()
	if sp.ID == "" {
		sp.ID, sp.User = store.NewID(), "kp0" // not assigned yet; only for validation
	}
	if sp.UsesWeb() && sp.WebPort == 0 {
		p, err := s.pickWebPort(ctx, x.ID)
		if err != nil {
			return 500, err
		}
		sp.WebPort = p
	}
	if err := sp.Validate(); err != nil {
		return 422, err
	}
	x.Domain, x.Aliases, x.Preset, x.PHPVersion, x.ProxyURL, x.ForceHTTPS = sp.Domain, sp.Aliases, sp.Preset, sp.PHPVersion, sp.ProxyURL, sp.ForceHTTPS
	x.RuntimeVersion, x.AppPort, x.AppCommand, x.AppBuild, x.Env = sp.RuntimeVersion, sp.AppPort, sp.AppCommand, sp.AppBuild, sp.Env
	x.DocRoot = sp.DocRoot
	x.WebServer, x.WebPort, x.WebConf = sp.WebServer, sp.WebPort, sp.WebConf
	if len(x.Note) > 500 {
		return 422, errors.New("note is too long")
	}
	sv, err := s.onlineHost(ctx)
	if err != nil {
		return 409, err
	}
	if !hasApp(sv, "nginx", "") {
		return 409, errors.New("websites need Nginx: install it from the App Store first")
	}
	if sp.UsesWeb() && !hasApp(sv, x.WebServer, "") {
		return 409, errors.New(spec.WebServers[x.WebServer] + " is not installed: install it from the App Store first")
	}
	if x.Type == "php" && !hasApp(sv, "php", x.PHPVersion) {
		return 409, errors.New("PHP " + x.PHPVersion + " is not installed: install it from the App Store first")
	}
	if sp.IsApp() || sp.IsCompose() {
		if app := spec.RuntimeApp[x.Type]; sp.IsApp() && !hasApp(sv, app, x.RuntimeVersion) {
			return 409, errors.New(runtimeName[x.Type] + " " + x.RuntimeVersion + " is not installed: install it from the App Store first")
		}
		if x.AppPort == s.panelPort() {
			return 422, errors.New("that port is used by KitePanel")
		}
		if d, err := s.store.PortTaken(ctx, x.AppPort, x.ID); err != nil {
			return 500, err
		} else if d != "" {
			return 409, errors.New("port " + strconv.Itoa(x.AppPort) + " is already used by " + d)
		}
	}
	if taken, err := s.store.DomainTaken(ctx, sp.Names(), x.ID); err != nil {
		return 500, err
	} else if taken != "" {
		return 409, errors.New(taken + " is already used by another website")
	}
	return 0, nil
}

// checkProxyTarget keeps a user of single websites from publishing what is not theirs: the panel
// (its IP allow-list would see this server) or another website's app, past its password and WAF.
func (s *Server) checkProxyTarget(ctx context.Context, x *store.Site) (int, error) {
	if x.Type != "proxy" {
		return 0, nil
	}
	u, err := url.Parse(x.ProxyURL)
	if err != nil {
		return 422, errors.New("invalid proxy target")
	}
	port, _ := strconv.Atoi(u.Port())
	taken, err := s.store.PortTaken(ctx, port, x.ID)
	if err != nil {
		return 500, err
	}
	sv, _ := s.local(ctx)
	if port == s.panelPort() || taken != "" || port < 1024 || sv != nil && slices.ContainsFunc(sv.Apps, func(a store.InstalledApp) bool { return a.Port == port }) {
		return 403, errors.New("port " + strconv.Itoa(port) + " belongs to another service of this server: ask an administrator to set this target")
	}
	return 0, nil
}

var runtimeName = map[string]string{"node": "Node.js", "python": "Python", "go": "Go"}

// panelPort is the TCP port KitePanel listens on.
func (s *Server) panelPort() int {
	n, _ := strconv.Atoi(s.cfg.Addr[strings.LastIndex(s.cfg.Addr, ":")+1:])
	return n
}

func (s *Server) listSites(w http.ResponseWriter, r *http.Request) {
	ids, err := s.allowedSites(r.Context(), userFrom(r.Context()))
	if err != nil {
		internalErr(w, r, err)
		return
	}
	list, err := s.userSites(r.Context(), ids)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	writeJSON(w, 200, list)
}

// userSites lists the websites people manage, without those the panel runs for its own features.
func (s *Server) userSites(ctx context.Context, allow []string) ([]*store.Site, error) {
	list, err := s.store.ListSites(ctx, allow)
	return slices.DeleteFunc(list, func(x *store.Site) bool { return x.Service != "" }), err
}

// loadSite fetches a website the current user may see (404 otherwise, to avoid leaking ids).
func (s *Server) loadSite(w http.ResponseWriter, r *http.Request) (*store.Site, bool) {
	id, ok := pathID(r)
	if !ok || !s.canAccessSite(r.Context(), userFrom(r.Context()), id) {
		writeErr(w, 404, "website not found")
		return nil, false
	}
	x, err := s.store.SiteByID(r.Context(), id)
	if err != nil {
		if isNotFound(err) {
			writeErr(w, 404, "website not found")
		} else {
			internalErr(w, r, err)
		}
		return nil, false
	}
	if x.Service != "" { // managed by the feature it belongs to
		writeErr(w, 404, "website not found")
		return nil, false
	}
	s.openEnv(x)
	return x, true
}

// errSiteDeleting: a change queued behind the delete job would put the website back on the
// server without a record in the panel.
const errSiteDeleting = "this website is being deleted"

// loadSiteForChange is loadSite for handlers that change the website.
func (s *Server) loadSiteForChange(w http.ResponseWriter, r *http.Request) (*store.Site, bool) {
	x, ok := s.loadSite(w, r)
	if ok && x.Status == "deleting" {
		writeErr(w, 409, errSiteDeleting)
		return nil, false
	}
	return x, ok
}

func (s *Server) getSite(w http.ResponseWriter, r *http.Request) {
	if x, ok := s.loadSite(w, r); ok {
		if !auth.Can(userFrom(r.Context()).Role, auth.PermSitesManage) { // values are often passwords and API keys
			for k := range x.Env {
				x.Env[k] = ""
			}
		}
		writeJSON(w, 200, x)
	}
}

func (s *Server) createSite(w http.ResponseWriter, r *http.Request) {
	var in struct {
		siteInput
		Install *installInput `json:"install"` // also install WordPress or Laravel
	}
	if !readJSON(w, r, &in) {
		return
	}
	x := &store.Site{Domain: in.Domain, Aliases: in.Aliases, Type: in.Type, Preset: in.Preset, PHPVersion: in.PHPVersion, ProxyURL: in.ProxyURL,
		RuntimeVersion: in.RuntimeVersion, AppPort: in.AppPort, AppCommand: in.AppCommand, AppBuild: in.AppBuild, Env: in.Env,
		Enabled: true, UploadMB: in.UploadMB, Note: strings.TrimSpace(in.Note), DocRoot: in.DocRoot, Flat: true,
		WebServer: in.WebServer}
	if x.Type == "compose" {
		writeErr(w, 422, errComposeGone)
		return
	}
	// New websites serve their own folder unless another one is chosen.
	if strings.Trim(strings.TrimSpace(x.DocRoot), "/") == "" {
		x.DocRoot = "."
	}
	if x.UploadMB == 0 {
		x.UploadMB = 64
	}
	var inst *spec.SiteInstall
	if in.Install != nil {
		if !canInstall(r) {
			writeErr(w, 403, "you may not create databases")
			return
		}
		inst = newInstall(in.Install)
		x.Type, x.Preset, x.DocRoot = "php", inst.App, spec.InstallDocRoot(inst.App)
	}
	code, err := s.checkSite(r.Context(), x)
	if err == nil && inst != nil {
		code, err = s.checkInstall(r.Context(), inst, x)
	}
	if err != nil {
		if code == 500 {
			internalErr(w, r, err)
		} else {
			writeErr(w, code, err.Error())
		}
		return
	}
	s.sealEnv(x)
	if err := s.store.CreateSite(r.Context(), x); err != nil {
		switch {
		case errors.Is(err, store.ErrConflict):
			writeErr(w, 409, "a website with this domain already exists")
		default:
			internalErr(w, r, err)
		}
		return
	}
	if inst != nil {
		out, err := s.queueInstall(r, x, inst)
		if err != nil {
			_ = s.store.DeleteSite(context.WithoutCancel(r.Context()), x.ID)
			jobErr(w, r, err)
			return
		}
		s.audit(r, "site.created", x.Domain+" ("+spec.InstallApps[inst.App]+")")
		out["site"] = x
		writeJSON(w, 201, out)
		return
	}
	sp := siteSpec(x)
	// The sample Compose project is started right away, and Docker runs as root.
	sp.StarterPage = in.StarterPage && (!sp.IsCompose() || auth.Can(userFrom(r.Context()).Role, auth.PermDocker))
	job, err := s.queueJob(r.Context(), actorID(r), &x.ID, spec.ActionSiteApply, "Create website "+x.Domain, "", sp)
	if err != nil {
		_ = s.store.DeleteSite(r.Context(), x.ID)
		jobErr(w, r, err)
		return
	}
	s.audit(r, "site.created", x.Domain)
	writeJSON(w, 201, map[string]any{"site": x, "job": job})
}

func (s *Server) updateSite(w http.ResponseWriter, r *http.Request) {
	var in siteInput
	if !readJSON(w, r, &in) {
		return
	}
	x, ok := s.loadSiteForChange(w, r)
	if !ok {
		return
	}
	if in.Domain != "" && spec.NormalizeDomain(in.Domain) != x.Domain {
		writeErr(w, 422, "the primary domain cannot be changed; add an alias or create a new website")
		return
	}
	if in.SSL && !x.SSL && x.SSLExpiresAt == nil {
		writeErr(w, 422, "issue a certificate first (SSL tab)")
		return
	}
	if in.Type == "compose" && x.Type != "compose" {
		writeErr(w, 422, errComposeGone)
		return
	}
	runtimeBefore, proxyBefore := s.runtimesFor(x), x.ProxyURL
	x.Aliases, x.Type, x.Preset, x.PHPVersion, x.ProxyURL = in.Aliases, in.Type, in.Preset, in.PHPVersion, in.ProxyURL
	x.SSL, x.ForceHTTPS, x.Enabled, x.UploadMB, x.Note = in.SSL, in.ForceHTTPS, in.Enabled, in.UploadMB, strings.TrimSpace(in.Note)
	x.RuntimeVersion, x.AppPort, x.AppCommand, x.AppBuild, x.Env = in.RuntimeVersion, in.AppPort, in.AppCommand, in.AppBuild, in.Env
	if in.DocRoot != "" {
		x.DocRoot = in.DocRoot
	}
	if !spec.CanChooseWeb(in.Type) {
		in.WebServer = spec.WebNginx
	}
	if err := setWebServer(x, in.WebServer); err != nil {
		jobErr(w, r, err)
		return
	}
	// Docker access is root access: only those trusted with Docker change it.
	dockerChanged := false
	if in.DockerAccess != nil && *in.DockerAccess != x.DockerAccess {
		if !auth.Can(userFrom(r.Context()).Role, auth.PermDocker) {
			writeErr(w, 403, "you may not change Docker access")
			return
		}
		x.DockerAccess = *in.DockerAccess
		dockerChanged = true
	}
	code, err := s.checkSite(r.Context(), x)
	if err == nil && x.ProxyURL != proxyBefore && !userCanCreateSites(r) {
		code, err = s.checkProxyTarget(r.Context(), x)
	}
	if err != nil {
		if code == 500 {
			internalErr(w, r, err)
		} else {
			writeErr(w, code, err.Error())
		}
		return
	}
	s.sealEnv(x)
	if err := s.store.UpdateSite(r.Context(), x); err != nil {
		internalErr(w, r, err)
		return
	}
	job, err := s.queueJob(r.Context(), actorID(r), &x.ID, spec.ActionSiteApply, "Update website "+x.Domain, "", siteSpec(x))
	if err != nil {
		_ = s.store.SetSiteStatus(r.Context(), x.ID, "error")
		jobErr(w, r, err)
		return
	}
	s.audit(r, "site.updated", x.Domain)
	if !maps.Equal(runtimeBefore, s.runtimesFor(x)) { // its cron jobs follow the new version
		if crons, err := s.store.ListCrons(r.Context(), []string{x.ID}); err == nil && len(crons) > 0 {
			s.syncCron(r.Context(), actorID(r))
		}
	}
	if dockerChanged {
		s.audit(r, map[bool]string{true: "site.docker_access_on", false: "site.docker_access_off"}[x.DockerAccess], x.Domain)
	}
	x.Status = "pending"
	writeJSON(w, 200, map[string]any{"site": x, "job": job})
}

func userCanCreateSites(r *http.Request) bool {
	return auth.Can(userFrom(r.Context()).Role, auth.PermSitesCreate)
}

func (s *Server) issueSSL(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Email    string `json:"email"`
		Method   string `json:"method"` // http | dns
		DNS      string `json:"dns_account"`
		Wildcard bool   `json:"wildcard"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	x, ok := s.loadSiteForChange(w, r)
	if !ok {
		return
	}
	sv, err := s.onlineHost(r.Context())
	if err != nil {
		jobErr(w, r, err)
		return
	}
	if !hasApp(sv, "certbot", "") {
		writeErr(w, 409, "SSL needs Certbot: install it from the App Store (Security) first")
		return
	}
	sp := siteSpec(x)
	// The site is marked SSL once the job succeeds, so the agent must write the HTTPS
	// server block right after obtaining the certificate (it serves HTTP for the challenge first).
	sp.SSL = true
	sp.Email = strings.TrimSpace(in.Email)
	mode := certMode{}
	if in.Method == "dns" {
		auth, err := s.dnsAuth(r.Context(), in.DNS)
		if err != nil || auth == nil {
			writeErr(w, 422, "choose a DNS account")
			return
		}
		sp.DNS, sp.Wildcard = auth, in.Wildcard
		mode = certMode{Wildcard: in.Wildcard, DNS: in.DNS}
	} else {
		sp.Wildcard = false
	}
	sp.Normalize()
	if err := sp.Validate(); err != nil {
		writeErr(w, 422, err.Error())
		return
	}
	title := "Issue SSL for " + x.Domain
	if sp.Wildcard {
		title = "Issue wildcard SSL for " + x.Domain
	}
	job, err := s.queueJobOnce(r.Context(), actorID(r), &x.ID, spec.ActionSiteSSL, title, "", sp, nil)
	if err != nil {
		jobErr(w, r, err)
		return
	}
	pendingCerts.Store(job.ID, mode)
	s.audit(r, "site.ssl_requested", x.Domain)
	writeJSON(w, 202, job)
}

func (s *Server) deleteSite(w http.ResponseWriter, r *http.Request) {
	x, ok := s.loadSite(w, r)
	if !ok {
		return
	}
	if acc, err := s.store.ListFTP(r.Context(), []string{x.ID}); err == nil && len(acc) > 0 {
		writeErr(w, 409, "delete the website's FTP/SFTP accounts first")
		return
	}
	files := r.URL.Query().Get("delete_files") == "1"
	dbs := r.URL.Query().Get("delete_databases") == "1"
	dbIDs, code, msg := s.siteDeleteDBs(r, x.ID)
	if code != 0 {
		writeErr(w, code, msg)
		return
	}
	if (dbs || len(dbIDs) > 0) && !auth.Can(userFrom(r.Context()).Role, auth.PermSitesManage) {
		writeErr(w, 403, "you may not delete databases")
		return
	}
	// Marked first: the job may finish before this request does. Deleting again stays possible.
	if err := s.store.SetSiteStatus(r.Context(), x.ID, "deleting"); err != nil {
		internalErr(w, r, err)
		return
	}
	// Databases are deleted only after the website is gone (see onJobDone).
	job, err := s.queueJobMeta(r.Context(), actorID(r), &x.ID, spec.ActionSiteDelete, "Delete website "+x.Domain, "",
		spec.SiteDelete{Site: siteSpec(x), DeleteFiles: files}, map[string]any{"delete_databases": dbs, "delete_db_ids": dbIDs})
	if err != nil {
		_ = s.store.SetSiteStatus(context.WithoutCancel(r.Context()), x.ID, x.Status)
		jobErr(w, r, err)
		return
	}
	note := ""
	if files {
		note += " (with files)"
	}
	if dbs || len(dbIDs) > 0 {
		note += " (with databases)"
	}
	s.audit(r, "site.delete_requested", x.Domain+note)
	writeJSON(w, 202, job)
}

// siteDeleteDBs reads ?delete_db_ids=a,b: databases of this website, or unassigned ones for
// users who see every website, to delete together with it.
func (s *Server) siteDeleteDBs(r *http.Request, siteID string) ([]string, int, string) {
	raw := strings.TrimSpace(r.URL.Query().Get("delete_db_ids"))
	if raw == "" {
		return nil, 0, ""
	}
	parts := strings.Split(raw, ",")
	if len(parts) > 50 {
		return nil, 422, "too many databases"
	}
	all := auth.AllSites(userFrom(r.Context()).Role)
	var ids []string
	for _, id := range parts {
		id = strings.TrimSpace(id)
		if id == "" || slices.Contains(ids, id) {
			continue
		}
		d, err := s.store.DatabaseByID(r.Context(), id)
		if err != nil {
			return nil, 404, "database not found"
		}
		if !(d.SiteID != nil && *d.SiteID == siteID) && !(d.SiteID == nil && all) {
			return nil, 404, "database not found"
		}
		if d.Status != "deleting" {
			ids = append(ids, id)
		}
	}
	return ids, 0, ""
}

func (s *Server) siteLog(w http.ResponseWriter, r *http.Request) {
	x, ok := s.loadSite(w, r)
	if !ok {
		return
	}
	kind := r.URL.Query().Get("log")
	if kind != "error" && kind != "app" {
		kind = "access"
	}
	sv, err := s.onlineHost(r.Context())
	if err != nil {
		jobErr(w, r, err)
		return
	}
	res, err := s.hub.Request(r.Context(), sv.ID, protocol.Request{Kind: protocol.ReqSiteLog, Domain: x.Domain, Log: kind, Lines: 300})
	if err != nil || res.Error != "" {
		writeErr(w, 502, "could not read the log from the server agent")
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Write(res.Data)
}

// appStatus reports whether an app website's process is running.
func (s *Server) appStatus(w http.ResponseWriter, r *http.Request) {
	x, ok := s.loadSite(w, r)
	if !ok {
		return
	}
	if !siteSpecIsApp(x) && spec.WebServers[x.WebServer] == "" {
		writeErr(w, 404, "this website does not run an app")
		return
	}
	sv, err := s.onlineHost(r.Context())
	if err != nil {
		jobErr(w, r, err)
		return
	}
	res, err := s.hub.Request(r.Context(), sv.ID, protocol.Request{Kind: protocol.ReqSiteAppStatus, Domain: x.Domain})
	if err != nil || res.Error != "" {
		writeErr(w, 502, "could not read the app status from the server agent")
		return
	}
	writeRaw(w, res.Data)
}

// errComposeGone: Docker Compose websites are no longer offered; existing ones keep working.
const errComposeGone = "Docker Compose websites are no longer offered: run the project with docker compose and use a Reverse proxy website"

func siteSpecIsApp(x *store.Site) bool { return spec.RuntimeApp[x.Type] != "" || x.Type == "compose" }

// appControl starts, stops or restarts an app website.
func (s *Server) appControl(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Op string `json:"op"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	x, ok := s.loadSiteForChange(w, r)
	if !ok {
		return
	}
	a := spec.AppAction{Site: siteSpec(x), Op: in.Op}
	if err := a.Validate(); err != nil {
		writeErr(w, 422, err.Error())
		return
	}
	// Docker runs as root: only those trusted with Docker may start a website's project.
	if a.Site.IsCompose() && !auth.Can(userFrom(r.Context()).Role, auth.PermDocker) {
		writeErr(w, 403, "you may not run Docker projects")
		return
	}
	title := map[string]string{"start": "Start", "stop": "Stop", "restart": "Restart"}[in.Op] + " app " + x.Domain
	if a.Site.IsCompose() {
		title = map[string]string{"start": "Build & start", "stop": "Stop", "restart": "Restart"}[in.Op] + " containers of " + x.Domain
	} else if a.Site.UsesWeb() {
		title = map[string]string{"start": "Start", "stop": "Stop", "restart": "Restart"}[in.Op] + " " + spec.WebServers[x.WebServer] + " of " + x.Domain
	}
	job, err := s.queueJobOnce(r.Context(), actorID(r), &x.ID, spec.ActionSiteApp, title, "", a, map[string]any{"op": in.Op})
	if err != nil {
		jobErr(w, r, err)
		return
	}
	s.audit(r, "site.app_"+in.Op, x.Domain)
	writeJSON(w, 202, job)
}

// buildApp runs the website's build command (npm ci, go build, pip install …) as the site user.
func (s *Server) buildApp(w http.ResponseWriter, r *http.Request) {
	x, ok := s.loadSiteForChange(w, r)
	if !ok {
		return
	}
	if !siteSpecIsApp(x) || x.Type == "compose" || x.AppBuild == "" {
		writeErr(w, 422, "set a build command first")
		return
	}
	job, err := s.queueJobOnce(r.Context(), actorID(r), &x.ID, spec.ActionSiteBuild, "Build app "+x.Domain, "", siteSpec(x), nil)
	if err != nil {
		jobErr(w, r, err)
		return
	}
	s.audit(r, "site.app_build", x.Domain)
	writeJSON(w, 202, job)
}

func writeRaw(w http.ResponseWriter, data []byte) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Write(data)
}

// certMode is applied to the site once its certificate job succeeds.
type certMode struct {
	Wildcard bool
	DNS      string
}

var pendingCerts sync.Map // job id -> certMode

// onJobDone updates records once the agent has finished a job.
// siteDataMovedKey marks that websites made by 0.11.0-0.11.1 were re-applied, which moves
// their .kp folder out of the website folder (to /www/sitedata).
const siteDataMovedKey = "sites.data_moved"

// moveSiteData re-applies those websites once.
func (s *Server) moveSiteData(ctx context.Context) {
	kv, err := s.store.Settings(ctx)
	if err != nil || kv[siteDataMovedKey] != "" {
		return
	}
	sites, err := s.store.ListSites(ctx, nil)
	if err != nil {
		return
	}
	for _, x := range sites {
		if !x.Flat || x.Status != "active" && x.Status != "error" {
			continue
		}
		s.openEnv(x)
		if _, err := s.queueJob(ctx, nil, &x.ID, spec.ActionSiteApply, "Update website "+x.Domain, "", siteSpec(x)); err != nil {
			slog.Error("move website data", "site", x.Domain, "err", err)
			return
		}
	}
	_ = s.store.SetSettings(ctx, map[string]string{siteDataMovedKey: "1"})
}

func (s *Server) onJobDone(ctx context.Context, j *store.Job, res protocol.JobResult) {
	var siteID string
	if j.SiteID != nil {
		siteID = *j.SiteID
	}
	if strings.HasPrefix(j.Action, "app.") && res.OK {
		// Cron lines carry the runtimes' PATH: a runtime installed or removed changes it.
		if crons, err := s.store.ListCrons(ctx, nil); err == nil && len(crons) > 0 {
			s.syncCron(ctx, nil)
		}
	}
	if j.Action == spec.ActionSecurity || strings.HasPrefix(j.Action, "app.") {
		s.sec.forget() // the risks are read again
	}
	if j.Action == catalog.ActionInstall && res.OK {
		s.resyncMail(ctx) // a mail server installed again gets the domains the panel still has
	}
	if !res.OK && !res.Stopped && (j.Action == spec.ActionBackup || j.Action == spec.ActionFullBackup || j.Action == spec.ActionSiteBackup) {
		s.noteBackupFailed(ctx, backupLabel(j), res.Error)
	}
	if res.OK && res.Error != "" && (j.Action == spec.ActionFullBackup || j.Action == spec.ActionSiteBackup) {
		s.noteBackupIncomplete(ctx, backupLabel(j), res.Error)
	}
	switch j.Action {
	case spec.ActionSiteInstall, spec.ActionSiteClone, spec.ActionPleskImport, spec.ActionCpanelImport, spec.ActionRestore, spec.ActionSiteRestore:
		if siteID != "" {
			_ = s.store.ForgetWPSite(ctx, siteID) // its WordPress may be another one now
		}
	}
	switch j.Action {
	case spec.ActionWPChange, spec.ActionWPCopy:
		s.wpDone(ctx, siteID, res)
	case catalog.ActionRemove:
		if res.OK {
			s.appPurged(ctx, j, res)
		}
	case spec.ActionSiteApply:
		_ = s.store.SettleSite(ctx, siteID, map[bool]string{true: "active", false: "error"}[res.OK])
		if res.OK {
			s.siteApplied(ctx, j, siteID)
		}
	case spec.ActionSiteInstall:
		s.installDone(ctx, j, siteID, res)
	case spec.ActionSiteClone, spec.ActionPleskImport, spec.ActionCpanelImport:
		s.cloneDone(ctx, j, siteID, res)
	case spec.ActionSiteSSL:
		if m, ok := pendingCerts.LoadAndDelete(j.ID); ok && res.OK {
			mode := m.(certMode)
			_ = s.store.SetSiteCertMode(ctx, siteID, mode.Wildcard, mode.DNS)
		}
		if res.OK {
			var out struct {
				Expires int64 `json:"ssl_expires_at"`
			}
			_ = json.Unmarshal(res.Data, &out)
			var exp *int64
			if out.Expires > 0 {
				exp = &out.Expires
			}
			_ = s.store.SetSiteSSL(ctx, siteID, true, exp)
			_ = s.store.SettleSite(ctx, siteID, "active")
		} else {
			_ = s.store.FailPendingSite(ctx, siteID)
		}
	case spec.ActionSiteDelete:
		if !res.OK {
			_ = s.store.SetSiteStatus(ctx, siteID, "error")
			return
		}
		hadCron := false
		if crons, err := s.store.ListCrons(ctx, []string{siteID}); err == nil {
			hadCron = len(crons) > 0
		}
		var meta struct {
			DeleteDatabases bool     `json:"delete_databases"`
			DeleteDBIDs     []string `json:"delete_db_ids"`
		}
		_ = json.Unmarshal([]byte(j.Params), &meta)
		var dbs []*store.Database
		if meta.DeleteDatabases {
			dbs, _ = s.store.ListDatabases(ctx, []string{siteID})
		}
		for _, id := range meta.DeleteDBIDs {
			// Checked when the delete was requested; still only this website's or unassigned.
			if d, err := s.store.DatabaseByID(ctx, id); err == nil && (d.SiteID == nil || *d.SiteID == siteID) {
				dbs = append(dbs, d)
			}
		}
		queued := map[string]bool{}
		for _, d := range dbs {
			if d.Status == "deleting" || queued[d.ID] {
				continue
			}
			queued[d.ID] = true
			if _, err := s.queueDBDelete(ctx, j.UserID, d); err != nil {
				slog.Error("delete site database", "db", d.Name, "err", err)
			}
		}
		_ = s.store.DeleteBackupSchedulesFor(ctx, "site", siteID)
		if err := s.store.DeleteSite(ctx, siteID); err != nil {
			slog.Error("delete site", "id", siteID, "err", err)
		}
		s.forgetWAFSite(ctx, siteID)
		if hadCron {
			s.syncCron(ctx, nil)
		}
	case spec.ActionDBTools:
		s.dbToolsDone(ctx, j, res)
	case spec.ActionWAF:
		s.syncDone(ctx, wafSyncedKey, j, res)
	case spec.ActionDBGrants:
		if res.OK {
			_ = s.store.SetSettings(ctx, map[string]string{dbGrantsFixedKey: "1"})
		}
	case spec.ActionLogRetention:
		if res.OK {
			s.logRetentionDone(ctx, j)
		}
	case spec.ActionFTP:
		var p struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal([]byte(j.Params), &p)
		s.ftpDone(ctx, p.ID, res)
	case spec.ActionMailSync:
		s.mailDone(ctx, res)
	case spec.ActionRepair:
		s.repairDone(ctx, j, res)
	case spec.ActionClean:
		s.cleanDone(ctx, j, res)
	case spec.ActionBackup, spec.ActionRestore, spec.ActionFullBackup, spec.ActionFullRestore, spec.ActionSiteBackup, spec.ActionSiteRestore:
		s.backupDone(ctx, j, res)
	case spec.ActionDBCreate, spec.ActionDBDelete, spec.ActionDBPassword:
		var p struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal([]byte(j.Params), &p)
		if p.ID == "" {
			return
		}
		switch {
		case j.Action == spec.ActionDBPassword:
			s.dbPasswordDone(ctx, j, p.ID, res)
		case j.Action == spec.ActionDBCreate:
			s.dbCreated(ctx, p.ID, res.OK, res.Lost)
		case res.OK:
			_ = s.store.DeleteBackupSchedulesFor(ctx, "database", p.ID)
			_ = s.store.DeleteDatabase(ctx, p.ID)
		default:
			_ = s.store.SetDatabaseStatus(ctx, p.ID, "error")
		}
	}
}

// siteStats returns request statistics from the website's access log.
func (s *Server) siteStats(w http.ResponseWriter, r *http.Request) {
	x, ok := s.loadSite(w, r)
	if !ok {
		return
	}
	hours, _ := strconv.Atoi(r.URL.Query().Get("hours"))
	if data, ok := s.fileCall(w, r, protocol.ReqSiteStats, map[string]any{"domain": x.Domain, "hours": hours}); ok {
		writeRaw(w, data)
	}
}

// sitesTraffic returns the last 24 hours of requests for every website the user can see,
// keyed by website id, in one agent call.
func (s *Server) sitesTraffic(w http.ResponseWriter, r *http.Request) {
	ids, err := s.allowedSites(r.Context(), userFrom(r.Context()))
	if err != nil {
		internalErr(w, r, err)
		return
	}
	sites, err := s.userSites(r.Context(), ids)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	out := map[string]json.RawMessage{}
	if len(sites) == 0 {
		writeJSON(w, 200, out)
		return
	}
	domains := make([]string, len(sites))
	for i, x := range sites {
		domains[i] = x.Domain
	}
	data, ok := s.fileCall(w, r, protocol.ReqSiteTraffic, map[string]any{"domains": domains})
	if !ok {
		return
	}
	var byDomain map[string]json.RawMessage
	if err := json.Unmarshal(data, &byDomain); err != nil {
		internalErr(w, r, err)
		return
	}
	for _, x := range sites {
		if t, ok := byDomain[x.Domain]; ok {
			out[x.ID] = t
		}
	}
	writeJSON(w, 200, out)
}
