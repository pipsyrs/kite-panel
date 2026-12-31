package api

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/secure"
	"github.com/kitepanel/kitepanel/internal/spec"
	"github.com/kitepanel/kitepanel/internal/store"
)

// Migration from a cPanel server over SSH. The login is kept in memory only, for the user who
// typed it, until the page is left or an hour has passed.

const (
	cpanelKeep = time.Hour
	cpanelMax  = 20
)

type cpanelSession struct {
	user     string
	login    spec.CpanelLogin
	accounts []spec.CpanelAccount
	scans    map[string]*spec.CpanelScan
	until    time.Time
}

type cpanelSessions struct {
	mu sync.Mutex
	by map[string]*cpanelSession
}

func (c *cpanelSessions) add(x *cpanelSession) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.by == nil {
		c.by = map[string]*cpanelSession{}
	}
	oldest := ""
	for id, o := range c.by {
		if time.Now().After(o.until) {
			delete(c.by, id)
		} else if oldest == "" || o.until.Before(c.by[oldest].until) {
			oldest = id
		}
	}
	if len(c.by) >= cpanelMax {
		delete(c.by, oldest)
	}
	id := secure.Token(24)
	x.until = time.Now().Add(cpanelKeep)
	c.by[id] = x
	time.AfterFunc(cpanelKeep, func() { c.drop(id, x.user) }) // the password does not stay longer
	return id
}

func (c *cpanelSessions) drop(id, user string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if x := c.by[id]; x != nil && x.user == user {
		delete(c.by, id)
	}
}

// get is the login and, once it was read, what the account holds.
func (c *cpanelSessions) get(id, user, account string) (spec.CpanelLogin, *spec.CpanelScan, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	x := c.by[id]
	if x == nil || x.user != user || time.Now().After(x.until) || !slices.ContainsFunc(x.accounts, func(a spec.CpanelAccount) bool { return a.User == account }) {
		return spec.CpanelLogin{}, nil, false
	}
	return x.login, x.scans[account], true
}

func (c *cpanelSessions) keep(id string, scan *spec.CpanelScan) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if x := c.by[id]; x != nil {
		x.scans[scan.Account] = scan
	}
}

func (s *Server) askCpanel(ctx context.Context, op string, l spec.CpanelLogin, account string, out any) (int, string) {
	data, code, msg := s.agentFS(ctx, protocol.ReqCpanel, map[string]any{"op": op, "login": l, "account": account})
	if code != 0 {
		return code, msg
	}
	if json.Unmarshal(data, out) != nil {
		return 502, "unexpected answer from the agent"
	}
	return 0, ""
}

// connectCpanel answers with the server's host key first; asked again with the key the admin
// confirmed, it signs in and lists the accounts.
func (s *Server) connectCpanel(w http.ResponseWriter, r *http.Request) {
	var l spec.CpanelLogin
	if !readJSON(w, r, &l) {
		return
	}
	if err := l.Validate(); err != nil {
		writeErr(w, 422, err.Error())
		return
	}
	if l.HostKey == "" {
		probe := l
		probe.Password, probe.Key = "-", "" // the login is not needed to read the key
		var out struct {
			HostKey string `json:"host_key"`
		}
		if code, msg := s.askCpanel(r.Context(), "hostkey", probe, "", &out); code != 0 {
			writeErr(w, code, msg)
			return
		}
		writeJSON(w, 200, map[string]string{"host_key": out.HostKey})
		return
	}
	accounts := []spec.CpanelAccount{}
	if code, msg := s.askCpanel(r.Context(), "accounts", l, "", &accounts); code != 0 {
		writeErr(w, code, msg)
		return
	}
	id := s.cpanel.add(&cpanelSession{user: userFrom(r.Context()).ID, login: l, accounts: accounts, scans: map[string]*spec.CpanelScan{}})
	s.audit(r, "cpanel.connected", l.User+"@"+l.Host)
	writeJSON(w, 201, map[string]any{"session": id, "accounts": accounts})
}

func (s *Server) closeCpanel(w http.ResponseWriter, r *http.Request) {
	s.cpanel.drop(r.PathValue("session"), userFrom(r.Context()).ID)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) cpanelLogin(w http.ResponseWriter, r *http.Request) (spec.CpanelLogin, *spec.CpanelScan, bool) {
	l, scan, ok := s.cpanel.get(r.PathValue("session"), userFrom(r.Context()).ID, r.PathValue("account"))
	if !ok {
		writeErr(w, 404, "the connection to the cPanel server has ended: connect again")
	}
	return l, scan, ok
}

// scanCpanel reads what an account holds, with the domains that already have a website here.
func (s *Server) scanCpanel(w http.ResponseWriter, r *http.Request) {
	l, scan, ok := s.cpanelLogin(w, r)
	if !ok {
		return
	}
	if scan == nil || r.URL.Query().Has("again") {
		scan = &spec.CpanelScan{}
		if code, msg := s.askCpanel(r.Context(), "scan", l, r.PathValue("account"), scan); code != 0 {
			writeErr(w, code, msg)
			return
		}
		scan.Account = r.PathValue("account")
		s.cpanel.keep(r.PathValue("session"), scan)
	}
	names := []string{}
	for _, d := range scan.Domains {
		names = append(names, d.Name)
	}
	taken, err := s.existingSites(r.Context(), names)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	out := map[string]any{"scan": scan, "existing": taken, "php": "", "mysql": false}
	if sv, ok := s.local(r.Context()); ok {
		out["php"] = newestPHP(sv)
		out["mysql"] = slices.ContainsFunc(sv.Apps, func(a store.InstalledApp) bool { return dbAppEngine[a.ID] == "mysql" })
	}
	writeJSON(w, 200, out)
}

// importCpanel creates a website (and its databases) for each chosen domain, one job each.
func (s *Server) importCpanel(w http.ResponseWriter, r *http.Request) {
	l, scan, ok := s.cpanelLogin(w, r)
	if !ok {
		return
	}
	var in struct {
		Domains   []string `json:"domains"`
		SSL       bool     `json:"ssl"`
		Databases bool     `json:"databases"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if scan == nil {
		writeErr(w, 409, "read the account first")
		return
	}
	if len(in.Domains) == 0 || len(in.Domains) > spec.MaxCpanelDomains {
		writeErr(w, 422, "choose 1–100 domains")
		return
	}
	ctx := r.Context()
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
	results := []pleskResult{}
	for _, name := range in.Domains {
		i := slices.IndexFunc(scan.Domains, func(d spec.CpanelDomain) bool { return d.Name == name })
		if i < 0 {
			results = append(results, pleskResult{Domain: name, Error: "not in this account"})
			continue
		}
		res, err := s.importCpanelDomain(r, sv, l, scan.Account, scan.Domains[i], in.SSL, in.Databases, taken)
		if err != nil {
			res.Error = err.Error()
		}
		results = append(results, res)
	}
	ok = slices.ContainsFunc(results, func(x pleskResult) bool { return x.Error == "" })
	s.audit(r, "cpanel.import", scan.Account+"@"+l.Host+": "+strconv.Itoa(len(results))+" domains")
	writeJSON(w, map[bool]int{true: 201, false: 422}[ok], map[string]any{"results": results})
}

func (s *Server) importCpanelDomain(r *http.Request, sv *store.Server, l spec.CpanelLogin, account string, d spec.CpanelDomain, ssl, withDB bool, taken map[string]bool) (pleskResult, error) {
	php := newestPHP(sv)
	if d.PHP != "" && hasApp(sv, "php", d.PHP) {
		php = d.PHP
	}
	in := siteImport{Domain: d.Name, WWWRoot: strings.Trim(d.WWWRoot, "/"), PHP: php, From: "cPanel", SSL: ssl}
	if withDB {
		for _, db := range d.Databases {
			in.Databases = append(in.Databases, spec.Database{Engine: "mysql", Name: db.Name, User: cmp.Or(db.User, db.Name)})
		}
	}
	return s.importSite(r, sv, in, taken, func(site spec.Site, dbs []spec.CloneDB) (string, any, error) {
		job := spec.CpanelImport{Login: l, Account: account, Domain: d, Site: site, SSL: ssl, Databases: dbs}
		return spec.ActionCpanelImport, &job, job.Validate()
	})
}
