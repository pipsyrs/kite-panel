package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/netip"
	"net/url"
	"os"
	pathpkg "path"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
)

// --- auto-ban: watches waf.log and bans IPs that keep getting blocked ---

type WAFBan struct {
	IP    string `json:"ip"`
	Since int64  `json:"since"`
	Until int64  `json:"until"`
	Hits  int    `json:"hits"`
	Site  string `json:"site"`
	Rule  string `json:"rule"` // what the last blocked request matched
}

type wafBanner struct {
	sync.Mutex
	cfg     spec.WAFConfig
	white   []netip.Prefix
	bots    []netip.Prefix // verified search engine crawlers
	offsets map[string]int64
	hits    map[string][]int64
	bans    map[string]WAFBan
	applyMu sync.Mutex // one apply at a time, so an older list never overwrites a newer one
}

var wafBans = &wafBanner{offsets: map[string]int64{}, hits: map[string][]int64{}, bans: map[string]WAFBan{}}

func (w *wafBanner) configure(c spec.WAFConfig) {
	w.Lock()
	defer w.Unlock()
	w.cfg, w.white = c, nil
	// Blocking a CDN's own servers would take the website offline for everyone behind them.
	for _, s := range slices.Concat(ipPrefixes(c.Whitelist), ipPrefixes(c.CDNRanges), cloudflareRanges) {
		if p, err := netip.ParsePrefix(s); err == nil {
			w.white = append(w.white, p)
		} else if a, err := netip.ParseAddr(s); err == nil {
			w.white = append(w.white, netip.PrefixFrom(a, a.BitLen()))
		}
	}
}

func (w *wafBanner) list() []WAFBan {
	w.Lock()
	defer w.Unlock()
	out := make([]WAFBan, 0, len(w.bans))
	for _, b := range w.bans {
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Until > out[j].Until })
	return out
}

func (w *wafBanner) whitelisted(ip string) bool {
	a, err := netip.ParseAddr(ip)
	if err != nil || a.Zone() != "" || a.Unmap().IsLoopback() {
		return true // never ban this server itself (health checks, local tools), nor what is no plain address
	}
	in := func(p netip.Prefix) bool { return p.Contains(a.Unmap()) }
	return slices.ContainsFunc(w.white, in) || slices.ContainsFunc(w.bots, in)
}

// startWAFWatcher loads saved state and reads new log lines every 2 seconds: they feed
// the live attack map and the auto-ban.
func startWAFWatcher(ctx context.Context) {
	if b, err := os.ReadFile(wafState); err == nil {
		var c spec.WAFConfig
		if json.Unmarshal(b, &c) == nil {
			wafBans.configure(c)
		}
	}
	if b, err := os.ReadFile(wafBanState); err == nil {
		var list []WAFBan
		if json.Unmarshal(b, &list) == nil {
			for _, x := range list {
				wafBans.bans[x.IP] = x
			}
		}
	}
	wafBans.loadGoodBots()
	go func() {
		t := time.NewTicker(2 * time.Second)
		defer t.Stop()
		daily := time.NewTicker(time.Hour)
		defer daily.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-t.C:
				if changed := wafBans.tick(now); changed {
					wafBans.apply(ctx)
				}
			case <-daily.C:
				wafBans.refreshGoodBots(ctx)
				wafBans.refreshFeeds(ctx)
			}
		}
	}()
}

func (w *wafBanner) tick(now time.Time) bool {
	w.Lock()
	defer w.Unlock()
	changed := false
	for ip, b := range w.bans {
		if b.Until <= now.Unix() {
			delete(w.bans, ip)
			changed = true
		}
	}
	a := w.cfg.AutoBan
	geo := geoDB.load()
	for _, s := range w.cfg.Sites {
		if !s.Enabled {
			continue
		}
		path := wafLogRoot + "/" + s.Domain + "/waf.log"
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		fi, _ := f.Stat()
		off, seen := w.offsets[path]
		if !seen || fi.Size() < off {
			off = fi.Size() // start at the end; restart after rotation
			if seen {
				off = 0
			}
		}
		_, _ = f.Seek(off, io.SeekStart)
		br := bufio.NewReaderSize(io.LimitReader(f, 32<<20), ingestLineCap)
		read := off
		for {
			line, ok, size, err := nextLineSized(br)
			if err != nil {
				break // end of file; a line still being written is read next time
			}
			read += int64(size)
			if !ok {
				continue
			}
			ev := parseWAFLine(line)
			if ev.IP != "" && ev.Result != "" && wafFeed.room() {
				wafFeed.push(liveEvent(ev, s.Domain, geo))
			}
			// A traffic limit that blocks: once over it is enough.
			if ev.Result == "cc" && ev.IP != "" && !w.whitelisted(ev.IP) {
				if m := limitBan(w.cfg.Limits, s.ID, ev.Path); m > 0 {
					changed = w.ban(ev, s.Domain, now, m, 1) || changed
					continue
				}
			}
			if !a.Enabled {
				continue
			}
			// A website in "log only" mode is being tested: its matches must not ban visitors
			// from every website. Its rate limit (cc) does refuse requests, so that counts.
			if s.Mode == "log" && ev.Result != "cc" {
				continue
			}
			if ev.IP == "" || ev.Result == "blacklist" || w.whitelisted(ev.IP) {
				continue
			}
			h := append(w.hits[ev.IP], ev.Time)
			cut := now.Unix() - 60
			h = slices.DeleteFunc(h, func(t int64) bool { return t < cut })
			w.hits[ev.IP] = h
			if len(h) >= a.Threshold {
				changed = w.ban(ev, s.Domain, now, a.Minutes, len(h)) || changed
				delete(w.hits, ev.IP)
			}
		}
		f.Close()
		w.offsets[path] = read
	}
	if len(w.hits) > 100000 {
		w.hits = map[string][]int64{}
	}
	return changed
}

// ban blocks an address unless it already is; the caller holds the lock.
func (w *wafBanner) ban(ev LogEntry, site string, now time.Time, minutes, hits int) bool {
	if _, banned := w.bans[ev.IP]; banned || len(w.bans) >= 50000 {
		return false
	}
	w.bans[ev.IP] = WAFBan{IP: ev.IP, Since: now.Unix(), Until: now.Add(time.Duration(minutes) * time.Minute).Unix(), Hits: hits, Site: site, Rule: ev.Result}
	slog.Info("waf auto-ban", "ip", ev.IP, "site", site, "hits", hits)
	return true
}

// limitBan returns how long a refused request blocks its address: the log does not say which limit
// refused it, so the longest one covering that address counts.
func limitBan(limits []spec.WAFLimit, siteID, target string) int {
	path, _, _ := strings.Cut(target, "?")
	if p, err := url.PathUnescape(path); err == nil {
		path = p
	}
	path = strings.ToLower(pathpkg.Clean("/" + path))
	most := 0
	for _, l := range limits {
		want := strings.ToLower(l.Path)
		if n := strings.IndexByte(want, '*'); n >= 0 {
			want = want[:n]
		}
		if l.Enabled && l.Ban > most && spec.ForSite(l.Sites, siteID) && strings.HasPrefix(path, strings.TrimSuffix(want, "/")) {
			most = l.Ban
		}
	}
	return most
}

// apply writes bans.conf and reloads nginx, keeping the old file if nginx rejects it.
func (w *wafBanner) apply(ctx context.Context) {
	w.applyMu.Lock()
	defer w.applyMu.Unlock()
	list := w.list()
	var b strings.Builder
	for _, x := range list {
		fmt.Fprintf(&b, "%s 1; # until %s\n", x.IP, time.Unix(x.Until, 0).UTC().Format(time.RFC3339))
	}
	path := wafDir + "/bans.conf"
	old, _ := os.ReadFile(path)
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		return
	}
	if _, err := output(ctx, "nginx", "-t"); err != nil {
		_ = os.WriteFile(path, old, 0o644)
		return
	}
	_, _ = output(ctx, "systemctl", "reload", "nginx")
	if j, err := json.Marshal(list); err == nil {
		_ = os.WriteFile(wafBanState, j, 0o600)
	}
}

// unban removes an auto-ban now.
func (r *RPC) wafUnban(ctx context.Context, req protocol.Request) (any, error) {
	var q struct {
		IP string `json:"ip"`
	}
	if err := params(req, &q); err != nil {
		return nil, err
	}
	if _, err := netip.ParseAddr(q.IP); err != nil {
		return nil, userErr("invalid IP address")
	}
	wafBans.Lock()
	_, ok := wafBans.bans[q.IP]
	delete(wafBans.bans, q.IP)
	delete(wafBans.hits, q.IP)
	wafBans.Unlock()
	if ok && !r.DryRun {
		wafBans.apply(ctx)
	}
	return map[string]any{"ok": true}, nil
}

// wafGeoInfo reports whether a country database is present and how old it is.
func (r *RPC) wafGeoInfo(_ context.Context, _ protocol.Request) (any, error) {
	fi, err := os.Stat(geoPath())
	if err != nil {
		return map[string]any{"present": false}, nil
	}
	return map[string]any{"present": true, "updated": fi.ModTime().Unix(), "size": fi.Size()}, nil
}

const sampleGeo = `1.0.0.0,1.0.0.255,AU
5.0.0.0,5.255.255.255,DE
23.0.0.0,63.255.255.255,US
64.0.0.0,99.255.255.255,US
100.0.0.0,119.255.255.255,CN
120.0.0.0,139.255.255.255,ID
140.0.0.0,159.255.255.255,RU
160.0.0.0,179.255.255.255,BR
180.0.0.0,199.255.255.255,VN
200.0.0.0,209.255.255.255,IN
2001:db8::,2001:db8:ffff:ffff:ffff:ffff:ffff:ffff,NL
`
