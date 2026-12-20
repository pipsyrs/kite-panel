package spec

import (
	"strings"
	"testing"
)

func installSpec(app string) SiteInstall {
	return SiteInstall{App: app, Title: "My shop", DBPort: 3306, AdminUser: "ana", AdminEmail: "ana@example.com", AdminPassword: "Abcdefgh12345678",
		Site:     Site{ID: "11111111-1111-1111-1111-111111111111", User: "kp1", Domain: "shop.test", PHPVersion: "8.4", UploadMB: 64},
		Database: Database{Engine: "mysql", Name: "shop_test", User: "shop_test", Password: "Abcdefgh12345678"}}
}

func TestSiteInstallValidate(t *testing.T) {
	for app, root := range map[string]string{"wordpress": ".", "laravel": "public"} {
		i := installSpec(app)
		if err := i.Validate(); err != nil {
			t.Fatalf("%s: %v", app, err)
		}
		if i.Site.DocRoot != root || i.Site.Preset != app || i.Site.Type != "php" || !i.Site.Flat {
			t.Errorf("%s: website not prepared: %+v", app, i.Site)
		}
	}
	bad := map[string]func(*SiteInstall){
		"app":            func(i *SiteInstall) { i.App = "joomla" },
		"title newline":  func(i *SiteInstall) { i.Title = "a\nDB_HOST=evil" },
		"title empty":    func(i *SiteInstall) { i.Title = " " },
		"title long":     func(i *SiteInstall) { i.Title = strings.Repeat("x", 101) },
		"db password":    func(i *SiteInstall) { i.Database.Password = "abc');system('id" },
		"db name":        func(i *SiteInstall) { i.Database.Name = "a'b" },
		"port":           func(i *SiteInstall) { i.DBPort = 0 },
		"admin user":     func(i *SiteInstall) { i.AdminUser = "a b" },
		"admin email":    func(i *SiteInstall) { i.AdminEmail = "Ana <ana@example.com>" },
		"email letters":  func(i *SiteInstall) { i.AdminEmail = "añа@example.com" },
		"email domain":   func(i *SiteInstall) { i.AdminEmail = "ana@localhost" },
		"admin password": func(i *SiteInstall) { i.AdminPassword = "" },
		"postgresql":     func(i *SiteInstall) { i.Database.Engine = "postgresql" },
		"domain":         func(i *SiteInstall) { i.Site.Domain = "../etc" },
	}
	for name, f := range bad {
		i := installSpec("wordpress")
		f(&i)
		if i.Validate() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	old := installSpec("laravel")
	old.Site.PHPVersion = "8.1"
	if old.Validate() == nil {
		t.Error("Laravel accepted on PHP 8.1")
	}
	pg := installSpec("laravel")
	pg.Database.Engine = "postgresql"
	if err := pg.Validate(); err != nil || pg.AdminPassword != "" {
		t.Errorf("laravel on postgresql: %v", err)
	}
}
