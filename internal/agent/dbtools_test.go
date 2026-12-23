package agent

import (
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/fcgi"
	"os"
	"os/exec"
	"os/user"
	"strings"
	"testing"
	"time"

	"github.com/kitepanel/kitepanel/internal/spec"
)

func TestDBToolsValidate(t *testing.T) {
	ok := spec.DBTools{Port: 888, Secret: "abcdEFGH12345678", PHP: "8.4", PhpMyAdmin: true}
	if ok.Validate() != nil {
		t.Fatal("valid config rejected")
	}
	for _, bad := range []spec.DBTools{
		{Port: 80, Secret: ok.Secret, PHP: "8.4", PhpMyAdmin: true},
		{Port: 0, Secret: ok.Secret, PHP: "8.4", PhpMyAdmin: true},
		{Port: 70000, Secret: ok.Secret, PHP: "8.4", PhpMyAdmin: true},
		{Port: 888, Secret: "short", PHP: "8.4", PhpMyAdmin: true},
		{Port: 888, Secret: "abcdEFGH1234567/", PHP: "8.4", PhpMyAdmin: true},
		{Port: 888, Secret: ok.Secret, PHP: "8.4;", PhpMyAdmin: true},
		{Port: 888, Secret: ok.Secret},
		{Port: 888, Secret: ok.Secret, PgAdmin: true, PgEmail: "a@b.co\nx", PgPassword: "longenough"},
		{Port: 888, Secret: ok.Secret, PgAdmin: true, PgEmail: "a@b.co", PgPassword: "short"},
	} {
		if bad.Validate() == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}

// Runs the rendered tools server in a real nginx: secret-path routing, blocked folders,
// PHP via FastCGI and the pgAdmin reverse proxy.
func TestToolsNginx(t *testing.T) {
	bin, err := exec.LookPath("nginx")
	if err != nil {
		t.Skip("nginx not installed")
	}
	dir := t.TempDir()
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()

	// Fake PHP-FPM: reports SCRIPT_FILENAME and SCRIPT_NAME (phpMyAdmin builds its URLs from
	// SCRIPT_NAME; without the secret prefix it redirects to /index.php after login: 404).
	fl, err := net.Listen("unix", dir+"/fpm.sock")
	if err != nil {
		t.Fatal(err)
	}
	defer fl.Close()
	os.Chmod(dir+"/fpm.sock", 0o777)
	go fcgi.Serve(fl, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		env := fcgi.ProcessEnv(r)
		fmt.Fprint(w, "php:"+env["SCRIPT_FILENAME"]+" "+env["X_SCRIPT_NAME"])
	}))
	// Fake pgAdmin.
	pl, _ := net.Listen("tcp", "127.0.0.1:0")
	defer pl.Close()
	go http.Serve(pl, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "pga:"+r.URL.Path+" "+r.Header.Get("X-Script-Name"))
	}))

	cfg := spec.DBTools{Port: port, Secret: "S3cretS3cretS3cr", PHP: "8.4", PhpMyAdmin: true, PgAdmin: true}
	vhost := strings.NewReplacer(pmaDir, dir+"/pma", toolsTLSDir, dir+"/tls", pmaSock, dir+"/fpm.sock", pgaAddr, pl.Addr().String(),
		"/var/log/nginx", dir, "listen [::]:"+fmt.Sprint(port)+" ssl;", "").Replace(RenderToolsVhost(cfg))
	// Go's fcgi hides SCRIPT_NAME; a renamed copy keeps nginx's order (the last value wins, as in PHP-FPM).
	vhost = strings.ReplaceAll(vhost, "fastcgi_param SCRIPT_NAME ", "fastcgi_param X_SCRIPT_NAME ")
	vhost = strings.Replace(vhost, fmt.Sprintf("listen %d ssl;", port), fmt.Sprintf("listen 127.0.0.1:%d ssl;", port), 1)
	if err := writeSelfSigned(dir+"/tls/tls.crt", dir+"/tls/tls.key"); err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(dir+"/pma/themes", 0o755)
	os.MkdirAll(dir+"/pma/libraries", 0o755)
	os.WriteFile(dir+"/pma/themes/a.css", []byte("css"), 0o644)
	os.WriteFile(dir+"/pma/index.php", []byte("<?php"), 0o644)
	os.WriteFile(dir+"/pma/libraries/secret.txt", []byte("no"), 0o644)
	conf := fmt.Sprintf(`pid %[1]s/nginx.pid;
error_log %[1]s/error.log;
events {}
http {
    client_body_temp_path %[1]s/tmp; proxy_temp_path %[1]s/tmp; fastcgi_temp_path %[1]s/tmp; uwsgi_temp_path %[1]s/tmp; scgi_temp_path %[1]s/tmp;
%[2]s
}
`, dir, vhost)
	os.WriteFile(dir+"/fastcgi_params", []byte("fastcgi_param REQUEST_METHOD $request_method;\nfastcgi_param X_SCRIPT_NAME $fastcgi_script_name;\nfastcgi_param QUERY_STRING $query_string;\nfastcgi_param SERVER_PROTOCOL $server_protocol;\nfastcgi_param REQUEST_URI $request_uri;\nfastcgi_param HTTP_HOST $host;\n"), 0o644)
	os.WriteFile(dir+"/nginx.conf", []byte(conf), 0o644)
	if out, err := exec.Command(bin, "-t", "-e", "stderr", "-p", dir, "-c", dir+"/nginx.conf").CombinedOutput(); err != nil {
		t.Fatalf("nginx -t: %v\n%s\n%s", err, out, conf)
	}
	srv := exec.Command(bin, "-e", "stderr", "-p", dir, "-c", dir+"/nginx.conf", "-g", "daemon off;")
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer srv.Process.Kill()
	for i := 0; i < 50; i++ {
		if c, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port)); err == nil {
			c.Close()
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	cl := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	get := func(p string) (int, string) {
		res, err := cl.Get(fmt.Sprintf("https://127.0.0.1:%d%s", port, p))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	s := "/" + cfg.Secret
	for _, c := range []struct {
		path, want string
		code       int
	}{
		{"/", "", 404},
		{"/phpmyadmin/", "", 404},
		{"/wrongsecret0000/phpmyadmin/", "", 404},
		{s + "/phpmyadmin/themes/a.css", "css", 200},
		{s + "/phpmyadmin/libraries/secret.txt", "", 404},
		{s + "/phpmyadmin/index.php", "php:" + dir + "/pma/index.php " + s + "/phpmyadmin/index.php", 200},
		{s + "/phpmyadmin/", "php:" + dir + "/pma/index.php " + s + "/phpmyadmin/index.php", 200},
		{s + "/phpmyadmin/index.php?route=/server/databases", "php:" + dir + "/pma/index.php " + s + "/phpmyadmin/index.php", 200},
		{s + "/pgadmin4/login", "pga:/login " + s + "/pgadmin4", 200},
	} {
		code, body := get(c.path)
		if code != c.code || (c.want != "" && body != c.want) {
			t.Errorf("%s: %d %q, want %d %q", c.path, code, body, c.code, c.want)
		}
	}
}

func TestDropOrphanPools(t *testing.T) {
	if _, err := user.Lookup(toolsUser); err == nil {
		t.Skip("this machine has the tools user")
	}
	old := poolGlob
	dir := t.TempDir()
	poolGlob = dir + "/"
	t.Cleanup(func() { poolGlob = old })
	for _, n := range []string{"kp-tools.conf", "kp-mail.conf", "kp-a.com.conf"} {
		_ = os.WriteFile(dir+"/"+n, nil, 0o644)
	}
	(&Executor{Log: func(string) {}}).dropOrphanPools()
	left, _ := os.ReadDir(dir)
	if len(left) != 1 || left[0].Name() != "kp-a.com.conf" {
		t.Fatal(left)
	}
}

// phpMyAdmin and the webmail must not reach each other's sessions.
func TestToolPoolsApart(t *testing.T) {
	pma, mail := RenderToolsPool("www-data"), RenderMailPool("www-data")
	for _, l := range []string{"user = kptools", "listen = " + pmaSock, "open_basedir] = " + pmaDir + "/:" + pmaData + "/\n", "save_path] = " + pmaData + "/sessions"} {
		if !strings.Contains(pma, l) {
			t.Errorf("phpMyAdmin's pool lacks %q", l)
		}
	}
	for _, l := range []string{"[kp-mail]", "user = kpmail", "listen = " + mailSock, "open_basedir] = " + rcDir + "/:" + rcData + "/\n", "save_path] = " + rcData + "/sessions", "tmp_dir] = " + rcData + "/temp"} {
		if !strings.Contains(mail, l) {
			t.Errorf("the webmail's pool lacks %q", l)
		}
	}
	if strings.Contains(mail, "phpmyadmin") || strings.Contains(pma, "roundcube") {
		t.Error("the pools share folders")
	}
	if v := webmailVhost(spec.DBTools{Secret: "x"}); !strings.Contains(v, mailSock) || strings.Contains(v, pmaSock) {
		t.Error("the webmail does not run in its own pool")
	}
}
