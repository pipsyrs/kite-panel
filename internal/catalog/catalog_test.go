package catalog

import (
	"path"
	"slices"
	"strings"
	"testing"
)

func TestCatalogIntegrity(t *testing.T) {
	ops := map[string]bool{"apt_key": true, "apt_source": true, "apt_install": true, "apt_upgrade": true, "apt_remove": true, "service": true, "download": true, "node_dist": true, "go_dist": true, "exec": true, "pgadmin": true, "pureftpd": true, "mailserver": true, "roundcube": true, "remove_dir": true, "remove_file": true}
	for _, a := range Default.Apps {
		if len(a.Versions) == 0 || len(a.Install) == 0 || len(a.Remove) == 0 {
			t.Errorf("%s: missing versions or recipes", a.ID)
		}
		for _, list := range [][]Step{a.Install, a.Update, a.Remove} {
			for _, s := range list {
				if !ops[s.Op] {
					t.Errorf("%s: unknown op %s", a.ID, s.Op)
				}
				for _, u := range []string{s.URL, s.SHA256URL} {
					if u != "" && !strings.HasPrefix(u, "https://") {
						t.Errorf("%s: non-https url %s", a.ID, u)
					}
				}
				if s.Op == "download" && s.SHA256URL == "" {
					t.Errorf("%s: download without checksum", a.ID)
				}
			}
		}
		for _, c := range append(append([]string{}, a.Conflicts...), a.Requires...) {
			if Default.App(c) == nil {
				t.Errorf("%s: references unknown app %s", a.ID, c)
			}
		}
	}
}

func TestPlanPHPUbuntu(t *testing.T) {
	php := Default.App("php")
	if err := php.Validate("8.3", []string{"mysql", "redis"}); err != nil {
		t.Fatal(err)
	}
	if php.Validate("8.3", []string{"mysql;rm -rf /"}) == nil || php.Validate("5.6", nil) == nil {
		t.Fatal("invalid input accepted")
	}
	steps, err := php.Plan(ActionInstall, Env{Distro: "ubuntu", Codename: "noble", Arch: "amd64", Version: "8.3"}, []string{"mysql", "redis"})
	if err != nil {
		t.Fatal(err)
	}
	var src, pkgs string
	for _, s := range steps {
		if s.Op == "apt_source" {
			src = s.Line
		}
		if s.Op == "apt_install" {
			pkgs = strings.Join(s.Packages, " ")
		}
		if strings.Contains(s.URL, "sury.org") {
			t.Fatal("debian step leaked into ubuntu plan")
		}
	}
	if !strings.Contains(src, "ppa.launchpadcontent.net/ondrej/php/ubuntu noble") {
		t.Fatalf("source: %s", src)
	}
	if pkgs != "php8.3-fpm php8.3-cli php8.3-common php8.3-mysql php8.3-redis" {
		t.Fatalf("packages: %s", pkgs)
	}
}

func TestPlanMariaDBDebian(t *testing.T) {
	steps, _ := Default.App("mariadb").Plan(ActionInstall, Env{Distro: "debian", Codename: "trixie", Arch: "amd64", Version: "11.8"}, nil)
	found := false
	for _, s := range steps {
		if s.Op == "apt_source" && strings.Contains(s.Line, "mariadb-server/11.8/repo/debian trixie main") {
			found = true
		}
	}
	if !found {
		t.Fatal("mariadb source line not expanded")
	}
}

// Every app, also one added later, must be removable without leftovers: its remove recipe
// covers each package it installs, and it names the folders it leaves behind.
func TestAppsCanBeRemovedCompletely(t *testing.T) {
	// Firewall programs stay: UFW and Docker use them too, and removing iptables removes UFW.
	shared := []string{"nftables", "iptables"}
	for _, a := range Default.Apps {
		env := Env{Distro: "ubuntu", Codename: "noble", Arch: "amd64", Version: a.Versions[0]}
		install, _ := a.Plan(ActionInstall, env, nil)
		remove, _ := a.Plan(ActionRemove, env, nil)
		var removed []string
		for _, s := range remove {
			removed = append(removed, s.Packages...)
		}
		for _, s := range install {
			if s.Op != "apt_install" {
				continue
			}
			if len(a.Data) == 0 {
				t.Errorf("%s installs packages but lists no data folders", a.ID)
			}
			for _, p := range s.Packages {
				if !slices.Contains(shared, p) && !slices.ContainsFunc(removed, func(pat string) bool { ok, _ := path.Match(pat, p); return ok }) {
					t.Errorf("%s: package %s is installed but never removed", a.ID, p)
				}
			}
		}
		if a.Config != nil && !inData(a, env, env.Expand(a.Config.File)) {
			t.Errorf("%s: %s would be left behind", a.ID, a.Config.File)
		}
		for _, f := range a.Files {
			if !inData(a, env, env.Expand(f.Path)) {
				t.Errorf("%s: %s would be left behind", a.ID, f.Path)
			}
		}
		for _, c := range a.Conflicts {
			if !slices.Contains(Default.App(c).Conflicts, a.ID) {
				t.Errorf("%s conflicts with %s, but not the other way round", a.ID, c)
			}
		}
	}
}

func inData(a *App, env Env, file string) bool {
	return slices.ContainsFunc(a.Data, func(d string) bool {
		d = env.Expand(d)
		return file == d || strings.HasPrefix(file, d+"/")
	})
}
