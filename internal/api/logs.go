package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kitepanel/kitepanel/internal/auth"
	"github.com/kitepanel/kitepanel/internal/catalog"
	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/secure"
	"github.com/kitepanel/kitepanel/internal/spec"
	"github.com/kitepanel/kitepanel/internal/store"
)

// Log scopes; the same strings are used for API keys.
const (
	ScopePanel    = "logs.panel"
	ScopeSites    = "logs.sites"
	ScopeSSH      = "logs.ssh"
	ScopeSystem   = "logs.system"
	ScopeSoftware = "logs.software"
)

var allScopes = []string{ScopePanel, ScopeSites, ScopeSSH, ScopeSystem, ScopeSoftware}

// logAccess is what the caller (a session or an API key) may read.
type logAccess struct {
	scopes map[string]bool
	sites  []string // nil = every website
	key    *store.APIKey
	user   *store.User
}

func (a *logAccess) can(scope string) bool { return a.scopes[scope] }

func (a *logAccess) site(id string) bool {
	return a.can(ScopeSites) && (a.sites == nil || slices.Contains(a.sites, id))
}

const ctxAPIKey ctxKey = 100

// accessFor derives log access from the API key in the context, or else from the session user.
func (s *Server) accessFor(r *http.Request) (*logAccess, error) {
	if a, ok := r.Context().Value(ctxAPIKey).(*logAccess); ok {
		return a, nil
	}
	u := userFrom(r.Context())
	sites, err := s.allowedSites(r.Context(), u)
	if err != nil {
		return nil, err
	}
	a := &logAccess{scopes: map[string]bool{ScopeSites: true}, sites: sites, user: u}
	if auth.Can(u.Role, auth.PermLogsServer) {
		for _, sc := range allScopes {
			a.scopes[sc] = true
		}
	}
	if !auth.Can(u.Role, auth.PermAuditView) {
		a.scopes[ScopePanel] = false
	}
	return a, nil
}

// keyAccess intersects a key's scopes and websites with what its owner may read today,
// so demoting a user or unassigning a website takes effect on existing keys at once.
func (s *Server) keyAccess(ctx context.Context, k *store.APIKey, u *store.User) (*logAccess, error) {
	owner, err := s.accessFor((&http.Request{}).WithContext(context.WithValue(ctx, ctxUser, u)))
	if err != nil {
		return nil, err
	}
	a := &logAccess{scopes: map[string]bool{}, key: k, user: u}
	for _, sc := range k.Scopes {
		if owner.scopes[sc] {
			a.scopes[sc] = true
		}
	}
	switch {
	case k.SiteIDs == nil:
		a.sites = owner.sites
	case owner.sites == nil:
		a.sites = k.SiteIDs
	default:
		a.sites = []string{}
		for _, id := range k.SiteIDs {
			if slices.Contains(owner.sites, id) {
				a.sites = append(a.sites, id)
			}
		}
	}
	return a, nil
}

// --- API key authentication (/api/v1) ---

const apiKeyPrefix = "kpk_"

type keyRate struct {
	mu   sync.Mutex
	hits map[string][2]int64 // key id -> {minute, count}
}

func (k *keyRate) allow(id string, perMinute int64) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	m := time.Now().Unix() / 60
	h := k.hits[id]
	if h[0] != m {
		h = [2]int64{m, 0}
	}
	h[1]++
	k.hits[id] = h
	if len(k.hits) > 10000 {
		clear(k.hits)
	}
	return h[1] <= perMinute
}

var apiRate = &keyRate{hits: map[string][2]int64{}}

// tokenUser checks the bearer token (or X-API-Key) of a request: known, not expired, used from an
// allowed address, within the rate limit and of an active user. Otherwise it returns a status and message.
func (s *Server) tokenUser(w http.ResponseWriter, r *http.Request, prefix string) (*store.APIKey, *store.User, int, string) {
	ip := s.clientIP(r)
	if ok, wait := s.apiIP.Allowed(ip); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		return nil, nil, 429, "too many failed attempts"
	}
	token := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	if token == "" || token == r.Header.Get("Authorization") {
		token = strings.TrimSpace(r.Header.Get("X-API-Key"))
	}
	if !strings.HasPrefix(token, prefix) || len(token) < 20 || len(token) > 100 {
		s.apiIP.Fail(ip)
		return nil, nil, 401, "missing or invalid API key"
	}
	k, err := s.store.APIKeyByHash(r.Context(), secure.Hash(token))
	if err != nil {
		if !isNotFound(err) {
			slog.Error("read API key", "err", err)
			return nil, nil, 500, "internal error"
		}
		s.apiIP.Fail(ip)
		return nil, nil, 401, "missing or invalid API key"
	}
	if k.ExpiresAt != nil && *k.ExpiresAt <= time.Now().Unix() {
		return nil, nil, 401, "API key expired"
	}
	if k.AllowedIPs != "" && !ipAllowed(ip, k.AllowedIPs) {
		return nil, nil, 403, "this API key is not allowed from your IP address"
	}
	u, err := s.store.UserByID(r.Context(), k.UserID)
	if err != nil || u.Disabled {
		return nil, nil, 401, "the owner of this API key is disabled"
	}
	if !apiRate.allow(k.ID, 120) {
		w.Header().Set("Retry-After", "60")
		return nil, nil, 429, "rate limit: 120 requests per minute"
	}
	return k, u, 0, ""
}

func (s *Server) requireAPIKey(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		k, u, code, msg := s.tokenUser(w, r, apiKeyPrefix)
		switch {
		case code == 401 && s.settings.Get("entry_path") != "":
			writeErr(w, 404, "not found") // keep a hidden panel hidden
			return
		case code == 401 || code == 403:
			w.Header().Set("WWW-Authenticate", `Bearer realm="kitepanel"`)
			writeErr(w, code, msg)
			return
		case code != 0:
			writeErr(w, code, msg)
			return
		}
		a, err := s.keyAccess(r.Context(), k, u)
		if err != nil {
			internalErr(w, r, err)
			return
		}
		ip := s.clientIP(r)
		s.apiIP.Reset(ip)
		s.store.TouchAPIKey(context.WithoutCancel(r.Context()), k.ID, ip)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxAPIKey, a)))
	})
}

// apiMe describes the calling key.
func (s *Server) apiMe(w http.ResponseWriter, r *http.Request) {
	a, _ := s.accessFor(r)
	scopes := []string{}
	for _, sc := range allScopes {
		if a.can(sc) {
			scopes = append(scopes, sc)
		}
	}
	out := map[string]any{"name": a.key.Name, "owner": a.user.Username, "scopes": scopes, "expires_at": a.key.ExpiresAt}
	if a.can(ScopeSites) {
		sites, _ := s.userSites(r.Context(), a.sites)
		names := []string{}
		for _, x := range sites {
			names = append(names, x.Domain)
		}
		out["websites"] = names
	}
	writeJSON(w, 200, out)
}

// --- shared log handlers (session UI and /api/v1) ---

// logRoutes are described in docs/logs-api.json; a test keeps the two the same.
func (s *Server) logRoutes() map[string]http.HandlerFunc {
	return map[string]http.HandlerFunc{
		"/logs/panel":                             s.logPanel,
		"/logs/sites":                             s.logSiteList,
		"/logs/sites/{domain}/{log}":              s.logSite,
		"/logs/ssh":                               s.logSSH,
		"/logs/system":                            s.logSystemSources,
		"/logs/system/{source}":                   s.logSystem,
		"/logs/software":                          s.logSoftwareApps,
		"/logs/software/{app}/{version}":          s.logSoftwareSources,
		"/logs/software/{app}/{version}/{source}": s.logSoftware,
	}
}

func (s *Server) logGuard(w http.ResponseWriter, r *http.Request, scope string) (*logAccess, bool) {
	a, err := s.accessFor(r)
	if err != nil {
		internalErr(w, r, err)
		return nil, false
	}
	if !a.can(scope) {
		writeErr(w, 403, "not allowed to read these logs")
		return nil, false
	}
	return a, true
}

// logQuery copies the supported query-string filters.
func logQuery(r *http.Request) map[string]any {
	q := r.URL.Query()
	out := map[string]any{}
	for _, k := range []string{"q", "ip", "status", "method", "level"} {
		if v := strings.TrimSpace(q.Get(k)); v != "" {
			out[k] = truncate(v, 200)
		}
	}
	for _, k := range []string{"limit", "before", "since"} {
		if n, err := strconv.ParseInt(q.Get(k), 10, 64); err == nil && n > 0 {
			out[k] = n
		}
	}
	return out
}

// agentLog forwards a log request to the agent and writes its JSON answer.
func (s *Server) agentLog(w http.ResponseWriter, r *http.Request, kind string, p map[string]any) {
	sv, err := s.onlineHost(r.Context())
	if err != nil {
		jobErr(w, r, err)
		return
	}
	raw, _ := json.Marshal(p)
	res, err := s.hub.Request(r.Context(), sv.ID, protocol.Request{Kind: kind, Params: raw})
	switch {
	case err != nil:
		writeErr(w, 504, "the server agent did not answer")
	case res.Error != "":
		writeErr(w, 422, res.Error)
	default:
		writeRaw(w, res.Data)
	}
}

func (s *Server) logPanel(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.logGuard(w, r, ScopePanel); !ok {
		return
	}
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	page = max(page, 1)
	per, _ := strconv.Atoi(q.Get("limit"))
	if per <= 0 || per > 500 {
		per = 50
	}
	f := store.AuditFilter{Query: truncate(strings.TrimSpace(q.Get("q")), 100), User: truncate(q.Get("user"), 64), Action: truncate(q.Get("action"), 64)}
	f.Since, _ = strconv.ParseInt(q.Get("since"), 10, 64)
	f.Until, _ = strconv.ParseInt(q.Get("until"), 10, 64)
	items, total, err := s.store.ListAudit(r.Context(), f, per, (page-1)*per)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"items": items, "total": total, "page": page, "per_page": per})
}

func (s *Server) logSiteList(w http.ResponseWriter, r *http.Request) {
	a, ok := s.logGuard(w, r, ScopeSites)
	if !ok {
		return
	}
	sites, err := s.userSites(r.Context(), a.sites)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	out := []map[string]any{}
	for _, x := range sites {
		logs := []string{"access", "error", "waf"}
		if spec.RuntimeApp[x.Type] != "" || spec.WebServers[x.WebServer] != "" {
			logs = append(logs, "app")
		}
		out = append(out, map[string]any{"id": x.ID, "domain": x.Domain, "logs": logs})
	}
	writeJSON(w, 200, out)
}

func (s *Server) logSite(w http.ResponseWriter, r *http.Request) {
	a, ok := s.logGuard(w, r, ScopeSites)
	if !ok {
		return
	}
	domain := spec.NormalizeDomain(r.PathValue("domain"))
	kind := r.PathValue("log")
	if !slices.Contains([]string{"access", "error", "app", "waf"}, kind) {
		writeErr(w, 404, "unknown log")
		return
	}
	x, err := s.siteByDomain(r.Context(), domain)
	if err != nil || !a.site(x.ID) {
		writeErr(w, 404, "website not found")
		return
	}
	p := logQuery(r)
	p["domain"], p["log"] = x.Domain, kind
	s.agentLog(w, r, protocol.ReqLogSite, p)
}

func (s *Server) siteByDomain(ctx context.Context, domain string) (*store.Site, error) {
	sites, err := s.store.ListSites(ctx, nil)
	if err != nil {
		return nil, err
	}
	for _, x := range sites {
		if x.Domain == domain {
			return x, nil
		}
	}
	return nil, store.ErrNotFound
}

func (s *Server) logSSH(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.logGuard(w, r, ScopeSSH); ok {
		s.agentLog(w, r, protocol.ReqLogSSH, logQuery(r))
	}
}

func (s *Server) logSystemSources(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.logGuard(w, r, ScopeSystem); ok {
		s.agentLog(w, r, protocol.ReqLogSystemSources, nil)
	}
}

func (s *Server) logSystem(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.logGuard(w, r, ScopeSystem); ok {
		p := logQuery(r)
		p["source"] = truncate(r.PathValue("source"), 64)
		s.agentLog(w, r, protocol.ReqLogSystem, p)
	}
}

// logSoftwareApps lists installed apps whose logs can be read.
func (s *Server) logSoftwareApps(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.logGuard(w, r, ScopeSoftware); !ok {
		return
	}
	sv, ok := s.local(r.Context())
	out := []map[string]string{}
	if ok {
		for _, a := range sv.Apps {
			if app := catalog.Default.App(a.ID); app != nil {
				out = append(out, map[string]string{"app": a.ID, "version": a.Version, "name": app.Name})
			}
		}
	}
	writeJSON(w, 200, out)
}

func (s *Server) installedForLogs(w http.ResponseWriter, r *http.Request) (string, string, bool) {
	app, ver := r.PathValue("app"), r.PathValue("version")
	sv, err := s.onlineHost(r.Context())
	if err != nil {
		jobErr(w, r, err)
		return "", "", false
	}
	if !hasApp(sv, app, ver) {
		writeErr(w, 404, "app not installed")
		return "", "", false
	}
	return app, ver, true
}

func (s *Server) logSoftwareSources(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.logGuard(w, r, ScopeSoftware); !ok {
		return
	}
	if app, ver, ok := s.installedForLogs(w, r); ok {
		s.agentLog(w, r, protocol.ReqLogSoftwareSources, map[string]any{"app": app, "version": ver})
	}
}

func (s *Server) logSoftware(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.logGuard(w, r, ScopeSoftware); !ok {
		return
	}
	if app, ver, ok := s.installedForLogs(w, r); ok {
		p := logQuery(r)
		p["app"], p["version"], p["source"] = app, ver, truncate(r.PathValue("source"), 64)
		s.agentLog(w, r, protocol.ReqLogSoftware, p)
	}
}

// --- API key management (session) ---

func (s *Server) listAPIKeys(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r.Context())
	var owner string
	if !auth.AllSites(u.Role) {
		owner = u.ID
	}
	keys, err := s.store.ListAPIKeys(r.Context(), owner)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	writeJSON(w, 200, keys)
}

func (s *Server) createAPIKey(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name       string   `json:"name"`
		Scopes     []string `json:"scopes"`
		SiteIDs    []string `json:"site_ids"` // null = all accessible websites
		AllowedIPs string   `json:"allowed_ips"`
		ExpiresIn  int      `json:"expires_days"` // 0 = never
	}
	if !readJSON(w, r, &in) {
		return
	}
	u := userFrom(r.Context())
	owner, err := s.accessFor(r)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len(in.Name) > 64 {
		writeErr(w, 422, "name is required (max 64 characters)")
		return
	}
	scopes := []string{}
	for _, sc := range in.Scopes {
		if !slices.Contains(allScopes, sc) {
			writeErr(w, 422, "unknown scope "+sc)
			return
		}
		if !owner.can(sc) {
			writeErr(w, 403, "you cannot grant "+sc)
			return
		}
		if !slices.Contains(scopes, sc) {
			scopes = append(scopes, sc)
		}
	}
	if len(scopes) == 0 {
		writeErr(w, 422, "choose at least one scope")
		return
	}
	if in.SiteIDs != nil {
		if len(in.SiteIDs) == 0 && slices.Contains(scopes, ScopeSites) {
			writeErr(w, 422, "choose at least one website, or all websites")
			return
		}
		for _, id := range in.SiteIDs {
			if !owner.site(id) {
				writeErr(w, 403, "you cannot grant access to website #"+id)
				return
			}
		}
	} else if owner.sites != nil && !auth.AllSites(u.Role) {
		in.SiteIDs = owner.sites // a developer's key never widens when more sites are assigned later
	}
	ips, expires, err := keyLimits(in.AllowedIPs, in.ExpiresIn)
	if err != nil {
		writeErr(w, 422, err.Error())
		return
	}
	token := apiKeyPrefix + secure.Token(32)
	k := &store.APIKey{UserID: u.ID, Username: u.Username, Name: in.Name, Prefix: token[:12], TokenHash: secure.Hash(token),
		Scopes: scopes, SiteIDs: in.SiteIDs, AllowedIPs: ips, ExpiresAt: expires}
	if err := s.store.CreateAPIKey(r.Context(), k); err != nil {
		internalErr(w, r, err)
		return
	}
	s.audit(r, "apikey.created", k.Name+" ("+strings.Join(scopes, ",")+")")
	writeJSON(w, 201, map[string]any{"key": k, "token": token})
}

// keyLimits checks a key's IP allow-list and its days until expiry (0 = never).
func keyLimits(allowed string, days int) (string, *int64, error) {
	ips := strings.Join(strings.Fields(strings.ReplaceAll(allowed, ",", " ")), ",")
	for item := range strings.SplitSeq(ips, ",") {
		if item != "" && !validIPOrCIDR(item) {
			return "", nil, errors.New("invalid IP address or CIDR: " + truncate(item, 50))
		}
	}
	if days < 0 || days > 3650 {
		return "", nil, errors.New("expiry must be 0-3650 days")
	}
	if days == 0 {
		return ips, nil, nil
	}
	exp := time.Now().AddDate(0, 0, days).Unix()
	return ips, &exp, nil
}

func (s *Server) deleteAPIKey(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	u := userFrom(r.Context())
	k, err := s.store.APIKeyByID(r.Context(), id)
	if !ok || err != nil || (k.UserID != u.ID && !auth.AllSites(u.Role)) {
		writeErr(w, 404, "API key not found")
		return
	}
	if err := s.store.DeleteAPIKey(r.Context(), id); err != nil {
		internalErr(w, r, err)
		return
	}
	if mcpLevel(k) >= 0 {
		s.mcpStopped(k)
	}
	s.audit(r, "apikey.revoked", k.Name)
	w.WriteHeader(204)
}

func validIPOrCIDR(s string) bool {
	if _, _, err := net.ParseCIDR(s); err == nil {
		return true
	}
	return net.ParseIP(s) != nil
}
