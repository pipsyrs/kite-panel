package api

import (
	"cmp"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kitepanel/kitepanel/internal/hub"
	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/store"
	"github.com/kitepanel/kitepanel/internal/vulndb"
)

// Weaknesses of the websites: the agent lists the software of each one and risky files; known
// vulnerabilities are looked up online only if the owner turned that on.

const siteChecksEvery = 24 * time.Hour

type siteIssue struct {
	Key     string `json:"key"`
	Kind    string `json:"kind"` // vulnerable | outdated | debug | writable | exposed | phpinfo | adminer
	Level   string `json:"level"`
	Name    string `json:"name,omitempty"`
	Version string `json:"version,omitempty"`
	Fixed   string `json:"fixed,omitempty"`
	Ref     string `json:"ref,omitempty"` // CVE or advisory
	URL     string `json:"url,omitempty"`
	Text    string `json:"text,omitempty"`
	Path    string `json:"path,omitempty"`
	Ignored bool   `json:"ignored"`
}

// siteReport is stored per website.
type siteReport struct {
	Software []siteSoft  `json:"software"`
	Packages int         `json:"packages"` // Composer packages, not listed one by one
	Issues   []siteIssue `json:"issues"`
	Partial  bool        `json:"partial"`
	Online   bool        `json:"online"` // known vulnerabilities were looked up
	Failed   bool        `json:"failed"` // some lookups did not work
}

type siteSoft struct {
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	Version string `json:"version"`
}

type siteCheckState struct {
	mu      sync.Mutex
	running bool
	done    int
	total   int
}

var vulnDB = vulndb.New()

func (s *Server) siteChecksDue(ctx context.Context) bool {
	sites, err := s.store.ListSites(ctx, nil)
	if err != nil {
		return false
	}
	have, err := s.store.ListSiteSoftware(ctx)
	return err == nil && slices.ContainsFunc(sites, func(x *store.Site) bool {
		return x.Status == "active" && time.Since(time.Unix(have[x.ID].CheckedAt, 0)) > siteChecksEvery
	})
}

// startSiteChecks checks every website in the background, one after another.
func (s *Server) startSiteChecks(ctx context.Context) bool {
	x := &s.sec.sites
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.running {
		return false
	}
	sites, err := s.store.ListSites(ctx, nil)
	if err != nil {
		return false
	}
	x.running, x.done, x.total = true, 0, len(sites)
	go func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Hour)
		defer cancel()
		online := s.secSettings(ctx).Online
		for _, site := range sites {
			if ctx.Err() == nil {
				if err := s.readSite(ctx, site, online); err != nil {
					slog.Warn("website check", "site", site.Domain, "err", err)
				}
			}
			x.mu.Lock()
			x.done++
			x.mu.Unlock()
		}
		x.mu.Lock()
		x.running = false
		x.mu.Unlock()
		s.hub.Broadcast(hub.Event{Type: "security.sites", AdminOnly: true})
	}()
	return true
}

func (s *Server) readSite(ctx context.Context, site *store.Site, online bool) error {
	sv, err := s.onlineHost(ctx)
	if err != nil {
		return err
	}
	raw, _ := json.Marshal(map[string]any{"doc_root": site.DocRoot})
	res, err := s.hub.Request(ctx, sv.ID, protocol.Request{Kind: protocol.ReqSecuritySite, Domain: site.Domain, Params: raw})
	if err != nil {
		return err
	}
	if res.Error != "" {
		return conflict(res.Error)
	}
	var soft protocol.SiteSoftware
	if err := json.Unmarshal(res.Data, &soft); err != nil {
		return err
	}
	rep := buildSiteReport(ctx, soft, online, vulnDB)
	data, _ := json.Marshal(rep)
	return s.store.SaveSiteSoftware(ctx, site.ID, string(data))
}

type vulnSource interface {
	Lookup(ctx context.Context, items []protocol.SoftItem) ([]vulndb.Vuln, error)
}

func buildSiteReport(ctx context.Context, soft protocol.SiteSoftware, online bool, db vulnSource) siteReport {
	rep := siteReport{Software: []siteSoft{}, Issues: []siteIssue{}, Partial: soft.Partial, Online: online}
	for _, i := range soft.Items {
		if i.Kind == "composer" && i.Name != "laravel/framework" {
			rep.Packages++
			continue
		}
		rep.Software = append(rep.Software, siteSoft{i.Kind, cmp.Or(i.Title, i.Name), i.Version})
	}
	for _, i := range soft.Issues {
		rep.Issues = append(rep.Issues, siteIssue{Key: i.Kind + ":" + i.Path, Kind: i.Kind, Level: i.Level, Path: i.Path})
	}
	if online {
		vulns, err := db.Lookup(ctx, soft.Items)
		rep.Failed = err != nil
		if err != nil {
			slog.Warn("vulnerability lookup", "err", err)
		}
		for _, v := range vulns {
			kind := "vulnerable"
			if v.Outdated {
				kind = "outdated"
			}
			rep.Issues = append(rep.Issues, siteIssue{Key: v.Item.Name + "@" + v.Item.Version + ":" + v.ID, Kind: kind, Level: v.Level, Name: cmp.Or(v.Item.Title, v.Item.Name), Version: v.Item.Version,
				Fixed: v.Fixed, Ref: v.ID, URL: v.URL, Text: v.Text, Path: v.Item.Path})
		}
	}
	for i := range rep.Issues {
		rep.Issues[i].Key = issueKey(rep.Issues[i].Key)
	}
	slices.SortStableFunc(rep.Issues, func(a, b siteIssue) int {
		return cmp.Or(riskWeight[b.Level]-riskWeight[a.Level], strings.Compare(a.Name, b.Name))
	})
	return rep
}

// issueKey keeps the characters an ignored risk may have in its id.
func issueKey(s string) string {
	s = strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("@:._/+ -", r) {
			return r
		}
		return '_'
	}, s)
	return truncate(s, 300)
}

type siteRiskOut struct {
	SiteID    string `json:"site_id"`
	Domain    string `json:"domain"`
	CheckedAt int64  `json:"checked_at"` // 0 = not yet
	siteReport
}

func (s *Server) siteRiskList(ctx context.Context, sites []*store.Site) ([]siteRiskOut, error) {
	have, err := s.store.ListSiteSoftware(ctx)
	if err != nil {
		return nil, err
	}
	ignored, err := s.store.IgnoredRisks(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]siteRiskOut, 0, len(sites))
	for _, x := range sites {
		o := siteRiskOut{SiteID: x.ID, Domain: x.Domain, siteReport: siteReport{Software: []siteSoft{}, Issues: []siteIssue{}}}
		if d, ok := have[x.ID]; ok && json.Unmarshal([]byte(d.Data), &o.siteReport) == nil {
			o.CheckedAt = d.CheckedAt
			for i, v := range o.Issues {
				_, o.Issues[i].Ignored = ignored["site:"+x.ID+":"+v.Key]
			}
		}
		out = append(out, o)
	}
	return out, nil
}

// siteIssueSummary names the websites with open issues and the worst level.
func (s *Server) siteIssueSummary(ctx context.Context, sites []*store.Site) (domains []string, level string, err error) {
	list, err := s.siteRiskList(ctx, sites)
	if err != nil {
		return nil, "", err
	}
	for _, x := range list {
		bad := false
		for _, i := range x.Issues {
			if i.Ignored {
				continue
			}
			bad = true
			if riskWeight[i.Level] > riskWeight[level] {
				level = i.Level
			}
		}
		if bad {
			domains = append(domains, x.Domain)
		}
	}
	return domains, level, nil
}

func (s *Server) siteRisks(w http.ResponseWriter, r *http.Request) {
	sites, err := s.store.ListSites(r.Context(), nil)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	list, err := s.siteRiskList(r.Context(), sites)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	x := &s.sec.sites
	x.mu.Lock()
	defer x.mu.Unlock()
	writeJSON(w, 200, map[string]any{"sites": list, "running": x.running, "done": x.done, "total": x.total, "online": s.secSettings(r.Context()).Online})
}

func (s *Server) siteRisksScan(w http.ResponseWriter, r *http.Request) {
	if _, err := s.onlineHost(r.Context()); err != nil {
		jobErr(w, r, err)
		return
	}
	if !s.startSiteChecks(r.Context()) {
		writeErr(w, 409, "a check is already running")
		return
	}
	s.audit(r, "security.sites_checked", "")
	writeJSON(w, 202, map[string]any{"ok": true})
}
