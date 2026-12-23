package agent

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kitepanel/kitepanel/internal/spec"
)

// wafNginx starts a real nginx with the rendered WAF for waf.test and returns its address and log folder.
func wafNginx(t *testing.T, cfg spec.WAFConfig, bots string, geo string) (addr, logs string) {
	t.Helper()
	bin, err := exec.LookPath("nginx")
	if err != nil {
		t.Skip("nginx not installed")
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	addr = l.Addr().String()
	l.Close()
	fix := func(s string) string {
		return strings.ReplaceAll(strings.ReplaceAll(s, wafDir, dir+"/waf"), spec.SiteLogRoot, dir+"/logs")
	}
	for _, d := range []string{"/waf/sites", "/logs/waf.test", "/www"} {
		os.MkdirAll(dir+d, 0o755)
	}
	for name, body := range map[string]string{"white": renderIPList(cfg.Whitelist), "black": renderIPList(cfg.Blacklist), "bans": "", "feeds": "# spamhaus\n127.0.0.9/32 1;\n", "geo": geo, "goodbots": bots} {
		os.WriteFile(dir+"/waf/"+name+".conf", []byte(body), 0o644)
	}
	os.WriteFile(dir+"/waf/sites/waf.test.conf", []byte(fix(RenderWAFSite(cfg.Sites[0], cfg))), 0o644)
	os.WriteFile(dir+"/www/index.html", []byte("ok\n"), 0o644)
	os.WriteFile(dir+"/www/page.html", []byte("error\n"), 0o644)
	conf := fmt.Sprintf(`pid %[1]s/nginx.pid;
error_log %[1]s/error.log;
events {}
http {
    access_log off;
    client_body_temp_path %[1]s/tmp; proxy_temp_path %[1]s/tmp; fastcgi_temp_path %[1]s/tmp; uwsgi_temp_path %[1]s/tmp; scgi_temp_path %[1]s/tmp;
%[2]s
    server {
        listen %[3]s;
        server_name waf.test;
        access_log %[1]s/logs/waf.test/access.log;
        include %[1]s/waf/sites/waf.test.con[f];
        root %[1]s/www;
        # As in the panel's websites: an error page is an internal redirect that runs the rules again.
        error_page 403 404 503 /_kp_errors/page.html;
        location ^~ /_kp_errors/ { internal; alias %[1]s/www/; }
        # Like a PHP website: every address ends at the index through an internal redirect.
        location / { try_files $uri $uri/ /index.html?$args; }
    }
}
`, dir, fix(RenderWAFHTTP(cfg, bots)), addr)
	os.WriteFile(dir+"/nginx.conf", []byte(conf), 0o644)
	if out, err := exec.Command(bin, "-t", "-e", "stderr", "-p", dir, "-c", dir+"/nginx.conf").CombinedOutput(); err != nil {
		t.Fatalf("nginx -t: %v\n%s\n%s", err, out, conf)
	}
	srv := exec.Command(bin, "-e", "stderr", "-p", dir, "-c", dir+"/nginx.conf", "-g", "daemon off;")
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Process.Signal(os.Interrupt); _ = srv.Wait() })
	for range 50 {
		if c, err := net.Dial("tcp", addr); err == nil {
			c.Close()
			return addr, dir + "/logs/waf.test"
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("nginx did not start")
	return
}

// wafAsk sends one raw request; 0 = the connection was closed without an answer (444).
func wafAsk(t *testing.T, addr, from, method, target string, head ...string) int {
	t.Helper()
	c, err := (&net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP(from)}, Timeout: 3 * time.Second}).Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(3 * time.Second))
	fmt.Fprintf(c, "%s %s HTTP/1.1\r\nHost: waf.test\r\nConnection: close\r\n%s\r\n", method, target, strings.Join(append(head, ""), "\r\n"))
	buf := make([]byte, 12)
	n, _ := c.Read(buf)
	code := 0
	_, _ = fmt.Sscanf(string(buf[:n]), "HTTP/1.1 %d", &code)
	return code
}

func TestWAFRulesNginx(t *testing.T) {
	id := tid(7)
	bots := "# google\n127.0.0.4/32 1;\n"
	cond := func(f, op, v string) spec.WAFCond { return spec.WAFCond{Field: f, Op: op, Value: v} }
	rule := func(rid, action string, status int, c ...spec.WAFCond) spec.WAFCustom {
		return spec.WAFCustom{ID: rid, Name: rid, Enabled: true, Action: action, Status: status, Conds: c}
	}
	off := rule("offrule", "block", 403, cond("url", "contains", "/index"))
	off.Enabled = false
	other := rule("othersite", "block", 403, cond("url", "contains", "/ok"))
	other.Sites = []string{tid(8)}
	cfg := spec.WAFConfig{
		Sites:     []spec.WAFSite{{ID: id, Domain: "waf.test", Enabled: true, Mode: "block", SQLi: true, RCE: true, BadUA: true, EmptyUA: true, FakeBot: true, Methods: true}},
		Blacklist: []string{"127.0.0.20-127.0.0.23"}, Whitelist: []string{"127.0.0.3"}, UABlack: []string{"EvilBot"}, UAWhite: []string{"sqlmap-ours"},
		URLBlack: []string{"/private"}, URLWhite: []string{"/hook"}, Words: []string{"slot gacor"}, Feeds: []string{"spamhaus"},
		Custom: []spec.WAFCustom{off, other,
			rule("both", "block", 404, cond("url", "starts", "/login"), cond("ua", "not_contains", "Mozilla")),
			rule("ends", "block", 444, cond("url", "ends", ".bak")),
			rule("iprule", "block", 503, cond("ip", "equals", "127.0.0.30, 127.0.0.32/31"), cond("query", "equals", "a=1")),
			rule("token", "block", 403, cond("query", "contains", "token=bad"), cond("method", "equals", "POST")),
			rule("okrule", "allow", 403, cond("query", "contains", "trusted=1"), cond("cookie", "contains", "team=yes"))},
		Regions: []spec.WAFRegion{{ID: "region", Enabled: true, Mode: "allow", Countries: []string{"ID"}, Status: 404}},
	}
	addr, logs := wafNginx(t, cfg, bots, "default \"\";\n127.0.0.40/32 ID;\n127.0.0.41/32 \"--\";\n")
	const sqli = "/p?id=1%20UNION%20SELECT%201"
	ua := func(s string) string { return "User-Agent: " + s }
	var refused, logged []string
	moz := ua("Mozilla/5.0")
	for _, c := range []struct {
		name, from, method, target string
		head                       []string
		want                       int
	}{
		{"plain", "127.0.0.1", "GET", "/a/b", []string{moz}, 200},
		{"sqli", "127.0.0.1", "GET", sqli, []string{moz}, 403},
		{"rce", "127.0.0.1", "GET", "/?x=;wget%20http", []string{moz}, 403},
		{"log4shell", "127.0.0.1", "GET", "/?x=$%7Bjndi:ldap", []string{moz}, 403},
		{"harmless id", "127.0.0.1", "GET", "/?cat=1&id=5&system=on&q=cat;dog", []string{moz}, 200},
		{"no user agent", "127.0.0.1", "GET", "/", nil, 403},
		{"ua list", "127.0.0.1", "GET", "/", []string{ua("evilbot/1")}, 403},
		{"ua allowed", "127.0.0.1", "GET", "/", []string{ua("sqlmap-ours")}, 200},
		{"allowed ua lifts nothing else", "127.0.0.1", "GET", sqli, []string{ua("sqlmap-ours")}, 403},
		{"fake googlebot", "127.0.0.1", "GET", "/", []string{ua("Googlebot/2.1")}, 403},
		{"real googlebot", "127.0.0.4", "GET", "/", []string{ua("Googlebot/2.1")}, 200},
		{"bingbot without a list", "127.0.0.1", "GET", "/", []string{ua("bingbot/2.0")}, 200},
		{"method", "127.0.0.1", "PROPFIND", "/", []string{moz}, 403},
		{"words", "127.0.0.1", "GET", "/x?q=Slot%20Gacor", []string{moz}, 403},
		{"url list", "127.0.0.1", "GET", "/private/x", []string{moz}, 403},
		{"url list disguised", "127.0.0.1", "GET", "/a/..//%70rivate/x", []string{moz}, 403},
		{"url allowed", "127.0.0.1", "GET", "/hook/in?id=1%20UNION%20SELECT%201", []string{moz}, 200},
		{"url allowed with a detour", "127.0.0.1", "GET", "/hook/../p?id=1%20UNION%20SELECT%201", []string{moz}, 403},
		{"url allowed in the query", "127.0.0.1", "GET", sqli + "&x=/hook", []string{moz}, 403},
		{"both conditions", "127.0.0.1", "GET", "/login", []string{ua("curl")}, 404},
		{"one condition", "127.0.0.1", "GET", "/login", []string{moz}, 200},
		{"444", "127.0.0.1", "GET", "/db.bak", []string{moz}, 0},
		{"ip rule", "127.0.0.33", "GET", "/?a=1", []string{moz}, 503},
		{"ip rule, other query", "127.0.0.33", "GET", "/?a=12", []string{moz}, 200},
		{"allow rule", "127.0.0.1", "GET", sqli + "&trusted=1", []string{moz, "Cookie: team=yes"}, 200},
		{"half an allow rule", "127.0.0.1", "GET", sqli + "&trusted=1", []string{moz}, 403},
		{"feed", "127.0.0.9", "GET", "/", []string{moz}, 403},
		{"range", "127.0.0.22", "GET", "/hook", []string{moz}, 403},
		{"after the range", "127.0.0.24", "GET", "/", []string{moz}, 200},
		{"allowed ip", "127.0.0.3", "GET", sqli, nil, 200},
		{"allowed country", "127.0.0.40", "GET", "/", []string{moz}, 200},
		{"other country", "127.0.0.41", "GET", "/", []string{moz}, 404},
		{"no cdn: header ignored", "127.0.0.1", "GET", "/", []string{moz, "X-Forwarded-For: 127.0.0.22"}, 200},
		{"query and method", "127.0.0.1", "POST", "/?token=bad", []string{moz, "Content-Length: 0"}, 403},
		{"query, other method", "127.0.0.1", "GET", "/?token=bad", []string{moz}, 200},
	} {
		if got := wafAsk(t, addr, c.from, c.method, c.target, c.head...); got != c.want {
			t.Errorf("%s: got %d, want %d", c.name, got, c.want)
		}
		if c.want != 200 {
			refused = append(refused, c.method+" "+c.target)
		}
	}
	time.Sleep(100 * time.Millisecond)
	raw, _ := os.ReadFile(logs + "/waf.log")
	ids := map[string]string{}
	for l := range strings.Lines(string(raw)) {
		ev := parseWAFLine([]byte(l))
		logged = append(logged, ev.Method+" "+ev.Path)
		if ev.Rule != "" {
			ids[ev.Rule] = ev.Result
		}
		if (ev.Rule != "") != (ev.Result == "custom" || ev.Result == "region") {
			t.Errorf("rule id on the wrong line: %s", l)
		}
	}
	if !slices.Equal(refused, logged) {
		t.Errorf("every refused request must be logged once:\n%q\n%q", refused, logged)
	}
	for want, kind := range map[string]string{"both": "custom", "ends": "custom", "iprule": "custom", "region": "region"} {
		if ids[want] != kind {
			t.Errorf("rule %s not logged: %v", want, ids)
		}
	}
}

func TestWAFCDNAndLimitsNginx(t *testing.T) {
	id := tid(7)
	cfg := spec.WAFConfig{
		Sites:     []spec.WAFSite{{ID: id, Domain: "waf.test", Enabled: true, Mode: "block", CDN: true, CC: spec.WAFCC{Status: 503}}},
		Blacklist: []string{"203.0.113.7"}, CDNRanges: []string{"127.0.0.50"}, Whitelist: []string{"127.0.0.3"},
		Limits: []spec.WAFLimit{{ID: "login", Name: "login", Enabled: true, Path: "/login", By: "ip", Rate: 1, Per: "m", Burst: 2, Ban: 30},
			{ID: "agent", Name: "agent", Enabled: true, Path: "/api", By: "ip_ua", Rate: 1, Per: "m", Burst: 0}},
	}
	addr, logs := wafNginx(t, cfg, "", "")
	if got := wafAsk(t, addr, "127.0.0.50", "GET", "/", "X-Forwarded-For: 203.0.113.7"); got != 403 {
		t.Errorf("visitor behind the CDN not recognised: %d", got)
	}
	if got := wafAsk(t, addr, "127.0.0.1", "GET", "/", "X-Forwarded-For: 203.0.113.7"); got != 200 {
		t.Errorf("a stranger's X-Forwarded-For was believed: %d", got)
	}
	run := func(from string, targets ...string) (out []int) {
		for _, x := range targets {
			out = append(out, wafAsk(t, addr, from, "GET", x))
		}
		return out
	}
	// Disguised spellings share the limit; other pages do not.
	if got := fmt.Sprint(run("127.0.0.60", "/login", "//login", "/%6cogin", "/x/../login", "/other")); got != "[200 200 200 503 200]" {
		t.Errorf("limit: %s", got)
	}
	if got := fmt.Sprint(run("127.0.0.3", "/login", "/login", "/login", "/login", "/login")); got != "[200 200 200 200 200]" {
		t.Errorf("an allowed address was limited: %s", got)
	}
	a := []int{wafAsk(t, addr, "127.0.0.61", "GET", "/api", "User-Agent: a"), wafAsk(t, addr, "127.0.0.61", "GET", "/api", "User-Agent: a"), wafAsk(t, addr, "127.0.0.61", "GET", "/api", "User-Agent: b")}
	if fmt.Sprint(a) != "[200 503 200]" {
		t.Errorf("limit per address and user agent: %v", a)
	}
	time.Sleep(100 * time.Millisecond)
	raw, _ := os.ReadFile(logs + "/waf.log")
	if n := strings.Count(string(raw), `"r":"cc"`); n != 2 {
		t.Errorf("%d refused requests logged, want 2:\n%s", n, raw)
	}
	// The refused login blocks its address; the API limit only refuses.
	old := wafLogRoot
	wafLogRoot = strings.TrimSuffix(logs, "/waf.test")
	defer func() { wafLogRoot = old }()
	w := &wafBanner{offsets: map[string]int64{logs + "/waf.log": 0}, hits: map[string][]int64{}, bans: map[string]WAFBan{}}
	w.configure(cfg)
	w.tick(time.Now())
	if l := w.list(); len(l) != 0 { // loopback is never blocked; see TestWAFLimitBans
		t.Errorf("bans %+v", l)
	}
	if limitBan(cfg.Limits, id, "/x/../%4cogin?a=1") != 30 || limitBan(cfg.Limits, id, "/api") != 0 || limitBan(cfg.Limits, id, "/other") != 0 {
		t.Error("limitBan")
	}
}

func TestWAFLimitBans(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(dir+"/a.test", 0o755)
	old := wafLogRoot
	wafLogRoot = dir
	defer func() { wafLogRoot = old }()
	now := time.Now()
	line := func(ip, u string) string {
		return fmt.Sprintf(`{"t":%d.1,"ip":"%s","m":"GET","u":"%s","s":503,"r":"cc","id":"","ua":"x"}`+"\n", now.Unix(), ip, u)
	}
	os.WriteFile(dir+"/a.test/waf.log", []byte(line("203.0.113.9", "/login")+line("203.0.113.10", "/")+line("10.0.0.1", "/login")+line("104.16.0.9", "/login")+line("198.51.100.4", "/login")), 0o644)
	w := &wafBanner{offsets: map[string]int64{dir + "/a.test/waf.log": 0}, hits: map[string][]int64{}, bans: map[string]WAFBan{}}
	w.configure(spec.WAFConfig{Sites: []spec.WAFSite{{ID: tid(1), Domain: "a.test", Enabled: true}}, Whitelist: []string{"10.0.0.0-10.0.0.9"}, CDNRanges: []string{"198.51.100.0/24"},
		Limits: []spec.WAFLimit{{ID: "login", Enabled: true, Path: "/login", Ban: 15}}})
	if !w.tick(now) {
		t.Fatal("no block")
	}
	if l := w.list(); len(l) != 1 || l[0].IP != "203.0.113.9" || l[0].Until-l[0].Since != 900 || l[0].Rule != "cc" {
		t.Fatalf("%+v", l)
	}
}

func TestWAFTestRequests(t *testing.T) {
	cfg := spec.WAFConfig{Sites: []spec.WAFSite{{ID: tid(7), Domain: "waf.test", Enabled: true, Mode: "block", SQLi: true, XSS: true, Trav: true, Scanner: true, RCE: true, BadUA: true, FakeBot: true, Methods: true}}}
	addr, logs := wafNginx(t, cfg, "# google\n66.249.64.0/27 1;\n", "")
	old := wafLogRoot
	wafLogRoot = strings.TrimSuffix(logs, "/waf.test")
	defer func() { wafLogRoot = old }()
	got, err := runWAFTests(context.Background(), "waf.test", "127.0.0.1:1", addr) // no HTTPS: falls back
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range got {
		if want := r.Rule != "" && r.Rule != "empty-ua"; r.Blocked != want { // that check is off here
			t.Errorf("%q: blocked=%v (%d)", r.Rule, r.Blocked, r.Status)
		}
	}
}

// A website that answers 403 by itself must not look protected.
func TestWAFTestOwn403(t *testing.T) {
	cfg := spec.WAFConfig{Sites: []spec.WAFSite{{ID: tid(7), Domain: "waf.test", Enabled: true, Mode: "block", SQLi: true}}}
	addr, logs := wafNginx(t, cfg, "", "")
	os.Remove(strings.TrimSuffix(logs, "/logs/waf.test") + "/www/index.html")
	os.Chmod(strings.TrimSuffix(logs, "/logs/waf.test")+"/www", 0)
	defer os.Chmod(strings.TrimSuffix(logs, "/logs/waf.test")+"/www", 0o755)
	old := wafLogRoot
	wafLogRoot = strings.TrimSuffix(logs, "/waf.test")
	defer func() { wafLogRoot = old }()
	got, err := runWAFTests(context.Background(), "waf.test", "127.0.0.1:1", addr)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range got {
		if r.Blocked != (r.Rule == "sqli") {
			t.Errorf("%q: blocked=%v (%d)", r.Rule, r.Blocked, r.Status)
		}
	}
}

func TestWAFFeeds(t *testing.T) {
	drop := []byte("{\"cidr\":\"1.10.16.0/20\",\"rir\":\"x\"}\n{\"cidr\":\"10.0.0.0/8\"}\n{\"cidr\":\"0.0.0.0/0\"}\n{\"type\":\"metadata\"}\n")
	files := map[string][]byte{feedSources[0].urls[0]: drop, feedSources[0].urls[1]: []byte("{\"cidr\":\"2a06:e480::/29\"}\n"),
		feedSources[1].urls[0]: []byte("1.2.3.4\n127.0.0.1\n2001:db9::5\n<html>\n1.2.3.4\n")}
	get := func(_ context.Context, u string, _ int64) ([]byte, error) {
		if b := files[u]; b != nil {
			return b, nil
		}
		return nil, errors.New("down")
	}
	ctx := context.Background()
	body, err := buildFeeds(ctx, []string{"spamhaus", "blocklist-de"}, "", false, get)
	if want := "# spamhaus\n1.10.16.0/20 1;\n2a06:e480::/29 1;\n# blocklist-de\n1.2.3.4/32 1;\n2001:db9::5/128 1;\n"; err != nil || body != want {
		t.Fatalf("%v\n%s", err, body)
	}
	delete(files, feedSources[0].urls[1])
	if again, err := buildFeeds(ctx, []string{"spamhaus"}, body, true, get); err == nil || again != "# spamhaus\n1.10.16.0/20 1;\n2a06:e480::/29 1;\n" {
		t.Fatalf("a failed download must keep the list: %v\n%s", err, again)
	}
}

func TestAccessResult(t *testing.T) {
	l := []byte(`1.2.3.4 - - [23/Dec/2026:10:00:00 +0700] "GET /a\x22b HTTP/1.1" 404 1234 "-" "UA 200 5"`)
	if s, n := accessResult(l); s != 404 || n != 1234 {
		t.Errorf("%d %d", s, n)
	}
	if s, _ := accessResult([]byte(`broken "x`)); s != 0 {
		t.Error(s)
	}
	if at, ms, ok := perfLine([]byte("1766450000.123 0.045")); !ok || at != 1766450000 || ms != 45 {
		t.Errorf("%d %d %v", at, ms, ok)
	}
	if _, _, ok := perfLine([]byte("x")); ok {
		t.Error("accepted")
	}
}
