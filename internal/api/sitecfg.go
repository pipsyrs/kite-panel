package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
	"github.com/kitepanel/kitepanel/internal/store"
)

// Error pages and an admin's own nginx config for one website.

func (s *Server) getErrorPages(w http.ResponseWriter, r *http.Request) {
	x, ok := s.loadSite(w, r)
	if !ok {
		return
	}
	defaults := map[string]string{}
	for _, c := range spec.ErrorCodes {
		defaults[strconv.Itoa(c)] = spec.DefaultErrorPage(c)
	}
	pages := x.ErrorHTML
	if pages == nil {
		pages = map[string]string{}
	}
	writeJSON(w, 200, map[string]any{"mode": x.ErrorPages, "pages": pages, "defaults": defaults, "codes": spec.ErrorCodes})
}

func (s *Server) putErrorPages(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Mode  string            `json:"mode"`
		Pages map[string]string `json:"pages"`
	}
	if !readJSONLimit(w, r, &in, 1<<20) {
		return
	}
	x, ok := s.loadSiteForChange(w, r)
	if !ok {
		return
	}
	x.ErrorPages, x.ErrorHTML = in.Mode, in.Pages
	sp := siteSpec(x)
	sp.Normalize()
	if err := sp.Validate(); err != nil {
		writeErr(w, 422, err.Error())
		return
	}
	// A page equal to the default is not stored: it follows future default updates.
	for c, body := range sp.ErrorHTML {
		if body == spec.DefaultErrorPage(atoiOr0(c)) {
			delete(sp.ErrorHTML, c)
		}
	}
	if err := s.store.SetSiteErrorPages(r.Context(), x.ID, sp.ErrorPages, sp.ErrorHTML); err != nil {
		internalErr(w, r, err)
		return
	}
	x.ErrorPages, x.ErrorHTML = sp.ErrorPages, sp.ErrorHTML
	s.applySite(w, r, x, "site.error_pages", sp.ErrorPages)
}

// getNginx returns the config on the server and whether it is the admin's own.
func (s *Server) getNginx(w http.ResponseWriter, r *http.Request) {
	x, ok := s.loadSite(w, r)
	if !ok {
		return
	}
	sv, err := s.onlineHost(r.Context())
	if err != nil {
		jobErr(w, r, err)
		return
	}
	res, err := s.hub.Request(r.Context(), sv.ID, protocol.Request{Kind: protocol.ReqSiteVhost, Domain: x.Domain})
	if err != nil || res.Error != "" {
		writeErr(w, 502, "could not read the config from the server agent")
		return
	}
	var out struct {
		Text string `json:"text"`
	}
	_ = json.Unmarshal(res.Data, &out)
	writeJSON(w, 200, map[string]any{"custom": x.NginxConf != "", "config": out.Text})
}

// putNginx saves an admin's own config ("" or reset: back to the generated one). The agent
// tests it with nginx -t and keeps the previous file if the test fails.
func (s *Server) putNginx(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Config string `json:"config"`
		Reset  bool   `json:"reset"`
	}
	if !readJSONLimit(w, r, &in, 1<<20) {
		return
	}
	x, ok := s.loadSiteForChange(w, r)
	if !ok {
		return
	}
	conf := strings.ReplaceAll(in.Config, "\r\n", "\n")
	if in.Reset {
		conf = ""
	} else if strings.TrimSpace(conf) == "" {
		writeErr(w, 422, "the config is empty")
		return
	}
	x.NginxConf = conf
	sp := siteSpec(x)
	sp.Normalize()
	if err := sp.Validate(); err != nil {
		writeErr(w, 422, err.Error())
		return
	}
	if err := s.store.SetSiteNginx(r.Context(), x.ID, conf); err != nil {
		internalErr(w, r, err)
		return
	}
	detail := "custom"
	if conf == "" {
		detail = "reset"
	}
	s.applySite(w, r, x, "site.nginx", detail)
}

// getSnippet returns the nginx directives added to the website's generated server blocks.
func (s *Server) getSnippet(w http.ResponseWriter, r *http.Request) {
	if x, ok := s.loadSite(w, r); ok {
		writeJSON(w, 200, map[string]any{"snippet": x.NginxSnippet, "custom": x.NginxConf != "", "path": spec.SnippetDir + "/" + x.Domain + ".conf"})
	}
}

// putSnippet saves them ("" removes them). The agent tests the result with nginx -t and keeps
// the previous snippet if the test fails.
func (s *Server) putSnippet(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Snippet string `json:"snippet"`
	}
	if !readJSONLimit(w, r, &in, 128<<10) {
		return
	}
	x, ok := s.loadSiteForChange(w, r)
	if !ok {
		return
	}
	snippet := strings.TrimSpace(strings.ReplaceAll(in.Snippet, "\r\n", "\n"))
	if err := spec.ValidNginxSnippet(snippet); err != nil {
		writeErr(w, 422, err.Error())
		return
	}
	x.NginxSnippet = snippet
	sp := siteSpec(x)
	sp.Normalize()
	if err := sp.Validate(); err != nil {
		writeErr(w, 422, err.Error())
		return
	}
	if err := s.store.SetSiteSnippet(r.Context(), x.ID, snippet); err != nil {
		internalErr(w, r, err)
		return
	}
	s.applySite(w, r, x, "site.nginx_snippet", map[bool]string{true: "saved", false: "removed"}[snippet != ""])
}

// applySite queues a site.apply job for a stored change and answers with it.
func (s *Server) applySite(w http.ResponseWriter, r *http.Request, x *store.Site, action, detail string) {
	job, err := s.queueJob(r.Context(), actorID(r), &x.ID, spec.ActionSiteApply, "Update website "+x.Domain, "", siteSpec(x))
	if err != nil {
		_ = s.store.SetSiteStatus(r.Context(), x.ID, "error")
		jobErr(w, r, err)
		return
	}
	s.audit(r, action, x.Domain+" "+detail)
	writeJSON(w, 200, map[string]any{"job": job})
}

func atoiOr0(s string) int { n, _ := strconv.Atoi(s); return n }
