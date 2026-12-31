package agent

import (
	"context"
	"hash/maphash"
	"path"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
)

// Traffic of a website per day. Days that are over do not change, so only today is read again.

const (
	dailyDays = 7
	dailyTTL  = time.Minute
)

type dailyEntry struct {
	at   time.Time
	days []protocol.SiteDay // oldest first, today last
}

var dailyCache = struct {
	sync.Mutex
	m map[string]dailyEntry
}{m: map[string]dailyEntry{}}

var (
	dailySeed = maphash.MakeSeed()
	botRe     = regexp.MustCompile(`(?i)bot\b|bot/|crawl|spider|slurp|curl/|wget/|python-|go-http-client|headless|monitor|uptime|^-?$|WordPress/`)
	viewRe    = regexp.MustCompile(`^/(?:wp-(?:json|admin|cron\.php|login\.php|content|includes)|xmlrpc\.php|\.well-known|feed)(?:/|$)`)
)

// pageView reports whether a request is a person opening a page.
func pageView(e LogEntry) bool {
	if e.Method != "GET" || e.Status != 200 && e.Status != 304 || botRe.MatchString(e.UA) {
		return false
	}
	p, _, _ := strings.Cut(e.Path, "?")
	ext := path.Ext(p)
	return (ext == "" || ext == ".php" || ext == ".html" || ext == ".htm") && !viewRe.MatchString(p)
}

func midnight(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}

// countDays reads the last n days, today included.
func countDays(domain string, n int, now time.Time) []protocol.SiteDay {
	type sets struct{ ips, visitors map[uint64]struct{} }
	days, seen, index := make([]protocol.SiteDay, n), make([]sets, n), map[string]int{}
	first := midnight(now).AddDate(0, 0, 1-n)
	for i := range days {
		days[i].Date = first.AddDate(0, 0, i).Format(time.DateOnly)
		index[days[i].Date] = i
		seen[i] = sets{map[uint64]struct{}{}, map[uint64]struct{}{}}
	}
	walkAccess(domain, first.Unix(), func(e LogEntry) {
		i, ok := index[time.Unix(e.Time, 0).In(now.Location()).Format(time.DateOnly)]
		if !ok {
			return
		}
		d := &days[i]
		d.Requests++
		d.Bytes += e.Bytes
		seen[i].ips[maphash.String(dailySeed, e.IP)] = struct{}{}
		if pageView(e) {
			d.Views++
			seen[i].visitors[maphash.String(dailySeed, e.IP+"\n"+e.UA)] = struct{}{}
		}
	})
	for i := range days {
		days[i].IPs, days[i].Visitors = len(seen[i].ips), len(seen[i].visitors)
	}
	return days
}

func siteDays(domain string, now time.Time) []protocol.SiteDay {
	dailyCache.Lock()
	c, ok := dailyCache.m[domain]
	dailyCache.Unlock()
	fresh := ok && c.days[len(c.days)-1].Date == now.Format(time.DateOnly)
	if fresh && now.Sub(c.at) < dailyTTL {
		return c.days
	}
	var days []protocol.SiteDay
	if fresh {
		days = append(append(days, c.days[:len(c.days)-1]...), countDays(domain, 1, now)...)
	} else {
		days = countDays(domain, dailyDays, now)
	}
	dailyCache.Lock()
	defer dailyCache.Unlock()
	for k, v := range dailyCache.m {
		if now.Sub(v.at) > 48*time.Hour {
			delete(dailyCache.m, k) // deleted websites
		}
	}
	dailyCache.m[domain] = dailyEntry{now, days}
	return days
}

func fakeDays(domain string, now time.Time) []protocol.SiteDay {
	st := fakeSiteStats(domain, 168, now)
	days := make([]protocol.SiteDay, dailyDays)
	for i := range days {
		n := st.Requests / (dailyDays + i%3)
		days[i] = protocol.SiteDay{Date: now.AddDate(0, 0, i-dailyDays+1).Format(time.DateOnly), Requests: n, Bytes: st.Bytes / int64(dailyDays+i%3), IPs: n / 9, Visitors: n / 12, Views: n / 3}
	}
	return days
}

func (r *RPC) siteDaily(_ context.Context, req protocol.Request) (any, error) {
	d := spec.NormalizeDomain(req.Domain)
	if !spec.ValidDomain(d) {
		return nil, userErr("invalid website")
	}
	if r.DryRun {
		return fakeDays(d, time.Now()), nil
	}
	return siteDays(d, time.Now()), nil
}
