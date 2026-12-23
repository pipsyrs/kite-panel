package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/kitepanel/kitepanel/internal/spec"
)

// WAF built from stock nginx: maps match attack patterns, geo blocks match IP lists and
// countries, limit_req throttles floods. Each protected website includes one small file
// that decides, logs (waf.log, JSON) and blocks. No nginx modules are needed.

const (
	wafHTTPConf = nginxConfDir + "/00-kitepanel-waf.conf"
	wafState    = "/var/lib/kite-agent/waf.json"
	geoCSV      = "/var/lib/kite-agent/geoip/dbip-country-lite.csv"
)

// Variables for tests.
var (
	wafDir      = "/etc/nginx/kitepanel/waf"
	wafBanState = "/var/lib/kite-agent/waf-bans.json"
)

func wafSiteConf(domain string) string { return wafDir + "/sites/" + domain + ".conf" }

// wafLogRoot is where the watcher reads waf.log files (a variable for tests).
var wafLogRoot = spec.SiteLogRoot

// Attack patterns. $request_uri is not URL-decoded, so encoded forms are matched too.
// Kept conservative to avoid false positives; each class can be turned off per website.
const (
	wsp = `(?:%20|\+|%09|%0a|%0d|\s|/\*.*?\*/)+`
	wq  = `(?:'|%27)`
)

var wafPatterns = []struct{ Var, Source, Re string }{
	{"kp_waf_sqli", "$request_uri", `(?:union` + wsp + `(?:all` + wsp + `)?select` + wsp + `|select` + wsp + `.+` + wsp + `from` + wsp + `information_schema|sleep(?:\(|%28)` + `\s*\d|benchmark(?:\(|%28)|waitfor` + wsp + `delay|` + wq + wsp + `or` + wsp + wq + `?\d+` + wq + `?(?:=|%3d)` + wq + `?\d)`},
	{"kp_waf_xss", "$request_uri", `(?:(?:<|%3c)(?:%20|\s)*(?:script|svg|iframe)|javascript(?::|%3a)|on(?:error|load|mouseover|focus)(?:%20|\s)*(?:=|%3d))`},
	{"kp_waf_trav", "$request_uri", `(?:(?:\.\.|%2e%2e|%252e%252e)(?:/|%2f|%5c)|/etc/(?:passwd|shadow)|/proc/self/)`},
	{"kp_waf_scan", "$request_uri", `(?:/\.(?:env|git/|svn/|hg/|aws/|DS_Store)|/wp-config\.php\.|/vendor/phpunit/|/actuator/env|/server-status)`},
	// Commands and PHP functions in the URL, Log4Shell, php:// wrappers.
	{"kp_waf_rce", "$request_uri", `(?:(?:\$|%24)(?:\{|%7b)jndi|php(?::|%3a)//(?:input|filter)|(?:;|%3b|\||%7c|%60)(?:%20|\+)*(?:wget|curl|bash|sh|nc|cat|id|whoami)(?:%20|\+|%7c|;|%3b|&|$)|(?:system|passthru|shell_exec|proc_open|popen|eval|assert)(?:\(|%28)|allow_url_include|auto_prepend_file|invokefunction)`},
	{"kp_waf_ua", "$http_user_agent", `(?:sqlmap|nikto|nmap|masscan|zgrab|acunetix|nessus|wpscan|dirbuster|gobuster|feroxbuster|nuclei|jaeles|havij|commix|whatweb)`},
}

var wafReasons = map[string]string{"kp_waf_sqli": "sqli", "kp_waf_xss": "xss", "kp_waf_trav": "traversal", "kp_waf_scan": "scanner", "kp_waf_rce": "rce", "kp_waf_ua": "bad-ua"}

// Search engines a visitor may claim to be, by the crawler list that proves it.
var wafBotClaims = map[string]string{"google": "googlebot|google-inspectiontool|adsbot-google", "bing": "bingbot", "apple": "applebot", "duckduckgo": "duckduckbot"}

const (
	wafSampleRate = 10 // percent of requests whose response time is logged
)

// RenderWAFHTTP renders the shared part. bots is the crawler list that is installed with it: an
// engine without known addresses is never called fake.
func RenderWAFHTTP(c spec.WAFConfig, bots string) string {
	var b strings.Builder
	b.WriteString(managedHeader + "# KitePanel WAF: shared maps and zones.\n")
	fmt.Fprintf(&b, "geo $kp_waf_white { default 0; include %s/white.conf; }\n", wafDir)
	fmt.Fprintf(&b, "geo $kp_waf_black { default 0; include %s/black.conf; include %s/bans.conf; }\n", wafDir, wafDir)
	fmt.Fprintf(&b, "geo $kp_waf_geo { include %s/geo.conf; }\n", wafDir)
	fmt.Fprintf(&b, "geo $kp_waf_feed { default 0; include %s/feeds.conf; }\n", wafDir)
	fmt.Fprintf(&b, "geo $kp_waf_goodbot { default 0; include %s; }\n", goodBotsConf)
	for _, p := range wafPatterns {
		fmt.Fprintf(&b, "map %s $%s { default \"\"; \"~*%s\" \"%s\"; }\n", p.Source, p.Var, p.Re, wafReasons[p.Var])
	}
	have := goodBotSections(bots)
	b.WriteString("map $http_user_agent $kp_waf_claim { default 0; ")
	for _, src := range goodBotSources {
		if re := wafBotClaims[src.name]; re != "" && len(have[src.name]) > 0 {
			fmt.Fprintf(&b, "\"~*(?:%s)\" 1; ", re)
		}
	}
	b.WriteString("}\n")
	b.WriteString("map \"$kp_waf_claim$kp_waf_goodbot\" $kp_waf_fake { default 0; \"10\" 1; }\n")
	list := func(name, src, prefix string, list []string, uri bool) {
		fmt.Fprintf(&b, "map %s $%s {\n    default 0;\n", src, name)
		for _, p := range list {
			fmt.Fprintf(&b, "    \"~*%s%s\" 1;\n", prefix, wafLiteral(p, uri))
		}
		b.WriteString("}\n")
	}
	list("kp_waf_ualist", "$http_user_agent", "", c.UABlack, false)
	list("kp_waf_uaok", "$http_user_agent", "", c.UAWhite, false)
	list("kp_waf_words", "$request_uri", "", c.Words, true)
	// $uri is decoded and has no "..": an address cannot be disguised. The value is kept for the whole
	// request, so a later internal redirect (try_files) does not change it.
	list("kp_waf_urllist", "$uri", "^", c.URLBlack, false)
	list("kp_waf_urlok", "$uri", "^", c.URLWhite, false)
	// Allowed IPs and verified search engine crawlers are never rate limited (empty key).
	b.WriteString("map \"$kp_waf_white$kp_waf_goodbot\" $kp_waf_key { \"~1\" \"\"; default $binary_remote_addr; }\n")
	// Declared here so the maps below never depend on a website's "set": without it a
	// WAF site whose vhost is gone (deleted) makes every nginx -t fail with "unknown variable".
	b.WriteString("map $host $kp_waf_reason { default \"\"; }\nmap $host $kp_waf_id { default \"\"; }\n")
	for _, r := range c.Regions {
		if !r.Enabled {
			continue
		}
		// "" = unknown (private address, or no country database): never blocked.
		in, out := 1, 0
		if r.Mode == "allow" {
			in, out = 0, 1
		}
		fmt.Fprintf(&b, "map $kp_waf_geo $kp_waf_rg_%s { default %d; \"\" 0;%s }\n", r.ID, out, countryMap(r.Countries, in))
	}
	for _, r := range c.Custom {
		if !r.Enabled {
			continue
		}
		for i, cond := range r.Conds {
			switch cond.Field {
			case "ip":
				fmt.Fprintf(&b, "geo $%s { default 0; %s}\n", condVar(r, i), strings.ReplaceAll(renderIPList(spec.WAFFields(cond.Value)), "\n", " "))
			case "country":
				in, out := 1, 0
				if cond.Op == "not_equals" {
					in, out = 0, 1
				}
				fmt.Fprintf(&b, "map $kp_waf_geo $%s { default %d; \"\" 0;%s }\n", condVar(r, i), out, countryMap(spec.WAFFields(cond.Value), in))
			}
		}
	}
	if slices.ContainsFunc(c.Sites, func(s spec.WAFSite) bool { return s.Enabled }) {
		// $kp_waf_reason is set by protected websites; a request refused by limit_req is a CC block.
		b.WriteString("map \"$kp_waf_reason|$limit_req_status\" $kp_waf_rule { default \"\"; \"~^\\|REJECTED$\" \"cc\"; \"~^([^|]+)\\|\" \"$1\"; }\n")
		// An error page is an internal redirect: a GET without a query. A map keeps its first value,
		// so the rules and the log still see the visitor's request.
		b.WriteString("map $request_method $kp_waf_method { default $request_method; }\nmap $args $kp_waf_args { default $args; }\n")
		b.WriteString(`log_format kp_waf escape=json '{"t":$msec,"ip":"$remote_addr","host":"$host","m":"$kp_waf_method","u":"$request_uri","s":$status,"r":"$kp_waf_rule","id":"$kp_waf_id","ua":"$http_user_agent"}';` + "\n")
		// Response times: a sample is enough for an average.
		fmt.Fprintf(&b, "split_clients $request_id $kp_waf_sample { %d%% 1; * 0; }\nlog_format kp_perf '$msec $request_time';\n", wafSampleRate)
	}
	for _, s := range c.Sites {
		if s.Enabled && s.CC.Enabled {
			fmt.Fprintf(&b, "limit_req_zone $kp_waf_key zone=kp_cc_%s:10m rate=%dr/s;\n", zoneID(s.ID), s.CC.Rate)
		}
	}
	for _, l := range c.Limits {
		if !l.Enabled {
			continue
		}
		key := "$binary_remote_addr"
		if l.By == "ip_ua" {
			key = `"$binary_remote_addr$http_user_agent"`
		}
		// Named by id, not by position: nginx refuses a reload that gives a zone another key.
		fmt.Fprintf(&b, "map $uri $kp_lim_on_%s { default 0; \"~*^%s\" 1; }\n", l.ID, wafLiteral(l.Path, false))
		fmt.Fprintf(&b, "map \"$kp_lim_on_%[1]s$kp_waf_white$kp_waf_goodbot\" $kp_lim_%[1]s_%[2]s { default \"\"; \"100\" %[3]s; }\n", l.ID, l.By, key)
		fmt.Fprintf(&b, "limit_req_zone $kp_lim_%[1]s_%[2]s zone=kp_lim_%[1]s_%[2]s:5m rate=%[3]dr/%[4]s;\n", l.ID, l.By, l.Rate, l.Per)
	}
	return b.String()
}

func countryMap(codes []string, v int) string {
	var b strings.Builder
	for i, cc := range codes {
		if !slices.Contains(codes[:i], cc) {
			fmt.Fprintf(&b, " %s %d;", cc, v)
		}
	}
	return b.String()
}

func condVar(r spec.WAFCustom, i int) string { return fmt.Sprintf("kp_waf_c_%s_%d", r.ID, i) }

var condSource = map[string]string{"url": "$request_uri", "query": "$kp_waf_args", "ua": "$http_user_agent", "referer": "$http_referer", "cookie": "$http_cookie", "method": "$kp_waf_method"}

// condExpr is the nginx "if" test of one condition.
func condExpr(r spec.WAFCustom, i int) string {
	c := r.Conds[i]
	switch c.Field {
	case "country":
		return "$" + condVar(r, i)
	case "ip":
		if c.Op == "not_equals" {
			return "$" + condVar(r, i) + " = 0"
		}
		return "$" + condVar(r, i)
	}
	re, op := wafLiteral(c.Value, c.Field == "url" || c.Field == "query"), "~*"
	switch c.Op {
	case "equals", "not_equals":
		re = "^" + re + "$"
	case "starts":
		re = "^" + re
	case "ends":
		re += "$"
	}
	if strings.HasPrefix(c.Op, "not_") {
		op = "!~*"
	}
	return fmt.Sprintf("%s %s \"%s\"", condSource[c.Field], op, re)
}

// wafLiteral turns a user pattern into an nginx regex: literal text, * as a wildcard.
func wafLiteral(p string, uri bool) string {
	var b strings.Builder
	for _, r := range p {
		switch {
		case r == '*':
			b.WriteString(".*")
		case r == ' ' && uri:
			b.WriteString(`(?:%20|\+| )`)
		case strings.ContainsRune(`.?+()[]{}|^$\`, r):
			b.WriteRune('\\')
			b.WriteRune(r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func RenderWAFSite(s spec.WAFSite, c spec.WAFConfig) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# KitePanel WAF for %s (mode: %s)\n", s.Domain, s.Mode)
	if s.CDN {
		// Only the CDN's own servers may tell the visitor's address: anyone else could make one up.
		for _, p := range append(slices.Clone(cloudflareRanges), ipPrefixes(c.CDNRanges)...) {
			fmt.Fprintf(&b, "set_real_ip_from %s;\n", p)
		}
		b.WriteString("real_ip_header X-Forwarded-For;\nreal_ip_recursive on;\n")
	}
	b.WriteString("set $kp_waf_seen $kp_waf_method;\n") // read it before any redirect
	b.WriteString("set $kp_waf_reason \"\";\nset $kp_waf_id \"\";\nset $kp_waf_code 403;\n")
	when := func(on bool, cond, reason string) {
		if on {
			fmt.Fprintf(&b, "if (%s) { set $kp_waf_reason \"%s\"; }\n", cond, reason)
		}
	}
	// User agent checks come first, so the user agent allow list cannot lift anything else.
	when(s.BadUA, "$kp_waf_ua", "bad-ua")
	when(s.EmptyUA, `$http_user_agent = ""`, "empty-ua")
	when(s.FakeBot, "$kp_waf_fake", "fake-bot")
	when(len(c.UABlack) > 0, "$kp_waf_ualist", "ua-list")
	when(len(c.UAWhite) > 0, "$kp_waf_uaok", "")
	on := map[string]bool{"kp_waf_sqli": s.SQLi, "kp_waf_xss": s.XSS, "kp_waf_trav": s.Trav, "kp_waf_scan": s.Scanner, "kp_waf_rce": s.RCE}
	for _, p := range wafPatterns {
		when(on[p.Var], "$"+p.Var, wafReasons[p.Var])
	}
	when(s.Methods, `$kp_waf_method !~ "^(?:GET|HEAD|POST|PUT|PATCH|DELETE|OPTIONS)$"`, "method")
	when(len(c.Words) > 0, "$kp_waf_words", "words")
	when(len(c.URLBlack) > 0, "$kp_waf_urllist", "url-list")
	codes := map[int]bool{403: true}
	custom := func(action string) {
		for _, r := range c.Custom {
			if !r.Enabled || r.Action != action || !spec.ForSite(r.Sites, s.ID) {
				continue
			}
			b.WriteString("set $kp_waf_m \"\";\n")
			for i := range r.Conds {
				fmt.Fprintf(&b, "if (%s) { set $kp_waf_m \"${kp_waf_m}1\"; }\n", condExpr(r, i))
			}
			all := strings.Repeat("1", len(r.Conds))
			if action == "allow" {
				fmt.Fprintf(&b, "if ($kp_waf_m = %s) { set $kp_waf_reason \"\"; }\n", all)
				continue
			}
			codes[r.Status] = true
			fmt.Fprintf(&b, "if ($kp_waf_m = %s) { set $kp_waf_reason \"custom\"; set $kp_waf_id \"%s\"; set $kp_waf_code %d; }\n", all, r.ID, r.Status)
		}
	}
	custom("block")
	for _, r := range c.Regions {
		if r.Enabled && spec.ForSite(r.Sites, s.ID) {
			codes[r.Status] = true
			fmt.Fprintf(&b, "if ($kp_waf_rg_%s) { set $kp_waf_reason \"region\"; set $kp_waf_id \"%[1]s\"; set $kp_waf_code %d; }\n", r.ID, r.Status)
		}
	}
	when(len(c.Feeds) > 0, "$kp_waf_feed", "feed")
	when(len(c.URLWhite) > 0, "$kp_waf_urlok", "")
	custom("allow")
	when(true, "$kp_waf_goodbot", "")
	when(true, "$kp_waf_black", "blacklist")
	when(true, "$kp_waf_white", "")
	b.WriteString("if ($kp_waf_reason !~ \"^(?:custom|region)$\") { set $kp_waf_id \"\"; set $kp_waf_code 403; }\n")
	if s.Mode == "block" {
		// The error page for a block is an internal redirect that runs these rules again:
		// it must not be blocked too, or nginx falls back to its own page.
		b.WriteString("set $kp_waf_block \"$kp_waf_reason:$kp_waf_code\";\n")
		fmt.Fprintf(&b, "if ($uri ~ \"^%s\") { set $kp_waf_block \"\"; }\n", spec.ErrorPageURI)
		for _, n := range []int{403, 404, 444, 503} {
			if codes[n] {
				fmt.Fprintf(&b, "if ($kp_waf_block ~ \"^[a-z-]+:%d$\") { return %[1]d; }\n", n)
			}
		}
	}
	limited := s.CC.Enabled
	if s.CC.Enabled {
		b.WriteString(limitReq("kp_cc_"+zoneID(s.ID), s.CC.Burst))
	}
	for _, l := range c.Limits {
		if l.Enabled && spec.ForSite(l.Sites, s.ID) {
			limited = true
			b.WriteString(limitReq("kp_lim_"+l.ID+"_"+l.By, l.Burst))
		}
	}
	if limited {
		fmt.Fprintf(&b, "limit_req_status %d;\n", s.CC.Answer())
	}
	fmt.Fprintf(&b, "access_log %s/%s/waf.log kp_waf if=$kp_waf_rule;\n", spec.SiteLogRoot, s.Domain)
	fmt.Fprintf(&b, "access_log %s/%s/perf.log kp_perf if=$kp_waf_sample;\n", spec.SiteLogRoot, s.Domain)
	return b.String()
}

func limitReq(zone string, burst int) string {
	if burst == 0 { // nginx refuses "burst=0"
		return "limit_req zone=" + zone + ";\n"
	}
	return fmt.Sprintf("limit_req zone=%s burst=%d nodelay;\n", zone, burst)
}

// ipPrefixes turns IPs, CIDRs and from-to ranges into what nginx reads, each once.
func ipPrefixes(list []string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(s string) {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	for _, ip := range list {
		if a, b, ok := spec.ParseIPRange(ip); ok {
			for _, p := range rangePrefixes(a, b) {
				add(p.String())
			}
		} else {
			add(ip)
		}
	}
	return out
}

func renderIPList(list []string) string {
	var b strings.Builder
	for _, ip := range ipPrefixes(list) {
		fmt.Fprintf(&b, "%s 1;\n", ip)
	}
	return b.String()
}

// Cloudflare's published edge ranges (https://www.cloudflare.com/ips/).
var cloudflareRanges = []string{
	"173.245.48.0/20", "103.21.244.0/22", "103.22.200.0/22", "103.31.4.0/22", "141.101.64.0/18", "108.162.192.0/18",
	"190.93.240.0/20", "188.114.96.0/20", "197.234.240.0/22", "198.41.128.0/17", "162.158.0.0/15", "104.16.0.0/13",
	"104.24.0.0/14", "172.64.0.0/13", "131.0.72.0/22",
	"2400:cb00::/32", "2606:4700::/32", "2803:f800::/32", "2405:b500::/32", "2405:8100::/32", "2a06:98c0::/29", "2c0f:f248::/32",
}

// wafCountries lists the countries any rule needs.
func wafCountries(c spec.WAFConfig) []string {
	var out []string
	for _, r := range c.Regions {
		if r.Enabled {
			out = append(out, r.Countries...)
		}
	}
	for _, r := range c.Custom {
		for _, cond := range r.Conds {
			if r.Enabled && cond.Field == "country" {
				out = append(out, spec.WAFFields(cond.Value)...)
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// --- sync ---

func (e *Executor) WAFRun(ctx context.Context, j spec.WAFJob) error {
	switch j.Op {
	case "geoip":
		// Refresh the database, then re-render so region blocks use the new ranges.
		if err := e.geoUpdate(ctx); err != nil {
			return err
		}
		if !e.DryRun && !haveCmd("nginx") {
			return nil // nothing to re-render yet
		}
	case "sync":
	default:
		return errors.New("unknown WAF operation")
	}
	c := j.Config
	if err := c.Validate(); err != nil {
		return err
	}
	bots := e.goodBotsFile(ctx)
	files := map[string]string{
		wafHTTPConf:            RenderWAFHTTP(c, bots),
		wafDir + "/white.conf": renderIPList(c.Whitelist),
		wafDir + "/black.conf": renderIPList(c.Blacklist),
	}
	geo, err := geoBlockConf(wafCountries(c))
	if err != nil {
		e.Log("region blocking skipped: " + err.Error())
	}
	files[wafDir+"/geo.conf"] = geo
	files[goodBotsConf] = bots
	files[feedsConf()] = e.feedsFile(ctx, c.Feeds)
	if _, err := os.Stat(wafDir + "/bans.conf"); err != nil {
		files[wafDir+"/bans.conf"] = ""
	}
	keep := map[string]bool{}
	for _, s := range c.Sites {
		if s.Enabled {
			files[wafSiteConf(s.Domain)] = RenderWAFSite(s, c)
			keep[s.Domain+".conf"] = true
		}
	}
	// Snapshot everything we touch so a failed nginx -t restores the old state.
	old := map[string][]byte{}
	for p := range files {
		if b, err := os.ReadFile(p); err == nil {
			old[p] = b
		}
	}
	var stale []string
	if ents, err := os.ReadDir(wafDir + "/sites"); err == nil {
		for _, en := range ents {
			if !keep[en.Name()] {
				p := wafDir + "/sites/" + en.Name()
				if b, err := os.ReadFile(p); err == nil {
					old[p] = b
				}
				stale = append(stale, p)
			}
		}
	}
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		if e.DryRun && (p == wafHTTPConf || strings.HasPrefix(p, wafDir+"/sites/")) {
			e.Log("--- " + p + " ---\n" + strings.TrimRight(files[p], "\n"))
		}
		if err := e.writeFile(p, []byte(files[p]), 0o644); err != nil {
			return err
		}
	}
	for _, p := range stale {
		e.Log("remove " + p)
		if !e.DryRun {
			_ = os.Remove(p)
		}
	}
	restore := func() {
		if e.DryRun {
			return
		}
		for _, p := range paths {
			if b, ok := old[p]; ok {
				_ = os.WriteFile(p, b, 0o644)
			} else {
				_ = os.Remove(p)
			}
		}
		for _, p := range stale {
			_ = os.WriteFile(p, old[p], 0o644)
		}
	}
	if err := e.cmd(ctx, "nginx", "-t"); err != nil {
		restore()
		return errors.New("nginx rejected the WAF configuration; the previous rules were restored")
	}
	if err := e.cmd(ctx, "systemctl", "reload", "nginx"); err != nil {
		restore()
		return errors.New("reloading nginx failed; the previous rules were restored")
	}
	if !e.DryRun {
		b, _ := json.Marshal(c)
		_ = os.MkdirAll(filepath.Dir(wafState), 0o700)
		_ = os.WriteFile(wafState, b, 0o600)
		wafBans.configure(c)
		wafBans.loadGoodBots()
	}
	n := 0
	for _, s := range c.Sites {
		if s.Enabled {
			n++
		}
	}
	e.Log(fmt.Sprintf("WAF active on %d website(s); %d blocked IPs, %d allowed IPs, %d region rules, %d custom rules, %d traffic limits", n, len(c.Blacklist), len(c.Whitelist), len(c.Regions), len(c.Custom), len(c.Limits)))
	return nil
}

// zoneID turns a website id into an nginx zone name part (hex only).
func zoneID(id string) string { return strings.ReplaceAll(id, "-", "") }
