package api

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"log/slog"
	"math/big"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/kitepanel/kitepanel/internal/hub"
	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
	"github.com/kitepanel/kitepanel/internal/store"
)

// requireSiteAccess checks an optional website link; restricted roles must link to one of theirs.
// It returns the website (nil when none is linked).
func (s *Server) requireSiteAccess(r *http.Request, siteID *string) (*store.Site, error) {
	if siteID == nil {
		if !userCanCreateSites(r) {
			return nil, errors.New("choose one of your websites")
		}
		return nil, nil
	}
	if !s.canAccessSite(r.Context(), userFrom(r.Context()), *siteID) {
		return nil, errors.New("website not found")
	}
	x, err := s.store.SiteByID(r.Context(), *siteID)
	if err != nil {
		return nil, errors.New("website not found")
	}
	if x.Status == "deleting" {
		return nil, errors.New(errSiteDeleting)
	}
	return x, nil
}

// Databases

// dbAppEngine maps a database server in the App Store to the engine it provides.
var dbAppEngine = map[string]string{"mysql": "mysql", "mariadb": "mysql", "postgresql": "postgresql"}

const pwAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789"

func randomPassword() string {
	b := make([]byte, 24)
	for i := range b {
		n, _ := rand.Int(rand.Reader, big.NewInt(int64(len(pwAlphabet))))
		b[i] = pwAlphabet[n.Int64()]
	}
	return string(b)
}

func (s *Server) listDatabases(w http.ResponseWriter, r *http.Request) {
	ids, err := s.allowedSites(r.Context(), userFrom(r.Context()))
	if err != nil {
		internalErr(w, r, err)
		return
	}
	list, err := s.store.ListDatabases(r.Context(), ids)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	engines := map[string]bool{}
	ports := map[string]int{"mysql": 3306, "postgresql": 5432}
	if sv, ok := s.local(r.Context()); ok {
		engines["mysql"] = hasApp(sv, "mariadb", "") || hasApp(sv, "mysql", "")
		engines["postgresql"] = hasApp(sv, "postgresql", "")
		for _, a := range sv.Apps {
			engine := dbAppEngine[a.ID]
			if engine != "" && a.Port > 0 {
				ports[engine] = a.Port
			}
		}
	}
	writeJSON(w, 200, map[string]any{"databases": list, "engines": engines, "ports": ports})
}

func (s *Server) loadDatabase(w http.ResponseWriter, r *http.Request) (*store.Database, bool) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, 404, "database not found")
		return nil, false
	}
	d, err := s.store.DatabaseByID(r.Context(), id)
	if err != nil || (!userCanCreateSites(r) && (d.SiteID == nil || !s.canAccessSite(r.Context(), userFrom(r.Context()), *d.SiteID))) {
		writeErr(w, 404, "database not found")
		return nil, false
	}
	return d, true
}

func (s *Server) createDatabase(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Engine   string  `json:"engine"`
		Name     string  `json:"name"`
		Username string  `json:"username"`
		Password string  `json:"password"`
		SiteID   *string `json:"site_id"`
		Note     string  `json:"note"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if in.Password == "" {
		in.Password = randomPassword()
	}
	d := spec.Database{Engine: in.Engine, Name: strings.ToLower(strings.TrimSpace(in.Name)), User: strings.ToLower(strings.TrimSpace(in.Username)), Password: in.Password}
	if err := d.Validate(true); err != nil {
		writeErr(w, 422, err.Error())
		return
	}
	if len(in.Note) > 255 {
		writeErr(w, 422, "note is too long")
		return
	}
	if _, err := s.requireSiteAccess(r, in.SiteID); err != nil {
		writeErr(w, 422, err.Error())
		return
	}
	sv, err := s.onlineHost(r.Context())
	if err != nil {
		jobErr(w, r, err)
		return
	}
	if (d.Engine == "mysql" && !hasApp(sv, "mariadb", "") && !hasApp(sv, "mysql", "")) || (d.Engine == "postgresql" && !hasApp(sv, "postgresql", "")) {
		writeErr(w, 409, "install the database server from the App Store first")
		return
	}
	rec := &store.Database{Engine: d.Engine, Name: d.Name, Username: d.User, SiteID: in.SiteID, Note: strings.TrimSpace(in.Note)}
	if err := s.store.CreateDatabase(r.Context(), rec); err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeErr(w, 409, "a database or user with this name already exists")
			return
		}
		internalErr(w, r, err)
		return
	}
	// Pending first: the job may finish before this handler returns.
	if err := s.store.SetDatabasePasswordPending(r.Context(), rec.ID, s.sealer.Seal(d.Password)); err != nil {
		_ = s.store.DeleteDatabase(r.Context(), rec.ID)
		internalErr(w, r, err)
		return
	}
	job, err := s.queueJob(r.Context(), actorID(r), rec.SiteID, spec.ActionDBCreate, "Create database "+rec.Name, rec.ID, d)
	if err != nil {
		_ = s.store.DeleteDatabase(r.Context(), rec.ID)
		jobErr(w, r, err)
		return
	}
	s.audit(r, "database.created", d.Engine+" "+d.Name)
	writeJSON(w, 201, map[string]any{"database": rec, "password": d.Password, "job": job})
}

func (s *Server) databasePassword(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Password string `json:"password"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	rec, ok := s.loadDatabase(w, r)
	if !ok {
		return
	}
	if in.Password == "" {
		in.Password = randomPassword()
	}
	d := spec.Database{Engine: rec.Engine, Name: rec.Name, User: rec.Username, Password: in.Password}
	if err := d.Validate(true); err != nil {
		writeErr(w, 422, err.Error())
		return
	}
	s.pwMu.Lock() // a retry of an earlier reset must not be queued after this one
	defer s.pwMu.Unlock()
	before, err := s.store.DatabasePasswordPending(r.Context(), rec.ID)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	// Pending first: the job may finish before this handler returns.
	if err := s.store.SetDatabasePasswordPending(r.Context(), rec.ID, s.sealer.Seal(d.Password)); err != nil {
		internalErr(w, r, err)
		return
	}
	job, err := s.queueJob(r.Context(), actorID(r), rec.SiteID, spec.ActionDBPassword, "Reset password of "+rec.Username, rec.ID, d)
	if err != nil {
		ctx := context.WithoutCancel(r.Context())
		if s.pwLost[rec.ID] { // the earlier reset is still to be repeated
			_ = s.store.SetDatabasePasswordPending(ctx, rec.ID, before)
		} else {
			_ = s.store.SettleDatabasePassword(ctx, rec.ID, false)
		}
		jobErr(w, r, err)
		return
	}
	delete(s.pwLost, rec.ID)
	s.audit(r, "database.password_reset", rec.Engine+" "+rec.Username)
	writeJSON(w, 202, map[string]any{"password": d.Password, "job": job})
}

// dbPasswordDone settles a password reset. When the agent was lost meanwhile, the server may have
// either password: both are kept, and the reset runs again once the agent is back.
func (s *Server) dbPasswordDone(ctx context.Context, j *store.Job, id string, res protocol.JobResult) {
	var p struct {
		Retry bool `json:"retry"`
	}
	_ = json.Unmarshal([]byte(j.Params), &p)
	if res.Lost || p.Retry && !res.OK {
		s.pwMu.Lock()
		s.pwLost[id] = true
		s.pwMu.Unlock()
		return
	}
	if err := s.store.SettleDatabasePassword(ctx, id, res.OK); err != nil {
		slog.Error("settle database password", "db", id, "err", err)
	}
}

// retryDBPasswords repeats the password resets whose outcome is unknown.
func (s *Server) retryDBPasswords(ctx context.Context) {
	s.pwMu.Lock()
	defer s.pwMu.Unlock()
	for id := range s.pwLost {
		done, err := s.retryDBPassword(ctx, id)
		if err != nil {
			slog.Warn("repeat database password reset", "db", id, "err", err)
		}
		if done {
			delete(s.pwLost, id)
		}
	}
}

// retryDBPassword queues the reset again; done is false when it must be tried once more later.
func (s *Server) retryDBPassword(ctx context.Context, id string) (done bool, err error) {
	d, err := s.store.DatabaseByID(ctx, id)
	if err != nil {
		return isNotFound(err), err
	}
	sealed, err := s.store.DatabasePasswordPending(ctx, id)
	if err != nil {
		return false, err
	}
	if sealed == "" || d.Status == "deleting" {
		return true, nil
	}
	pw, err := s.sealer.Open(sealed)
	if err != nil {
		return true, err
	}
	_, err = s.queueJobMeta(ctx, nil, d.SiteID, spec.ActionDBPassword, "Reset password of "+d.Username, id,
		spec.Database{Engine: d.Engine, Name: d.Name, User: d.Username, Password: pw}, map[string]any{"retry": true})
	return err == nil, err
}

// showDatabasePassword reveals a stored password on request; every view is audited.
func (s *Server) showDatabasePassword(w http.ResponseWriter, r *http.Request) {
	rec, ok := s.loadDatabase(w, r)
	if !ok {
		return
	}
	sealed, err := s.store.DatabasePassword(r.Context(), rec.ID)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	if sealed == "" {
		writeErr(w, 404, "the panel does not hold this password: reset it to save a new one")
		return
	}
	pw, err := s.sealer.Open(sealed)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	s.audit(r, "database.password_viewed", rec.Engine+" "+rec.Username)
	writeJSON(w, 200, map[string]string{"password": pw})
}

func (s *Server) deleteDatabase(w http.ResponseWriter, r *http.Request) {
	rec, ok := s.loadDatabase(w, r)
	if !ok {
		return
	}
	job, err := s.queueDBDelete(r.Context(), actorID(r), rec)
	if err != nil {
		jobErr(w, r, err)
		return
	}
	s.audit(r, "database.delete_requested", rec.Engine+" "+rec.Name)
	writeJSON(w, 202, job)
}

const dbGrantsFixedKey = "dbgrants.fixed"

// fixDBGrants narrows, once, the MySQL grants of databases created before 0.28.0, which also
// matched databases with similar names. A failed try is repeated on the next connection.
func (s *Server) fixDBGrants(ctx context.Context) {
	kv, err := s.store.Settings(ctx)
	if err != nil || kv[dbGrantsFixedKey] != "" {
		return
	}
	list, err := s.store.ListDatabases(ctx, nil)
	if err != nil {
		return
	}
	var g spec.DBGrants
	for _, d := range list {
		if d.Engine == "mysql" && strings.Contains(d.Name, "_") {
			g.Databases = append(g.Databases, spec.DBGrant{Name: d.Name, User: d.Username})
		}
	}
	if len(g.Databases) == 0 {
		_ = s.store.SetSettings(ctx, map[string]string{dbGrantsFixedKey: "1"})
		return
	}
	if _, err := s.queueJob(ctx, nil, nil, spec.ActionDBGrants, "Limit database users to their own database", "", g); err != nil {
		slog.Warn("narrow database grants", "err", err)
	}
}

// queueDBDelete starts dropping a database and its user and marks the record as deleting.
func (s *Server) queueDBDelete(ctx context.Context, actor *string, rec *store.Database) (*store.Job, error) {
	d := spec.Database{Engine: rec.Engine, Name: rec.Name, User: rec.Username}
	// Marked first: the job may finish before this returns.
	if err := s.store.SetDatabaseStatus(ctx, rec.ID, "deleting"); err != nil {
		return nil, err
	}
	if err := s.store.KeepDatabaseLogin(ctx, rec.ID); err != nil {
		slog.Warn("keep the login of a deleted database", "db", rec.Name, "err", err)
	}
	job, err := s.queueJob(ctx, actor, rec.SiteID, spec.ActionDBDelete, "Delete database "+rec.Name, rec.ID, d)
	if err != nil {
		_ = s.store.SetDatabaseStatus(context.WithoutCancel(ctx), rec.ID, rec.Status)
		return nil, err
	}
	return job, nil
}

// Cron

func (s *Server) listCrons(w http.ResponseWriter, r *http.Request) {
	ids, err := s.allowedSites(r.Context(), userFrom(r.Context()))
	if err != nil {
		internalErr(w, r, err)
		return
	}
	list, err := s.store.ListCrons(r.Context(), ids)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	writeJSON(w, 200, list)
}

func (s *Server) loadCron(w http.ResponseWriter, r *http.Request) (*store.Cron, bool) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, 404, "cron job not found")
		return nil, false
	}
	c, err := s.store.CronByID(r.Context(), id)
	if err != nil || (!userCanCreateSites(r) && (c.SiteID == nil || !s.canAccessSite(r.Context(), userFrom(r.Context()), *c.SiteID))) {
		writeErr(w, 404, "cron job not found")
		return nil, false
	}
	return c, true
}

func (s *Server) saveCron(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name     string  `json:"name"`
		SiteID   *string `json:"site_id"`
		Schedule string  `json:"schedule"`
		Command  string  `json:"command"`
		Enabled  bool    `json:"enabled"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	c := &store.Cron{}
	if r.PathValue("id") != "" {
		var ok bool
		if c, ok = s.loadCron(w, r); !ok {
			return
		}
	}
	in.Name, in.Schedule, in.Command = strings.TrimSpace(in.Name), strings.Join(strings.Fields(in.Schedule), " "), strings.TrimSpace(in.Command)
	if !nameRe.MatchString(in.Name) {
		writeErr(w, 422, "name must be 1-64 letters, digits, spaces or . _ ( ) -")
		return
	}
	site, err := s.requireSiteAccess(r, in.SiteID)
	if err != nil {
		writeErr(w, 422, err.Error())
		return
	}
	sc := spec.Cron{ID: c.ID, Schedule: in.Schedule, Command: in.Command}
	if sc.ID == "" {
		sc.ID = store.NewID() // not assigned yet; only for validation
	}
	if site != nil {
		sc.SiteID, sc.SiteDomain, sc.SiteUser, sc.SiteFlat = site.ID, site.Domain, site.SysUser, site.Flat
	}
	if err := sc.Validate(); err != nil {
		writeErr(w, 422, err.Error())
		return
	}
	c.Name, c.SiteID, c.Schedule, c.Command, c.Enabled = in.Name, in.SiteID, in.Schedule, in.Command, in.Enabled
	if err := s.store.SaveCron(r.Context(), c); err != nil {
		internalErr(w, r, err)
		return
	}
	s.audit(r, "cron.saved", c.Name)
	s.syncCron(r.Context(), actorID(r))
	writeJSON(w, 200, c)
}

func (s *Server) deleteCron(w http.ResponseWriter, r *http.Request) {
	c, ok := s.loadCron(w, r)
	if !ok {
		return
	}
	if err := s.store.DeleteCron(r.Context(), c.ID); err != nil {
		internalErr(w, r, err)
		return
	}
	s.audit(r, "cron.deleted", c.Name)
	s.syncCron(r.Context(), actorID(r))
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) runCron(w http.ResponseWriter, r *http.Request) {
	c, ok := s.loadCron(w, r)
	if !ok {
		return
	}
	job, err := s.queueJobOnce(r.Context(), actorID(r), c.SiteID, spec.ActionCronRun, "Run cron job "+c.Name, c.ID, cronSpec(c, s.cronRuntimes(r.Context(), c, nil)), nil)
	if err != nil {
		jobErr(w, r, err)
		return
	}
	s.audit(r, "cron.run", c.Name)
	writeJSON(w, 202, job)
}

func cronSpec(c *store.Cron, rt spec.Runtimes) spec.Cron {
	sc := spec.Cron{ID: c.ID, Schedule: c.Schedule, Command: c.Command, Enabled: c.Enabled, SiteDomain: c.SiteDomain, SiteUser: c.SiteUser, SiteFlat: c.SiteFlat, Runtimes: rt}
	if c.SiteID != nil {
		sc.SiteID = *c.SiteID
	}
	return sc
}

// cronRuntimes are the runtime versions of a job: its website's, or the defaults for root
// jobs. sites, when given, saves a lookup per job.
func (s *Server) cronRuntimes(ctx context.Context, c *store.Cron, sites map[string]*store.Site) spec.Runtimes {
	if c.SiteID == nil {
		return s.runtimesFor(nil)
	}
	x := sites[*c.SiteID]
	if x == nil {
		var err error
		if x, err = s.store.SiteByID(ctx, *c.SiteID); err != nil {
			return s.runtimesFor(nil)
		}
	}
	return s.runtimesFor(x)
}

// syncCron pushes the full list to the agent, which rewrites /etc/cron.d/kitepanel.
// When the agent is offline it is synced again on the next connection.
func (s *Server) syncCron(ctx context.Context, userID *string) {
	list, err := s.store.ListCrons(ctx, nil)
	if err != nil {
		slog.Error("list crons", "err", err)
		return
	}
	sites := map[string]*store.Site{}
	if all, err := s.store.ListSites(ctx, nil); err == nil {
		for _, x := range all {
			sites[x.ID] = x
		}
	}
	entries := make([]spec.Cron, 0, len(list))
	for _, c := range list {
		entries = append(entries, cronSpec(c, s.cronRuntimes(ctx, c, sites)))
	}
	if _, err := s.queueJob(context.WithoutCancel(ctx), userID, nil, spec.ActionCronSync, "Update cron schedule", "", spec.CronSync{Entries: entries}); err != nil {
		s.cronDirty.Store(true)
		slog.Warn("cron sync deferred", "err", err)
		return
	}
	s.cronDirty.Store(false)
}

// Terminal

const terminalIdle = 30 * time.Minute

// terminalWS bridges the browser (xterm.js) and a root shell on the agent.
// Browser → server: binary frames are keystrokes, text frames "cols,rows" resize.
// terminalTarget reads where the shell starts: ?site=<id>[&as=site] (the website folder,
// optionally as the website's own user) or ?path=/abs/folder.
func (s *Server) terminalTarget(r *http.Request) (protocol.TermOpen, string, error) {
	q := r.URL.Query()
	if id := q.Get("site"); id != "" {
		x, err := s.store.SiteByID(r.Context(), id)
		if err != nil {
			return protocol.TermOpen{}, "", errors.New("website not found")
		}
		o := protocol.TermOpen{Dir: spec.SiteBase(x.Domain), Runtimes: s.runtimesFor(x)}
		if sub := strings.Trim(q.Get("sub"), "/"); sub != "" {
			if path.Clean("/"+sub) != "/"+sub || strings.ContainsAny(sub, "\x00\n") || len(sub) > 4096 {
				return protocol.TermOpen{}, "", errors.New("invalid folder")
			}
			o.Dir += "/" + sub
		}
		where := o.Dir + " as root"
		if q.Get("as") == "site" {
			o.RunAs = x.SysUser
			where = o.Dir + " as " + o.RunAs
		}
		return o, where, nil
	}
	if p := q.Get("path"); p != "" {
		if !strings.HasPrefix(p, "/") || path.Clean(p) != p || len(p) > 4096 || strings.ContainsAny(p, "\x00\n") {
			return protocol.TermOpen{}, "", errors.New("invalid folder")
		}
		return protocol.TermOpen{Dir: p, Runtimes: s.runtimesFor(nil)}, p, nil
	}
	return protocol.TermOpen{Runtimes: s.runtimesFor(nil)}, "", nil
}

func (s *Server) terminalWS(w http.ResponseWriter, r *http.Request) {
	open, where, err := s.terminalTarget(r)
	if err != nil {
		writeErr(w, 422, err.Error())
		return
	}
	sv, err := s.onlineHost(r.Context())
	if err != nil {
		jobErr(w, r, err)
		return
	}
	opts := &websocket.AcceptOptions{}
	if s.cfg.DevCORS != "" {
		opts.OriginPatterns = []string{strings.TrimPrefix(strings.TrimPrefix(s.cfg.DevCORS, "http://"), "https://")}
	}
	conn, err := websocket.Accept(w, r, opts)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(64 * 1024)
	session := randomPassword() + randomPassword()
	cols, rows := 80, 24
	open.Session, open.Cols, open.Rows = session, cols, rows
	sink, err := s.hub.OpenTerminal(sv.ID, open)
	if err != nil {
		conn.Close(websocket.StatusTryAgainLater, "agent offline")
		return
	}
	defer s.hub.CloseTerminal(session)
	s.audit(r, "terminal.opened", where)

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	// Signing out, revoking the session or disabling the user closes the shell.
	sessHash, _ := r.Context().Value(ctxSessionHash).(string)
	watch := &hub.Client{UserID: userFrom(r.Context()).ID, Session: sessHash, Silent: true, Close: cancel}
	s.hub.AddClient(watch)
	defer s.hub.RemoveClient(watch)
	activity := make(chan struct{}, 1)
	go func() {
		defer cancel()
		for {
			typ, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			select {
			case activity <- struct{}{}:
			default:
			}
			if typ == websocket.MessageBinary {
				s.hub.TerminalInput(session, data)
				continue
			}
			var c, rr int
			if n, _ := sscanSize(string(data), &c, &rr); n == 2 {
				s.hub.TerminalResize(session, c, rr)
			}
		}
	}()
	idle := time.NewTimer(terminalIdle)
	defer idle.Stop()
	check := time.NewTicker(touchEvery)
	defer check.Stop()
	used := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-sink.Done:
			conn.Close(websocket.StatusNormalClosure, "shell exited")
			return
		case <-activity:
			idle.Reset(terminalIdle)
			used = true
		case <-check.C:
			if !s.sessionLive(ctx, sessHash) {
				conn.Close(websocket.StatusPolicyViolation, "session expired")
				return
			}
			if used { // typing counts as activity of the session
				_ = s.store.TouchSession(ctx, sessHash)
				used = false
			}
		case <-idle.C:
			conn.Close(websocket.StatusNormalClosure, "idle timeout")
			return
		case b := <-sink.Out:
			wctx, c := context.WithTimeout(ctx, 10*time.Second)
			err := conn.Write(wctx, websocket.MessageBinary, b)
			c()
			if err != nil {
				return
			}
		}
	}
}

// sscanSize parses "cols,rows".
func sscanSize(s string, cols, rows *int) (int, error) {
	a, b, ok := strings.Cut(s, ",")
	if !ok {
		return 0, errors.New("bad size")
	}
	x, err1 := atoiSmall(a)
	y, err2 := atoiSmall(b)
	if err1 != nil || err2 != nil {
		return 0, errors.New("bad size")
	}
	*cols, *rows = x, y
	return 2, nil
}

func atoiSmall(s string) (int, error) {
	if len(s) == 0 || len(s) > 4 {
		return 0, errors.New("bad number")
	}
	n := 0
	for _, ch := range s {
		if ch < '0' || ch > '9' {
			return 0, errors.New("bad number")
		}
		n = n*10 + int(ch-'0')
	}
	return n, nil
}
