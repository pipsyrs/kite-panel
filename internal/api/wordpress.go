package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
	"github.com/kitepanel/kitepanel/internal/store"
	"github.com/kitepanel/kitepanel/internal/vulndb"
)

// The WordPress menu: the WordPress websites found on the server. What each one says about itself is
// kept in the database, as asking takes PHP and a visit to wordpress.org.

const (
	wpCheckEvery = 12 * time.Hour
	wpRetryAfter = 10 * time.Minute // after a failed look
	wpParallel   = 3
)

// checkQueue looks at websites in the background, a few at a time.
type checkQueue struct {
	mu      sync.Mutex
	running map[string]bool // website ids
}

func (q *checkQueue) busy(id string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.running[id]
}

func (q *checkQueue) start(ids []string, look func(id string)) {
	q.mu.Lock()
	if q.running == nil {
		q.running = map[string]bool{}
	}
	todo := make(chan string, len(ids))
	n := 0
	for _, id := range ids {
		if !q.running[id] {
			q.running[id] = true
			todo <- id
			n++
		}
	}
	q.mu.Unlock()
	close(todo)
	for range min(wpParallel, n) {
		go func() {
			for id := range todo {
				look(id)
				q.mu.Lock()
				delete(q.running, id)
				q.mu.Unlock()
			}
		}()
	}
}

type wpRow struct {
	ID        string `json:"id"`
	Domain    string `json:"domain"`
	PHP       string `json:"php_version"`
	Status    string `json:"status"`
	Enabled   bool   `json:"enabled"`
	SSL       bool   `json:"ssl"`
	SSLUntil  *int64 `json:"ssl_expires_at"`
	Dir       string `json:"dir"`
	Version   string `json:"version"`
	New       string `json:"new,omitempty"`
	Title     string `json:"title,omitempty"`
	Plugins   int    `json:"plugins"`
	Themes    int    `json:"themes"`
	Updates   int    `json:"updates"` // WordPress itself included
	Broken    string `json:"broken,omitempty"`
	Multisite bool   `json:"multisite,omitempty"`
	CheckedAt int64  `json:"checked_at"` // 0: not looked at yet
	Checking  bool   `json:"checking,omitempty"`
	Error     string `json:"error,omitempty"`
	Missing   bool   `json:"missing,omitempty"` // set up for WordPress, but none was found in its folder
}

func wpSite(x *store.Site) spec.WPSite {
	return spec.WPSite{Domain: x.Domain, Aliases: x.Aliases, User: x.SysUser, PHPVersion: x.PHPVersion, DocRoot: cmp.Or(x.DocRoot, "."), SSL: x.SSL, Flat: x.Flat}
}

// wpSites are the user's websites that hold a WordPress, by id.
func (s *Server) wpSites(ctx context.Context, u *store.User) ([]*store.Site, map[string]protocol.WPFound, int, error) {
	allow, err := s.allowedSites(ctx, u)
	if err != nil {
		return nil, nil, 500, err
	}
	sites, err := s.userSites(ctx, allow)
	if err != nil {
		return nil, nil, 500, err
	}
	sites = slices.DeleteFunc(sites, func(x *store.Site) bool { return x.Type != "php" || x.Status == "pending" || x.Status == "deleting" })
	found := map[string]protocol.WPFound{}
	for part := range slices.Chunk(sites, spec.MaxWPSites) {
		ask := []map[string]string{}
		for _, x := range part {
			ask = append(ask, map[string]string{"domain": x.Domain, "doc_root": x.DocRoot})
		}
		raw, code, msg := s.agentFS(ctx, protocol.ReqWPFind, map[string]any{"sites": ask})
		if code != 0 {
			return nil, nil, code, errors.New(msg)
		}
		var by map[string]protocol.WPFound
		if err := json.Unmarshal(raw, &by); err != nil {
			return nil, nil, 500, err
		}
		for _, x := range part {
			if w, ok := by[x.Domain]; ok {
				found[x.ID] = w
			}
		}
	}
	return slices.DeleteFunc(sites, func(x *store.Site) bool { _, ok := found[x.ID]; return !ok }), found, 0, nil
}

func wpFail(w http.ResponseWriter, r *http.Request, code int, err error) {
	if code == 500 {
		internalErr(w, r, err)
		return
	}
	writeErr(w, code, err.Error())
}

func wpUpdates(i *protocol.WPInfo) int {
	n := 0
	if i.New != "" {
		n++
	}
	for _, x := range slices.Concat(i.Plugins, i.Themes) {
		if x.New != "" {
			n++
		}
	}
	return n
}

func (s *Server) listWP(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sites, found, code, err := s.wpSites(ctx, userFrom(ctx))
	if err != nil {
		wpFail(w, r, code, err)
		return
	}
	have, err := s.store.ListWPSites(ctx)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	rows, due := []*wpRow{}, []*store.Site{}
	for _, x := range sites {
		f, h := found[x.ID], have[x.ID]
		row := &wpRow{ID: x.ID, Domain: x.Domain, PHP: x.PHPVersion, Status: x.Status, Enabled: x.Enabled, SSL: x.SSL, SSLUntil: x.SSLExpiresAt,
			Dir: f.Dir, Version: f.Version, CheckedAt: h.CheckedAt, Error: h.Error}
		var i protocol.WPInfo
		if h.Data != "" && json.Unmarshal([]byte(h.Data), &i) == nil {
			row.Title, row.Plugins, row.Themes, row.Updates, row.Broken, row.Multisite = i.Title, len(i.Plugins), len(i.Themes), wpUpdates(&i), i.Broken, i.Multisite
			if i.New != f.Version {
				row.New = i.New
			}
		}
		age := time.Since(time.Unix(h.CheckedAt, 0))
		if age > wpCheckEvery || age > wpRetryAfter && (h.Error != "" || i.Version != f.Version) {
			due = append(due, x)
		}
		rows = append(rows, row)
	}
	// A website made for WordPress is listed here in any state: the website list leaves these out.
	missing, err := s.wpMissing(ctx, userFrom(ctx), found)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	rows = append(rows, missing...)
	slices.SortStableFunc(rows, func(a, b *wpRow) int { return cmp.Compare(a.Domain, b.Domain) })
	s.startWPChecks(ctx, due)
	for _, row := range rows {
		row.Checking = s.wp.busy(row.ID)
	}
	writeJSON(w, 200, map[string]any{"sites": rows})
}

// wpMissing are the websites set up for WordPress that have none (yet): being installed, failed or emptied.
func (s *Server) wpMissing(ctx context.Context, u *store.User, found map[string]protocol.WPFound) ([]*wpRow, error) {
	allow, err := s.allowedSites(ctx, u)
	if err != nil {
		return nil, err
	}
	sites, err := s.userSites(ctx, allow)
	if err != nil {
		return nil, err
	}
	var out []*wpRow
	for _, x := range sites {
		if _, ok := found[x.ID]; !ok && x.Type == "php" && x.Preset == "wordpress" {
			out = append(out, &wpRow{ID: x.ID, Domain: x.Domain, PHP: x.PHPVersion, Status: x.Status, Enabled: x.Enabled, SSL: x.SSL, SSLUntil: x.SSLExpiresAt, Missing: true})
		}
	}
	return out, nil
}

func (s *Server) startWPChecks(ctx context.Context, sites []*store.Site) {
	ctx = context.WithoutCancel(ctx)
	by := map[string]*store.Site{}
	ids := []string{}
	for _, x := range sites {
		by[x.ID] = x
		ids = append(ids, x.ID)
	}
	s.wp.start(ids, func(id string) {
		if _, _, err := s.lookWP(ctx, by[id], true); err != nil {
			slog.Warn("WordPress check", "site", by[id].Domain, "err", err)
		}
	})
}

// lookWP asks a WordPress about itself and keeps the answer.
func (s *Server) lookWP(ctx context.Context, x *store.Site, refresh bool) (*protocol.WPInfo, int, error) {
	raw, code, msg := s.agentFS(ctx, protocol.ReqWPInfo, map[string]any{"site": wpSite(x), "refresh": refresh})
	if code != 0 {
		if code != 409 { // offline says nothing about the website
			_ = s.store.SaveWPSite(ctx, x.ID, "", msg)
		}
		return nil, code, errors.New(msg)
	}
	var i protocol.WPInfo
	if err := json.Unmarshal(raw, &i); err != nil {
		return nil, 500, err
	}
	return &i, 0, s.saveWP(ctx, x.ID, &i)
}

func (s *Server) saveWP(ctx context.Context, siteID string, i *protocol.WPInfo) error {
	b, err := json.Marshal(i)
	if err != nil {
		return err
	}
	return s.store.SaveWPSite(ctx, siteID, string(b), "")
}

func (s *Server) wpDone(ctx context.Context, siteID string, res protocol.JobResult) {
	var out protocol.WPResult
	if json.Unmarshal(res.Data, &out) == nil && out.Info != nil {
		_ = s.saveWP(ctx, siteID, out.Info)
	} else {
		_ = s.store.ForgetWPSite(ctx, siteID)
	}
}

func (s *Server) checkAllWP(w http.ResponseWriter, r *http.Request) {
	var in struct {
		IDs []string `json:"ids"` // none: all
	}
	if !readJSON(w, r, &in) {
		return
	}
	sites, _, code, err := s.wpSites(r.Context(), userFrom(r.Context()))
	if err != nil {
		wpFail(w, r, code, err)
		return
	}
	if len(in.IDs) > 0 {
		sites = slices.DeleteFunc(sites, func(x *store.Site) bool { return !slices.Contains(in.IDs, x.ID) })
	}
	s.startWPChecks(r.Context(), sites)
	writeJSON(w, 202, map[string]int{"sites": len(sites)})
}

// loadWP is the website of the request with what its WordPress said last; it is asked now when
// it never was.
func (s *Server) loadWP(w http.ResponseWriter, r *http.Request) (*store.Site, *protocol.WPInfo, bool) {
	x, ok := s.loadSiteForChange(w, r)
	if !ok {
		return nil, nil, false
	}
	i, code, err := s.wpOf(r.Context(), x)
	if err != nil {
		wpFail(w, r, code, err)
		return nil, nil, false
	}
	return x, i, true
}

func (s *Server) wpOf(ctx context.Context, x *store.Site) (*protocol.WPInfo, int, error) {
	if x.Type != "php" {
		return nil, 422, errors.New("this website has no WordPress")
	}
	if x.Status == "pending" {
		return nil, 409, errors.New("wait until the website is ready")
	}
	have, err := s.store.ListWPSites(ctx)
	if err != nil {
		return nil, 500, err
	}
	var i protocol.WPInfo
	if h := have[x.ID]; h.Data != "" && json.Unmarshal([]byte(h.Data), &i) == nil {
		return &i, 0, nil
	}
	return s.lookWP(ctx, x, false)
}

func (s *Server) getWP(w http.ResponseWriter, r *http.Request) {
	if _, i, ok := s.loadWP(w, r); ok {
		writeJSON(w, 200, i)
	}
}

func (s *Server) checkWP(w http.ResponseWriter, r *http.Request) {
	x, ok := s.loadSiteForChange(w, r)
	if !ok {
		return
	}
	i, code, err := s.lookWP(r.Context(), x, true)
	if err != nil {
		wpFail(w, r, code, err)
		return
	}
	writeJSON(w, 200, i)
}

// wpBackup is the backup made before a change: the website with its settings and databases. The
// database WordPress uses comes along when it belongs to no website.
func (s *Server) wpBackup(ctx context.Context, x *store.Site, db string) (*spec.FullBackupJob, error) {
	in := &spec.BackupInclude{Databases: true, Settings: true, SSL: true}
	all, err := s.store.ListDatabases(ctx, nil)
	if err != nil {
		return nil, err
	}
	for _, d := range all {
		if d.SiteID == nil && d.Status == "active" && d.Engine == "mysql" && d.Name == db {
			in.More = append(in.More, d.ID)
		}
	}
	return s.siteBackupJob(ctx, true, x, 0, in)
}

// wpUpdateOps are the changes that bring a WordPress up to date, itself last.
func wpUpdateOps(i *protocol.WPInfo) []spec.WPOp {
	var ops []spec.WPOp
	add := func(kind string, l []protocol.WPItem) {
		for _, x := range l {
			if x.New != "" && x.NeedsPHP == "" {
				ops = append(ops, spec.WPOp{Do: "update", Kind: kind, Name: x.Name})
			}
		}
	}
	add("plugin", i.Plugins)
	add("theme", i.Themes)
	if i.New != "" {
		ops = append(ops, spec.WPOp{Do: "update", Kind: "core"})
	}
	return ops
}

func (s *Server) changeWP(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Ops       []spec.WPOp `json:"ops"`
		UpdateAll bool        `json:"update_all"`
		SetID     string      `json:"set_id"`
		Backup    *bool       `json:"backup"` // default: before anything is replaced or removed
	}
	if !readJSON(w, r, &in) {
		return
	}
	x, i, ok := s.loadWP(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	title, detail := "Change WordPress of ", ""
	switch {
	case in.UpdateAll:
		title, in.Ops = "Update WordPress of ", wpUpdateOps(i)
		if len(in.Ops) == 0 {
			writeErr(w, 409, "everything is up to date")
			return
		}
	case in.SetID != "":
		set, err := s.wpSet(ctx, in.SetID)
		if err != nil {
			wpSetErr(w, r, err)
			return
		}
		title, detail, in.Ops = "Install WP set on ", ": "+set.Name, nil
		for _, t := range set.Items {
			in.Ops = append(in.Ops, spec.WPOp{Do: "install", Kind: t.Kind, Name: t.Slug, Activate: t.Activate})
		}
	case !slices.ContainsFunc(in.Ops, func(o spec.WPOp) bool { return o.Do != "update" }):
		title = "Update WordPress of "
	}
	c := spec.WPChange{Site: wpSite(x), Ops: in.Ops}
	want := slices.ContainsFunc(c.Ops, spec.WPOp.Risky)
	if in.Backup != nil {
		want = *in.Backup
	}
	if want {
		b, err := s.wpBackup(ctx, x, i.DB)
		if err != nil {
			jobErr(w, r, err)
			return
		}
		c.Backup = b
	}
	if err := c.Validate(); err != nil {
		writeErr(w, 422, err.Error())
		return
	}
	job, err := s.queueJobOnce(ctx, actorID(r), &x.ID, spec.ActionWPChange, title+x.Domain, "", c, nil)
	if err != nil {
		jobErr(w, r, err)
		return
	}
	if detail == "" {
		names := []string{}
		for _, o := range c.Ops[:min(len(c.Ops), 5)] {
			names = append(names, o.Title())
		}
		detail = ": " + strings.Join(names, ", ")
	}
	s.audit(r, "wordpress.changed", x.Domain+detail)
	writeJSON(w, 202, job)
}

func (s *Server) copyWP(w http.ResponseWriter, r *http.Request) {
	var in struct {
		From    string   `json:"from"`
		To      string   `json:"to"`
		Plugins []string `json:"plugins"`
		Themes  []string `json:"themes"`
		Tables  []string `json:"tables"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	ctx := r.Context()
	load := func(id string) (*store.Site, *protocol.WPInfo, bool) {
		if !store.ValidID(id) || !s.canAccessSite(ctx, userFrom(ctx), id) {
			writeErr(w, 404, "website not found")
			return nil, nil, false
		}
		x, err := s.store.SiteByID(ctx, id)
		if err != nil || x.Service != "" {
			writeErr(w, 404, "website not found")
			return nil, nil, false
		}
		if x.Status == "deleting" {
			writeErr(w, 409, errSiteDeleting)
			return nil, nil, false
		}
		i, code, err := s.wpOf(ctx, x)
		if err != nil {
			wpFail(w, r, code, err)
			return nil, nil, false
		}
		return x, i, true
	}
	from, _, ok := load(in.From)
	if !ok {
		return
	}
	to, i, ok := load(in.To)
	if !ok {
		return
	}
	b, err := s.wpBackup(ctx, to, i.DB)
	if err != nil {
		jobErr(w, r, err)
		return
	}
	c := spec.WPCopy{From: wpSite(from), To: wpSite(to), Plugins: in.Plugins, Themes: in.Themes, Tables: in.Tables, Backup: b}
	if err := c.Validate(); err != nil {
		writeErr(w, 422, err.Error())
		return
	}
	job, err := s.queueJobOnce(ctx, actorID(r), &to.ID, spec.ActionWPCopy, "Copy WordPress data to "+to.Domain, "", c, nil)
	if err != nil {
		jobErr(w, r, err)
		return
	}
	s.audit(r, "wordpress.copied", from.Domain+" → "+to.Domain)
	writeJSON(w, 202, job)
}

type wpUserInput struct {
	User int64 `json:"user"` // 0: the first administrator
}

// loginWP makes a one-time address that signs in to wp-admin.
func (s *Server) loginWP(w http.ResponseWriter, r *http.Request) {
	var in wpUserInput
	if !readJSON(w, r, &in) {
		return
	}
	x, _, ok := s.loadWP(w, r)
	if !ok {
		return
	}
	if !x.Enabled {
		writeErr(w, 409, "the website is disabled: turn it on first")
		return
	}
	if data, ok := s.fileCall(w, r, protocol.ReqWPLogin, map[string]any{"site": wpSite(x), "user": in.User}); ok {
		s.audit(r, "wordpress.login", x.Domain)
		writeRaw(w, data)
	}
}

func (s *Server) passwordWP(w http.ResponseWriter, r *http.Request) {
	var in wpUserInput
	if !readJSON(w, r, &in) {
		return
	}
	x, i, ok := s.loadWP(w, r)
	if !ok {
		return
	}
	pw := randomPassword()
	data, ok := s.fileCall(w, r, protocol.ReqWPPassword, map[string]any{"site": wpSite(x), "user": in.User, "password": pw})
	if !ok {
		return
	}
	var a protocol.WPAdmin
	if err := json.Unmarshal(data, &a); err != nil {
		internalErr(w, r, err)
		return
	}
	s.audit(r, "wordpress.password", x.Domain+" "+a.Login)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]string{"username": a.Login, "password": pw, "url": strings.TrimRight(i.URL, "/") + "/wp-login.php"})
}

// wpStats is the traffic of every WordPress of the last week, per day.
func (s *Server) wpStats(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sites, _, code, err := s.wpSites(ctx, userFrom(ctx))
	if err != nil {
		wpFail(w, r, code, err)
		return
	}
	sv, err := s.onlineHost(ctx)
	if err != nil {
		jobErr(w, r, err)
		return
	}
	type row struct {
		ID     string             `json:"id"`
		Domain string             `json:"domain"`
		Days   []protocol.SiteDay `json:"days"`
	}
	rows, failed := make([]row, len(sites)), make([]bool, len(sites))
	slots := make(chan struct{}, wpParallel)
	var wg sync.WaitGroup
	for n, x := range sites {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			rows[n] = row{ID: x.ID, Domain: x.Domain, Days: []protocol.SiteDay{}}
			res, err := s.hub.Request(ctx, sv.ID, protocol.Request{Kind: protocol.ReqSiteDaily, Domain: x.Domain})
			failed[n] = err != nil || res.Error != "" || json.Unmarshal(res.Data, &rows[n].Days) != nil
		}()
	}
	wg.Wait()
	writeJSON(w, 200, map[string]any{"sites": rows, "partial": slices.Contains(failed, true)})
}

// wpDirectory searches wordpress.org, for installs and sets.
func (s *Server) wpDirectory(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	kind := r.URL.Query().Get("kind")
	if kind != "plugin" && kind != "theme" || len(q) > 100 || !utf8.ValidString(q) {
		writeErr(w, 422, "invalid search")
		return
	}
	list, err := vulnDB.Search(r.Context(), kind, q)
	if err != nil {
		slog.Warn("wordpress.org search", "err", err)
		writeErr(w, 502, "wordpress.org did not answer: try again in a moment")
		return
	}
	writeJSON(w, 200, slices.DeleteFunc(list, func(e vulndb.Extension) bool { return !spec.ValidWPSlug(e.Slug) }))
}

// --- Sets ---

func (s *Server) listWPSets(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListWPSets(r.Context())
	if err != nil {
		internalErr(w, r, err)
		return
	}
	writeJSON(w, 200, list)
}

func (s *Server) wpSet(ctx context.Context, id string) (*store.WPSet, error) {
	list, err := s.store.ListWPSets(ctx)
	if err != nil {
		return nil, err
	}
	if n := slices.IndexFunc(list, func(x *store.WPSet) bool { return x.ID == id }); n >= 0 {
		return list[n], nil
	}
	return nil, store.ErrNotFound
}

func wpSetErr(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case isNotFound(err):
		writeErr(w, 404, "set not found")
	case errors.Is(err, store.ErrConflict):
		writeErr(w, 409, "a set with this name already exists")
	default:
		internalErr(w, r, err)
	}
}

// saveWPSet creates a set, or changes the one in the path.
func (s *Server) saveWPSet(w http.ResponseWriter, r *http.Request) {
	var x store.WPSet
	if !readJSON(w, r, &x) {
		return
	}
	x.Name = strings.TrimSpace(x.Name)
	if x.Name == "" || utf8.RuneCountInString(x.Name) > 60 || !utf8.ValidString(x.Name) || strings.ContainsFunc(x.Name, unicode.IsControl) {
		writeErr(w, 422, "the name must be 1-60 characters")
		return
	}
	if err := spec.ValidWPSet(x.Items); err != nil {
		writeErr(w, 422, err.Error())
		return
	}
	code, save := 201, s.store.CreateWPSet
	if x.ID = r.PathValue("id"); x.ID != "" {
		code, save = 200, s.store.UpdateWPSet
	}
	if err := save(r.Context(), &x); err != nil {
		wpSetErr(w, r, err)
		return
	}
	s.audit(r, "wordpress.set_saved", x.Name)
	writeJSON(w, code, x)
}

func (s *Server) deleteWPSet(w http.ResponseWriter, r *http.Request) {
	x, err := s.wpSet(r.Context(), r.PathValue("id"))
	if err == nil {
		err = s.store.DeleteWPSet(r.Context(), x.ID)
	}
	if err != nil {
		wpSetErr(w, r, err)
		return
	}
	s.audit(r, "wordpress.set_deleted", x.Name)
	writeJSON(w, 200, map[string]bool{"ok": true})
}
