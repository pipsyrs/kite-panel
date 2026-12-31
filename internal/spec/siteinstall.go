package spec

import (
	"errors"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ActionSiteInstall creates a website with an application in one job: the website, its
// certificate, its database, the application's files and its configuration.
const ActionSiteInstall = "site.install"

// InstallApps maps an application that can be installed to its name.
var InstallApps = map[string]string{"wordpress": "WordPress", "laravel": "Laravel"}

type SiteInstall struct {
	Site     Site     `json:"site"`
	App      string   `json:"app"` // wordpress | laravel
	Database Database `json:"database"`
	DBPort   int      `json:"db_port"`
	// SSL asks for a Let's Encrypt certificate; without one the website is installed over http.
	SSL   bool   `json:"ssl"`
	Title string `json:"title"`
	// WordPress administrator.
	AdminUser     string `json:"admin_user,omitempty"`
	AdminEmail    string `json:"admin_email,omitempty"`
	AdminPassword string `json:"admin_password,omitempty"`
}

// SiteInstallResult says what is in place, also when a later step failed.
type SiteInstallResult struct {
	Site     bool  `json:"site"`
	Database bool  `json:"database"`
	Expires  int64 `json:"ssl_expires_at,omitempty"`
	// Untouched: it failed before anything was created on the server.
	Untouched bool `json:"untouched,omitempty"`
}

var adminUserRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._@-]{2,59}$`)

// adminEmailRe is what WordPress keeps of an address; it drops the characters of any other.
var adminEmailRe = regexp.MustCompile(`^[A-Za-z0-9!#$%&'*+/=?^_{|}~.-]+@([A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?\.)+[A-Za-z0-9][A-Za-z0-9-]*[A-Za-z0-9]$`)

// Prepare sets what the application needs of its website.
func (i *SiteInstall) Prepare() {
	i.Title = strings.TrimSpace(i.Title)
	i.AdminUser, i.AdminEmail = strings.TrimSpace(i.AdminUser), strings.TrimSpace(i.AdminEmail)
	i.Site.Type, i.Site.Preset, i.Site.Flat, i.Site.StarterPage = "php", i.App, true, false
	i.Site.DocRoot = InstallDocRoot(i.App)
	if i.App != "wordpress" {
		i.AdminUser, i.AdminEmail, i.AdminPassword = "", "", ""
	}
}

// InstallDocRoot is the folder an application serves.
func InstallDocRoot(app string) string {
	if app == "laravel" {
		return "public"
	}
	return "."
}

func (i *SiteInstall) Validate() error {
	if InstallApps[i.App] == "" {
		return errors.New("choose WordPress or Laravel")
	}
	i.Prepare()
	i.Site.Normalize()
	if err := i.Site.Validate(); err != nil {
		return err
	}
	// Both are written into a config file.
	if err := i.Database.Validate(true); err != nil {
		return err
	}
	if i.DBPort < 1 || i.DBPort > 65535 {
		return errors.New("invalid database port")
	}
	if i.Title == "" || utf8.RuneCountInString(i.Title) > 100 || !utf8.ValidString(i.Title) || strings.ContainsFunc(i.Title, unicode.IsControl) {
		return errors.New("the website title must be 1-100 characters")
	}
	if i.App == "laravel" {
		if slices.Contains([]string{"8.0", "8.1"}, i.Site.PHPVersion) {
			return errors.New("Laravel needs PHP 8.2 or newer")
		}
		return nil
	}
	if i.Database.Engine != "mysql" {
		return errors.New("WordPress needs MariaDB or MySQL")
	}
	if !adminUserRe.MatchString(i.AdminUser) {
		return errors.New("the admin username must be 3-60 letters, digits or . _ @ -")
	}
	if !adminEmailRe.MatchString(i.AdminEmail) || len(i.AdminEmail) > 100 {
		return errors.New("invalid admin email")
	}
	if !ValidDBPassword(i.AdminPassword) {
		return errors.New("invalid admin password")
	}
	return nil
}
