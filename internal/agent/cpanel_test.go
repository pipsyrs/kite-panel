package agent

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kitepanel/kitepanel/internal/spec"
)

// localHost runs the scripts here, with a uapi that prints prepared answers.
func localHost(t *testing.T, home string, answers map[string]string) *cpanelHost {
	t.Helper()
	bin := t.TempDir()
	for call, json := range answers {
		if err := os.WriteFile(filepath.Join(bin, call+".json"), []byte(strings.ReplaceAll(json, "HOME", home)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	uapi := "#!/bin/sh\ncat " + bin + "/$3.json 2>/dev/null || echo '{\"result\":{\"status\":0,\"errors\":[\"no such call\"]}}'\n"
	if err := os.WriteFile(filepath.Join(bin, "uapi"), []byte(uapi), 0o755); err != nil {
		t.Fatal(err)
	}
	return &cpanelHost{login: spec.CpanelLogin{User: "ana"}, close: func() {}, start: func(s, stdin string) (io.Reader, func() error, error) {
		c := exec.Command("sh", "-c", script(s)) // twice, like a login shell does it
		c.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"))
		c.Stdin = strings.NewReader(stdin)
		b, err := c.Output()
		return bytes.NewReader(b), func() error {
			var x *exec.ExitError
			if errors.As(err, &x) {
				return &remoteExit{x.ExitCode(), string(x.Stderr)}
			}
			return err
		}, nil
	}}
}

func TestCpanelScan(t *testing.T) {
	home := filepath.Join(t.TempDir(), "an a'x")
	write := func(name, text string) {
		p := filepath.Join(home, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("public_html/wp-config.php", "define('DB_NAME', 'ana_wp');\n@@KP 1 text\nana_other")
	write("public_html/shop/index.php", "x")
	write("app/.env", "DB_DATABASE=ana_app")
	write("app/artisan", "x")
	write("app/public/index.php", "x")
	h := localHost(t, home, map[string]string{
		"domains_data": `{"result":{"status":1,"errors":null,"data":{"main_domain":{"domain":"Ana.test","homedir":"HOME","documentroot":"HOME/public_html","phpversion":"ea-php82"},
			"addon_domains":[{"domain":"shop.test","documentroot":"HOME/public_html/shop","phpversion":"inherit"},{"domain":"app.test","documentroot":"HOME/app/public"},{"domain":"bad.test","documentroot":"HOME"},{"domain":"$(id).test","documentroot":"HOME/x"}],
			"sub_domains":[{"domain":"shop.ana.test","documentroot":"HOME/public_html/shop"},{"domain":"blog.ana.test","documentroot":"HOME/blog"}],"parked_domains":["ana.example"]}}}`,
		"list_databases": `{"result":{"status":1,"data":[{"database":"ana_wp","disk_usage":2048,"users":["ana_u"]},{"database":"ana_wp2","disk_usage":1,"users":[]},{"database":"ana_app","disk_usage":"5","users":[]},{"database":"x;drop","disk_usage":1,"users":[]}]}}`,
		"list_pops":      `{"result":{"status":1,"data":[{"email":"ana"},{"email":"info@ana.test"}]}}`,
	})
	s, err := h.scan("ana")
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]spec.CpanelDomain{}
	for _, d := range s.Domains {
		by[d.Name] = d
	}
	if len(by) != 4 || by["shop.ana.test"].Name != "" || len(s.Warnings) != 3 {
		t.Fatalf("domains: %+v\n%v", s.Domains, s.Warnings)
	}
	main := by["ana.test"]
	if main.PHP != "8.2" || main.Bytes == 0 || len(main.Exclude) != 1 || main.Exclude[0] != "shop" {
		t.Errorf("main: %+v", main)
	}
	if len(main.Databases) != 2 || main.Databases[0].Name != "ana_wp" || main.Databases[0].User != "ana_u" || main.Databases[0].Loose || main.Databases[1].Name != "ana_wp2" || !main.Databases[1].Loose {
		t.Errorf("databases: %+v", main.Databases)
	}
	if app := by["app.test"]; app.WWWRoot != "public" || app.Dir != filepath.Join(home, "app") || len(app.Databases) != 1 || app.Databases[0].Bytes != 5 {
		t.Errorf("laravel: %+v", app)
	}
	if s.Manual["mailboxes"] != 1 || s.Manual["domain_aliases"] != 1 {
		t.Errorf("manual: %v", s.Manual)
	}
}

func TestCpanelWords(t *testing.T) {
	for text, want := range map[string]bool{"'a_wp'": true, "a_wp": true, "a_wp2 x": false, "xa_wp a_wp-1": false, "a_wp1 a_wp;": true, "": false} {
		if hasWord(text, "a_wp") != want {
			t.Error(text)
		}
	}
	for v, want := range map[string]string{"ea-php82": "8.2", "alt-php74": "7.4", "8.3": "8.3", "inherit": "", "": ""} {
		if got := cpanelPHP(v); got != want {
			t.Error(v, got)
		}
	}
	if got := shq("a'b $(x)"); got != `'a'\''b $(x)'` {
		t.Error(got)
	}
}
