package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
	"github.com/kitepanel/kitepanel/internal/store"
)

// cloneSite copies a PHP or static website, and optionally its databases, to a new domain.
func (s *Server) cloneSite(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Domain    string `json:"domain"`
		Databases bool   `json:"databases"`
		SSL       bool   `json:"ssl"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	src, ok := s.loadSiteForChange(w, r)
	if !ok {
		return
	}
	if !spec.CanClone(src.Type) {
		writeErr(w, 422, "only PHP and static websites can be copied")
		return
	}
	if src.Status == "pending" {
		writeErr(w, 409, "wait until the website is ready")
		return
	}
	if in.Databases && !canInstall(r) {
		writeErr(w, 403, "you may not create databases")
		return
	}
	ctx := r.Context()
	x := &store.Site{Domain: spec.NormalizeDomain(in.Domain), Aliases: []string{}, Type: src.Type, Preset: src.Preset, PHPVersion: src.PHPVersion,
		Enabled: true, UploadMB: src.UploadMB, Note: "Copy of " + src.Domain, DocRoot: src.DocRoot, Flat: src.Flat, WebServer: src.WebServer}
	if code, err := s.checkSite(ctx, x); err != nil {
		if code == 500 {
			internalErr(w, r, err)
		} else {
			writeErr(w, code, err.Error())
		}
		return
	}
	sv, err := s.onlineHost(ctx)
	if err != nil {
		jobErr(w, r, err)
		return
	}
	if in.SSL && !hasApp(sv, "certbot", "") {
		writeErr(w, 409, "SSL needs Certbot: install it from the App Store (Security) first")
		return
	}
	var dbs []*store.Database
	if in.Databases {
		if dbs, err = s.siteDatabases(ctx, src.ID); err != nil {
			internalErr(w, r, err)
			return
		}
		if len(dbs) > spec.MaxCloneDatabases {
			writeErr(w, 422, "this website has more than "+strconv.Itoa(spec.MaxCloneDatabases)+" databases: copy them by hand")
			return
		}
	}
	all, err := s.store.ListDatabases(ctx, nil)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	if err := s.store.CreateSite(ctx, x); err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeErr(w, 409, "a website with this domain already exists")
		} else {
			internalErr(w, r, err)
		}
		return
	}
	undo := func() { _ = s.store.DeleteSite(context.WithoutCancel(ctx), x.ID) }
	// Settings that belong to the website, not to its domain.
	if src.Extras != "" {
		_ = s.store.SetSiteExtras(ctx, x.ID, src.Extras)
		x.Extras = src.Extras
	}
	if src.NginxSnippet != "" {
		_ = s.store.SetSiteSnippet(ctx, x.ID, src.NginxSnippet)
		x.NginxSnippet = src.NginxSnippet
	}
	if src.DiskQuotaMB > 0 {
		_ = s.store.SetSiteQuota(ctx, x.ID, src.DiskQuotaMB)
	}
	job := spec.SiteClone{From: siteSpec(src), Site: siteSpec(x), SSL: in.SSL}
	var ids []string
	taken := takenDBNames(all)
	for _, d := range dbs {
		to := spec.Database{Engine: d.Engine, Name: cloneDBName(d.Name, taken), Password: randomPassword()}
		taken[to.Name] = true
		to.User = to.Name
		if d.Username != d.Name {
			to.User = cloneDBName(d.Username, taken)
			taken[to.User] = true
		}
		rec := &store.Database{Engine: to.Engine, Name: to.Name, Username: to.User, SiteID: &x.ID}
		if err := s.store.CreateDatabase(ctx, rec); err != nil {
			s.dropCloneRecords(ctx, ids)
			undo()
			if errors.Is(err, store.ErrConflict) {
				jobErr(w, r, conflict("a database or user named "+to.Name+" already exists"))
			} else {
				internalErr(w, r, err)
			}
			return
		}
		ids = append(ids, rec.ID)
		if err := s.store.SetDatabasePasswordPending(ctx, rec.ID, s.sealer.Seal(to.Password)); err != nil {
			s.dropCloneRecords(ctx, ids)
			undo()
			internalErr(w, r, err)
			return
		}
		job.Databases = append(job.Databases, spec.CloneDB{From: spec.Database{Engine: d.Engine, Name: d.Name, User: d.Username}, To: to, Port: dbPort(sv, d.Engine)})
	}
	if err := job.Validate(); err != nil {
		s.dropCloneRecords(ctx, ids)
		undo()
		writeErr(w, 422, err.Error())
		return
	}
	j, err := s.queueJobMeta(ctx, actorID(r), &x.ID, spec.ActionSiteClone, "Copy "+src.Domain+" to "+x.Domain, "", job, map[string]any{"databases": ids})
	if err != nil {
		s.dropCloneRecords(ctx, ids)
		undo()
		jobErr(w, r, err)
		return
	}
	s.audit(r, "site.cloned", src.Domain+" → "+x.Domain+" ("+strconv.Itoa(len(ids))+" databases)")
	writeJSON(w, 201, map[string]any{"site": x, "job": j})
}

// siteDatabases are the active databases linked to a website.
func (s *Server) siteDatabases(ctx context.Context, siteID string) ([]*store.Database, error) {
	all, err := s.store.ListDatabases(ctx, []string{siteID})
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(all, func(d *store.Database) bool { return d.Status != "active" }), nil
}

func takenDBNames(all []*store.Database) map[string]bool {
	out := map[string]bool{}
	for _, d := range all {
		out[d.Name], out[d.Username] = true, true
	}
	return out
}

// cloneDBName is name with a _copy suffix that is not taken (at most 32 characters).
func cloneDBName(name string, taken map[string]bool) string {
	for i := 1; ; i++ {
		suffix := "_copy"
		if i > 1 {
			suffix += strconv.Itoa(i)
		}
		n := strings.TrimRight(name[:min(len(name), 32-len(suffix))], "_") + suffix
		if !taken[n] {
			return n
		}
	}
}

func dbPort(sv *store.Server, engine string) int {
	port := map[string]int{"mysql": 3306, "postgresql": 5432}[engine]
	for _, a := range sv.Apps {
		if dbAppEngine[a.ID] == engine && a.Port > 0 {
			port = a.Port
		}
	}
	return port
}

func (s *Server) dropCloneRecords(ctx context.Context, ids []string) {
	for _, id := range ids {
		_ = s.store.DeleteDatabase(context.WithoutCancel(ctx), id)
	}
}

// cloneDone settles the copy, its certificate and its databases, each as far as the job got.
func (s *Server) cloneDone(ctx context.Context, j *store.Job, siteID string, res protocol.JobResult) {
	var out spec.SiteCloneResult
	_ = json.Unmarshal(res.Data, &out)
	if out.Expires > 0 {
		_ = s.store.SetSiteSSL(ctx, siteID, true, &out.Expires)
	}
	_ = s.store.SettleSite(ctx, siteID, map[bool]string{true: "active", false: "error"}[out.Site])
	var p struct {
		Databases []string `json:"databases"`
	}
	_ = json.Unmarshal([]byte(j.Params), &p)
	for _, id := range p.Databases {
		d, err := s.store.DatabaseByID(ctx, id)
		if err != nil {
			continue
		}
		s.dbCreated(ctx, id, slices.Contains(out.Databases, d.Name), res.Lost)
	}
}
