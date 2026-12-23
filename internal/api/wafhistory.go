package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kitepanel/kitepanel/internal/hub"
	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/store"
)

// WAF history: the panel copies new lines of each website's waf.log and access.log into its
// database, so statistics survive log rotation and reach back as far as the data does.

const (
	wafIngestEvery  = time.Minute
	wafIngestMinGap = 2 * time.Second // live blocks trigger a pass at most this often
	wafPassChunks   = 40              // per log and pass; the rest follows in the next pass
	wafImportFiles  = 400             // rotated copies looked at by the first import
)

type wafHistory struct {
	once      sync.Once
	kick      chan struct{}
	importing atomic.Bool
	agent     func(context.Context, protocol.WAFIngestReq) (*protocol.WAFIngest, error) // tests stand in for the agent
	cacheMu   sync.Mutex
	cache     map[string]wafCached // long ranges: a year of summaries takes a second to add up
}

type wafCached struct {
	at  time.Time
	out wafStatsOut
}

const wafCacheFor = time.Minute // long ranges refresh once a minute on the page anyway

func (s *Server) wafKickCh() chan struct{} {
	s.wafHist.once.Do(func() { s.wafHist.kick = make(chan struct{}, 1) })
	return s.wafHist.kick
}

// wafKick asks for a pass soon (new blocks arrived or someone opened the WAF page).
func (s *Server) wafKick() {
	select {
	case s.wafKickCh() <- struct{}{}:
	default:
	}
}

func (s *Server) runWAFHistory(ctx context.Context) {
	t := time.NewTicker(wafIngestEvery)
	defer t.Stop()
	kick := s.wafKickCh()
	var last, lastFold time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-kick:
		}
		if wait := wafIngestMinGap - time.Since(last); wait > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
		}
		last = time.Now()
		s.noteWAFBans(ctx)
		if s.ingestWAFPass(ctx) {
			s.hub.Broadcast(hub.Event{Type: "waf.updated", AdminOnly: true})
		}
		if time.Since(lastFold) > time.Hour {
			lastFold = time.Now()
			if err := s.store.FoldWAF(ctx, time.Now().Unix()); err != nil {
				slog.Warn("waf history fold", "err", err)
			}
		}
	}
}

type wafLog struct{ domain, kind string }

// wafLogs lists the logs to follow: every website's waf.log, and access.log of protected websites.
func (s *Server) wafLogs(ctx context.Context) ([]wafLog, error) {
	set, err := s.loadWAF(ctx)
	if err != nil {
		return nil, err
	}
	_, protected, err := s.wafConfig(ctx, set)
	if err != nil {
		return nil, err
	}
	sites, err := s.store.ListSites(ctx, nil)
	if err != nil {
		return nil, err
	}
	var out []wafLog
	for _, x := range sites {
		out = append(out, wafLog{x.Domain, "waf"})
		if slices.Contains(protected, x.Domain) {
			out = append(out, wafLog{x.Domain, "access"}, wafLog{x.Domain, "perf"})
		}
	}
	return out, nil
}

// ingestWAFPass reads what is new in every log; it reports whether anything was added.
func (s *Server) ingestWAFPass(ctx context.Context) bool {
	logs, err := s.wafLogs(ctx)
	if err != nil {
		return false
	}
	changed, pending := false, false
	for _, l := range logs {
		c, err := s.followWAFLog(ctx, l)
		if err != nil {
			if !errors.Is(err, errAgentOffline) {
				slog.Warn("waf history", "site", l.domain, "log", l.kind, "err", err)
			}
			return changed
		}
		changed = changed || c
		if cur, err := s.store.WAFCursor(ctx, l.domain, l.kind); err == nil && !cur.Imported {
			pending = true
		}
	}
	if pending && s.wafHist.importing.CompareAndSwap(false, true) {
		go func() {
			defer s.wafHist.importing.Store(false)
			if s.importWAFHistory(context.WithoutCancel(ctx), logs) {
				s.hub.Broadcast(hub.Event{Type: "waf.updated", AdminOnly: true})
			}
		}()
	}
	return changed
}

var errAgentOffline = errors.New("agent offline")

func (s *Server) wafIngestCall(ctx context.Context, q protocol.WAFIngestReq) (*protocol.WAFIngest, error) {
	if s.wafHist.agent != nil {
		return s.wafHist.agent(ctx, q)
	}
	raw, _ := json.Marshal(q)
	var p map[string]any
	_ = json.Unmarshal(raw, &p)
	data, code, msg := s.agentFS(ctx, protocol.ReqWAFIngest, p)
	if code == 409 {
		return nil, errAgentOffline
	}
	if code != 0 {
		return nil, errors.New(msg)
	}
	var out protocol.WAFIngest
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func wafChunk(in *protocol.WAFIngest) store.WAFChunk {
	ch := store.WAFChunk{Requests: in.Counts}
	if len(in.Traffic) > 0 {
		ch.Traffic = make(map[int64]store.WAFTraffic, len(in.Traffic))
		for t, x := range in.Traffic {
			ch.Traffic[t] = store.WAFTraffic{Bytes: x.Bytes, S2: x.S2, S3: x.S3, S4: x.S4, S5: x.S5, Millis: x.Millis, Samples: x.Samples}
		}
	}
	for _, e := range in.Events {
		ch.Events = append(ch.Events, store.WAFEvent{Time: e.T, IP: e.IP, Country: e.Country, Rule: e.Rule, RuleID: e.RuleID, Method: e.Method, Path: e.Path, Status: e.Status, UA: e.UA, Hits: max(e.Hits, 1)})
	}
	return ch
}

func (s *Server) followWAFLog(ctx context.Context, l wafLog) (bool, error) {
	cur, err := s.store.WAFCursor(ctx, l.domain, l.kind)
	if err != nil {
		return false, err
	}
	changed := false
	for range wafPassChunks {
		res, err := s.wafIngestCall(ctx, protocol.WAFIngestReq{Domain: l.domain, Kind: l.kind, Inode: cur.Inode, Offset: cur.Pos})
		if err != nil || !res.Exists {
			return changed, err
		}
		if res.Gap {
			slog.Warn("waf history: the last read position was rotated away; some lines may be missing", "site", l.domain, "log", l.kind)
		}
		ch := wafChunk(res)
		cur.Inode, cur.Pos = res.Inode, res.Offset
		// A followed file is read from its start: mark it done, so an import after a rotation skips it.
		if err := s.store.SaveWAFChunk(ctx, l.domain, l.kind, ch, &cur, store.WAFImport{Inode: res.Inode, Done: true}); err != nil {
			return changed, err
		}
		changed = changed || len(ch.Events) > 0 || len(ch.Requests) > 0 || len(ch.Traffic) > 0
		if !res.More {
			break
		}
	}
	return changed, nil
}

// importWAFHistory copies the rotated copies (.1, .2.gz …) that existed before the history did.
func (s *Server) importWAFHistory(ctx context.Context, logs []wafLog) bool {
	added := false
	for _, l := range logs {
		cur, err := s.store.WAFCursor(ctx, l.domain, l.kind)
		if err != nil || cur.Imported {
			continue
		}
		ok, a := s.importWAFLog(ctx, l, cur.Inode)
		added = added || a
		if !ok {
			return added // agent gone: try again later
		}
		if err := s.store.MarkWAFImported(ctx, l.domain, l.kind); err != nil {
			return added
		}
	}
	return added
}

func (s *Server) importWAFLog(ctx context.Context, l wafLog, followed uint64) (ok, added bool) {
	shift := 0 // logrotate renamed everything one number up during the import
	for n := 1; n+shift <= wafImportFiles; n++ {
		var ino uint64
		var prog store.WAFImport
		for {
			res, err := s.wafIngestCall(ctx, protocol.WAFIngestReq{Domain: l.domain, Kind: l.kind, File: n + shift, Skip: prog.Lines, Inode: ino})
			if err != nil {
				return false, added
			}
			if !res.Exists {
				if ino == 0 {
					return true, added // no older copies
				}
				break
			}
			if ino != 0 && res.Inode != ino {
				shift++
				continue
			}
			if ino == 0 {
				if res.Inode == followed {
					break // the live file, already being followed
				}
				if prog, err = s.store.WAFImportProgress(ctx, l.domain, l.kind, res.Inode); err != nil {
					return false, added
				}
				if prog.Done {
					break
				}
				ino = res.Inode
				if prog.Lines > 0 {
					continue // resume where a restart left off: ask again from there
				}
			}
			ch := wafChunk(res)
			prog = store.WAFImport{Inode: ino, Lines: res.Lines, Done: !res.More}
			if err := s.store.SaveWAFChunk(ctx, l.domain, l.kind, ch, nil, prog); err != nil {
				return false, added
			}
			added = added || len(ch.Events) > 0 || len(ch.Requests) > 0
			if !res.More {
				break
			}
		}
	}
	return true, added
}

// --- reading the history ---

// wafRange maps a time range to its chart bucket (all hour-aligned above an hour).
var wafRange = map[int]int64{1: 300, 24: 3600, 168: 6 * 3600, 720: 86400, 2160: 3 * 86400, 8760: 14 * 86400}

func wafHours(v string) int {
	h, _ := strconv.Atoi(v)
	if _, ok := wafRange[h]; !ok {
		return 24
	}
	return h
}

// wafDomains are the websites the WAF page shows: protected now, or with stored history.
func (s *Server) wafDomains(ctx context.Context) ([]string, error) {
	set, err := s.loadWAF(ctx)
	if err != nil {
		return nil, err
	}
	_, domains, err := s.wafConfig(ctx, set)
	if err != nil {
		return nil, err
	}
	past, err := s.store.WAFHistorySites(ctx)
	if err != nil {
		return nil, err
	}
	for _, d := range past {
		if !slices.Contains(domains, d) {
			domains = append(domains, d)
		}
	}
	return domains, nil
}

type wafPrev struct {
	Requests int `json:"requests"`
	Blocked  int `json:"blocked"`
}

type wafStatsOut struct {
	Since     int64             `json:"since"`
	Bucket    int64             `json:"bucket"`
	Requests  int               `json:"requests"`
	Blocked   int               `json:"blocked"`
	Series    []store.WAFBucket `json:"series"`
	Rules     []store.WAFCount  `json:"rules"`
	Sites     []store.WAFCount  `json:"sites"`
	IPs       []store.WAFCount  `json:"ips"`
	Countries []store.WAFCount  `json:"countries"`
	Recent    []store.WAFEvent  `json:"recent"`
	Custom    []store.WAFCount  `json:"custom"` // hits per custom and region rule id
	Prev      wafPrev           `json:"prev"`   // the period before, equally long
	Peak      float64           `json:"peak"`   // most requests per second in one step of the series
	Now       float64           `json:"now"`    // requests per second in the last full 5 minutes
	Geo       bool              `json:"geo"`
	Approx    bool              `json:"approx"`
	Bans      json.RawMessage   `json:"bans"`
}

func (s *Server) wafStats(w http.ResponseWriter, r *http.Request) {
	s.wafKick()
	ctx := r.Context()
	domains, err := s.wafDomains(ctx)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	hours := wafHours(r.URL.Query().Get("hours"))
	key := strconv.Itoa(hours) + "|" + strings.Join(domains, ",")
	h := &s.wafHist
	h.cacheMu.Lock()
	c, hit := h.cache[key]
	h.cacheMu.Unlock()
	out := c.out
	if !hit || time.Since(c.at) > wafCacheFor {
		if out, err = s.computeWAFStats(ctx, domains, hours); err != nil {
			internalErr(w, r, err)
			return
		}
		if hours > 168 {
			h.cacheMu.Lock()
			if h.cache == nil || len(h.cache) > 50 {
				h.cache = map[string]wafCached{}
			}
			h.cache[key] = wafCached{time.Now(), out}
			h.cacheMu.Unlock()
		}
	}
	// Bans live on the agent and change by the second; the history still shows when it is offline.
	out.Bans = json.RawMessage("[]")
	if data, code, _ := s.agentFS(ctx, protocol.ReqWAFBans, map[string]any{}); code == 0 {
		var b struct {
			Bans json.RawMessage `json:"bans"`
			Geo  bool            `json:"geo"`
		}
		if json.Unmarshal(data, &b) == nil && len(b.Bans) > 0 && string(b.Bans) != "null" {
			out.Bans, out.Geo = b.Bans, out.Geo || b.Geo
		}
	}
	writeJSON(w, 200, out)
}

func (s *Server) computeWAFStats(ctx context.Context, domains []string, hours int) (wafStatsOut, error) {
	var err error
	bucket, now := wafRange[hours], time.Now().Unix()
	out := wafStatsOut{Bucket: bucket}
	out.Since = now - int64(hours)*3600
	out.Since -= out.Since % bucket
	// Summaries are hourly (daily after two days): align their start so a range never cuts a row.
	keysSince := out.Since - out.Since%store.WAFHour
	if hours > 48 {
		keysSince = out.Since - out.Since%store.WAFDay
	}
	series, err := s.store.WAFSeries(ctx, domains, out.Since, bucket)
	if err != nil {
		return out, err
	}
	got := map[int64]store.WAFBucket{}
	for _, b := range series {
		got[b.T] = b
		out.Requests += b.Requests
		out.Blocked += b.Blocked
		out.Peak = max(out.Peak, float64(b.Requests)/float64(bucket))
	}
	if out.Prev.Requests, out.Prev.Blocked, err = s.store.WAFTotals(ctx, domains, out.Since-(now-out.Since), out.Since); err != nil {
		return out, err
	}
	last := now - now%store.WAFFine
	recent, _, err := s.store.WAFTotals(ctx, domains, last-store.WAFFine, last)
	if err != nil {
		return out, err
	}
	out.Now = float64(recent) / store.WAFFine
	for t := out.Since; t <= now; t += bucket {
		b := got[t]
		b.T = t
		out.Series = append(out.Series, b)
	}
	short := hours <= 1
	if short { // details are capped per day: on such a day the hourly summary is the complete one
		rules, err := s.store.WAFTop(ctx, domains, "rule", out.Since, true, 100)
		if err != nil {
			return out, err
		}
		n := 0
		for _, c := range rules {
			n += c.Count
		}
		short = n >= out.Blocked
	}
	for _, q := range []struct {
		dst   *[]store.WAFCount
		kind  string
		limit int
	}{{&out.Rules, "rule", 20}, {&out.IPs, "ip", 20}, {&out.Countries, "country", 250}} {
		since := keysSince
		if short {
			since = out.Since
		}
		if *q.dst, err = s.store.WAFTop(ctx, domains, q.kind, since, short, q.limit); err != nil {
			return out, err
		}
	}
	if out.Custom, err = s.store.WAFTop(ctx, domains, "custom", keysSince, false, 300); err != nil {
		return out, err
	}
	if out.Sites, err = s.store.WAFSiteTotals(ctx, domains, out.Since, 20); err != nil {
		return out, err
	}
	if out.Recent, _, _, err = s.store.ListWAFEvents(ctx, store.WAFEventFilter{Sites: domains, Since: out.Since, Limit: 50}); err != nil {
		return out, err
	}
	out.Geo = len(out.Countries) > 0
	return out, nil
}

// wafEventFilter reads the shared filters of the event list and its export.
func (s *Server) wafEventFilter(w http.ResponseWriter, r *http.Request) (f store.WAFEventFilter, ok bool) {
	q := r.URL.Query()
	f.Rule, f.Q = q.Get("rule"), strings.TrimSpace(q.Get("q"))
	if len(f.Rule) > 32 || len(f.Q) > 200 || len(q.Get("site")) > 253 {
		writeErr(w, 400, "filter too long")
		return f, false
	}
	domains, err := s.wafDomains(r.Context())
	if err != nil {
		internalErr(w, r, err)
		return f, false
	}
	if d := q.Get("site"); d != "" {
		domains = slices.DeleteFunc(domains, func(x string) bool { return x != d })
	}
	f.Sites = domains
	f.Since = time.Now().Unix() - int64(wafHours(q.Get("hours")))*3600
	return f, true
}

// wafEvents lists blocked requests newest first, filtered and paged in the database;
// format=csv downloads every match (the newest 10,000).
func (s *Server) wafEvents(w http.ResponseWriter, r *http.Request) {
	s.wafKick()
	q := r.URL.Query()
	f, ok := s.wafEventFilter(w, r)
	if !ok {
		return
	}
	if q.Get("format") == "csv" {
		f.Limit = store.WAFMaxSeek
		evs, _, _, err := s.store.ListWAFEvents(r.Context(), f)
		if err != nil {
			internalErr(w, r, err)
			return
		}
		rows := [][]string{{"time", "hits", "rule", "method", "path", "status", "ip", "country", "site", "user_agent"}}
		for _, e := range evs {
			rows = append(rows, []string{time.Unix(e.Time, 0).UTC().Format(time.RFC3339), strconv.Itoa(e.Hits), e.Rule, e.Method, e.Path, strconv.Itoa(e.Status), e.IP, e.Country, e.Site, e.UA})
		}
		writeCSV(w, "waf-events.csv", rows)
		return
	}
	page, _ := strconv.Atoi(q.Get("page"))
	per, _ := strconv.Atoi(q.Get("per_page"))
	if per < 1 || per > 100 {
		per = 50
	}
	page = max(page, 1)
	if (page-1)*per >= store.WAFMaxSeek {
		page = (store.WAFMaxSeek-1)/per + 1
	}
	f.Limit, f.Offset = per, (page-1)*per
	evs, total, capped, err := s.store.ListWAFEvents(r.Context(), f)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"events": evs, "total": total, "page": page, "per_page": per, "approx": capped})
}

// clearWAFEvents deletes the stored details; the counters behind the charts and reports stay.
func (s *Server) clearWAFEvents(w http.ResponseWriter, r *http.Request) {
	n, err := s.store.ClearWAFEvents(r.Context())
	if err != nil {
		internalErr(w, r, err)
		return
	}
	s.audit(r, "waf.events_cleared", strconv.FormatInt(n, 10))
	writeJSON(w, 200, map[string]any{"deleted": n})
}

// wafRanking lists the busiest blocked addresses (by=ip) or requested pages (by=uri).
func (s *Server) wafRanking(w http.ResponseWriter, r *http.Request) {
	f, ok := s.wafEventFilter(w, r)
	if !ok {
		return
	}
	by := r.URL.Query().Get("by")
	if by != "ip" && by != "uri" {
		writeErr(w, 422, "invalid ranking")
		return
	}
	rows, err := s.store.WAFRanking(r.Context(), f, by, 200)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	writeJSON(w, 200, rows)
}

type agentBan struct {
	IP    string `json:"ip"`
	Since int64  `json:"since"`
	Until int64  `json:"until"`
	Hits  int    `json:"hits"`
	Site  string `json:"site"`
	Rule  string `json:"rule"`
}

// noteWAFBans copies the agent's current temporary blocks into the record.
func (s *Server) noteWAFBans(ctx context.Context) {
	data, code, _ := s.agentFS(ctx, protocol.ReqWAFBans, map[string]any{})
	if code != 0 {
		return
	}
	var in struct {
		Bans []agentBan `json:"bans"`
	}
	if json.Unmarshal(data, &in) != nil {
		return
	}
	bans := []store.WAFBan{}
	for _, b := range in.Bans {
		if b.Since > 0 { // agents before 0.36 do not say when
			bans = append(bans, store.WAFBan{IP: b.IP, Since: b.Since, Until: b.Until, Hits: b.Hits, Site: b.Site, Rule: b.Rule})
		}
	}
	if err := s.store.NoteWAFBans(ctx, bans); err != nil {
		slog.Warn("waf bans", "err", err)
	}
}

// wafBanLog lists temporary blocks, current and past.
func (s *Server) wafBanLog(w http.ResponseWriter, r *http.Request) {
	s.noteWAFBans(r.Context())
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if len(q) > 200 {
		writeErr(w, 400, "filter too long")
		return
	}
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	page = min(max(page, 1), 1000)
	const per = 50
	bans, total, err := s.store.ListWAFBans(r.Context(), q, per, (page-1)*per)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"bans": bans, "total": total, "page": page, "per_page": per})
}
