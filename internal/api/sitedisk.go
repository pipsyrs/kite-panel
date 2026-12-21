package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/store"
)

// Disk usage per website: the agent counts files in the background; the panel adds the
// website's databases and compares the total with its quota.

// maxQuotaMB is 100 TB: anything larger is a typo.
const maxQuotaMB = 100 << 20

type agentDisk struct {
	Sites map[string]struct {
		Files int64 `json:"files"`
		Data  int64 `json:"data"`
		At    int64 `json:"at"`
	} `json:"sites"`
	Databases map[string]int64 `json:"databases"`
	DBAt      int64            `json:"databases_at"`
	Counting  bool             `json:"counting"`
	DiskTotal int64            `json:"disk_total"`
}

type siteDiskOut struct {
	Files     int64 `json:"files"`
	Data      int64 `json:"data"`
	Databases int64 `json:"databases"`
	Total     int64 `json:"total"`
	QuotaMB   int   `json:"quota_mb"`
	At        int64 `json:"at"` // 0 = not counted yet
}

// diskUsage asks the agent for the last counts of these websites and adds their databases.
func (s *Server) diskUsage(ctx context.Context, sites []*store.Site, refresh bool) (map[string]siteDiskOut, *agentDisk, error) {
	domains := make([]string, len(sites))
	for i, x := range sites {
		domains[i] = x.Domain
	}
	data, code, msg := s.agentFS(ctx, protocol.ReqSiteDisk, map[string]any{"domains": domains, "refresh": refresh})
	if code != 0 {
		return nil, nil, conflict(msg)
	}
	var a agentDisk
	if err := json.Unmarshal(data, &a); err != nil {
		return nil, nil, err
	}
	ids := make([]string, len(sites))
	for i, x := range sites {
		ids[i] = x.ID
	}
	dbs, err := s.store.ListDatabases(ctx, ids)
	if err != nil {
		return nil, nil, err
	}
	out := make(map[string]siteDiskOut, len(sites))
	for _, x := range sites {
		v := siteDiskOut{QuotaMB: x.DiskQuotaMB}
		if c, ok := a.Sites[x.Domain]; ok {
			v.Files, v.Data, v.At = c.Files, c.Data, c.At
		}
		for _, d := range dbs {
			if d.SiteID != nil && *d.SiteID == x.ID {
				v.Databases += a.Databases[d.Engine+":"+d.Name]
			}
		}
		v.Total = v.Files + v.Data + v.Databases
		out[x.ID] = v
	}
	return out, &a, nil
}

// sitesDisk lists the disk usage of the websites the user can see, keyed by website id.
func (s *Server) sitesDisk(w http.ResponseWriter, r *http.Request) {
	ids, err := s.allowedSites(r.Context(), userFrom(r.Context()))
	if err != nil {
		internalErr(w, r, err)
		return
	}
	sites, err := s.store.ListSites(r.Context(), ids)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	out, a, err := s.diskUsage(r.Context(), sites, r.URL.Query().Get("refresh") == "1")
	if err != nil {
		jobErr(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"sites": out, "counting": a.Counting, "disk_total": a.DiskTotal})
}

// putQuota sets a website's disk quota in MB (0 removes it).
func (s *Server) putQuota(w http.ResponseWriter, r *http.Request) {
	var in struct {
		QuotaMB int `json:"quota_mb"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	x, ok := s.loadSiteForChange(w, r)
	if !ok {
		return
	}
	if in.QuotaMB < 0 || in.QuotaMB > maxQuotaMB {
		writeErr(w, 422, "the quota must be between 0 and 100 TB")
		return
	}
	if err := s.store.SetSiteQuota(r.Context(), x.ID, in.QuotaMB); err != nil {
		internalErr(w, r, err)
		return
	}
	if in.QuotaMB == 0 {
		s.settle(r.Context(), "quota:"+x.ID)
		s.audit(r, "site.quota", x.Domain+" none")
	} else {
		s.audit(r, "site.quota", fmt.Sprintf("%s %d MB", x.Domain, in.QuotaMB))
	}
	go s.checkQuotas(context.WithoutCancel(r.Context()), s.alertRules(r.Context())) // against the new quota now
	writeJSON(w, 200, map[string]int{"quota_mb": in.QuotaMB})
}

// checkQuotas raises an alert for each website over its quota and resolves it once it is
// back under. Counts older than a day are not trusted.
func (s *Server) checkQuotas(ctx context.Context, rules alertRules) {
	sites, err := s.store.ListSites(ctx, nil)
	if err != nil || len(sites) == 0 {
		return
	}
	usage, _, err := s.diskUsage(ctx, sites, false)
	if err != nil {
		return
	}
	for _, x := range sites {
		key := "quota:" + x.ID
		u := usage[x.ID]
		limit := int64(x.DiskQuotaMB) << 20
		if !rules.Quota || limit == 0 {
			s.settle(ctx, key)
			continue
		}
		if u.At == 0 || time.Since(time.Unix(u.At, 0)) > 24*time.Hour {
			continue
		}
		if u.Total < limit {
			s.settle(ctx, key)
			continue
		}
		level := "warning"
		if u.Total >= limit+limit/5 {
			level = "critical"
		}
		id := x.ID
		s.raise(ctx, store.Alert{Rule: "quota", Key: key, Level: level, SiteID: &id, Title: "Disk quota exceeded: " + x.Domain,
			Message: fmt.Sprintf("%s uses %s of its %s quota (files %s, logs and data %s, databases %s). Nothing is blocked: clean up or raise the quota.",
				x.Domain, sizeText(u.Total), sizeText(limit), sizeText(u.Files), sizeText(u.Data), sizeText(u.Databases))})
	}
}

// sizeText writes bytes as KB, MB, GB or TB (1024-based, like the panel).
func sizeText(n int64) string {
	units := []string{"B", "KB", "MB", "GB", "TB"}
	f, i := float64(n), 0
	for f >= 1024 && i < len(units)-1 {
		f /= 1024
		i++
	}
	if i == 0 {
		return fmt.Sprintf("%d B", n)
	}
	return fmt.Sprintf("%.1f %s", f, units[i])
}
