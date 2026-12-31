package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
	"github.com/kitepanel/kitepanel/internal/store"
)

// WAF settings live in the settings table as one JSON document; every change re-renders
// the whole nginx WAF on the agent (it is small) so the server always matches the panel.

const wafSettingKey = "waf"

type wafSiteSettings struct {
	Enabled bool       `json:"enabled"`
	Mode    string     `json:"mode"`
	SQLi    bool       `json:"sqli"`
	XSS     bool       `json:"xss"`
	Trav    bool       `json:"traversal"`
	Scanner bool       `json:"scanner"`
	RCE     bool       `json:"rce"`
	BadUA   bool       `json:"bad_ua"`
	EmptyUA bool       `json:"empty_ua"`
	FakeBot bool       `json:"fake_bot"`
	Methods bool       `json:"methods"`
	CDN     bool       `json:"cdn"`
	CC      spec.WAFCC `json:"cc"`
	// Before 0.36; upgrade moves them to the rules shared by all websites.
	OldRegion bool         `json:"region,omitempty"`
	OldRules  []oldWAFRule `json:"rules,omitempty"`
}

type oldWAFRule struct {
	Field   string `json:"field"` // uri | ua
	Pattern string `json:"pattern"`
	Note    string `json:"note,omitempty"`
}

type wafSettings struct {
	Off       bool                       `json:"off"` // the main switch
	Sites     map[string]wafSiteSettings `json:"sites"`
	Defaults  *wafSiteSettings           `json:"defaults,omitempty"` // for websites not set up yet
	Blacklist []string                   `json:"blacklist"`
	Whitelist []string                   `json:"whitelist"`
	UABlack   []string                   `json:"ua_black"`
	UAWhite   []string                   `json:"ua_white"`
	URLBlack  []string                   `json:"url_black"`
	URLWhite  []string                   `json:"url_white"`
	Words     []string                   `json:"words"`
	CDNRanges []string                   `json:"cdn_ranges"`
	Feeds     []string                   `json:"feeds"`
	Notes     map[string]string          `json:"notes"` // "list|value": why it is there
	Regions   []spec.WAFRegion           `json:"regions"`
	Custom    []spec.WAFCustom           `json:"custom"`
	Limits    []spec.WAFLimit            `json:"limits"`
	AutoBan   spec.WAFAutoBan            `json:"auto_ban"`

	OldCountries []string `json:"countries,omitempty"` // before 0.36
}

func defaultWAFSite() wafSiteSettings {
	return wafSiteSettings{Mode: "block", SQLi: true, XSS: true, Trav: true, Scanner: true, RCE: true, BadUA: true, FakeBot: true, Methods: true,
		CC: spec.WAFCC{Rate: 20, Burst: 40, Status: 429}}
}

func (w *wafSettings) siteDefaults() wafSiteSettings {
	if w.Defaults != nil {
		return *w.Defaults
	}
	return defaultWAFSite()
}

// lists names every plain list, as in the JSON.
func (w *wafSettings) lists() map[string]*[]string {
	return map[string]*[]string{"blacklist": &w.Blacklist, "whitelist": &w.Whitelist, "ua_black": &w.UABlack, "ua_white": &w.UAWhite,
		"url_black": &w.URLBlack, "url_white": &w.URLWhite, "words": &w.Words, "cdn_ranges": &w.CDNRanges, "feeds": &w.Feeds}
}

// upgrade turns the settings of 0.35 and older into rules. Their ids only depend on the settings,
// so loading twice before the first save gives the same rules.
func (w *wafSettings) upgrade() {
	ids := []string{}
	for id := range w.Sites {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	region := spec.WAFRegion{ID: "region1", Mode: "block", Countries: w.OldCountries, Status: 403, Sites: []string{}}
	for _, id := range ids {
		x := w.Sites[id]
		if x.OldRegion {
			region.Sites = append(region.Sites, id)
		}
		for i, r := range x.OldRules {
			field, op := map[string]string{"uri": "url", "ua": "ua"}[r.Field], "contains"
			sum := sha256.Sum256([]byte(id + "|" + strconv.Itoa(i)))
			name := r.Note
			if name == "" {
				name = r.Pattern
			}
			rule := spec.WAFCustom{ID: hex.EncodeToString(sum[:6]), Name: truncate(name, 100), Enabled: true, Action: "block", Status: 403, Sites: []string{id},
				Conds: []spec.WAFCond{{Field: field, Op: op, Value: strings.TrimSpace(r.Pattern)}}}
			known := slices.ContainsFunc(w.Custom, func(x spec.WAFCustom) bool { return x.ID == rule.ID }) // restored twice
			if !known && rule.Validate() == nil {
				w.Custom = append(w.Custom, rule)
			}
		}
		x.OldRegion, x.OldRules = false, nil
		w.Sites[id] = x
	}
	if len(w.OldCountries) > 0 {
		region.Enabled = len(region.Sites) > 0 // chosen countries that no website used stay, turned off
		if !slices.ContainsFunc(w.Regions, func(x spec.WAFRegion) bool { return x.ID == region.ID }) {
			w.Regions = append(w.Regions, region)
		}
		w.OldCountries = nil
	}
}

// forget drops a deleted website. A rule for only that website goes with it: without websites it
// would apply to all of them.
func (w *wafSettings) forget(id string) (changed bool) {
	drop := func(sites []string) ([]string, bool) {
		if !slices.Contains(sites, id) {
			return sites, false
		}
		changed = true
		left := slices.DeleteFunc(slices.Clone(sites), func(x string) bool { return x == id })
		return left, len(left) == 0
	}
	w.Regions = slices.DeleteFunc(w.Regions, func(r spec.WAFRegion) bool { _, gone := drop(r.Sites); return gone })
	w.Custom = slices.DeleteFunc(w.Custom, func(r spec.WAFCustom) bool { _, gone := drop(r.Sites); return gone })
	w.Limits = slices.DeleteFunc(w.Limits, func(r spec.WAFLimit) bool { _, gone := drop(r.Sites); return gone })
	for i := range w.Regions {
		w.Regions[i].Sites, _ = drop(w.Regions[i].Sites)
	}
	for i := range w.Custom {
		w.Custom[i].Sites, _ = drop(w.Custom[i].Sites)
	}
	for i := range w.Limits {
		w.Limits[i].Sites, _ = drop(w.Limits[i].Sites)
	}
	if _, ok := w.Sites[id]; ok {
		delete(w.Sites, id)
		changed = true
	}
	return changed
}

var wafMu sync.Mutex // serialises read-modify-write of the settings document

func parseWAF(raw string) (*wafSettings, error) {
	w := &wafSettings{Sites: map[string]wafSiteSettings{}, AutoBan: spec.WAFAutoBan{Threshold: 30, Minutes: 60}}
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), w); err != nil {
			return nil, err
		}
	}
	if w.Sites == nil {
		w.Sites = map[string]wafSiteSettings{}
	}
	w.upgrade()
	for _, l := range w.lists() {
		if *l == nil {
			*l = []string{}
		}
	}
	if w.Notes == nil {
		w.Notes = map[string]string{}
	}
	if w.Regions == nil {
		w.Regions = []spec.WAFRegion{}
	}
	if w.Custom == nil {
		w.Custom = []spec.WAFCustom{}
	}
	if w.Limits == nil {
		w.Limits = []spec.WAFLimit{}
	}
	return w, nil
}

func (s *Server) loadWAF(ctx context.Context) (*wafSettings, error) {
	kv, err := s.store.Settings(ctx)
	if err != nil {
		return nil, err
	}
	return parseWAF(kv[wafSettingKey])
}

func (ss wafSiteSettings) site(id, domain string) spec.WAFSite {
	return spec.WAFSite{ID: id, Domain: domain, Enabled: true, Mode: ss.Mode, SQLi: ss.SQLi, XSS: ss.XSS, Trav: ss.Trav, Scanner: ss.Scanner, RCE: ss.RCE,
		BadUA: ss.BadUA, EmptyUA: ss.EmptyUA, FakeBot: ss.FakeBot, Methods: ss.Methods, CDN: ss.CDN, CC: ss.CC}
}

// wafConfig builds the agent payload from settings and the current websites. With the main switch
// off no website is protected; everything else stays as it is.
func (s *Server) wafConfig(ctx context.Context, w *wafSettings) (spec.WAFConfig, []string, error) {
	sites, err := s.store.ListSites(ctx, nil)
	if err != nil {
		return spec.WAFConfig{}, nil, err
	}
	c := spec.WAFConfig{Blacklist: w.Blacklist, Whitelist: w.Whitelist, UABlack: w.UABlack, UAWhite: w.UAWhite, URLBlack: w.URLBlack, URLWhite: w.URLWhite,
		Words: w.Words, CDNRanges: w.CDNRanges, Feeds: w.Feeds, Regions: w.Regions, Custom: w.Custom, Limits: w.Limits, AutoBan: w.AutoBan, Sites: []spec.WAFSite{}}
	var domains []string
	for _, x := range sites {
		ss, ok := w.Sites[x.ID]
		if !ok || !ss.Enabled || w.Off {
			continue
		}
		c.Sites = append(c.Sites, ss.site(x.ID, x.Domain))
		domains = append(domains, x.Domain)
	}
	return c, domains, nil
}

// saveWAF validates, stores and queues a sync job.
func (s *Server) saveWAF(w http.ResponseWriter, r *http.Request, set *wafSettings, op, title, action, target string) {
	ctx := r.Context()
	c, _, err := s.wafConfig(ctx, set)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	if err := c.Validate(); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	raw, _ := json.Marshal(set)
	if err := s.store.SetSettings(ctx, map[string]string{wafSettingKey: string(raw)}); err != nil {
		internalErr(w, r, err)
		return
	}
	u := userFrom(ctx)
	job, err := s.queueJob(ctx, &u.ID, nil, spec.ActionWAF, title, "", spec.WAFJob{Op: op, Config: c})
	if err != nil {
		jobErr(w, r, err)
		return
	}
	s.audit(r, action, truncate(target, 500))
	writeJSON(w, 202, job)
}

func (s *Server) getWAF(w http.ResponseWriter, r *http.Request) {
	set, err := s.loadWAF(r.Context())
	if err != nil {
		internalErr(w, r, err)
		return
	}
	sites, err := s.userSites(r.Context(), nil)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	type siteRow struct {
		ID     string `json:"id"`
		Domain string `json:"domain"`
		wafSiteSettings
	}
	rows := []siteRow{}
	for _, x := range sites {
		ss, ok := set.Sites[x.ID]
		if !ok {
			ss = set.siteDefaults()
			ss.Enabled = false
		}
		rows = append(rows, siteRow{ID: x.ID, Domain: x.Domain, wafSiteSettings: ss})
	}
	var geo json.RawMessage
	if data, code, _ := s.agentFS(r.Context(), protocol.ReqWAFGeo, map[string]any{}); code == 0 {
		geo = data
	}
	out := map[string]any{"sites": rows, "enabled": !set.Off, "defaults": set.siteDefaults(), "notes": set.Notes, "regions": set.Regions, "custom": set.Custom,
		"limits": set.Limits, "auto_ban": set.AutoBan, "geo": geo, "feed_names": spec.WAFFeeds, "ip": s.clientIP(r)}
	for name, l := range set.lists() {
		out[name] = *l
	}
	writeJSON(w, 200, out)
}

func (s *Server) putWAFSite(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, 404, "website not found")
		return
	}
	var in wafSiteSettings
	if !readJSONLimit(w, r, &in, 256<<10) {
		return
	}
	in.OldRegion, in.OldRules = false, nil
	site, err := s.store.SiteByID(r.Context(), id)
	if err != nil {
		writeErr(w, 404, "website not found")
		return
	}
	// Validate as the agent will, with this site's identity.
	if err := in.site(id, site.Domain).Validate(); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	wafMu.Lock()
	defer wafMu.Unlock()
	set, err := s.loadWAF(r.Context())
	if err != nil {
		internalErr(w, r, err)
		return
	}
	set.Sites[id] = in
	state := "off"
	if in.Enabled {
		state = "on, " + in.Mode
	}
	s.saveWAF(w, r, set, "sync", "WAF for "+site.Domain, "waf.site", site.Domain+": "+state)
}

// putWAFDefaults stores the protections new websites start with; apply also gives them to every
// website that has the WAF set up, keeping its switch, mode and CDN setting.
func (s *Server) putWAFDefaults(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Settings wafSiteSettings `json:"settings"`
		Apply    bool            `json:"apply"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	d := in.Settings
	d.Enabled, d.CDN, d.OldRegion, d.OldRules = false, false, false, nil
	if err := d.site("00000000-0000-4000-8000-000000000000", "example.com").Validate(); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	wafMu.Lock()
	defer wafMu.Unlock()
	set, err := s.loadWAF(r.Context())
	if err != nil {
		internalErr(w, r, err)
		return
	}
	set.Defaults = &d
	what := "new websites"
	if in.Apply {
		what = "all websites"
		for id, x := range set.Sites {
			n := d
			n.Enabled, n.Mode, n.CDN = x.Enabled, x.Mode, x.CDN
			set.Sites[id] = n
		}
	}
	s.saveWAF(w, r, set, "sync", "WAF protections", "waf.defaults", what)
}

func cleanList(in []string, upper bool) []string {
	out := []string{}
	for _, v := range in {
		v = strings.TrimSpace(v)
		if upper {
			v = strings.ToUpper(v)
		}
		if v != "" && !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

// wafPatch changes parts of the shared settings; what is missing stays as it is, so two people
// working on different tabs do not undo each other.
type wafPatch struct {
	Enabled   *bool             `json:"enabled"`
	Blacklist *[]string         `json:"blacklist"`
	Whitelist *[]string         `json:"whitelist"`
	UABlack   *[]string         `json:"ua_black"`
	UAWhite   *[]string         `json:"ua_white"`
	URLBlack  *[]string         `json:"url_black"`
	URLWhite  *[]string         `json:"url_white"`
	Words     *[]string         `json:"words"`
	CDNRanges *[]string         `json:"cdn_ranges"`
	Feeds     *[]string         `json:"feeds"`
	Notes     map[string]string `json:"notes"` // added to the saved ones
	Regions   *[]spec.WAFRegion `json:"regions"`
	Custom    *[]spec.WAFCustom `json:"custom"`
	Limits    *[]spec.WAFLimit  `json:"limits"`
	AutoBan   *spec.WAFAutoBan  `json:"auto_ban"`
}

const maxWAFNote = 200

func (p wafPatch) apply(set *wafSettings) (changed []string, err error) {
	if p.Enabled != nil {
		set.Off = !*p.Enabled
		changed = append(changed, map[bool]string{true: "on", false: "off"}[*p.Enabled])
	}
	lists := set.lists()
	for name, l := range map[string]*[]string{"blacklist": p.Blacklist, "whitelist": p.Whitelist, "ua_black": p.UABlack, "ua_white": p.UAWhite,
		"url_black": p.URLBlack, "url_white": p.URLWhite, "words": p.Words, "cdn_ranges": p.CDNRanges, "feeds": p.Feeds} {
		if l != nil {
			*lists[name] = cleanList(*l, false)
			changed = append(changed, name+" "+strconv.Itoa(len(*lists[name])))
		}
	}
	if p.Regions != nil {
		set.Regions = *p.Regions
		for i := range set.Regions {
			set.Regions[i].Countries = cleanList(set.Regions[i].Countries, true)
		}
		changed = append(changed, "regions "+strconv.Itoa(len(set.Regions)))
	}
	if p.Custom != nil {
		set.Custom = *p.Custom
		changed = append(changed, "rules "+strconv.Itoa(len(set.Custom)))
	}
	if p.Limits != nil {
		set.Limits = *p.Limits
		changed = append(changed, "limits "+strconv.Itoa(len(set.Limits)))
	}
	if p.AutoBan != nil {
		set.AutoBan = *p.AutoBan
		changed = append(changed, "auto-ban")
	}
	for k, v := range p.Notes {
		v = strings.TrimSpace(v)
		if utf8.RuneCountInString(v) > maxWAFNote {
			return nil, errors.New("a note has at most 200 characters")
		}
		set.Notes[k] = v
	}
	// Notes live as long as their entry.
	for k, v := range set.Notes {
		name, value, _ := strings.Cut(k, "|")
		if l := lists[name]; v == "" || l == nil || !slices.Contains(*l, value) {
			delete(set.Notes, k)
		}
	}
	slices.Sort(changed)
	return changed, nil
}

// ownAddressBlocked keeps the admin's own address off the block list.
func ownAddressBlocked(ip string, set *wafSettings) bool {
	return inWAFList(ip, set.Blacklist) && !inWAFList(ip, set.Whitelist)
}

func inWAFList(ip string, list []string) bool {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	a = a.Unmap()
	return slices.ContainsFunc(list, func(x string) bool {
		if from, to, ok := spec.ParseIPRange(x); ok {
			return from.Is4() == a.Is4() && !a.Less(from) && !to.Less(a)
		}
		return ipAllowed(ip, x)
	})
}

func (s *Server) putWAFGlobal(w http.ResponseWriter, r *http.Request) {
	var in wafPatch
	if !readJSONLimit(w, r, &in, 4<<20) {
		return
	}
	wafMu.Lock()
	defer wafMu.Unlock()
	set, err := s.loadWAF(r.Context())
	if err != nil {
		internalErr(w, r, err)
		return
	}
	changed, err := in.apply(set)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if ip := s.clientIP(r); ownAddressBlocked(ip, set) {
		writeErr(w, 400, "your own IP address ("+ip+") is in the block list")
		return
	}
	s.saveWAF(w, r, set, "sync", "WAF global settings", "waf.global", strings.Join(changed, ", "))
}

// wafTest sends harmless attack requests to one website, from the server itself.
func (s *Server) wafTest(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID string `json:"id"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if !spec.ValidID(in.ID) {
		writeErr(w, 404, "website not found")
		return
	}
	site, err := s.store.SiteByID(r.Context(), in.ID)
	if err != nil {
		writeErr(w, 404, "website not found")
		return
	}
	if data, ok := s.fileCall(w, r, protocol.ReqWAFTest, map[string]any{"domain": site.Domain}); ok {
		s.audit(r, "waf.test", site.Domain)
		writeRaw(w, data)
	}
}

// --- export, import, reset ---

const wafExportFormat = "kitepanel-waf"

// The file names websites by domain: ids differ between servers.
type wafFile struct {
	Format   string            `json:"format"`
	Version  string            `json:"version"`
	Domains  map[string]string `json:"domains"` // website id in this file: domain
	Settings *wafSettings      `json:"settings"`
}

func (s *Server) exportWAF(w http.ResponseWriter, r *http.Request) {
	set, err := s.loadWAF(r.Context())
	if err != nil {
		internalErr(w, r, err)
		return
	}
	sites, err := s.store.ListSites(r.Context(), nil)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	f := wafFile{Format: wafExportFormat, Version: s.version, Domains: map[string]string{}, Settings: set}
	for _, x := range sites {
		f.Domains[x.ID] = x.Domain
	}
	raw, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		internalErr(w, r, err)
		return
	}
	s.audit(r, "waf.export", "")
	sendFile(w, "kitepanel-waf.json", "application/json", raw)
}

func (s *Server) importWAF(w http.ResponseWriter, r *http.Request) {
	var f wafFile
	if !readJSONLimit(w, r, &f, 4<<20) {
		return
	}
	if f.Format != wafExportFormat || f.Settings == nil {
		writeErr(w, 422, "this is not a KitePanel WAF export")
		return
	}
	raw, _ := json.Marshal(f.Settings)
	set, err := parseWAF(string(raw))
	if err != nil {
		writeErr(w, 422, "this is not a KitePanel WAF export")
		return
	}
	sites, err := s.store.ListSites(r.Context(), nil)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	here := map[string]string{}
	for _, x := range sites {
		here[x.Domain] = x.ID
	}
	set.moveSites(func(id string) string { return here[f.Domains[id]] })
	for id, x := range set.Sites {
		if err := x.site(id, "example.com").Validate(); err != nil {
			writeErr(w, 422, err.Error())
			return
		}
	}
	if d := set.Defaults; d != nil && d.site("00000000-0000-4000-8000-000000000000", "example.com").Validate() != nil {
		set.Defaults = nil
	}
	if _, err := (wafPatch{}).apply(set); err != nil { // drops notes without an entry
		writeErr(w, 422, err.Error())
		return
	}
	for k, v := range set.Notes {
		if utf8.RuneCountInString(v) > maxWAFNote {
			delete(set.Notes, k)
		}
	}
	if ip := s.clientIP(r); ownAddressBlocked(ip, set) {
		writeErr(w, 400, "your own IP address ("+ip+") is in the block list")
		return
	}
	wafMu.Lock()
	defer wafMu.Unlock()
	s.saveWAF(w, r, set, "sync", "WAF import", "waf.import", strconv.Itoa(len(set.Sites))+" websites")
}

// moveSites renames website ids; a website that is not here ("") is forgotten.
func (w *wafSettings) moveSites(to func(string) string) {
	ids := map[string]bool{}
	for id := range w.Sites {
		ids[id] = true
	}
	note := func(list []string) {
		for _, id := range list {
			ids[id] = true
		}
	}
	for _, r := range w.Regions {
		note(r.Sites)
	}
	for _, r := range w.Custom {
		note(r.Sites)
	}
	for _, r := range w.Limits {
		note(r.Sites)
	}
	for id := range ids {
		if to(id) == "" {
			w.forget(id)
		}
	}
	rename := func(list []string) []string {
		out := []string{}
		for _, id := range list {
			out = append(out, to(id))
		}
		return out
	}
	moved := map[string]wafSiteSettings{}
	for id, x := range w.Sites {
		moved[to(id)] = x
	}
	w.Sites = moved
	for i := range w.Regions {
		w.Regions[i].Sites = rename(w.Regions[i].Sites)
	}
	for i := range w.Custom {
		w.Custom[i].Sites = rename(w.Custom[i].Sites)
	}
	for i := range w.Limits {
		w.Limits[i].Sites = rename(w.Limits[i].Sites)
	}
}

// resetWAF returns to the settings of a new installation: off everywhere. The history stays.
func (s *Server) resetWAF(w http.ResponseWriter, r *http.Request) {
	set, _ := parseWAF("")
	wafMu.Lock()
	defer wafMu.Unlock()
	s.saveWAF(w, r, set, "sync", "WAF reset", "waf.reset", "")
}

// wafBlockIP adds one address to the block list (from the report screens), or with allow an address
// or page to the allow list.
func (s *Server) wafBlockIP(w http.ResponseWriter, r *http.Request) {
	var in struct {
		IP    string `json:"ip"`
		URL   string `json:"url"`
		Allow bool   `json:"allow"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	in.IP = strings.TrimSpace(in.IP)
	wafMu.Lock()
	defer wafMu.Unlock()
	set, err := s.loadWAF(r.Context())
	if err != nil {
		internalErr(w, r, err)
		return
	}
	add := func(l *[]string, v string) {
		if !slices.Contains(*l, v) {
			*l = append(*l, v)
		}
	}
	title, action, target := "WAF: block "+in.IP, "waf.block", in.IP
	switch {
	case in.URL != "" && in.Allow:
		// The page only: what follows "?" is what the WAF looks at.
		page, _, _ := strings.Cut(in.URL, "?")
		if p, err := url.PathUnescape(page); err == nil {
			page = p
		}
		if page == "/" {
			writeErr(w, 400, "allowing / would turn the rules off for the whole website")
			return
		}
		add(&set.URLWhite, page)
		title, action, target = "WAF: allow "+truncate(page, 100), "waf.allow", page
	case !spec.ValidIPOrCIDR(in.IP):
		writeErr(w, 400, "invalid IP address")
		return
	case in.Allow:
		set.Blacklist = slices.DeleteFunc(set.Blacklist, func(x string) bool { return x == in.IP })
		add(&set.Whitelist, in.IP)
		title, action = "WAF: allow "+in.IP, "waf.allow"
	default:
		if ipAllowed(s.clientIP(r), in.IP) {
			writeErr(w, 400, "that is your own IP address")
			return
		}
		add(&set.Blacklist, in.IP)
	}
	s.saveWAF(w, r, set, "sync", title, action, target)
}

func (s *Server) wafGeoUpdate(w http.ResponseWriter, r *http.Request) {
	wafMu.Lock()
	defer wafMu.Unlock()
	set, err := s.loadWAF(r.Context())
	if err != nil {
		internalErr(w, r, err)
		return
	}
	s.saveWAF(w, r, set, "geoip", "Update country database", "waf.geoip", "DB-IP Lite")
}

func (s *Server) wafUnban(w http.ResponseWriter, r *http.Request) {
	var in struct {
		IP string `json:"ip"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if data, ok := s.fileCall(w, r, protocol.ReqWAFUnban, map[string]any{"ip": in.IP}); ok {
		if err := s.store.ReleaseWAFBan(r.Context(), in.IP, time.Now().Unix()); err != nil {
			slog.Warn("waf bans", "err", err)
		}
		s.audit(r, "waf.unban", in.IP)
		writeRaw(w, data)
	}
}

// wafLive tells the attack map where the server is: the country of the address the
// panel was opened with, else of the server's own public address.
func (s *Server) wafLive(w http.ResponseWriter, r *http.Request) {
	ips := []string{}
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	if a, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
		ips = append(ips, a.String())
	} else if spec.ValidDomain(host) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		addrs, _ := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		cancel()
		for _, a := range addrs[:min(len(addrs), 4)] {
			ips = append(ips, a.Unmap().String())
		}
	}
	if data, ok := s.fileCall(w, r, protocol.ReqWAFLocate, map[string]any{"ips": ips}); ok {
		writeRaw(w, data)
	}
}

const wafSyncedKey = "waf.synced_version"

// syncWAF re-renders the WAF files on the server from the stored settings (system job).
func (s *Server) syncWAF(ctx context.Context, w *wafSettings) error {
	c, _, err := s.wafConfig(ctx, w)
	if err != nil {
		return err
	}
	if err := c.Validate(); err != nil {
		return err
	}
	_, err = s.queueJobMeta(ctx, nil, nil, spec.ActionWAF, "Sync WAF", "", spec.WAFJob{Op: "sync", Config: c},
		map[string]any{syncedMeta: s.syncVersion(ctx)})
	return err
}

// syncedMeta is the job param with the panel and agent version an automatic sync was made for.
const syncedMeta = "synced"

func (s *Server) syncVersion(ctx context.Context) string {
	return s.version + "/" + s.localAgentVersion(ctx)
}

// syncDone records an automatic sync as done for its version; a failed one runs again when the
// agent next connects. Other jobs change nothing.
func (s *Server) syncDone(ctx context.Context, key string, j *store.Job, res protocol.JobResult) {
	var p struct {
		Synced string `json:"synced"`
	}
	if json.Unmarshal([]byte(j.Params), &p) != nil || p.Synced == "" {
		return
	}
	if !res.OK {
		p.Synced = ""
	}
	if err := s.store.SetSettings(ctx, map[string]string{key: p.Synced}); err != nil {
		slog.Error("record sync", "key", key, "err", err)
	}
}

// forgetWAFSite drops a deleted website's WAF settings and re-syncs, so its shared maps
// and rate-limit zone leave the server too.
func (s *Server) forgetWAFSite(ctx context.Context, siteID string) {
	wafMu.Lock()
	defer wafMu.Unlock()
	w, err := s.loadWAF(ctx)
	if err != nil {
		return
	}
	if !w.forget(siteID) {
		return
	}
	raw, _ := json.Marshal(w)
	if s.store.SetSettings(ctx, map[string]string{wafSettingKey: string(raw)}) != nil {
		return
	}
	if err := s.syncWAF(ctx, w); err != nil {
		slog.Error("waf sync after site delete", "err", err)
	}
}

// resyncWAF re-renders the WAF once per panel and agent version, so fixes to its nginx files
// reach servers that were configured earlier: the agent updates itself a moment after the panel.
// Only when the WAF has been set up.
func (s *Server) resyncWAF(ctx context.Context) {
	wafMu.Lock()
	defer wafMu.Unlock()
	kv, err := s.store.Settings(ctx)
	version := s.syncVersion(ctx)
	if err != nil || kv[wafSyncedKey] == version {
		return
	}
	if kv[wafSettingKey] != "" {
		if w, err := s.loadWAF(ctx); err == nil {
			if err := s.syncWAF(ctx, w); err != nil {
				slog.Warn("waf sync deferred", "err", err)
			}
		}
		return // marked by syncDone once the agent has done it
	}
	_ = s.store.SetSettings(ctx, map[string]string{wafSyncedKey: version})
}

// The country database (DB-IP Lite) is published monthly. It is downloaded as soon as
// the agent is online and refreshed each month; a failed try waits 6 hours.
var geoAuto struct {
	sync.Mutex
	last time.Time
}

// geoDue reports whether a database updated at (0 = none) should be refreshed now.
func geoDue(updated int64, now time.Time) bool {
	if updated == 0 {
		return true
	}
	u := time.Unix(updated, 0).UTC()
	now = now.UTC()
	// The new month's file is out after the 1st; wait until the 3rd to be safe.
	return now.Sub(u) > 40*24*time.Hour || (u.Year() != now.Year() || u.Month() != now.Month()) && now.Day() >= 3
}

func (s *Server) autoGeoIP(ctx context.Context) {
	geoAuto.Lock()
	defer geoAuto.Unlock()
	if time.Since(geoAuto.last) < 6*time.Hour {
		return
	}
	data, code, _ := s.agentFS(ctx, protocol.ReqWAFGeo, map[string]any{})
	if code != 0 {
		return // agent offline: the next connect retries
	}
	var info struct {
		Present bool  `json:"present"`
		Updated int64 `json:"updated"`
	}
	if json.Unmarshal(data, &info) != nil || (info.Present && !geoDue(info.Updated, time.Now())) {
		return
	}
	geoAuto.last = time.Now()
	wafMu.Lock()
	defer wafMu.Unlock()
	w, err := s.loadWAF(ctx)
	if err != nil {
		return
	}
	c, _, err := s.wafConfig(ctx, w)
	if err != nil || c.Validate() != nil {
		return
	}
	if _, err := s.queueJob(ctx, nil, nil, spec.ActionWAF, "Update country database (automatic)", "", spec.WAFJob{Op: "geoip", Config: c}); err != nil {
		slog.Warn("automatic country database update", "err", err)
	}
}
