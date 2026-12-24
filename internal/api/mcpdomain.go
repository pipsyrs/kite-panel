package api

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strings"

	"github.com/kitepanel/kitepanel/internal/spec"
	"github.com/kitepanel/kitepanel/internal/store"
)

// claude.ai only connects to port 443 with a trusted certificate. When the panel itself is not
// reachable like that, a website of its own passes /mcp, and nothing else, on to the panel.

const (
	mcpSiteKey    = "mcp.site" // id of that website
	mcpService    = "mcp"      // store.Site.Service when it was made for this
	mcpBlockBegin = "# KitePanel: Claude (begin)"
	mcpBlockEnd   = "# KitePanel: Claude (end)"
)

// mcpBlock is the nginx part of that website.
func (s *Server) mcpBlock() string {
	scheme := "http"
	if s.cfg.TLS {
		scheme = "https"
	}
	host, port, _ := net.SplitHostPort(s.cfg.Addr)
	if ip := net.ParseIP(host); ip == nil || ip.IsUnspecified() {
		host = "127.0.0.1"
	}
	return mcpBlockBegin + `
location = ` + mcpPath + ` {
    proxy_pass ` + scheme + `://` + net.JoinHostPort(host, port) + `;
    proxy_set_header Host $host;
    proxy_set_header X-Real-IP $remote_addr;
    proxy_read_timeout 120s;
}
` + mcpBlockEnd
}

// withMCPBlock puts the block into a snippet: over an older one, else after the user's own lines.
func withMCPBlock(snippet, block string) string {
	if a := strings.Index(snippet, mcpBlockBegin); a >= 0 {
		if n := strings.Index(snippet[a:], mcpBlockEnd); n >= 0 {
			return snippet[:a] + block + snippet[a+n+len(mcpBlockEnd):]
		}
	}
	if strings.Contains(snippet, "location = "+mcpPath+" ") { // made by hand
		return snippet
	}
	return strings.TrimSpace(snippet + "\n\n" + block)
}

// withoutMCPBlock is the snippet as the user wrote it.
func withoutMCPBlock(snippet string) string {
	a := strings.Index(snippet, mcpBlockBegin)
	b := strings.Index(snippet, mcpBlockEnd)
	if a < 0 || b < a {
		return snippet
	}
	return strings.TrimSpace(strings.TrimRight(snippet[:a], "\n") + "\n" + strings.TrimLeft(snippet[b+len(mcpBlockEnd):], "\n"))
}

// mcpClient takes the caller's address from nginx on this server, so that rate limits, allow-lists
// and the activity log do not see 127.0.0.1 for everyone.
func (s *Server) mcpClient(r *http.Request) *http.Request {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	from, real := net.ParseIP(host), net.ParseIP(r.Header.Get("X-Real-IP"))
	if s.cfg.TrustProxy || real == nil || from == nil || !from.IsLoopback() {
		return r
	}
	c := *r
	c.RemoteAddr = net.JoinHostPort(real.String(), "0")
	return &c
}

type mcpPublic struct {
	Domain       string `json:"domain"`
	URL          string `json:"url"`
	State        string `json:"state"` // preparing | ready | failed | removing
	Error        string `json:"error"`
	Own          bool   `json:"own"` // made for this, so removing it deletes the website
	SSLExpiresAt *int64 `json:"ssl_expires_at"`
}

// mcpSite is the website for claude.ai, nil when there is none.
func (s *Server) mcpSite(ctx context.Context) (*store.Site, error) {
	kv, err := s.store.Settings(ctx)
	if err != nil || kv[mcpSiteKey] == "" {
		return nil, err
	}
	x, err := s.store.SiteByID(ctx, kv[mcpSiteKey])
	if isNotFound(err) {
		return nil, nil
	}
	return x, err
}

// mcpPublicInfo describes the website for claude.ai, nil when there is none.
func (s *Server) mcpPublicInfo(ctx context.Context) (*mcpPublic, error) {
	x, err := s.mcpSite(ctx)
	if err != nil || x == nil || x.Service == "" && x.Status == "deleting" {
		return nil, err
	}
	out := &mcpPublic{Domain: x.Domain, URL: "https://" + x.Domain + mcpPath, State: "failed", Own: x.Service != "", SSLExpiresAt: x.SSLExpiresAt}
	jobs, err := s.store.ListJobs(ctx, nil, x.ID, "", false, 1)
	if err != nil {
		return nil, err
	}
	switch {
	case x.Status == "deleting" && len(jobs) > 0 && store.JobOpen(jobs[0].Status):
		out.State = "removing"
	case len(jobs) > 0 && store.JobOpen(jobs[0].Status):
		out.State = "preparing"
	case x.SSL && x.Status == "active" && x.NginxConf == "" && withMCPBlock(x.NginxSnippet, s.mcpBlock()) == x.NginxSnippet:
		out.State = "ready"
	case len(jobs) > 0 && jobs[0].Error != "":
		out.Error = jobs[0].Error
	default: // e.g. the panel's port or the website's settings changed
		out.Error = "the website is no longer set up for Claude: set it up again"
	}
	return out, nil
}

// setupMCPDomain creates the website for claude.ai, or adds Claude to an existing one, and gets
// its certificate. Safe to repeat.
func (s *Server) setupMCPDomain(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Domain string `json:"domain"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	ctx := r.Context()
	domain := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(in.Domain)), ".")
	if !spec.ValidDomain(domain) {
		writeErr(w, 422, "invalid domain")
		return
	}
	// The website tells browsers to insist on a trusted certificate for its name, on every port:
	// the panel's own certificate would lock the admin out.
	if s.selfTLS != nil && domain == strings.ToLower(requestHost(r)) {
		writeErr(w, 422, "use another name than the panel's own address, e.g. a subdomain for Claude")
		return
	}
	old, err := s.mcpSite(ctx)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	if old != nil && old.Domain == domain {
		old = nil
	}
	if old != nil && old.Service != "" {
		// Nobody would see it any more once another one takes its place.
		if now, err := s.mcpPublicInfo(ctx); err != nil {
			internalErr(w, r, err)
			return
		} else if now != nil && now.State != "failed" {
			writeErr(w, 409, "remove the current address first")
			return
		}
	}
	sv, err := s.onlineHost(ctx)
	if err != nil {
		jobErr(w, r, err)
		return
	}
	if !hasApp(sv, "certbot", "") {
		writeErr(w, 409, "SSL needs Certbot: install it from the App Store (Security) first")
		return
	}
	x, err := s.siteByName(ctx, domain)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	fresh := x == nil
	switch {
	case fresh:
		x = &store.Site{Domain: domain, Aliases: []string{}, Type: "static", Enabled: true, UploadMB: 64, DocRoot: ".", Flat: true, ForceHTTPS: true, Note: "Claude (MCP)", Service: mcpService}
		if code, err := s.checkSite(ctx, x); err != nil {
			if code == 500 {
				internalErr(w, r, err)
			} else {
				writeErr(w, code, err.Error())
			}
			return
		}
		x.ForceHTTPS = true
		if err := s.store.CreateSite(ctx, x); err != nil {
			if errors.Is(err, store.ErrConflict) {
				writeErr(w, 409, "a website with this domain already exists")
			} else {
				internalErr(w, r, err)
			}
			return
		}
	case x.Status == "deleting":
		writeErr(w, 409, errSiteDeleting)
		return
	case x.NginxConf != "":
		writeErr(w, 409, "this website uses its own nginx config: choose another domain")
		return
	default:
		s.openEnv(x)
	}
	undo := func() {
		if fresh {
			_ = s.store.DeleteSite(context.WithoutCancel(ctx), x.ID)
			if old != nil {
				_ = s.store.SetSettings(context.WithoutCancel(ctx), map[string]string{mcpSiteKey: old.ID})
			}
		}
	}

	x.NginxSnippet = withMCPBlock(x.NginxSnippet, s.mcpBlock())
	sp := siteSpec(x)
	action := spec.ActionSiteApply
	if !x.SSL {
		action, sp.SSL = spec.ActionSiteSSL, true // creates the website first
	}
	sp.Normalize()
	if err := sp.Validate(); err != nil {
		undo()
		writeErr(w, 422, err.Error())
		return
	}
	if err = s.store.SetSiteSnippet(ctx, x.ID, x.NginxSnippet); err == nil {
		err = s.store.SetSettings(ctx, map[string]string{mcpSiteKey: x.ID})
	}
	if err != nil {
		undo()
		internalErr(w, r, err)
		return
	}
	job, err := s.queueJobOnce(ctx, actorID(r), &x.ID, action, "Set up for Claude "+x.Domain, "", sp, nil)
	if err != nil {
		if !fresh {
			_ = s.store.SettleSite(ctx, x.ID, "error")
		}
		undo()
		jobErr(w, r, err)
		return
	}
	if action == spec.ActionSiteSSL {
		pendingCerts.Store(job.ID, certMode{})
	}
	s.audit(r, "mcp.domain_requested", x.Domain)
	if old != nil && old.Service != "" { // a failed one
		if _, err := s.dropMCPSite(r, old); err != nil {
			slog.Error("remove the old address for Claude", "domain", old.Domain, "err", err)
		}
	}
	writeJSON(w, 202, job)
}

// dropMCPSite deletes a website that was made for Claude, with its certificate.
func (s *Server) dropMCPSite(r *http.Request, x *store.Site) (*store.Job, error) {
	ctx := r.Context()
	if err := s.store.SetSiteStatus(ctx, x.ID, "deleting"); err != nil {
		return nil, err
	}
	job, err := s.queueJob(ctx, actorID(r), &x.ID, spec.ActionSiteDelete, "Remove from Claude "+x.Domain, "", spec.SiteDelete{Site: siteSpec(x), DeleteFiles: true})
	if err != nil {
		_ = s.store.SetSiteStatus(context.WithoutCancel(ctx), x.ID, x.Status)
	}
	return job, err
}

// removeMCPDomain undoes setupMCPDomain: it deletes the website made for Claude, or takes Claude
// out of a website that has its own use.
func (s *Server) removeMCPDomain(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	x, err := s.mcpSite(ctx)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	if x == nil {
		writeErr(w, 404, "there is no address for claude.ai")
		return
	}
	var job *store.Job
	switch {
	case x.Service != "":
		s.openEnv(x)
		job, err = s.dropMCPSite(r, x)
	case x.Status == "deleting":
		writeErr(w, 409, errSiteDeleting)
		return
	default:
		s.openEnv(x)
		before := x.NginxSnippet
		if x.NginxSnippet = withoutMCPBlock(before); x.NginxSnippet != before {
			if err = s.store.SetSiteSnippet(ctx, x.ID, x.NginxSnippet); err == nil {
				job, err = s.queueJob(ctx, actorID(r), &x.ID, spec.ActionSiteApply, "Remove from Claude "+x.Domain, "", siteSpec(x))
			}
			if err != nil {
				_ = s.store.SetSiteSnippet(context.WithoutCancel(ctx), x.ID, before)
				_ = s.store.SettleSite(context.WithoutCancel(ctx), x.ID, x.Status)
			}
		}
		if err == nil {
			err = s.store.SetSettings(ctx, map[string]string{mcpSiteKey: ""})
		}
	}
	if err != nil {
		jobErr(w, r, err)
		return
	}
	s.audit(r, "mcp.domain_removed", x.Domain)
	writeJSON(w, 202, job)
}

// siteByName finds the website that answers to a domain or alias, nil if none does.
func (s *Server) siteByName(ctx context.Context, domain string) (*store.Site, error) {
	list, err := s.store.ListSites(ctx, nil)
	if err != nil {
		return nil, err
	}
	for _, x := range list {
		if x.Domain == domain {
			return x, nil
		}
	}
	return nil, nil
}
