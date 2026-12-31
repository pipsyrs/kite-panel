package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
)

func TestFindWP(t *testing.T) {
	old := fsSandbox
	fsSandbox = t.TempDir()
	defer func() { fsSandbox = old }()
	put := func(p, version string) {
		p = filepath.Join(siteDiskPath(spec.SiteBase("a.test")), p, "wp-includes/version.php")
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte("<?php\n$wp_version = '"+version+"';\n"), 0o644)
	}
	if _, ok := findWP("a.test", "."); ok {
		t.Fatal("found one without files")
	}
	put("blog", "6.9")
	if w, ok := findWP("a.test", "."); !ok || w.Dir != "blog" || w.Version != "6.9" {
		t.Fatal(w, ok)
	}
	put("", "7.2")
	if w, _ := findWP("a.test", "."); w.Version != "7.2" {
		t.Fatal("the document root comes first:", w)
	}
	// A link out of the website's folder is not followed.
	base := siteDiskPath(spec.SiteBase("b.test"))
	os.MkdirAll(filepath.Dir(base), 0o755)
	os.Mkdir(base, 0o755)
	os.Symlink(siteDiskPath(spec.SiteBase("a.test")), filepath.Join(base, "wp"))
	if w, ok := findWP("b.test", "wp"); ok {
		t.Fatal("read another website:", w)
	}
}

func TestWPAddress(t *testing.T) {
	s := spec.WPSite{Domain: "a.test", Aliases: []string{"b.test"}, DocRoot: "."}
	ssl := s
	ssl.SSL = true
	for _, c := range []struct {
		s              spec.WPSite
		dir, own, want string
	}{
		{s, ".", "http://a.test", "http://a.test"},
		{ssl, ".", "http://a.test/", "https://a.test"},
		{s, "blog", "http://www.b.test/blog/", "http://www.b.test/blog"},
		{s, "blog", "https://evil.test/blog", "http://a.test/blog"}, // never to another host
		{s, ".", "https://a.test@evil.test/", "http://a.test"},
		{s, ".", "javascript:alert(1)", "http://a.test"},
		{s, ".", "", "http://a.test"},
	} {
		if got := wpAddress(c.s, c.dir, c.own); got != c.want {
			t.Errorf("%s in %s: %s, want %s", c.own, c.dir, got, c.want)
		}
	}
}

func TestCleanWP(t *testing.T) {
	i := &protocol.WPInfo{New: "7.3<script>", URL: "javascript:x", Prefix: "wp_`", Title: strings.Repeat("a", 500),
		Plugins: []protocol.WPItem{{Name: "../../x.php"}, {Name: "a/a.php", New: "2.0"}}, Tables: []protocol.WPTable{{Name: "posts"}, {Name: "a`b"}}}
	cleanWP(i)
	if i.New != "" || i.URL != "" || i.Prefix != "" || len(i.Title) > 210 || len(i.Plugins) != 1 || i.Plugins[0].New != "2.0" || len(i.Tables) != 1 || i.Themes == nil || i.Admins == nil {
		t.Fatalf("%+v", i)
	}
}

func TestWPLoginPage(t *testing.T) {
	page := wpLoginPage(7, "secret-token", time.Unix(1000, 0))
	if strings.Contains(page, "secret-token") || strings.Contains(page, "%") && strings.Contains(page, "%HASH%") || !strings.Contains(page, "1000") || !strings.Contains(page, "unlink") {
		t.Fatal(page)
	}
	dir := t.TempDir()
	for name, age := range map[string]time.Duration{spec.WPLoginFile + "old.php": time.Hour, spec.WPLoginFile + "new.php": 0, "index.php": time.Hour} {
		os.WriteFile(filepath.Join(dir, name), nil, 0o600)
		os.Chtimes(filepath.Join(dir, name), time.Now(), time.Now().Add(-age))
	}
	pruneWPLogins(dir, ".", time.Now())
	if l, _ := os.ReadDir(dir); len(l) != 2 {
		t.Fatal(l)
	}
}

func TestWPPairs(t *testing.T) {
	c := spec.WPCopy{From: spec.WPSite{Domain: "a.test"}, To: spec.WPSite{Domain: "b.test", SSL: true}}
	p := wpPairs(c, "http://a.test", "https://b.test")
	if p["http://a.test"] != "https://b.test" || p["https://a.test"] != "https://b.test" {
		t.Fatal(p)
	}
	p = wpPairs(c, "https://a.test/blog", "https://b.test/")
	if p["https://a.test/blog"] != "https://b.test" || p[`http:\/\/a.test\/blog`] != `https:\/\/b.test` {
		t.Fatal(p)
	}
}

func TestSiteDays(t *testing.T) {
	old := siteStatsRoot
	siteStatsRoot = t.TempDir()
	defer func() { siteStatsRoot = old }()
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.Local)
	const ua = "Mozilla/5.0"
	line := func(at time.Time, ip, path, ua string) string {
		return ip + ` - - [` + at.Format("02/Jan/2006:15:04:05 -0700") + `] "GET ` + path + ` HTTP/1.1" 200 100 "-" "` + ua + `"` + "\n"
	}
	os.MkdirAll(siteStatsRoot+"/a.test", 0o755)
	os.WriteFile(siteStatsRoot+"/a.test/access.log", []byte(line(now.AddDate(0, 0, -8), "9.9.9.9", "/", ua)+line(now.AddDate(0, 0, -1), "1.1.1.1", "/", ua)+
		line(now, "1.1.1.1", "/", ua)+line(now, "1.1.1.1", "/wp-content/a.css", ua)+line(now, "2.2.2.2", "/post?x=1", ua)+line(now, "3.3.3.3", "/", "Googlebot/2.1")), 0o644)
	d := countDays("a.test", 7, now)
	if len(d) != 7 || d[6] != (protocol.SiteDay{Date: "2026-12-31", Requests: 4, Bytes: 400, IPs: 3, Visitors: 2, Views: 2}) || d[5].Requests != 1 || d[0].Requests != 0 {
		t.Fatalf("%+v", d)
	}
}
