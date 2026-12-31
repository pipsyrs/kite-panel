package api

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
	"github.com/kitepanel/kitepanel/internal/store"
)

// Database tools (phpMyAdmin / pgAdmin) are published by nginx on their own port; the
// panel keeps the port, the secret path and what was last published successfully.

const dbToolsKey = "dbtools"

type dbToolsState struct {
	PhpMyAdmin bool   `json:"phpmyadmin"`
	PgAdmin    bool   `json:"pgadmin"`
	Webmail    bool   `json:"webmail,omitempty"`
	PHP        string `json:"php,omitempty"`
	Port       int    `json:"port"`
}

type dbToolsSettings struct {
	Secret  string        `json:"secret"`
	Port    int           `json:"port"`
	PgLogin bool          `json:"pg_login"` // first pgAdmin login exists
	Active  dbToolsState  `json:"active"`
	Pending *dbToolsState `json:"pending,omitempty"`
}

var dbToolsMu sync.Mutex

func (s *Server) loadDBTools(ctx context.Context) (*dbToolsSettings, error) {
	kv, err := s.store.Settings(ctx)
	if err != nil {
		return nil, err
	}
	t := &dbToolsSettings{Port: 888}
	if raw := kv[dbToolsKey]; raw != "" {
		if err := json.Unmarshal([]byte(raw), t); err != nil {
			return nil, err
		}
	}
	return t, nil
}

func (s *Server) saveDBTools(ctx context.Context, t *dbToolsSettings) error {
	raw, err := json.Marshal(t)
	if err != nil {
		return err
	}
	return s.store.SetSettings(ctx, map[string]string{dbToolsKey: string(raw)})
}

// newestPHP returns the highest installed PHP version.
func newestPHP(sv *store.Server) string {
	best := ""
	num := func(v string) (int, int) {
		a, b, _ := strings.Cut(v, ".")
		x, _ := strconv.Atoi(a)
		y, _ := strconv.Atoi(b)
		return x, y
	}
	for _, a := range sv.Apps {
		if a.ID != "php" {
			continue
		}
		if best == "" {
			best = a.Version
			continue
		}
		x1, y1 := num(a.Version)
		x2, y2 := num(best)
		if x1 > x2 || (x1 == x2 && y1 > y2) {
			best = a.Version
		}
	}
	return best
}

func (s *Server) getDBTools(w http.ResponseWriter, r *http.Request) {
	t, err := s.loadDBTools(r.Context())
	if err != nil {
		writeErr(w, 500, "could not load settings")
		return
	}
	sv, _ := s.local(r.Context())
	has := func(id string) bool { return sv != nil && hasApp(sv, id, "") }
	tool := func(id string, active bool) map[string]any {
		out := map[string]any{"installed": has(id), "ready": has(id) && active && has("nginx")}
		if out["ready"] == true {
			out["path"] = "/" + t.Secret + "/" + map[string]string{"phpmyadmin": "phpmyadmin", "pgadmin": "pgadmin4", "roundcube": "webmail"}[id] + "/"
		}
		return out
	}
	phpOK := t.Active.PHP != "" && has("php") && slices.ContainsFunc(sv.Apps, func(a store.InstalledApp) bool { return a.ID == "php" && a.Version == t.Active.PHP })
	pma := tool("phpmyadmin", t.Active.PhpMyAdmin && phpOK)
	writeJSON(w, 200, map[string]any{
		"port": t.Active.Port, "nginx": has("nginx"), "php": has("php"), "pg_login": t.PgLogin, "mailserver": has("mailserver"),
		"phpmyadmin": pma, "pgadmin": tool("pgadmin", t.Active.PgAdmin), "webmail": tool("roundcube", t.Active.Webmail && phpOK),
	})
}

func (s *Server) setupDBTools(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Port       int    `json:"port"`
		PgEmail    string `json:"pg_email"`
		PgPassword string `json:"pg_password"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	dbToolsMu.Lock()
	defer dbToolsMu.Unlock()
	t, err := s.loadDBTools(r.Context())
	if err != nil {
		writeErr(w, 500, "could not load settings")
		return
	}
	sv, err := s.onlineHost(r.Context())
	if err != nil {
		jobErr(w, r, err)
		return
	}
	if in.Port == 0 {
		in.Port = cmp.Or(t.Port, 888) // e.g. the Mail page publishing webmail
	}
	if in.Port == s.panelPort() {
		writeErr(w, 422, "this port is used by the panel")
		return
	}
	if !hasApp(sv, "nginx", "") {
		writeErr(w, 409, "install Nginx from the App Store first")
		return
	}
	job := spec.DBTools{Port: in.Port, PhpMyAdmin: hasApp(sv, "phpmyadmin", ""), PgAdmin: hasApp(sv, "pgadmin", ""),
		Webmail: hasApp(sv, "roundcube", "") && hasApp(sv, "mailserver", "")}
	if job.PhpMyAdmin || job.Webmail {
		if job.PHP = newestPHP(sv); job.PHP == "" {
			writeErr(w, 409, "phpMyAdmin and webmail need PHP: install it from the App Store first")
			return
		}
	}
	if !job.PhpMyAdmin && !job.PgAdmin && !job.Webmail {
		writeErr(w, 409, "install phpMyAdmin, pgAdmin or Roundcube from the App Store first")
		return
	}
	if job.PgAdmin && !t.PgLogin {
		if in.PgEmail == "" {
			writeErr(w, 422, "pgAdmin needs a first login: enter an email and a password")
			return
		}
		job.PgEmail, job.PgPassword = strings.TrimSpace(in.PgEmail), in.PgPassword
	}
	if t.Secret == "" {
		t.Secret = rand.Text()[:24]
	}
	job.Secret = t.Secret
	if err := job.Validate(); err != nil {
		writeErr(w, 422, err.Error())
		return
	}
	t.Port = in.Port
	t.Pending = &dbToolsState{PhpMyAdmin: job.PhpMyAdmin, PgAdmin: job.PgAdmin, Webmail: job.Webmail, PHP: job.PHP, Port: job.Port}
	if err := s.saveDBTools(r.Context(), t); err != nil {
		writeErr(w, 500, "could not save settings")
		return
	}
	j, err := s.queueJob(r.Context(), actorID(r), nil, spec.ActionDBTools, "Publish database tools on port "+strconv.Itoa(in.Port), "", job)
	if err != nil {
		jobErr(w, r, err)
		return
	}
	s.audit(r, "dbtools.publish", "port "+strconv.Itoa(in.Port))
	writeJSON(w, 202, j)
}

// dbToolsDone promotes the pending state once the agent has published it.
func (s *Server) dbToolsDone(ctx context.Context, j *store.Job, res protocol.JobResult) {
	dbToolsMu.Lock()
	defer dbToolsMu.Unlock()
	s.syncDone(ctx, dbToolsSyncedKey, j, res)
	t, err := s.loadDBTools(ctx)
	if err != nil || t.Pending == nil {
		return
	}
	if res.OK {
		t.Active = *t.Pending
		t.PgLogin = t.PgLogin || t.Pending.PgAdmin
	}
	t.Pending = nil
	_ = s.saveDBTools(ctx, t)
}

// dbToolsPurged forgets what was published through an app that is now gone with its files.
func (s *Server) dbToolsPurged(ctx context.Context, app, version string) {
	dbToolsMu.Lock()
	defer dbToolsMu.Unlock()
	t, err := s.loadDBTools(ctx)
	if err != nil {
		return
	}
	switch app {
	case "nginx":
		t.Active = dbToolsState{}
	case "php":
		if t.Active.PHP != version {
			return
		}
		t.Active.PhpMyAdmin, t.Active.Webmail = false, false
	case "phpmyadmin":
		t.Active.PhpMyAdmin = false
	case "roundcube", "mailserver":
		t.Active.Webmail = false
	case "pgadmin":
		t.Active.PgAdmin, t.PgLogin = false, false // its logins are deleted too
	}
	_ = s.saveDBTools(ctx, t)
}

const dbToolsSyncedKey = "dbtools.synced_version"

// resyncDBTools republishes the active database tools once per panel and agent version, so a fix in
// their nginx server (such as the phpMyAdmin path) reaches servers that published them earlier.
func (s *Server) resyncDBTools(ctx context.Context) {
	dbToolsMu.Lock()
	defer dbToolsMu.Unlock()
	kv, err := s.store.Settings(ctx)
	version := s.syncVersion(ctx)
	if err != nil || kv[dbToolsSyncedKey] == version {
		return
	}
	t, err := s.loadDBTools(ctx)
	if err != nil {
		return
	}
	a := t.Active
	if t.Secret == "" || t.Pending != nil || (!a.PhpMyAdmin && !a.PgAdmin && !a.Webmail) {
		_ = s.store.SetSettings(ctx, map[string]string{dbToolsSyncedKey: version})
		return
	}
	job := spec.DBTools{Port: a.Port, Secret: t.Secret, PHP: a.PHP, PhpMyAdmin: a.PhpMyAdmin, PgAdmin: a.PgAdmin, Webmail: a.Webmail}
	if job.Validate() != nil {
		return
	}
	t.Pending = &a
	if s.saveDBTools(ctx, t) != nil {
		return
	}
	// dbToolsDone marks the version as synced once the agent has done it.
	if _, err := s.queueJobMeta(ctx, nil, nil, spec.ActionDBTools, "Publish database tools on port "+strconv.Itoa(a.Port), "", job,
		map[string]any{syncedMeta: version}); err != nil {
		t.Pending = nil
		_ = s.saveDBTools(ctx, t)
	}
}

// pmaSignOn opens phpMyAdmin signed in as a database's own user: the agent keeps the login
// behind a one-time token that expires within a minute, and the browser gets only the token.
func (s *Server) pmaSignOn(w http.ResponseWriter, r *http.Request) {
	rec, ok := s.loadDatabase(w, r)
	if !ok {
		return
	}
	if rec.Engine != "mysql" || rec.Status != "active" {
		writeErr(w, 409, "phpMyAdmin opens active MariaDB and MySQL databases only")
		return
	}
	t, err := s.loadDBTools(r.Context())
	if err != nil {
		internalErr(w, r, err)
		return
	}
	if !t.Active.PhpMyAdmin || t.Secret == "" {
		writeErr(w, 409, "phpMyAdmin is not published yet: set up web access first")
		return
	}
	sealed, err := s.store.DatabasePassword(r.Context(), rec.ID)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	if sealed == "" {
		writeErr(w, 409, "the panel does not hold this database's password: reset it first")
		return
	}
	pw, err := s.sealer.Open(sealed)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	raw := make([]byte, 32)
	_, _ = rand.Read(raw) // never fails (crypto/rand)
	token := hex.EncodeToString(raw)
	if _, code, msg := s.agentFS(r.Context(), protocol.ReqPMASSO, map[string]any{"token": token, "user": rec.Username, "password": pw, "db": rec.Name}); code != 0 {
		writeErr(w, code, msg)
		return
	}
	s.audit(r, "database.phpmyadmin", rec.Engine+" "+rec.Name)
	writeJSON(w, 200, map[string]any{"port": t.Active.Port, "path": "/" + t.Secret + "/phpmyadmin/kp-sso.php?t=" + token})
}

// getWebmail tells the Mail page whether Roundcube is installed and where it is published.
func (s *Server) getWebmail(w http.ResponseWriter, r *http.Request) {
	t, err := s.loadDBTools(r.Context())
	if err != nil {
		internalErr(w, r, err)
		return
	}
	sv, _ := s.local(r.Context())
	has := func(id string) bool { return sv != nil && hasApp(sv, id, "") }
	ready := has("roundcube") && has("nginx") && has("mailserver") && t.Active.Webmail && t.Secret != "" &&
		slices.ContainsFunc(sv.Apps, func(a store.InstalledApp) bool { return a.ID == "php" && a.Version == t.Active.PHP })
	out := map[string]any{"installed": has("roundcube"), "ready": ready, "publishing": t.Pending != nil && t.Pending.Webmail}
	if ready {
		out["port"], out["path"] = t.Active.Port, "/"+t.Secret+"/webmail/"
	}
	writeJSON(w, 200, out)
}
