package agent

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kitepanel/kitepanel/internal/spec"
)

func TestWAFPatterns(t *testing.T) {
	attacks := map[string][]string{
		"kp_waf_sqli": {"/p?id=1%20UNION%20SELECT%20password%20FROM%20users", "/p?id=1+union+all+select+1,2", "/p?q=1'%20or%20'1'='1", "/x?a=sleep(5)", "/x?id=1/**/UNION/**/SELECT/**/1"},
		"kp_waf_xss":  {"/s?q=%3Cscript%3Ealert(1)%3C/script%3E", "/s?q=<svg/onload=alert(1)>", "/r?u=javascript:alert(1)", "/s?q=%3Cimg%20src=x%20onerror%3Dalert(1)%3E"},
		"kp_waf_trav": {"/d?f=../../etc/passwd", "/d?f=..%2f..%2fetc%2fpasswd", "/d?f=%2e%2e%2fsecret"},
		"kp_waf_scan": {"/.env", "/.git/config", "/vendor/phpunit/phpunit/src/Util/PHP/eval-stdin.php"},
	}
	benign := []string{"/", "/blog/union-station-review", "/search?q=select+a+plan", "/products?sort=price&order=desc", "/docs/the-select-element",
		"/img/onerror-handling.png", "/a/b/c.js?v=2", "/user/O'Brien", "/static/..hidden", "/environment", "/.well-known/acme-challenge/x"}
	for _, p := range wafPatterns {
		re := regexp.MustCompile("(?i)" + p.Re)
		for _, a := range attacks[p.Var] {
			if !re.MatchString(a) {
				t.Errorf("%s missed %s", p.Var, a)
			}
		}
		if p.Source == "$request_uri" {
			for _, b := range benign {
				if re.MatchString(b) {
					t.Errorf("%s false positive on %s", p.Var, b)
				}
			}
		}
	}
}

func TestWAFLiteralAndPrefixes(t *testing.T) {
	re := regexp.MustCompile("(?i)" + wafLiteral("/xmlrpc.php*evil (x)", true))
	if !re.MatchString("/xmlrpc.php?q=evil%20(x)") || re.MatchString("/xmlrpcXphp") {
		t.Error("literal escaping")
	}
	ps := rangePrefixes(netip.MustParseAddr("1.0.0.0"), netip.MustParseAddr("1.0.3.255"))
	if len(ps) != 1 || ps[0].String() != "1.0.0.0/22" {
		t.Errorf("%v", ps)
	}
	ps = rangePrefixes(netip.MustParseAddr("10.0.0.1"), netip.MustParseAddr("10.0.0.6"))
	if fmt.Sprint(ps) != "[10.0.0.1/32 10.0.0.2/31 10.0.0.4/31 10.0.0.6/32]" {
		t.Errorf("%v", ps)
	}
	ps = rangePrefixes(netip.MustParseAddr("2001:db8::"), netip.MustParseAddr("2001:db8:ffff:ffff:ffff:ffff:ffff:ffff"))
	if len(ps) != 1 || ps[0].String() != "2001:db8::/32" {
		t.Errorf("%v", ps)
	}
}

func TestWAFConfigValidate(t *testing.T) {
	ok := spec.WAFConfig{Sites: []spec.WAFSite{{ID: tid(1), Domain: "a.com", Enabled: true, Mode: "block", CC: spec.WAFCC{Enabled: true, Rate: 10, Burst: 20}}},
		Custom: []spec.WAFCustom{urlRule("rule1", "/xmlrpc.php")}, Blacklist: []string{"1.2.3.4", "10.0.0.0/8", "10.0.0.1-10.0.0.9"}}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	// Nothing a person types may leave its place in the nginx file.
	evil := []string{`a"; return 200; #`, "${host}", "a\nb", `a\b`, "a;b", "a{b", "$uri", "  ", "**"}
	for _, v := range evil {
		for _, f := range []string{"url", "query", "ua", "referer", "cookie", "method", "ip", "country"} {
			for _, op := range []string{"contains", "equals"} {
				if (spec.WAFCond{Field: f, Op: op, Value: v}).Validate() == nil {
					t.Errorf("accepted %s %s %q", f, op, v)
				}
			}
		}
		for i, c := range []spec.WAFConfig{{Blacklist: []string{v}}, {Whitelist: []string{v}}, {CDNRanges: []string{v}}, {UABlack: []string{v}}, {UAWhite: []string{v}},
			{URLBlack: []string{v}}, {URLWhite: []string{v}}, {Words: []string{v}}, {Feeds: []string{v}},
			{Regions: []spec.WAFRegion{{ID: "abcd", Mode: "block", Status: 403, Countries: []string{v}}}},
			{Regions: []spec.WAFRegion{{ID: v, Mode: "block", Status: 403, Countries: []string{"CN"}}}},
			{Limits: []spec.WAFLimit{{ID: "abcd", Name: "x", Path: v, By: "ip", Per: "s", Rate: 1}}},
			{Limits: []spec.WAFLimit{{ID: "abcd", Name: "x", Path: "/", By: v, Per: "s", Rate: 1}}},
			{Custom: []spec.WAFCustom{urlRule(v, "/x")}}} {
			if c.Validate() == nil {
				t.Errorf("config %d accepted %q", i, v)
			}
		}
	}
	for _, r := range []string{"1.2.3.9-1.2.3.1", "1.2.3.4-::1", "1.2.3.4-", "-1.2.3.4"} {
		if spec.ValidWAFIP(r) {
			t.Errorf("accepted range %q", r)
		}
	}
	dup := ok
	dup.Limits = []spec.WAFLimit{{ID: "rule1", Name: "x", Path: "/", By: "ip", Per: "s", Rate: 1}}
	if dup.Validate() == nil {
		t.Error("two rules with one id accepted")
	}
}

func urlRule(id, text string) spec.WAFCustom {
	return spec.WAFCustom{ID: id, Name: "rule", Enabled: true, Action: "block", Status: 403, Conds: []spec.WAFCond{{Field: "url", Op: "contains", Value: text}}}
}

// TestWAFNginx renders the config, runs a real nginx on a free port and checks verdicts.
func TestWAFNginx(t *testing.T) {
	bin, err := exec.LookPath("nginx")
	if err != nil {
		t.Skip("nginx not installed")
	}
	dir := t.TempDir()
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	cfg := spec.WAFConfig{
		Sites: []spec.WAFSite{{ID: tid(7), Domain: "waf.test", Enabled: true, Mode: "block", SQLi: true, XSS: true, Trav: true, Scanner: true, BadUA: true,
			CC: spec.WAFCC{Enabled: true, Rate: 1, Burst: 3}}},
		Custom: []spec.WAFCustom{urlRule("rule1", "/xmlrpc.php")}, UABlack: []string{"EvilBot*"},
		Blacklist: []string{"127.0.0.2"}, Whitelist: []string{"127.0.0.3"},
	}
	fix := func(s string) string {
		s = strings.ReplaceAll(s, wafDir, dir+"/waf")
		return strings.ReplaceAll(s, spec.SiteLogRoot, dir+"/logs")
	}
	os.MkdirAll(dir+"/waf/sites", 0o755)
	os.MkdirAll(dir+"/logs/waf.test", 0o755)
	os.WriteFile(dir+"/waf/white.conf", []byte(renderIPList(cfg.Whitelist)), 0o644)
	os.WriteFile(dir+"/waf/black.conf", []byte(renderIPList(cfg.Blacklist)), 0o644)
	os.WriteFile(dir+"/waf/bans.conf", nil, 0o644)
	os.WriteFile(dir+"/waf/geo.conf", nil, 0o644)
	os.WriteFile(dir+"/waf/feeds.conf", nil, 0o644)
	os.WriteFile(dir+"/waf/goodbots.conf", []byte(renderGoodBots(map[string][]netip.Prefix{"bing": {netip.MustParsePrefix("127.0.0.4/32")}})), 0o644)
	os.WriteFile(dir+"/waf/sites/waf.test.conf", []byte(fix(RenderWAFSite(cfg.Sites[0], cfg))), 0o644)
	conf := fmt.Sprintf(`pid %[1]s/nginx.pid;
error_log %[1]s/error.log;
events {}
http {
    access_log off;
    client_body_temp_path %[1]s/tmp; proxy_temp_path %[1]s/tmp; fastcgi_temp_path %[1]s/tmp; uwsgi_temp_path %[1]s/tmp; scgi_temp_path %[1]s/tmp;
%[2]s
    server {
        listen 127.0.0.1:%[3]d;
        server_name waf.test;
        access_log %[1]s/logs/waf.test/access.log;
        include %[1]s/waf/sites/waf.test.con[f];
        root %[1]s/www;
    }
}
`, dir, fix(RenderWAFHTTP(cfg, "")), port)
	os.MkdirAll(dir+"/www/search", 0o755)
	for _, f := range []string{"/www/index.html", "/www/search/index.html", "/www/p", "/www/s"} {
		os.WriteFile(dir+f, []byte("ok\n"), 0o644)
	}
	os.WriteFile(dir+"/nginx.conf", []byte(conf), 0o644)
	if out, err := exec.Command(bin, "-t", "-e", "stderr", "-p", dir, "-c", dir+"/nginx.conf").CombinedOutput(); err != nil {
		t.Fatalf("nginx -t: %v\n%s\n%s", err, out, conf)
	}
	srv := exec.Command(bin, "-e", "stderr", "-p", dir, "-c", dir+"/nginx.conf", "-g", "daemon off;")
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer srv.Process.Kill()
	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	for i := 0; i < 50; i++ {
		if c, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port)); err == nil {
			c.Close()
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	get := func(path, ua, from string) int {
		d := &net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP(from)}}
		c := &http.Client{Transport: &http.Transport{DialContext: d.DialContext}}
		req, _ := http.NewRequest("GET", base+path, nil)
		req.Host = "waf.test"
		if ua != "" {
			req.Header.Set("User-Agent", ua)
		}
		res, err := c.Do(req)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		res.Body.Close()
		time.Sleep(1100 * time.Millisecond) // stay under the 1 r/s limit
		return res.StatusCode
	}
	cases := []struct {
		path, ua, from string
		want           int
	}{
		{"/", "", "127.0.0.1", 200},
		{"/p?id=1%20UNION%20SELECT%201", "", "127.0.0.1", 403},
		{"/s?q=%3Cscript%3E", "", "127.0.0.1", 403},
		{"/.env", "", "127.0.0.1", 403},
		{"/xmlrpc.php", "", "127.0.0.1", 403},
		{"/", "EvilBot/2.0", "127.0.0.1", 403},
		{"/", "sqlmap/1.8", "127.0.0.1", 403},
		{"/", "", "127.0.0.2", 403},                            // blacklisted
		{"/p?id=1%20UNION%20SELECT%201", "", "127.0.0.3", 200}, // whitelisted
		{"/search/?q=select+a+plan", "", "127.0.0.1", 200},
		{"/p?id=1%20UNION%20SELECT%201", "Googlebot/2.1", "127.0.0.4", 200}, // verified crawler IP
		{"/p?id=1%20UNION%20SELECT%201", "Googlebot/2.1", "127.0.0.1", 403}, // the user agent alone is not trusted
	}
	for _, c := range cases {
		if got := get(c.path, c.ua, c.from); got != c.want {
			t.Errorf("%s ua=%q from %s: got %d, want %d", c.path, c.ua, c.from, got, c.want)
		}
	}
	// flood: burst 3 at 1 r/s, so a quick run of 10 must see 429s
	n429 := 0
	for i := 0; i < 10; i++ {
		req, _ := http.NewRequest("GET", base+"/", nil)
		req.Host = "waf.test"
		if res, err := http.DefaultClient.Do(req); err == nil {
			if res.StatusCode == 429 {
				n429++
			}
			res.Body.Close()
		}
	}
	if n429 == 0 {
		t.Error("rate limit never returned 429")
	}
	// A verified crawler is never rate limited.
	bot := &http.Client{Transport: &http.Transport{DialContext: (&net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP("127.0.0.4")}}).DialContext}}
	for i := 0; i < 10; i++ {
		req, _ := http.NewRequest("GET", base+"/", nil)
		req.Host = "waf.test"
		if res, err := bot.Do(req); err == nil {
			if res.StatusCode == 429 {
				t.Fatal("a verified crawler was rate limited")
			}
			res.Body.Close()
		}
	}
	time.Sleep(200 * time.Millisecond)
	raw, _ := os.ReadFile(dir + "/logs/waf.test/waf.log")
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	rules := map[string]int{}
	for _, l := range lines {
		ev := parseWAFLine([]byte(l))
		if ev.Time == 0 || ev.IP == "" {
			t.Fatalf("unparsable waf.log line: %s", l)
		}
		rules[ev.Result]++
	}
	for _, r := range []string{"sqli", "xss", "scanner", "custom", "ua-list", "bad-ua", "blacklist", "cc"} {
		if rules[r] == 0 {
			t.Errorf("no %s entry in waf.log: %v", r, rules)
		}
	}
	if strings.Contains(string(raw), `"ip":"127.0.0.3"`) {
		t.Error("whitelisted IP logged")
	}
	_ = filepath.Join
}

func TestWAFAutoBan(t *testing.T) {
	dir := t.TempDir()
	logDir := dir + "/a.test"
	os.MkdirAll(logDir, 0o755)
	w := &wafBanner{offsets: map[string]int64{}, hits: map[string][]int64{}, bans: map[string]WAFBan{}}
	w.configure(spec.WAFConfig{Sites: []spec.WAFSite{{ID: tid(1), Domain: "a.test", Enabled: true}}, Whitelist: []string{"10.0.0.0/8"},
		AutoBan: spec.WAFAutoBan{Enabled: true, Threshold: 5, Minutes: 10}})
	old := wafLogRoot
	wafLogRoot = dir
	defer func() { wafLogRoot = old }()
	path := dir + "/a.test/waf.log"
	w.offsets[path] = 0
	now := time.Now()
	line := func(ip string) string {
		return fmt.Sprintf(`{"t":%d.123,"ip":"%s","host":"a.test","m":"GET","u":"/.env","s":403,"r":"scanner","ua":"x"}`+"\n", now.Unix(), ip)
	}
	var b strings.Builder
	for i := 0; i < 6; i++ {
		b.WriteString(line("203.0.113.9"))
		b.WriteString(line("10.1.2.3"))
	}
	b.WriteString(line("198.51.100.1"))
	os.WriteFile(path, []byte(b.String()), 0o644)
	if !w.tick(now) {
		t.Fatal("expected a ban")
	}
	list := w.list()
	if len(list) != 1 || list[0].IP != "203.0.113.9" {
		t.Fatalf("%+v", list)
	}
	if w.tick(now.Add(11 * time.Minute)); len(w.list()) != 0 {
		t.Error("ban did not expire")
	}
}

func TestGoodBots(t *testing.T) {
	raw := []byte(`{"creationTime":"x","prefixes":[{"ipv4Prefix":"66.249.64.0/27"},{"ipv6Prefix":"2001:4860:4801:10::/64"},{"ipv4Prefix":"66.249.64.0/27"}]}`)
	ps, err := parseGoodBots(raw)
	if err != nil || len(ps) != 3 {
		t.Fatalf("parse: %v %v", ps, err)
	}
	if _, err := parseGoodBots([]byte(`{"prefixes":[{"ipv4Prefix":"1.2.3.4/33"}]}`)); err == nil {
		t.Fatal("bad range accepted")
	}
	if _, err := parseGoodBots([]byte(`<html>`)); err == nil {
		t.Fatal("html accepted")
	}

	lists := map[string]string{
		"google":         `{"prefixes":[{"ipv4Prefix":"66.249.64.0/27"},{"ipv6Prefix":"2001:4860:4801:10::/64"}]}`,
		"google-special": `{"prefixes":[{"ipv4Prefix":"66.249.64.0/27"}]}`, // duplicate of google: kept once
		"bing":           `{"prefixes":[{"ipv4Prefix":"157.55.39.0/24"}]}`,
		"apple":          `{"prefixes":[{"ipv4Prefix":"17.241.208.160/27"}]}`,
		"duckduckgo":     `{"prefixes":[{"ipv4Prefix":"20.191.45.212/32"}]}`,
	}
	down := map[string]bool{}
	get := func(_ context.Context, url string, _ int64) ([]byte, error) {
		for _, src := range goodBotSources {
			if src.url == url {
				if down[src.name] {
					return nil, errors.New("timeout")
				}
				return []byte(lists[src.name]), nil
			}
		}
		return nil, errors.New("unknown source")
	}
	body, failed, err := downloadGoodBots(context.Background(), get, "")
	if err != nil || len(failed) != 0 {
		t.Fatalf("download: %v %v", failed, err)
	}
	want := "# google\n2001:4860:4801:10::/64 1;\n66.249.64.0/27 1;\n# bing\n157.55.39.0/24 1;\n# apple\n17.241.208.160/27 1;\n# duckduckgo\n20.191.45.212/32 1;\n"
	if body != want {
		t.Fatalf("render:\n%s", body)
	}
	// Bing is down: its saved ranges stay, the others are refreshed.
	down["bing"] = true
	lists["apple"] = `{"prefixes":[{"ipv4Prefix":"17.241.208.192/27"}]}`
	body2, failed, err := downloadGoodBots(context.Background(), get, body)
	if err != nil || !slices.Equal(failed, []string{"bing"}) || !strings.Contains(body2, "157.55.39.0/24 1;") || !strings.Contains(body2, "17.241.208.192/27 1;") || strings.Contains(body2, "17.241.208.160/27") {
		t.Fatalf("partial: %v %v\n%s", failed, err, body2)
	}
	// Everything down and nothing saved: an error, so the caller keeps its file.
	for _, src := range goodBotSources {
		down[src.name] = true
	}
	if _, _, err := downloadGoodBots(context.Background(), get, ""); err == nil {
		t.Fatal("empty list accepted")
	}

	dir := t.TempDir()
	old := goodBotsConf
	defer func() { goodBotsConf = old }()
	goodBotsConf = dir + "/goodbots.conf"
	os.WriteFile(goodBotsConf, []byte(body), 0o644)
	w := &wafBanner{}
	w.loadGoodBots()
	for _, ip := range []string{"fe80::1%x 1; } #", "66.249.64.5", "2001:4860:4801:10::1", "157.55.39.20", "17.241.208.170", "20.191.45.212"} {
		if !w.whitelisted(ip) {
			t.Errorf("%s not recognised as a crawler", ip)
		}
	}
	if w.whitelisted("66.249.65.1") || w.whitelisted("8.8.8.8") {
		t.Fatalf("crawler ranges too wide: %v", w.bots)
	}
}

// A WAF website that was deleted (no vhost sets $kp_waf_reason) must not break nginx -t
// for the remaining or newly created websites.
func TestWAFNginxSiteGone(t *testing.T) {
	bin, err := exec.LookPath("nginx")
	if err != nil {
		t.Skip("nginx not installed")
	}
	dir := t.TempDir()
	cfg := spec.WAFConfig{Sites: []spec.WAFSite{{ID: tid(9), Domain: "gone.test", Enabled: true, Mode: "block", CC: spec.WAFCC{Enabled: true, Rate: 5, Burst: 10}}}}
	os.MkdirAll(dir+"/waf/sites", 0o755)
	for _, f := range []string{"white.conf", "black.conf", "bans.conf", "geo.conf", "feeds.conf", "goodbots.conf"} {
		os.WriteFile(dir+"/waf/"+f, nil, 0o644)
	}
	conf := fmt.Sprintf(`pid %[1]s/nginx.pid;
error_log %[1]s/error.log;
events {}
http {
    access_log off;
    client_body_temp_path %[1]s/tmp; proxy_temp_path %[1]s/tmp; fastcgi_temp_path %[1]s/tmp; uwsgi_temp_path %[1]s/tmp; scgi_temp_path %[1]s/tmp;
%[2]s
    server {
        listen 127.0.0.1:1;
        server_name new.test;
        include %[1]s/waf/sites/new.test.con[f];
    }
}
`, dir, strings.ReplaceAll(RenderWAFHTTP(cfg, ""), wafDir, dir+"/waf"))
	os.WriteFile(dir+"/nginx.conf", []byte(conf), 0o644)
	if out, err := exec.Command(bin, "-t", "-e", "stderr", "-p", dir, "-c", dir+"/nginx.conf").CombinedOutput(); err != nil {
		t.Fatalf("nginx -t: %v\n%s\n%s", err, out, conf)
	}
}
