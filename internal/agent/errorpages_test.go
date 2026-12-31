package agent

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kitepanel/kitepanel/internal/spec"
)

// TestNginxErrorPagesLive runs a real nginx: its own errors (missing file, upstream down,
// WAF block, disabled site) get the panel page; the website's own 404 reaches the visitor.
func TestNginxErrorPagesLive(t *testing.T) {
	if _, err := exec.LookPath("nginx"); err != nil {
		t.Skip("nginx not installed")
	}
	dir := t.TempDir()
	free, _ := net.Listen("tcp", "127.0.0.1:0")
	listen := free.Addr().String()
	free.Close()
	// an upstream that answers 404 itself
	up, _ := net.Listen("tcp", "127.0.0.1:0")
	go http.Serve(up, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(404); io.WriteString(w, "APP-OWN-404") }))
	upPort := up.Addr().(*net.TCPAddr).Port
	dead, _ := net.Listen("tcp", "127.0.0.1:0")
	deadPort := dead.Addr().(*net.TCPAddr).Port
	dead.Close()

	var confs []string
	mk := func(s spec.Site, waf string) {
		s.Normalize()
		if err := s.Validate(); err != nil {
			t.Fatal(err)
		}
		p := testPaths(t, dir, s.Domain)
		os.MkdirAll(p.Errors, 0o755)
		for _, c := range spec.ErrorCodes {
			os.WriteFile(filepath.Join(p.Errors, strconv.Itoa(c)+".html"), []byte(spec.DefaultErrorPage(c)), 0o644)
		}
		c := RenderVhost(s, p, false)
		c = strings.ReplaceAll(c, "listen 80;", "listen "+listen+";")
		c = strings.ReplaceAll(c, "listen [::]:80;\n", "")
		lines := strings.Split(c, "\n")
		for i, l := range lines {
			if strings.Contains(l, "include ") && strings.Contains(l, ".con[f]") {
				lines[i] = waf
			}
		}
		f := filepath.Join(dir, s.Domain+".conf")
		os.WriteFile(f, []byte(strings.Join(lines, "\n")), 0o644)
		confs = append(confs, f)
	}
	mk(spec.Site{ID: tid(1), User: "kp1", Domain: "static.test", Type: "static", Enabled: true, UploadMB: 1}, "")
	mk(spec.Site{ID: tid(2), User: "kp2", Domain: "app.test", Type: "proxy", ProxyURL: fmt.Sprintf("http://127.0.0.1:%d", upPort), Enabled: true, UploadMB: 1}, "")
	mk(spec.Site{ID: tid(3), User: "kp3", Domain: "dead.test", Type: "proxy", ProxyURL: fmt.Sprintf("http://127.0.0.1:%d", deadPort), Enabled: true, UploadMB: 1}, "")
	waf := RenderWAFSite(spec.WAFSite{ID: tid(4), Domain: "waf.test", Mode: "block"}, spec.WAFConfig{})
	waf = strings.ReplaceAll(waf, "access_log", "#")
	waf = strings.ReplaceAll(waf, "$kp_waf_method", "$request_method")
	waf = strings.Replace(waf, "set $kp_waf_reason \"\";\n", "set $kp_waf_reason \"\";\nif ($arg_attack) { set $kp_waf_reason \"custom\"; }\n", 1)
	for _, v := range []string{"$kp_waf_goodbot", "$kp_waf_black", "$kp_waf_white"} {
		waf = strings.ReplaceAll(waf, "if ("+v+") {", "if ($arg_never_"+v[1:]+") {")
	}
	mk(spec.Site{ID: tid(4), User: "kp4", Domain: "waf.test", Type: "proxy", ProxyURL: fmt.Sprintf("http://127.0.0.1:%d", upPort), Enabled: true, UploadMB: 1}, waf)
	mk(spec.Site{ID: tid(5), User: "kp5", Domain: "off.test", Type: "static", Enabled: false, UploadMB: 1}, "")

	main := "pid " + dir + "/nginx.pid;\nerror_log " + dir + "/err.log;\ndaemon off;\nevents {}\nhttp {\n  access_log off;\n" + tempPaths(dir) + "  include " + dir + "/maps.conf;\n"
	os.WriteFile(dir+"/maps.conf", []byte(NginxMaps), 0o644)
	for _, c := range confs {
		main += "  include " + c + ";\n"
	}
	main += "}\n"
	os.WriteFile(dir+"/nginx.conf", []byte(main), 0o644)
	cmd := exec.Command("nginx", "-p", dir, "-c", dir+"/nginx.conf", "-e", dir+"/err.log")
	out, _ := os.Create(dir + "/out")
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	time.Sleep(700 * time.Millisecond)
	get := func(host, path string) (int, string) {
		req, _ := http.NewRequest("GET", "http://"+listen+path, nil)
		req.Host = host
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			b, _ := os.ReadFile(dir + "/out")
			e, _ := os.ReadFile(dir + "/err.log")
			t.Fatalf("%v\n%s\n%s", err, b, e)
		}
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		return res.StatusCode, string(b)
	}
	panelPage := func(b string, code string) bool { return strings.Contains(b, `<h1>`+code+`</h1>`) }
	for _, tc := range []struct {
		host, path, code string
		panel            bool
		want             string
	}{
		{"static.test", "/missing", "404", true, ""},
		{"static.test", "/_kp_errors/404.html", "404", true, ""},
		{"app.test", "/x", "404", false, "APP-OWN-404"},
		{"dead.test", "/", "502", true, ""},
		{"waf.test", "/?attack=1", "403", true, ""},
		{"waf.test", "/ok", "404", false, "APP-OWN-404"},
		{"off.test", "/", "503", true, ""},
	} {
		st, body := get(tc.host, tc.path)
		if strconv.Itoa(st) != tc.code || panelPage(body, tc.code) != tc.panel || (tc.want != "" && !strings.Contains(body, tc.want)) {
			t.Errorf("%s%s: status %d panel=%v body=%.80q", tc.host, tc.path, st, panelPage(body, tc.code), body)
		} else {
			t.Logf("ok %s%s -> %d panel=%v", tc.host, tc.path, st, tc.panel)
		}
	}
}

func TestRefreshErrorPages(t *testing.T) {
	root := t.TempDir()
	write := func(p, s string) {
		os.MkdirAll(filepath.Dir(filepath.Join(root, p)), 0o755)
		os.WriteFile(filepath.Join(root, p), []byte(s), 0o644)
	}
	read := func(p string) string { b, _ := os.ReadFile(filepath.Join(root, p)); return string(b) }
	refreshErrorPages(root) // nothing there yet
	write("default/404.html", "old default")
	write("sites/a.com/404.html", "old default")
	write("sites/b.com/404.html", "my own page")
	refreshErrorPages(root)
	want := spec.DefaultErrorPage(404)
	if read("default/404.html") != want || read("sites/a.com/404.html") != want {
		t.Error("the default pages were not updated")
	}
	if read("sites/b.com/404.html") != "my own page" {
		t.Error("a website's own page was replaced")
	}
	if fileExists(filepath.Join(root, "default/500.html")) {
		t.Error("pages were made on a server without them")
	}
}
