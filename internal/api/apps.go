package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kitepanel/kitepanel/internal/catalog"
	"github.com/kitepanel/kitepanel/internal/hub"
	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
	"github.com/kitepanel/kitepanel/internal/store"
)

type versionInfo struct {
	Latest string `json:"latest"`
	EOL    bool   `json:"eol"`
}

func (s *Server) listApps(w http.ResponseWriter, r *http.Request) {
	vs, err := s.store.AppVersions(r.Context())
	if err != nil {
		internalErr(w, r, err)
		return
	}
	upstream := map[string]map[string]versionInfo{}
	var checked int64
	for _, v := range vs {
		if upstream[v.AppID] == nil {
			upstream[v.AppID] = map[string]versionInfo{}
		}
		upstream[v.AppID][v.Branch] = versionInfo{Latest: v.Latest, EOL: v.EOL}
		checked = max(checked, v.CheckedAt)
	}
	writeJSON(w, 200, map[string]any{"categories": catalog.Default.Categories, "apps": catalog.Default.Apps,
		"upstream": upstream, "checked_at": checked})
}

func (s *Server) refreshVersions(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	n, errs := s.checkUpstream(ctx)
	s.audit(r, "apps.versions_refreshed", strconv.Itoa(n)+" branches")
	writeJSON(w, 200, map[string]any{"updated": n, "errors": len(errs)})
}

func (s *Server) checkUpstream(ctx context.Context) (int, []error) {
	rels, errs := catalog.Default.CheckUpstream(ctx)
	vs := make([]store.AppVersion, 0, len(rels))
	for _, r := range rels {
		vs = append(vs, store.AppVersion{AppID: r.AppID, Branch: r.Branch, Latest: r.Latest, EOL: r.EOL})
	}
	if err := s.store.SaveAppVersions(ctx, vs); err != nil {
		errs = append(errs, err)
	}
	return len(vs), errs
}

type appActionInput struct {
	Action  string   `json:"action"` // install | update | remove
	App     string   `json:"app"`
	Version string   `json:"version"`
	Options []string `json:"options"`
	Purge   bool     `json:"purge,omitempty"` // remove only: delete settings and data too
}

func (s *Server) runAppAction(w http.ResponseWriter, r *http.Request) {
	var in appActionInput
	if !readJSON(w, r, &in) {
		return
	}
	sv, err := s.onlineHost(r.Context())
	if err != nil {
		jobErr(w, r, err)
		return
	}
	job, code, err := s.queueAppJob(r.Context(), sv, actorID(r), in)
	if err != nil {
		writeErr(w, code, err.Error())
		return
	}
	detail := in.Version
	if in.Action == "remove" && in.Purge {
		detail += " (with settings and data)"
	}
	s.audit(r, in.Action+" "+in.App, detail)
	writeJSON(w, 202, job)
}

// appPurged forgets the records of what a removed app took with it.
func (s *Server) appPurged(ctx context.Context, j *store.Job, res protocol.JobResult) {
	var in appActionInput
	var out struct {
		Purged bool `json:"purged"`
	}
	if json.Unmarshal([]byte(j.Params), &in) != nil || json.Unmarshal(res.Data, &out) != nil || !out.Purged {
		return // removed only, or by an older agent that keeps the data
	}
	switch in.App {
	case "mariadb", "mysql":
		s.forgetDatabases(ctx, "mysql")
	case "postgresql":
		sv, ok := s.local(ctx)
		other := func(a store.InstalledApp) bool { return a.ID == in.App && a.Version != in.Version }
		if ok && !slices.ContainsFunc(sv.Apps, other) { // another version may hold them
			s.forgetDatabases(ctx, "postgresql")
		}
	case "pureftpd":
		if err := s.store.DropFTPLogins(ctx); err != nil {
			slog.Error("forget FTP accounts", "err", err)
		}
	case spec.MailApp:
		s.forgetMail(ctx)
		s.dbToolsPurged(ctx, "mailserver", "")
	case "nginx", "php", "phpmyadmin", "pgadmin", "roundcube":
		s.dbToolsPurged(ctx, in.App, in.Version)
	}
}

func (s *Server) forgetDatabases(ctx context.Context, engine string) {
	dbs, err := s.store.ListDatabases(ctx, nil)
	if err != nil {
		slog.Error("forget databases", "err", err)
		return
	}
	for _, d := range dbs {
		if d.Engine == engine {
			_ = s.store.DeleteBackupSchedulesFor(ctx, "database", d.ID)
			_ = s.store.DeleteDatabase(ctx, d.ID)
		}
	}
}

// queueAppJob validates an app action against the catalog and the server state, then dispatches it.
func (s *Server) queueAppJob(ctx context.Context, sv *store.Server, userID *string, in appActionInput) (*store.Job, int, error) {
	app := catalog.Default.App(in.App)
	if app == nil {
		return nil, 422, errors.New("unknown app")
	}
	action := "app." + in.Action
	if !slices.Contains([]string{catalog.ActionInstall, catalog.ActionUpdate, catalog.ActionRemove}, action) {
		return nil, 422, errors.New("invalid action")
	}
	if err := app.Validate(in.Version, in.Options); err != nil {
		return nil, 422, err
	}
	installed := func(id, version string) bool {
		return slices.ContainsFunc(sv.Apps, func(a store.InstalledApp) bool {
			return a.ID == id && (version == "" || a.Version == version)
		})
	}
	switch action {
	case catalog.ActionInstall:
		if installed(app.ID, in.Version) {
			return nil, 409, errors.New(app.Name + " " + in.Version + " is already installed")
		}
		if !app.Multi && installed(app.ID, "") {
			return nil, 409, errors.New("another version of " + app.Name + " is installed; remove it first")
		}
		for _, c := range app.Conflicts {
			if installed(c, "") {
				return nil, 409, errors.New(app.Name + " conflicts with installed " + catalog.Default.App(c).Name)
			}
		}
		for _, req := range app.Requires {
			if !installed(req, "") {
				return nil, 409, errors.New(app.Name + " requires " + catalog.Default.App(req).Name)
			}
		}
	default:
		if !installed(app.ID, in.Version) {
			return nil, 409, errors.New(app.Name + " " + in.Version + " is not installed")
		}
		if action == catalog.ActionRemove && app.PerSite {
			used, err := s.sitesUsingWeb(ctx, app.ID)
			if err != nil {
				return nil, 500, errors.New("internal error")
			}
			if len(used) > 0 {
				return nil, 409, errors.New("websites still use " + app.Name + ": " + strings.Join(used, ", ") + ". Choose another web server for them first")
			}
		}
	}
	if !s.hub.Online(sv.ID) {
		return nil, 409, hub.ErrOffline
	}
	if userID != nil {
		s.onceMu.Lock()
		defer s.onceMu.Unlock()
		if busy, err := s.appJobOpen(ctx, app, in.Version); err != nil {
			return nil, 500, errors.New("internal error")
		} else if busy {
			return nil, 409, errJobRunning
		}
	}
	in.Purge = in.Purge && action == catalog.ActionRemove
	params, _ := json.Marshal(in)
	job := &store.Job{ServerID: sv.ID, UserID: userID, Action: action, Params: string(params)}
	if err := s.store.CreateJob(ctx, job); err != nil {
		return nil, 500, errors.New("internal error")
	}
	if err := s.hub.Dispatch(sv.ID, job.ID, protocol.Job{Action: action, App: app.ID, Version: in.Version, Options: in.Options, Purge: in.Purge}); err != nil {
		_ = s.store.FinishJob(ctx, job.ID, false, err.Error())
		return nil, 409, err
	}
	s.hub.Broadcast(hub.JobEvent("job.created", job, job))
	return job, 0, nil
}

var jobActionRe = regexp.MustCompile(`^[a-z][a-z0-9_.]{0,39}$`)

// appJobOpen reports an unfinished install, update or removal of the app: of this version, or of
// any version when only one can be installed.
func (s *Server) appJobOpen(ctx context.Context, app *catalog.App, version string) (bool, error) {
	for _, action := range []string{catalog.ActionInstall, catalog.ActionUpdate, catalog.ActionRemove} {
		open, err := s.store.ListJobs(ctx, nil, "", action, true, 100)
		if err != nil {
			return false, err
		}
		for _, j := range open {
			var p appActionInput
			if json.Unmarshal([]byte(j.Params), &p) == nil && p.App == app.ID && (!app.Multi || p.Version == version) {
				return true, nil
			}
		}
	}
	return false, nil
}

func (s *Server) listJobs(w http.ResponseWriter, r *http.Request) {
	ids, err := s.allowedSites(r.Context(), userFrom(r.Context()))
	if err != nil {
		internalErr(w, r, err)
		return
	}
	siteID := r.URL.Query().Get("site_id")
	action := r.URL.Query().Get("action")
	if action != "" && !jobActionRe.MatchString(action) {
		writeErr(w, 422, "invalid action")
		return
	}
	jobs, err := s.store.ListJobs(r.Context(), ids, siteID, action, r.URL.Query().Get("open") == "1", 50)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	writeJSON(w, 200, jobs)
}

func (s *Server) getJob(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, 404, "job not found")
		return
	}
	j, err := s.store.JobByID(r.Context(), id)
	if err != nil || (!userCanCreateSites(r) && (j.SiteID == nil || !s.canAccessSite(r.Context(), userFrom(r.Context()), *j.SiteID))) {
		writeErr(w, 404, "job not found")
		return
	}
	writeJSON(w, 200, j)
}

// autoUpdateApps queues updates for every installed app.
func (s *Server) autoUpdateApps(ctx context.Context) {
	sv, err := s.onlineHost(ctx)
	if err != nil {
		return
	}
	for _, a := range sv.Apps {
		if _, _, err := s.queueAppJob(ctx, sv, nil, appActionInput{Action: "update", App: a.ID, Version: a.Version}); err == nil {
			s.store.Audit(ctx, nil, "system", "auto-update "+a.ID, a.Version, "")
		}
	}
}

// appAvailability asks the agent which versions of an app its OS cannot install.
func (s *Server) appAvailability(w http.ResponseWriter, r *http.Request) {
	app := catalog.Default.App(r.PathValue("app"))
	if app == nil {
		writeErr(w, 404, "app not found")
		return
	}
	if data, ok := s.fileCall(w, r, protocol.ReqAppAvailability, map[string]any{"app": app.ID}); ok {
		writeRaw(w, data)
	}
}

// App settings and service control

func (s *Server) installedApp(w http.ResponseWriter, r *http.Request, appID, version string) (*catalog.App, bool) {
	app := catalog.Default.App(appID)
	if app == nil || app.Validate(version, nil) != nil {
		writeErr(w, 404, "app not found")
		return nil, false
	}
	sv, err := s.onlineHost(r.Context())
	if err != nil {
		jobErr(w, r, err)
		return nil, false
	}
	if !hasApp(sv, app.ID, version) {
		writeErr(w, 409, app.Name+" "+version+" is not installed")
		return nil, false
	}
	return app, true
}

func (s *Server) getAppConfig(w http.ResponseWriter, r *http.Request) {
	app := catalog.Default.App(r.PathValue("app"))
	version := r.PathValue("version")
	if app == nil || app.Config == nil || app.Validate(version, nil) != nil {
		writeErr(w, 404, "this app has no settings")
		return
	}
	saved, err := s.store.AppConfig(r.Context(), app.ID, version)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	// The agent may have picked another port at install: show (and so keep) the real one.
	if _, ok := saved["port"]; !ok && app.Port > 0 {
		if sv, ok := s.local(r.Context()); ok {
			for _, a := range sv.Apps {
				if a.ID == app.ID && a.Version == version && a.Port > 0 {
					saved["port"] = strconv.Itoa(a.Port)
				}
			}
		}
	}
	values, err := app.Config.Normalize(saved)
	if err != nil { // stale values from an older catalog: fall back to defaults
		values, _ = app.Config.Normalize(map[string]string{})
	}
	writeJSON(w, 200, map[string]any{"fields": app.Config.Fields, "apply": app.Config.Apply, "values": values})
}

func (s *Server) putAppConfig(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Values map[string]string `json:"values"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	version := r.PathValue("version")
	app, ok := s.installedApp(w, r, r.PathValue("app"), version)
	if !ok {
		return
	}
	if app.Config == nil {
		writeErr(w, 404, "this app has no settings")
		return
	}
	values, err := app.Config.Normalize(in.Values)
	if err != nil {
		writeErr(w, 422, err.Error())
		return
	}
	job, err := s.queueJobMeta(r.Context(), actorID(r), nil, spec.ActionAppConfig, "Configure "+app.Name+" "+version, "",
		spec.AppConfig{App: app.ID, Version: version, Values: values}, map[string]any{"app": app.ID, "version": version})
	if err != nil {
		jobErr(w, r, err)
		return
	}
	if err := s.store.SetAppConfig(r.Context(), app.ID, version, values); err != nil {
		internalErr(w, r, err)
		return
	}
	s.audit(r, "app.configured", app.ID+" "+version)
	writeJSON(w, 202, job)
}

func (s *Server) appService(w http.ResponseWriter, r *http.Request) {
	var in spec.Service
	if !readJSON(w, r, &in) {
		return
	}
	if err := in.Validate(); err != nil {
		writeErr(w, 422, err.Error())
		return
	}
	app, ok := s.installedApp(w, r, in.App, in.Version)
	if !ok {
		return
	}
	if app.Service == "" {
		writeErr(w, 422, "this app has no service")
		return
	}
	if app.PerSite && in.Op == "start" {
		writeErr(w, 422, app.Name+" runs per website: choose it in a website's settings")
		return
	}
	job, err := s.queueJobOnce(r.Context(), actorID(r), nil, spec.ActionService, strings.ToUpper(in.Op[:1])+in.Op[1:]+" "+app.Name+" "+in.Version, "", in,
		map[string]any{"app": app.ID, "version": in.Version, "op": in.Op})
	if err != nil {
		jobErr(w, r, err)
		return
	}
	s.audit(r, "app.service_"+in.Op, app.ID+" "+in.Version)
	writeJSON(w, 202, job)
}

// appFiles lists the raw config files of an installed app version.
func (s *Server) appFiles(w http.ResponseWriter, r *http.Request) {
	app, ok := s.installedApp(w, r, r.PathValue("app"), r.PathValue("version"))
	if !ok {
		return
	}
	env := catalog.Env{Version: r.PathValue("version")}
	out := []map[string]any{}
	for _, f := range app.Files {
		out = append(out, map[string]any{"path": env.Expand(f.Path), "label": f.Label, "apply": f.Apply, "tested": len(f.Test) > 0})
	}
	writeJSON(w, 200, out)
}

func (s *Server) getAppFile(w http.ResponseWriter, r *http.Request) {
	app, ok := s.installedApp(w, r, r.PathValue("app"), r.PathValue("version"))
	if !ok {
		return
	}
	p := r.URL.Query().Get("path")
	if _, ok := app.FileFor(r.PathValue("version"), p); !ok {
		writeErr(w, 404, "this file cannot be edited")
		return
	}
	if data, ok := s.fileCall(w, r, protocol.ReqAppFile, map[string]any{"app": app.ID, "version": r.PathValue("version"), "path": p}); ok {
		writeRaw(w, data)
	}
}

func (s *Server) putAppFile(w http.ResponseWriter, r *http.Request) {
	var in spec.AppFile
	if !readJSONLimit(w, r, &in, spec.MaxAppFile+4096) {
		return
	}
	in.App, in.Version = r.PathValue("app"), r.PathValue("version")
	app, ok := s.installedApp(w, r, in.App, in.Version)
	if !ok {
		return
	}
	if _, ok := app.FileFor(in.Version, in.Path); !ok {
		writeErr(w, 404, "this file cannot be edited")
		return
	}
	if err := in.Validate(); err != nil {
		writeErr(w, 422, err.Error())
		return
	}
	job, err := s.queueJobMeta(r.Context(), actorID(r), nil, spec.ActionAppFile, "Edit "+in.Path, "", in, map[string]any{"app": app.ID, "version": in.Version})
	if err != nil {
		jobErr(w, r, err)
		return
	}
	s.audit(r, "app.file_edit", app.ID+" "+in.Version+" "+in.Path)
	writeJSON(w, 202, job)
}

// getAppOptions lists the optional packages (PHP extensions) of an installed version.
func (s *Server) getAppOptions(w http.ResponseWriter, r *http.Request) {
	app, ok := s.installedApp(w, r, r.PathValue("app"), r.PathValue("version"))
	if !ok {
		return
	}
	if data, ok := s.fileCall(w, r, protocol.ReqAppOptions, map[string]any{"app": app.ID, "version": r.PathValue("version")}); ok {
		writeRaw(w, data)
	}
}

func (s *Server) putAppOptions(w http.ResponseWriter, r *http.Request) {
	var in spec.AppOptions
	if !readJSON(w, r, &in) {
		return
	}
	in.App, in.Version = r.PathValue("app"), r.PathValue("version")
	if err := in.Validate(); err != nil {
		writeErr(w, 422, err.Error())
		return
	}
	app, ok := s.installedApp(w, r, in.App, in.Version)
	if !ok {
		return
	}
	if err := app.Validate(in.Version, append(slices.Clone(in.Install), in.Remove...)); err != nil {
		writeErr(w, 422, err.Error())
		return
	}
	job, err := s.queueJobMeta(r.Context(), actorID(r), nil, spec.ActionAppOptions, "Change "+app.Name+" "+in.Version+" extensions", "", in, map[string]any{"app": app.ID, "version": in.Version})
	if err != nil {
		jobErr(w, r, err)
		return
	}
	s.audit(r, "app.options", fmt.Sprintf("%s %s +%v -%v", app.ID, in.Version, in.Install, in.Remove))
	writeJSON(w, 202, job)
}
