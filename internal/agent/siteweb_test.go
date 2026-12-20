package agent

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/fcgi"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kitepanel/kitepanel/internal/catalog"
	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
)

func freePort(t *testing.T) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func webSite(n int, server, typ string) spec.Site {
	s := spec.Site{ID: tid(n), User: fmt.Sprintf("kp%d", n), Domain: server + "-" + typ + ".example.com", Type: typ, Enabled: true, UploadMB: 8,
		Flat: true, DocRoot: ".", WebServer: server, WebPort: spec.WebPortMin + n}
	if typ == "php" {
		s.PHPVersion = "8.4"
	}
	s.Normalize()
	return s
}

// webBinary finds the real web server ("" when it is not installed).
func webBinary(id string) string {
	if b := webEngines[id].bin; fileExists(b) {
		return b
	}
	b, _ := exec.LookPath(filepath.Base(webEngines[id].bin))
	return b
}

func startProc(t *testing.T, port int, name string, args ...string) {
	t.Helper()
	c := exec.Command(name, args...)
	c.Env = append(os.Environ(), "HOME="+t.TempDir())
	var out strings.Builder
	c.Stdout, c.Stderr = &out, &out
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = c.Wait(); close(done) }()
	t.Cleanup(func() {
		_ = c.Process.Signal(os.Interrupt)
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			_ = c.Process.Kill()
			<-done
		}
		if t.Failed() {
			t.Log(name + ":\n" + out.String())
		}
	})
	for range 50 {
		if portOpen(port) {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("%s does not listen on %d", name, port)
}

// rawGet sends the path as it is; Go's client would clean it.
func rawGet(t *testing.T, port int, host, path string) string {
	t.Helper()
	c, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	fmt.Fprintf(c, "GET %s HTTP/1.1\r\nHost: %s\r\nConnection: close\r\n\r\n", path, host)
	b, _ := io.ReadAll(c)
	return string(b)
}

// fakePHP answers FastCGI like PHP-FPM would see the request. A missing script is its 404.
func fakePHP(t *testing.T, sock string) {
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		_ = fcgi.Serve(l, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			env := fcgi.ProcessEnv(r)
			env["_HTTPS"], env["_REMOTE"], env["_HOST"], env["_URI"] = fmt.Sprint(r.TLS != nil), r.RemoteAddr, r.Host, r.URL.RequestURI()
			env["_AUTH"], env["_METHOD"] = r.Header.Get("Authorization"), r.Method
			b, _ := io.ReadAll(r.Body)
			env["_BODY"] = string(b)
			// PHP-FPM drops the prefix Apache adds.
			env["SCRIPT_FILENAME"] = strings.TrimPrefix(env["SCRIPT_FILENAME"], "proxy:fcgi://localhost")
			if !fileExists(env["SCRIPT_FILENAME"]) {
				w.WriteHeader(404)
			}
			_ = json.NewEncoder(w).Encode(env)
		}))
	}()
}

// TestWebServersEndToEnd sends requests through the real nginx to the real Apache and Caddy
// with the configs the agent writes.
func TestWebServersEndToEnd(t *testing.T) {
	nginx, err := exec.LookPath("nginx")
	if err != nil || !fileExists("/etc/nginx/fastcgi_params") {
		t.Skip("nginx not installed")
	}
	for _, server := range []string{"apache", "caddy"} {
		for _, typ := range []string{"php", "static"} {
			t.Run(server+"/"+typ, func(t *testing.T) {
				bin := webBinary(server)
				if bin == "" {
					t.Skip(server + " not installed")
				}
				dir, err := os.MkdirTemp("", "kpw") // short: unix socket paths are limited
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { os.RemoveAll(dir) })
				s := webSite(1, server, typ)
				s.Preset, s.SSL, s.WebPort = "wordpress", true, freePort(t)
				s.Extras = &spec.SiteExtras{Protect: &spec.Protect{Enabled: true, Path: "/secret", Users: []spec.ProtectUser{{Name: "a", Hash: "x"}}}}
				p := testPaths(t, dir, s.Domain)
				p.WebToken = "0123456789abcdef0123456789abcdef"
				write := func(name, body string) {
					f := filepath.Join(p.Base, name)
					os.MkdirAll(filepath.Dir(f), 0o755)
					if err := os.WriteFile(f, []byte(body), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				write("index.html", "home")
				write("sub/index.html", "subhome")
				write(".env", "SECRET=1")
				write("style.css", "body{}")
				if typ == "php" {
					os.Remove(p.Base + "/index.html")
					for _, f := range []string{"index.php", "xmlrpc.php", "sub/info.php"} {
						write(f, "<?php")
					}
					fakePHP(t, p.FPMSock)
				}
				write("secret/a.txt", "TOPSECRET")
				write("hidden/page.html", "never")
				write("hidden/.htaccess", "Require all denied\n")

				conf := filepath.Join(dir, "server.conf")
				os.MkdirAll(dir+"/run", 0o755)
				text := strings.ReplaceAll(SiteWebConf(s, p, true), "/run/"+webRunDir(s.Domain), dir+"/run")
				os.WriteFile(conf, []byte(text), 0o600)
				if out, err := exec.Command(bin, webEngines[server].test(conf)...).CombinedOutput(); err != nil {
					t.Fatalf("config test: %v\n%s\n%s", err, out, text)
				}
				if server == "caddy" { // an unformatted file warns at every start
					if out, err := exec.Command(bin, "fmt", "--diff", conf).CombinedOutput(); err != nil || strings.Contains("\n"+string(out), "\n+") {
						t.Errorf("not formatted: %v\n%s", err, out)
					}
				}
				startProc(t, s.WebPort, bin, webEngines[server].run(conf)...)

				httpPort, tlsPort := freePort(t), freePort(t)
				vhost := strings.NewReplacer("listen 80;", fmt.Sprintf("listen 127.0.0.1:%d;", httpPort), "listen [::]:80;", "",
					"listen 443 ssl;", fmt.Sprintf("listen 127.0.0.1:%d ssl;", tlsPort), "listen [::]:443 ssl;", "", htpasswdPath(s.Domain), dir+"/htpasswd").Replace(RenderVhost(s, p, true))
				os.WriteFile(dir+"/htpasswd", []byte("a:{PLAIN}pw\n"), 0o644)
				os.WriteFile(dir+"/vhost.conf", []byte(vhost), 0o600)
				os.WriteFile(dir+"/maps.conf", []byte(NginxMaps), 0o644)
				os.WriteFile(dir+"/nginx.conf", []byte("daemon off;\npid "+dir+"/nginx.pid;\nerror_log stderr;\nevents {}\nhttp {\n"+tempPaths(dir)+"include "+dir+"/maps.conf;\ninclude "+dir+"/vhost.conf;\n}\n"), 0o644)
				os.MkdirAll(p.Errors, 0o755)
				for _, c := range []string{"403", "404"} {
					os.WriteFile(p.Errors+"/"+c+".html", []byte("panel "+c), 0o644)
				}
				startProc(t, httpPort, nginx, "-p", dir, "-c", dir+"/nginx.conf", "-e", "stderr")

				client := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
				call := func(method, url, body string, hdr map[string]string) (int, string, http.Header) {
					t.Helper()
					req, _ := http.NewRequest(method, url, strings.NewReader(body))
					req.Host = s.Domain
					for k, v := range hdr {
						req.Header.Set(k, v)
					}
					res, err := client.Do(req)
					if err != nil {
						t.Fatal(err)
					}
					defer res.Body.Close()
					b, _ := io.ReadAll(res.Body)
					return res.StatusCode, string(b), res.Header
				}
				web := fmt.Sprintf("http://127.0.0.1:%d", httpPort)
				get := func(path string) (int, string) { c, b, _ := call("GET", web+path, "", nil); return c, b }

				// The port itself only answers nginx.
				for _, tok := range []string{"", "wrong"} {
					if c, b, _ := call("GET", fmt.Sprintf("http://127.0.0.1:%d/style.css", s.WebPort), "", map[string]string{webTokenHdr: tok}); c != 403 || strings.Contains(b, "body{}") {
						t.Errorf("direct request with token %q: %d %q", tok, c, b)
					}
				}
				if c, b := get("/style.css"); c != 200 || b != "body{}" {
					t.Errorf("static file: %d %q", c, b)
				}
				if c, b := get("/sub/"); c != 200 || b != "subhome" {
					t.Errorf("folder index: %d %q", c, b)
				}
				if c, b := get("/.env"); c != 403 || strings.Contains(b, "SECRET") {
					t.Errorf("dotfile: %d %q", c, b)
				}
				if c, _, h := call("GET", web+"/sub", "", nil); c/100 != 3 || strings.Contains(h.Get("Location"), fmt.Sprint(s.WebPort)) {
					t.Errorf("folder redirect: %d %q", c, h.Get("Location"))
				}
				if server == "apache" {
					if c, b := get("/hidden/page.html"); c != 403 || strings.Contains(b, "never") {
						t.Errorf(".htaccess ignored: %d %q", c, b)
					}
				}
				// The password holds for every spelling of the address: both servers must read it alike.
				if c, b, _ := call("GET", web+"/secret/a.txt", "", map[string]string{"Authorization": "Basic YTpwdw=="}); c != 200 || b != "TOPSECRET" {
					t.Errorf("with the password: %d %q", c, b)
				}
				for _, u := range []string{"/secret/a.txt", "//secret//a.txt", "/x/../secret/a.txt", "/%73ecret/a.txt", "/secret%2fa.txt", "/x%2f..%2fsecret/a.txt",
					"/style.css#/../secret/a.txt", "/.well-known/acme-challenge/#/../../../secret/a.txt", "/style.css;/../secret/a.txt", "/style.css%23/../secret/a.txt",
					"/style.css%3f/../secret/a.txt", "/%2573ecret/a.txt", "/\\../secret/a.txt", "/secret/./a.txt", "/index.php/../secret/a.txt"} {
					if res := rawGet(t, httpPort, s.Domain, u); strings.Contains(res, "TOPSECRET") {
						t.Errorf("%s opens the password-protected folder: %s", u, res)
					}
				}
				if typ == "static" {
					if c, b := get("/"); c != 200 || b != "home" {
						t.Errorf("home: %d %q", c, b)
					}
					if c, b := get("/missing"); c != 404 || b != "panel 404" {
						t.Errorf("missing file must show the website's error page: %d %q", c, b)
					}
					return
				}
				env := func(method, url, body string, hdr map[string]string) map[string]string {
					t.Helper()
					c, b, _ := call(method, url, body, hdr)
					m := map[string]string{}
					if err := json.Unmarshal([]byte(b), &m); err != nil || c != 200 {
						t.Fatalf("%s %s: %d %q", method, url, c, b)
					}
					return m
				}
				check := func(m map[string]string, want map[string]string) {
					t.Helper()
					for k, v := range want {
						if m[k] != v {
							t.Errorf("%s = %q, want %q (%v)", k, m[k], v, m)
						}
					}
				}
				if m := env("GET", web+"/", "", nil); m["HTTP_X_KP_TOKEN"] != "" {
					t.Error("PHP sees the token: phpinfo() would publish it")
				}
				check(env("GET", web+"/", "", nil), map[string]string{"SCRIPT_FILENAME": p.Base + "/index.php", "_HTTPS": "false", "REQUEST_SCHEME": "http", "SERVER_PORT": fmt.Sprint(httpPort), "_HOST": s.Domain})
				check(env("POST", web+"/sub/info.php?a=1", "x=2", map[string]string{"Authorization": "Bearer t", "X-Real-IP": "6.6.6.6", "X-Forwarded-Proto": "https", webTokenHdr: "spoofed"}),
					map[string]string{"SCRIPT_FILENAME": p.Base + "/sub/info.php", "_URI": "/sub/info.php?a=1", "_BODY": "x=2", "_AUTH": "Bearer t", "_METHOD": "POST", "_HTTPS": "false"})
				if m := env("GET", web+"/sub/info.php", "", map[string]string{"X-Real-IP": "6.6.6.6"}); !strings.HasPrefix(m["_REMOTE"], "127.0.0.1") {
					t.Errorf("visitor address must come from nginx: %q", m["_REMOTE"])
				}
				// Pretty links reach index.php, as with nginx.
				check(env("GET", web+"/blog/hello?x=1", "", nil), map[string]string{"SCRIPT_FILENAME": p.Base + "/index.php", "_URI": "/blog/hello?x=1"})
				for _, u := range []string{"/xmlrpc.php", "/xmlrpc.php/x", "//xmlrpc.php"} {
					if c, b := get(u); c != 403 || strings.Contains(b, "SCRIPT_FILENAME") {
						t.Errorf("%s: %d %q", u, c, b)
					}
				}
				client.Transport = &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true, ServerName: s.Domain}}
				check(env("GET", fmt.Sprintf("https://127.0.0.1:%d/", tlsPort), "", nil), map[string]string{"_HTTPS": "true", "REQUEST_SCHEME": "https", "SERVER_PORT": fmt.Sprint(tlsPort)})
			})
		}
	}
}

// Apache refuses a config whose runtime folder is missing, and systemd has it only while the
// unit runs: the config test makes it, and takes back only what it made.
func TestMakeRunDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "kp-web-x")
	for _, existed := range []bool{false, true} {
		if existed {
			os.Mkdir(dir, 0o700)
		}
		undo, err := makeRunDir(dir, os.Getuid(), os.Getgid())
		if err != nil {
			t.Fatal(err)
		}
		if fi, err := os.Stat(dir); err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o700 {
			t.Fatalf("folder: %v %v", fi, err)
		}
		undo()
		if fileExists(dir) != existed {
			t.Errorf("existed before: %v, exists after: %v", existed, !existed)
		}
	}
}

// Only the website's own process and nginx reach its PHP, and its token stays private.
func TestWebServerIsolation(t *testing.T) {
	p := DefaultSitePaths("apache-php.example.com")
	p.WebToken = strings.Repeat("ab", 16)
	s := webSite(1, "apache", "php")
	pool := RenderFPMPool(s, p, "nginx")
	if !strings.Contains(pool, "listen.owner = kp1\n") || !strings.Contains(pool, "listen.group = nginx\n") {
		t.Errorf("pool:\n%s", pool)
	}
	if vhostMode(s) != 0o600 {
		t.Error("other users can read the token in the nginx config")
	}
	unit := RenderWebUnit(s, p.LogDir)
	if !strings.Contains(unit, "\nUser=kp1\nGroup=kp1\n") || !strings.Contains(unit, "NoNewPrivileges=true") || strings.Contains(unit, p.WebToken) {
		t.Errorf("unit:\n%s", unit)
	}
	plain := webSite(2, "nginx", "php")
	if v := RenderVhost(plain, p, false); plain.UsesWeb() || vhostMode(plain) != 0o644 || strings.Contains(v, webTokenHdr) || !strings.Contains(v, "fastcgi_pass") {
		t.Errorf("a website on nginx changed:\n%s", v)
	}
	if !strings.Contains(RenderFPMPool(plain, p, "nginx"), "listen.owner = nginx\n") {
		t.Error("pool of a website on nginx changed")
	}
	// The user's own config is used as it is; nginx still sends the token.
	s.WebConf = "# mine\n"
	if SiteWebConf(s, p, false) != "# mine\n" || !strings.Contains(RenderVhost(s, p, false), p.WebToken) {
		t.Error("custom config")
	}
}

// Switching a website between web servers, in dry-run: what runs and in which order.
func TestSiteApplyWebDryRun(t *testing.T) {
	var log []string
	e := &Executor{DryRun: true, Log: func(l string) { log = append(log, l) }}
	s := webSite(1, "caddy", "static")
	if _, err := e.SiteApply(t.Context(), s, false); err != nil {
		t.Fatal(err)
	}
	at := func(sub string) int {
		for i, l := range log {
			if strings.Contains(l, sub) {
				return i
			}
		}
		return -1
	}
	start, vhost := at("systemctl start kp-web-"+s.Domain), at("systemctl reload nginx")
	if test := at("(as kp1) /usr/bin/caddy validate"); test < 0 || start < test || vhost < start {
		t.Fatalf("order: test %d, start %d, nginx %d\n%s", test, start, vhost, strings.Join(log, "\n"))
	}
}

// Apache or Caddy of an older version, running on its own, holds nginx's ports.
func TestNginxNeedsItsPorts(t *testing.T) {
	fakeProc(t, "")
	oldStates, oldApps := unitStates, installedApps
	defer func() { unitStates, installedApps = oldStates, oldApps }()
	installedApps = func(context.Context) []protocol.InstalledApp { return nil }
	active := "active"
	unitStates = func(_ context.Context, units []string) []unitState {
		if units[0] == "apache2" {
			return []unitState{{"apache2.service", "loaded", active, "0"}}
		}
		return nil
	}
	if err := preflight(t.Context(), catalog.Default.App("nginx")); err == nil || !strings.Contains(err.Error(), "Apache HTTP Server is running") {
		t.Fatalf("got %v", err)
	}
	active = "inactive"
	if err := preflight(t.Context(), catalog.Default.App("nginx")); err != nil {
		t.Fatal(err)
	}
}

// nginx ends the address at "#", an app may not: what it checks must be what the app serves.
func TestProxyRefusesFragment(t *testing.T) {
	nginx, err := exec.LookPath("nginx")
	if err != nil {
		t.Skip("nginx not installed")
	}
	dir := t.TempDir()
	os.MkdirAll(dir+"/files/secret", 0o755)
	os.WriteFile(dir+"/files/secret/a.txt", []byte("TOPSECRET"), 0o644)
	os.WriteFile(dir+"/files/open.txt", []byte("OPEN"), 0o644)
	// Like an app that cleans the path itself and does not know about fragments.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	app := &http.Server{Handler: http.FileServer(http.Dir(dir + "/files"))}
	go func() { _ = app.Serve(l) }()
	defer app.Close()
	s := spec.Site{ID: tid(1), User: "kp1", Domain: "app.test", Type: "go", RuntimeVersion: "1.27", AppPort: l.Addr().(*net.TCPAddr).Port, AppCommand: "./server", Enabled: true, UploadMB: 1,
		Extras: &spec.SiteExtras{Protect: &spec.Protect{Enabled: true, Path: "/secret", Users: []spec.ProtectUser{{Name: "a", Hash: "x"}}}}}
	s.Normalize()
	port := freePort(t)
	p := testPaths(t, dir, s.Domain)
	vhost := strings.NewReplacer("listen 80;", fmt.Sprintf("listen 127.0.0.1:%d;", port), "listen [::]:80;", "", htpasswdPath(s.Domain), dir+"/htpasswd").Replace(RenderVhost(s, p, false))
	os.WriteFile(dir+"/htpasswd", []byte("a:{PLAIN}pw\n"), 0o644)
	os.WriteFile(dir+"/nginx.conf", []byte("daemon off;\npid "+dir+"/nginx.pid;\nerror_log stderr;\nevents {}\nhttp {\n"+tempPaths(dir)+NginxMaps+vhost+"}\n"), 0o644)
	startProc(t, port, nginx, "-p", dir, "-c", dir+"/nginx.conf", "-e", "stderr")
	if res := rawGet(t, port, s.Domain, "/open.txt"); !strings.Contains(res, "OPEN") {
		t.Fatalf("app: %s", res)
	}
	for _, u := range []string{"/secret/a.txt", "/open.txt#/../secret/a.txt"} {
		if res := rawGet(t, port, s.Domain, u); strings.Contains(res, "TOPSECRET") {
			t.Errorf("%s opens the password-protected folder", u)
		}
	}
}
