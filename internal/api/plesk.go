package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/kitepanel/kitepanel/internal/auth"
	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
	"github.com/kitepanel/kitepanel/internal/store"
)

// Import from a Plesk backup: the backup is uploaded like any other (kind=plesk), read by the
// agent in the background, then each chosen domain becomes a website with its databases.

func (s *Server) listPlesk(w http.ResponseWriter, r *http.Request) {
	if data, ok := s.fileCall(w, r, protocol.ReqPlesk, map[string]any{"op": "list"}); ok {
		writeRaw(w, data)
	}
}

func pleskFile(w http.ResponseWriter, r *http.Request) (string, bool) {
	f := r.PathValue("file")
	if !spec.ValidPleskFile(f) {
		writeErr(w, 404, "backup file not found")
		return "", false
	}
	return f, true
}

type pleskScanReply struct {
	Scan     *spec.PleskScan `json:"scan"`
	Scanning bool            `json:"scanning"`
}

func (s *Server) readPlesk(ctx context.Context, file string) (*pleskScanReply, int, string) {
	data, code, msg := s.agentFS(ctx, protocol.ReqPlesk, map[string]any{"op": "scan", "file": file})
	if code != 0 {
		return nil, code, msg
	}
	var out pleskScanReply
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, 502, "unexpected answer from the agent"
	}
	return &out, 0, ""
}

// scanPlesk returns what the backup holds, with the domains that already have a website.
func (s *Server) scanPlesk(w http.ResponseWriter, r *http.Request) {
	file, ok := pleskFile(w, r)
	if !ok {
		return
	}
	rep, code, msg := s.readPlesk(r.Context(), file)
	if code != 0 {
		writeErr(w, code, msg)
		return
	}
	out := map[string]any{"scanning": rep.Scanning}
	if rep.Scan != nil {
		names := []string{}
		for _, d := range rep.Scan.Domains {
			names = append(names, d.Name)
		}
		taken, err := s.existingSites(r.Context(), names)
		if err != nil {
			internalErr(w, r, err)
			return
		}
		out["scan"], out["existing"] = rep.Scan, taken
	}
	if sv, ok := s.local(r.Context()); ok {
		engines := map[string]bool{}
		for _, a := range sv.Apps {
			if e := dbAppEngine[a.ID]; e != "" {
				engines[e] = true
			}
		}
		out["engines"], out["php"] = engines, newestPHP(sv)
	}
	writeJSON(w, 200, out)
}

func (s *Server) deletePlesk(w http.ResponseWriter, r *http.Request) {
	file, ok := pleskFile(w, r)
	if !ok {
		return
	}
	if _, ok := s.fileCall(w, r, protocol.ReqPlesk, map[string]any{"op": "delete", "file": file}); !ok {
		return
	}
	s.audit(r, "plesk.deleted", file)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

type pleskResult struct {
	Domain string     `json:"domain"`
	SiteID string     `json:"site_id,omitempty"`
	Job    *store.Job `json:"job,omitempty"`
	Error  string     `json:"error,omitempty"`
}

// importPlesk creates a website (and its databases) for each chosen domain, one job each.
func (s *Server) importPlesk(w http.ResponseWriter, r *http.Request) {
	file, ok := pleskFile(w, r)
	if !ok {
		return
	}
	if !auth.Can(userFrom(r.Context()).Role, auth.PermBackups) {
		writeErr(w, 403, "you may not use backups")
		return
	}
	var in struct {
		Domains []struct {
			Name      string `json:"name"`
			SSL       bool   `json:"ssl"`
			Databases bool   `json:"databases"`
		} `json:"domains"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if len(in.Domains) == 0 || len(in.Domains) > 100 {
		writeErr(w, 422, "choose 1–100 domains")
		return
	}
	ctx := r.Context()
	rep, code, msg := s.readPlesk(ctx, file)
	if code != 0 {
		writeErr(w, code, msg)
		return
	}
	if rep.Scan == nil {
		writeErr(w, 409, "the backup is still being read: try again in a moment")
		return
	}
	sv, err := s.onlineHost(ctx)
	if err != nil {
		jobErr(w, r, err)
		return
	}
	all, err := s.store.ListDatabases(ctx, nil)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	taken := takenDBNames(all)
	php := newestPHP(sv)
	results := []pleskResult{}
	for _, want := range in.Domains {
		name := spec.NormalizeDomain(want.Name)
		i := slices.IndexFunc(rep.Scan.Domains, func(d spec.PleskDomain) bool { return d.Name == name })
		if i < 0 {
			results = append(results, pleskResult{Domain: name, Error: "not in this backup"})
			continue
		}
		res, err := s.importPleskDomain(r, sv, file, rep.Scan.Domains[i], php, want.SSL, want.Databases, taken)
		if err != nil {
			res.Error = err.Error()
		}
		results = append(results, res)
	}
	ok = slices.ContainsFunc(results, func(x pleskResult) bool { return x.Error == "" })
	s.audit(r, "plesk.import", file+": "+strconv.Itoa(len(results))+" domains")
	writeJSON(w, map[bool]int{true: 201, false: 422}[ok], map[string]any{"results": results})
}

func (s *Server) importPleskDomain(r *http.Request, sv *store.Server, file string, d spec.PleskDomain, php string, ssl, withDB bool, taken map[string]bool) (pleskResult, error) {
	in := siteImport{Domain: d.Name, WWWRoot: d.WWWRoot, PHP: php, From: "Plesk", SSL: ssl}
	if withDB {
		for _, db := range d.Databases {
			in.Databases = append(in.Databases, spec.Database{Engine: db.Engine, Name: db.Name, User: db.User})
		}
	}
	return s.importSite(r, sv, in, taken, func(site spec.Site, dbs []spec.CloneDB) (string, any, error) {
		job := spec.PleskImport{File: file, Domain: d.Name, Site: site, SSL: ssl, Databases: dbs}
		return spec.ActionPleskImport, &job, job.Validate()
	})
}

// siteImport is a website of another server that becomes one here.
type siteImport struct {
	Domain    string
	WWWRoot   string
	PHP       string // "": static
	From      string // Plesk | cPanel
	SSL       bool
	Databases []spec.Database // as named there
}

// importSite records the website and its databases and queues the job build makes.
func (s *Server) importSite(r *http.Request, sv *store.Server, in siteImport, taken map[string]bool, build func(spec.Site, []spec.CloneDB) (string, any, error)) (pleskResult, error) {
	ctx := r.Context()
	res := pleskResult{Domain: in.Domain}
	if in.SSL && !hasApp(sv, "certbot", "") {
		return res, errors.New("SSL needs Certbot: install it from the App Store (Security) first")
	}
	if len(in.Databases) > 0 && !canInstall(r) {
		return res, errors.New("you may not create databases")
	}
	typ := "php"
	if in.PHP == "" {
		typ = "static"
	}
	x := &store.Site{Domain: in.Domain, Aliases: []string{}, Type: typ, PHPVersion: in.PHP, Enabled: true, UploadMB: 64,
		Note: "Imported from " + in.From, DocRoot: cmp.Or(in.WWWRoot, "."), Flat: true, WebServer: spec.WebNginx}
	if code, err := s.checkSite(ctx, x); err != nil {
		if code == 500 {
			return res, errors.New("could not check the website")
		}
		return res, err
	}
	if err := s.store.CreateSite(ctx, x); err != nil {
		if errors.Is(err, store.ErrConflict) {
			return res, errors.New("a website with this domain already exists")
		}
		return res, err
	}
	var ids []string
	fail := func(err error) (pleskResult, error) {
		s.dropCloneRecords(ctx, ids)
		_ = s.store.DeleteSite(context.WithoutCancel(ctx), x.ID)
		return res, err
	}
	var dbs []spec.CloneDB
	for _, db := range in.Databases {
		if len(dbs) == spec.MaxCloneDatabases {
			break
		}
		if !slices.ContainsFunc(sv.Apps, func(a store.InstalledApp) bool { return dbAppEngine[a.ID] == db.Engine }) {
			continue // its engine is not installed: reported in the scan
		}
		to := spec.Database{Engine: db.Engine, Name: uniqueIdent(db.Name, taken), Password: randomPassword()}
		taken[to.Name] = true
		to.User = to.Name
		if !taken[spec.DBIdent(db.User)] && db.User != "" && spec.DBIdent(db.User) != "" {
			to.User = spec.DBIdent(db.User)
			taken[to.User] = true
		}
		rec := &store.Database{Engine: to.Engine, Name: to.Name, Username: to.User, SiteID: &x.ID}
		if err := s.store.CreateDatabase(ctx, rec); err != nil {
			return fail(errors.New("could not record the database " + to.Name))
		}
		ids = append(ids, rec.ID)
		if err := s.store.SetDatabasePasswordPending(ctx, rec.ID, s.sealer.Seal(to.Password)); err != nil {
			return fail(err)
		}
		dbs = append(dbs, spec.CloneDB{From: db, To: to, Port: dbPort(sv, db.Engine)})
	}
	action, job, err := build(siteSpec(x), dbs)
	if err != nil {
		return fail(err)
	}
	j, err := s.queueJobMeta(ctx, actorID(r), &x.ID, action, "Import "+in.Domain+" from "+in.From, "", job, map[string]any{"databases": ids})
	if err != nil {
		return fail(err)
	}
	res.SiteID, res.Job = x.ID, j
	return res, nil
}

// existingSites are the names that are a website or an alias here already.
func (s *Server) existingSites(ctx context.Context, names []string) ([]string, error) {
	sites, err := s.store.ListSites(ctx, nil)
	if err != nil {
		return nil, err
	}
	taken := []string{}
	for _, n := range names {
		if slices.ContainsFunc(sites, func(x *store.Site) bool { return x.Domain == n || slices.Contains(x.Aliases, n) }) {
			taken = append(taken, n)
		}
	}
	return taken, nil
}

// uniqueIdent is spec.DBIdent(name), numbered when it is taken.
func uniqueIdent(name string, taken map[string]bool) string {
	base := cmp.Or(spec.DBIdent(name), "imported")
	if !taken[base] {
		return base
	}
	for i := 2; ; i++ {
		suffix := "_" + strconv.Itoa(i)
		n := strings.TrimRight(base[:min(len(base), 32-len(suffix))], "_") + suffix
		if !taken[n] {
			return n
		}
	}
}
