package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/kitepanel/kitepanel/internal/auth"
	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
	"github.com/kitepanel/kitepanel/internal/store"
)

// installInput asks for an application together with a new website.
type installInput struct {
	App        string `json:"app"` // wordpress | laravel
	Engine     string `json:"engine"`
	DBName     string `json:"db_name"` // also the database user's name
	SSL        bool   `json:"ssl"`
	Title      string `json:"title"`
	AdminUser  string `json:"admin_user"`
	AdminEmail string `json:"admin_email"`
}

// newInstall builds the job's payload; the passwords are made here.
func newInstall(in *installInput) *spec.SiteInstall {
	i := &spec.SiteInstall{App: in.App, SSL: in.SSL, Title: in.Title, AdminUser: in.AdminUser, AdminEmail: in.AdminEmail,
		AdminPassword: randomPassword(),
		Database:      spec.Database{Engine: in.Engine, Name: in.DBName, User: in.DBName, Password: randomPassword()}}
	i.Prepare()
	return i
}

// checkInstall validates the request against the software on the server. i.Site is complete
// except for its id and user, which the store assigns.
func (s *Server) checkInstall(ctx context.Context, i *spec.SiteInstall, x *store.Site) (int, error) {
	i.Site = siteSpec(x)
	i.Site.ID, i.Site.User = store.NewID(), "kp0" // only for validation
	sv, err := s.onlineHost(ctx)
	if err != nil {
		return 409, err
	}
	i.DBPort = map[string]int{"mysql": 3306, "postgresql": 5432}[i.Database.Engine]
	found := false
	for _, a := range sv.Apps {
		if dbAppEngine[a.ID] == i.Database.Engine {
			found = true
			if a.Port > 0 {
				i.DBPort = a.Port
			}
		}
	}
	if err := i.Validate(); err != nil {
		return 422, err
	}
	if !found {
		return 409, errors.New("install the database server from the App Store first")
	}
	if i.App == "laravel" && !hasApp(sv, "composer", "") {
		return 409, errors.New("Laravel needs Composer: install it from the App Store first")
	}
	if i.SSL && !hasApp(sv, "certbot", "") {
		return 409, errors.New("SSL needs Certbot: install it from the App Store (Security) first")
	}
	return 0, nil
}

// queueInstall records the website's database and starts the job. On an error the database
// record is gone again; the caller removes the website's.
func (s *Server) queueInstall(r *http.Request, x *store.Site, i *spec.SiteInstall) (map[string]any, error) {
	ctx := r.Context()
	i.Site = siteSpec(x)
	rec := &store.Database{Engine: i.Database.Engine, Name: i.Database.Name, Username: i.Database.User, SiteID: &x.ID}
	if err := s.store.CreateDatabase(ctx, rec); err != nil {
		if errors.Is(err, store.ErrConflict) {
			return nil, conflict("a database or user with this name already exists")
		}
		return nil, err
	}
	// Pending first: the job may finish before this returns.
	err := s.store.SetDatabasePasswordPending(ctx, rec.ID, s.sealer.Seal(i.Database.Password))
	var job *store.Job
	if err == nil {
		job, err = s.queueJob(ctx, actorID(r), &x.ID, spec.ActionSiteInstall, "Install "+spec.InstallApps[i.App]+" on "+x.Domain, rec.ID, i)
	}
	if err != nil {
		_ = s.store.DeleteDatabase(context.WithoutCancel(ctx), rec.ID)
		return nil, err
	}
	s.audit(r, "database.created", rec.Engine+" "+rec.Name)
	out := map[string]any{"job": job}
	if i.App == "wordpress" { // shown once; the panel does not keep it
		out["admin"] = map[string]string{"username": i.AdminUser, "password": i.AdminPassword}
	}
	return out, nil
}

func canInstall(r *http.Request) bool {
	return auth.Can(userFrom(r.Context()).Role, auth.PermSitesManage)
}

// installDone settles the website, its certificate and its database, each as far as the job got.
func (s *Server) installDone(ctx context.Context, j *store.Job, siteID string, res protocol.JobResult) {
	var out spec.SiteInstallResult
	_ = json.Unmarshal(res.Data, &out)
	untouched := !res.OK && !res.Lost && out.Untouched
	if out.Expires > 0 {
		_ = s.store.SetSiteSSL(ctx, siteID, true, &out.Expires)
	}
	_ = s.store.SettleSite(ctx, siteID, map[bool]string{true: "active", false: "error"}[out.Site])
	var p struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal([]byte(j.Params), &p)
	if p.ID != "" {
		s.dbCreated(ctx, p.ID, out.Database, res.Lost)
	}
	if untouched { // no website on the server: the domain can be used again right away
		if err := s.store.DeleteSite(ctx, siteID); err != nil {
			slog.Error("delete site", "id", siteID, "err", err)
		}
	}
}

// dbCreated settles a new database's record.
func (s *Server) dbCreated(ctx context.Context, id string, ok, lost bool) {
	switch {
	case ok:
		_ = s.store.SettleDatabasePassword(ctx, id, true)
		_ = s.store.SetDatabaseStatus(ctx, id, "active")
	case lost:
		// It may exist on the server: keep the record, so it can be deleted from the panel.
		_ = s.store.SettleDatabasePassword(ctx, id, true)
		_ = s.store.SetDatabaseStatus(ctx, id, "error")
	default:
		_ = s.store.DeleteDatabase(ctx, id) // nothing was created; allow retrying the name
	}
}
