// Package spec defines the payloads for website, database and cron actions together with
// their validation. Controller and agent both validate with these same rules, so the agent
// (which runs as root) never trusts the controller blindly.
package spec

import (
	"errors"
	"fmt"
	"net/mail"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/kitepanel/kitepanel/internal/catalog"
)

// Agent actions beyond the App Store ("app.*").
const (
	ActionSiteApply  = "site.apply"
	ActionSiteSSL    = "site.ssl"
	ActionSiteDelete = "site.delete"
	ActionSiteApp    = "site.app"   // start | stop | restart an app website
	ActionSiteBuild  = "site.build" // run an app website's build command
	ActionDBCreate   = "db.create"
	ActionDBDelete   = "db.delete"
	ActionDBPassword = "db.password"
	ActionDBGrants   = "db.grants" // narrow the MySQL grants of older versions
	ActionCronSync   = "cron.sync"
	ActionCronRun    = "cron.run"
	ActionAppConfig  = "app.config"
	ActionService    = "service.control"
	ActionAppFile    = "app.file"
	ActionDBTools    = "dbtools.sync"
	ActionFTP        = "ftp.account"
	ActionFTPServer  = "ftp.server"
	ActionBackup     = "backup.run"
	ActionRestore    = "backup.restore"
	ActionCompress   = "files.compress"
	ActionExtract    = "files.extract"
	ActionDocker     = "docker.job"
)

// Filesystem layout on the managed host.
const (
	WebRoot     = "/www/wwwroot"
	SiteLogRoot = "/var/log/kitepanel/sites"
	CronLogRoot = "/var/log/kitepanel/cron"
	ACMERoot    = "/var/lib/kite-agent/acme" // outside the panel data dir (0750): nginx must read it
)

var (
	labelRe   = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	tldRe     = regexp.MustCompile(`^[a-z]{2,63}$|^xn--[a-z0-9-]{2,59}$`)
	identRe   = regexp.MustCompile(`^[a-z][a-z0-9_]{1,31}$`)
	passRe    = regexp.MustCompile(`^[A-Za-z0-9!@#%^*_+=.,:~-]{12,64}$`)
	proxyRe   = regexp.MustCompile(`^http://(127\.0\.0\.1|localhost|\[::1\]):([0-9]{2,5})(/[A-Za-z0-9._~/-]*)?$`)
	cronFldRe = regexp.MustCompile(`^[0-9*,/-]+$`)
)

// NormalizeDomain lower-cases and trims a domain, dropping a trailing dot.
func NormalizeDomain(d string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(d)), ".")
}

// ValidDomain accepts fully qualified hostnames (at least one dot, LDH labels, IDN as punycode).
func ValidDomain(d string) bool {
	if len(d) < 3 || len(d) > 253 {
		return false
	}
	labels := strings.Split(d, ".")
	if len(labels) < 2 {
		return false
	}
	for _, l := range labels {
		if !labelRe.MatchString(l) {
			return false
		}
	}
	return tldRe.MatchString(labels[len(labels)-1])
}

// Website

type Site struct {
	ID         string   `json:"id"`
	User       string   `json:"user"` // Linux user (kp…)
	Domain     string   `json:"domain"`
	Aliases    []string `json:"aliases"`
	Type       string   `json:"type"`   // php | static | proxy | node | python | go
	Preset     string   `json:"preset"` // default | laravel | wordpress
	PHPVersion string   `json:"php_version"`
	ProxyURL   string   `json:"proxy_url"`
	// App websites (node, python, go): a systemd service running as the site user behind Nginx.
	RuntimeVersion string            `json:"runtime_version,omitempty"`
	AppPort        int               `json:"app_port,omitempty"`
	AppCommand     string            `json:"app_command,omitempty"`
	AppBuild       string            `json:"app_build,omitempty"`
	Env            map[string]string `json:"env,omitempty"`
	SSL            bool              `json:"ssl"`
	ForceHTTPS     bool              `json:"force_https"`
	Enabled        bool              `json:"enabled"`
	UploadMB       int               `json:"upload_mb"`
	Email          string            `json:"email,omitempty"`    // Let's Encrypt account (site.ssl)
	Wildcard       bool              `json:"wildcard,omitempty"` // also serve and certify *.domain
	DNS            *DNSAuth          `json:"dns,omitempty"`      // DNS-01 challenge (site.ssl only)
	// Pages for errors nginx itself produces: panel (neutral default), custom or off.
	ErrorPages string            `json:"error_pages,omitempty"`
	ErrorHTML  map[string]string `json:"error_html,omitempty"` // custom: status code -> HTML
	// DocRoot is the folder served, relative to the website folder (default "public").
	DocRoot string `json:"doc_root,omitempty"`
	// NginxConf replaces the generated nginx config when set (edited by an admin).
	NginxConf string `json:"nginx_conf,omitempty"`
	// NginxSnippet is included in each generated server block (not with NginxConf).
	NginxSnippet string `json:"nginx_snippet,omitempty"`
	// WebServer answers behind nginx (nginx: none) on 127.0.0.1:WebPort; WebConf replaces its
	// generated config when set.
	WebServer string `json:"web_server,omitempty"`
	WebPort   int    `json:"web_port,omitempty"`
	WebConf   string `json:"web_conf,omitempty"`
	// Flat websites keep their files in the website folder itself (no public/, app/, logs/,
	// tmp/); the panel's data lives in the hidden .kp folder.
	Flat bool `json:"flat,omitempty"`
	// DockerAccess puts the website user in the docker group, so its terminal can run docker.
	// Docker access is root access to the server: off by default, set by Docker admins.
	DockerAccess bool `json:"docker_access,omitempty"`
	// StarterPage writes a sample page or app into a new website (creation only).
	StarterPage bool `json:"starter_page,omitempty"`
	// Extras: redirects, password protection, maintenance mode and PHP settings.
	Extras *SiteExtras `json:"extras,omitempty"`
}

// SiteDataDir holds a website's logs/ and tmp/ (PHP sessions, uploads) and app caches:
// outside the website folder for flat websites, so that folder stays as the user left it.
func SiteDataDir(domain string, flat bool) string {
	if flat {
		return SiteDataRoot + "/" + domain
	}
	return SiteBase(domain)
}

// SiteDataRoot holds the data folders of flat websites (0711 root: no listing).
const SiteDataRoot = "/www/sitedata"

// FlatDataDir is where 0.11.0-0.11.1 kept a flat website's data, inside its folder.
const FlatDataDir = ".kp"

// DNSAuth lets certbot prove domain ownership through the DNS provider's API.
type DNSAuth struct {
	Provider string `json:"provider"`
	Token    string `json:"token"`
}

// DNSProviders maps a provider to its certbot plugin (Debian/Ubuntu package python3-certbot-dns-<id>).
var DNSProviders = map[string]string{"cloudflare": "Cloudflare", "digitalocean": "DigitalOcean", "linode": "Linode (Akamai)",
	"dnsimple": "DNSimple", "nsone": "NS1"}

// DNSPlugin is how certbot's DNS plugin for a provider reads its single API token.
type DNSPlugin struct {
	TokenKey    string // key in the credentials .ini file
	Propagation int    // seconds to wait for the TXT record to be visible
}

var DNSPlugins = map[string]DNSPlugin{
	"cloudflare":   {"dns_cloudflare_api_token", 30},
	"digitalocean": {"dns_digitalocean_token", 60},
	"linode":       {"dns_linode_key", 180}, // Linode updates its name servers every few minutes
	"dnsimple":     {"dns_dnsimple_token", 60},
	"nsone":        {"dns_nsone_api_key", 60},
}

var dnsTokenRe = regexp.MustCompile(`^[A-Za-z0-9_.-]{20,200}$`)

func (d DNSAuth) Validate() error {
	if DNSProviders[d.Provider] == "" {
		return errors.New("unsupported DNS provider")
	}
	if !dnsTokenRe.MatchString(d.Token) {
		return errors.New("the API token looks invalid")
	}
	return nil
}

var PHPVersions = []string{"8.6", "8.5", "8.4", "8.3", "8.2", "8.1", "8.0"}

func (s *Site) Normalize() {
	s.Domain = NormalizeDomain(s.Domain)
	seen := map[string]bool{s.Domain: true}
	out := []string{}
	for _, a := range s.Aliases {
		a = NormalizeDomain(a)
		if a != "" && !seen[a] {
			seen[a] = true
			out = append(out, a)
		}
	}
	s.Aliases = out
	if s.Preset == "" {
		s.Preset = "default"
	}
	if s.Type != "php" {
		s.PHPVersion = ""
	}
	if s.IsApp() {
		s.ProxyURL = "http://127.0.0.1:" + strconv.Itoa(s.AppPort)
		s.AppCommand = strings.TrimSpace(s.AppCommand)
		s.AppBuild = strings.TrimSpace(s.AppBuild)
	} else if s.IsCompose() {
		// The containers publish AppPort on 127.0.0.1; their settings live in the compose file.
		s.ProxyURL = "http://127.0.0.1:" + strconv.Itoa(s.AppPort)
		s.RuntimeVersion, s.AppCommand, s.AppBuild, s.Env = "", "", "", nil
	} else {
		s.RuntimeVersion, s.AppPort, s.AppCommand, s.AppBuild, s.Env = "", 0, "", "", nil
		if s.Type != "proxy" {
			s.ProxyURL = ""
		}
	}
	s.normalizeWeb()
	if !s.SSL {
		s.ForceHTTPS = false
	}
	if s.ErrorPages == "" {
		s.ErrorPages = ErrorPagesPanel
	}
	s.DocRoot = strings.Trim(strings.TrimSpace(s.DocRoot), "/")
	if s.DocRoot == "" {
		s.DocRoot = DefaultDocRoot
	}
	if s.ErrorPages != ErrorPagesCustom {
		s.ErrorHTML = nil
	}
	for k, v := range s.ErrorHTML {
		if strings.TrimSpace(v) == "" {
			delete(s.ErrorHTML, k) // empty: the default page is used
		}
	}
}

func (s *Site) Validate() error {
	if !ValidID(s.ID) {
		return errors.New("invalid site id")
	}
	if err := validErrorPages(s.ErrorPages, s.ErrorHTML); err != nil {
		return err
	}
	if err := ValidDocRoot(s.DocRoot); err != nil {
		return err
	}
	if s.DocRoot == "." && !s.Flat {
		// Older websites keep logs/ and tmp/ (PHP sessions) in the website folder.
		return errors.New("this website keeps logs and tmp in its folder: choose a folder such as public")
	}
	if s.Flat && (s.DocRoot == FlatDataDir || strings.HasPrefix(s.DocRoot, FlatDataDir+"/")) {
		return errors.New("document root cannot be the logs or tmp folder")
	}
	if len(s.NginxConf) > MaxNginxConf || !utf8.ValidString(s.NginxConf) || strings.ContainsRune(s.NginxConf, 0) {
		return errors.New("the nginx config must be UTF-8 text of at most 64 KB")
	}
	if err := ValidNginxSnippet(s.NginxSnippet); err != nil {
		return err
	}
	if err := s.validateWeb(); err != nil {
		return err
	}
	if !ValidSysUser(s.User) {
		return errors.New("invalid website user")
	}
	if !ValidDomain(s.Domain) {
		return errors.New("invalid domain")
	}
	if len(s.Aliases) > 20 {
		return errors.New("at most 20 aliases")
	}
	for _, a := range s.Aliases {
		if !ValidDomain(a) {
			return fmt.Errorf("invalid alias %q", a)
		}
	}
	if s.DNS != nil {
		if err := s.DNS.Validate(); err != nil {
			return err
		}
	}
	if err := s.Extras.Validate(); err != nil {
		return err
	}
	switch s.Type {
	case "php":
		if !slices.Contains(PHPVersions, s.PHPVersion) {
			return errors.New("choose an installed PHP version")
		}
	case "static":
	case "proxy":
		m := proxyRe.FindStringSubmatch(s.ProxyURL)
		if m == nil {
			return errors.New("proxy target must be http://127.0.0.1:PORT (local app)")
		}
		if p, _ := strconv.Atoi(m[2]); p < 1 || p > 65535 {
			return errors.New("invalid proxy port")
		}
	case "node", "python", "go":
		if err := s.validateApp(); err != nil {
			return err
		}
	case "compose":
		if s.AppPort < 1024 || s.AppPort > 65535 {
			return errors.New("app port must be 1024-65535")
		}
	default:
		return errors.New("type must be php, static, proxy, node, python, go or compose")
	}
	if !slices.Contains([]string{"default", "laravel", "wordpress"}, s.Preset) {
		return errors.New("invalid preset")
	}
	if s.UploadMB < 1 || s.UploadMB > 4096 {
		return errors.New("upload limit must be 1-4096 MB")
	}
	if s.Email != "" {
		if a, err := mail.ParseAddress(s.Email); err != nil || a.Address != s.Email || s.Email[0] == '-' {
			return errors.New("invalid email")
		}
	}
	return nil
}

// RuntimeApp maps a website type to the App Store runtime it needs.
var RuntimeApp = map[string]string{"node": "nodejs", "python": "python", "go": "go"}

// RuntimeKinds are the App Store runtimes a shell can be pinned to, in PATH order.
var RuntimeKinds = []string{"php", "nodejs", "python", "go"}

// Runtimes maps a runtime (RuntimeKinds) to the version terminals and cron jobs use.
type Runtimes map[string]string

func (r Runtimes) Validate() error {
	for k, v := range r {
		if !slices.Contains(RuntimeKinds, k) || !slices.Contains(catalog.Default.App(k).Versions, v) {
			return errors.New("invalid runtime version")
		}
	}
	return nil
}

// Runtimes returns defaults with the website's own runtime version in place of the default.
func (s *Site) Runtimes(defaults Runtimes) Runtimes {
	out := Runtimes{}
	for k, v := range defaults {
		out[k] = v
	}
	switch {
	case s.Type == "php" && s.PHPVersion != "":
		out["php"] = s.PHPVersion
	case s.IsApp() && s.RuntimeVersion != "":
		out[RuntimeApp[s.Type]] = s.RuntimeVersion
	}
	return out
}

// IsApp reports whether the site runs its own process (Node.js, Python, Go).
func (s *Site) IsApp() bool { return RuntimeApp[s.Type] != "" }

// IsCompose reports whether the site runs the Docker Compose project in its folder.
func (s *Site) IsCompose() bool { return s.Type == "compose" }

// ComposeProject is the Compose project name of a website ("." is not allowed, "_" never
// occurs in a domain, so names cannot collide).
func ComposeProject(domain string) string {
	return "kp_" + strings.ReplaceAll(NormalizeDomain(domain), ".", "_")
}

var envKeyRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)

// ReservedEnv are set by KitePanel for every app.
var ReservedEnv = map[string]bool{"PORT": true, "HOST": true, "HOME": true, "PATH": true, "USER": true}

// loaderEnv names variables that make the dynamic loader or libc load other code.
func loaderEnv(k string) bool {
	return strings.HasPrefix(k, "LD_") || k == "GCONV_PATH" || k == "GLIBC_TUNABLES"
}

func (s *Site) validateApp() error {
	if !slices.Contains(catalog.Default.App(RuntimeApp[s.Type]).Versions, s.RuntimeVersion) {
		return errors.New("choose an installed runtime version")
	}
	if s.AppPort < 1024 || s.AppPort > 65535 {
		return errors.New("app port must be 1024-65535")
	}
	if !ValidCommand(s.AppCommand) {
		return errors.New("start command is required: one line, max 1000 characters")
	}
	if s.AppBuild != "" && !ValidCommand(s.AppBuild) {
		return errors.New("build command must be one line, max 1000 characters")
	}
	if len(s.Env) > 50 {
		return errors.New("at most 50 environment variables")
	}
	for k, v := range s.Env {
		if !envKeyRe.MatchString(k) {
			return fmt.Errorf("invalid environment variable name %q", k)
		}
		if ReservedEnv[k] {
			return fmt.Errorf("%s is set by KitePanel", k)
		}
		if loaderEnv(k) {
			return fmt.Errorf("%s is not allowed: it changes how programs are loaded", k)
		}
		if len(v) > 4096 || strings.ContainsAny(v, "\n\r\x00") {
			return fmt.Errorf("%s: value must be one line, max 4096 characters", k)
		}
	}
	return nil
}

// AppAction is the payload of site.app.
type AppAction struct {
	Site Site   `json:"site"`
	Op   string `json:"op"` // start | stop | restart (compose: start builds and recreates)
}

func (a *AppAction) Validate() error {
	if !slices.Contains([]string{"start", "stop", "restart"}, a.Op) {
		return errors.New("invalid operation")
	}
	a.Site.Normalize()
	if err := a.Site.Validate(); err != nil {
		return err
	}
	if !a.Site.IsApp() && !a.Site.IsCompose() && !a.Site.UsesWeb() {
		return errors.New("this website does not run an app")
	}
	return nil
}

// Names returns the primary domain followed by aliases.
func (s *Site) Names() []string {
	n := append([]string{s.Domain}, s.Aliases...)
	if s.Wildcard {
		n = append(n, "*."+s.Domain)
	}
	return n
}

var (
	idRe      = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	sysUserRe = regexp.MustCompile(`^kp[0-9a-f]{1,12}$`)
)

// ValidID checks a record id (UUID).
func ValidID(s string) bool { return idRe.MatchString(s) }

// ValidSysUser checks a website's Linux user name (kp + digits/hex).
func ValidSysUser(s string) bool    { return sysUserRe.MatchString(s) }
func SiteBase(domain string) string { return WebRoot + "/" + domain }

// SiteDelete is the payload of site.delete.
type SiteDelete struct {
	Site        Site `json:"site"`
	DeleteFiles bool `json:"delete_files"`
}
