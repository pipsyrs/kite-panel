package agent

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/kitepanel/kitepanel/internal/spec"
)

// SitePaths are the host locations used when rendering site configs (overridable in tests).
type SitePaths struct {
	Base    string // /www/wwwroot/<domain>
	LogDir  string // /var/log/kitepanel/sites/<domain>  (root-owned: nginx opens logs as root)
	ACME    string // shared webroot for HTTP-01 challenges
	CertDir string // /etc/letsencrypt/live/<domain>
	FPMSock string // /run/php/kp-<domain>.sock
	Errors  string // error pages served for this site ("" = nginx's own)
	Data    string // holds logs/ and tmp/: the website folder, or /www/sitedata/<domain> when flat
	Flat    bool
	// WebToken lets nginx into the website's own web server ("" when it has none).
	WebToken string
}

func DefaultSitePaths(domain string) SitePaths {
	return SitePaths{
		Base:    spec.SiteBase(domain),
		LogDir:  spec.SiteLogRoot + "/" + domain,
		ACME:    spec.ACMERoot,
		CertDir: "/etc/letsencrypt/live/" + domain,
		FPMSock: "/run/php/kp-" + domain + ".sock",
		Errors:  spec.ErrorPageRoot + "/default",
		Data:    spec.SiteBase(domain),
	}
}

// SitePathsFor is DefaultSitePaths with the website's folder layout applied.
func SitePathsFor(s spec.Site) SitePaths {
	p := DefaultSitePaths(s.Domain)
	p.Data, p.Flat = spec.SiteDataDir(s.Domain, s.Flat), s.Flat
	if s.UsesWeb() {
		p.WebToken = webToken(s.Domain)
	}
	return p
}

const managedHeader = "# Managed by KitePanel. Manual changes are overwritten.\n"

// iniHeader is managedHeader for INI files (PHP-FPM pools), where ";" is the comment marker.
const iniHeader = "; Managed by KitePanel. Manual changes are overwritten.\n"

// NginxMaps is shared http-level config: the WebSocket upgrade map for proxy sites, and
// the symlink rule. nginx is in every website's group, so without it a site user could
// link another website's files (wp-config.php, .env) into their own folder and read them.
const NginxMaps = managedHeader + `map $http_upgrade $kp_connection_upgrade {
    default upgrade;
    ''      close;
}

# A link is followed only when it and its target have the same owner.
disable_symlinks if_not_owner;
`

// RenderVhost builds the nginx server blocks for a site. Inputs are validated by spec.Site.
// withSSL controls whether the HTTPS block is emitted (false while the first certificate is issued).
func RenderVhost(s spec.Site, p SitePaths, withSSL bool) string {
	var b strings.Builder
	b.WriteString(managedHeader)
	fmt.Fprintf(&b, "# Site %s: %s (%s)\n", s.ID, s.Domain, s.Type)
	names := strings.Join(s.Names(), " ")
	extrasMaps(&b, s)

	acme := fmt.Sprintf("    location ^~ /.well-known/acme-challenge/ {\n        root %s;\n        default_type text/plain;\n    }\n", p.ACME)

	// HTTP
	b.WriteString("server {\n    listen 80;\n    listen [::]:80;\n")
	fmt.Fprintf(&b, "    server_name %s;\n", names)
	if withSSL && s.ForceHTTPS {
		fmt.Fprintf(&b, "    access_log %s/access.log;\n    error_log %s/error.log;\n", p.LogDir, p.LogDir)
		b.WriteString(acme)
		b.WriteString("    location / {\n        return 301 https://$host$request_uri;\n    }\n}\n")
	} else {
		siteBody(&b, s, p, acme)
		b.WriteString("}\n")
	}

	// HTTPS
	if withSSL {
		b.WriteString("\nserver {\n    listen 443 ssl;\n    listen [::]:443 ssl;\n    http2 on;\n")
		fmt.Fprintf(&b, "    server_name %s;\n", names)
		fmt.Fprintf(&b, "    ssl_certificate %s/fullchain.pem;\n    ssl_certificate_key %s/privkey.pem;\n", p.CertDir, p.CertDir)
		b.WriteString("    ssl_protocols TLSv1.2 TLSv1.3;\n    ssl_session_timeout 1d;\n    ssl_session_tickets off;\n")
		if s.ForceHTTPS {
			b.WriteString("    add_header Strict-Transport-Security \"max-age=31536000\" always;\n")
		}
		siteBody(&b, s, p, acme)
		b.WriteString("}\n")
	}
	return b.String()
}

func siteBody(b *strings.Builder, s spec.Site, p SitePaths, acme string) {
	fmt.Fprintf(b, "    access_log %s/access.log;\n    error_log %s/error.log;\n", p.LogDir, p.LogDir)
	// WAF rules, if enabled for this site ([f] makes a missing file a no-op glob).
	fmt.Fprintf(b, "    include %s/sites/%s.con[f];\n", wafDir, s.Domain)
	fmt.Fprintf(b, "    client_max_body_size %dm;\n", s.UploadMB)
	if s.NginxSnippet != "" {
		fmt.Fprintf(b, "    include %s;\n", snippetPath(s.Domain))
	}
	b.WriteString(acme)
	pages := errorPages(b, s, p)
	extrasServer(b, s, p, pages)
	if !s.Enabled {
		if pages {
			b.WriteString("    location / {\n        return 503;\n    }\n")
		} else {
			b.WriteString("    location / {\n        return 503 \"This website is temporarily disabled.\\n\";\n        default_type text/plain;\n    }\n")
		}
		return
	}
	redirects(b, s)
	b.WriteString("    location ~ /\\.(?!well-known) {\n        deny all;\n    }\n")
	if s.UsesWeb() || s.Type != "static" && s.Type != "php" {
		// nginx ends the address at "#" but passes all of it on, so "/a#/../admin/" would
		// reach /admin/ past its password. Browsers never send a "#".
		b.WriteString("    if ($request_uri ~ \"#\") {\n        return 400;\n    }\n")
	}
	if s.UsesWeb() {
		webProxy(b, s, p, pages)
		return
	}
	switch s.Type {
	case "proxy", "node", "python", "go", "compose":
		fmt.Fprintf(b, `    location / {
        proxy_pass %s;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection $kp_connection_upgrade;
        proxy_read_timeout 300s;
    }
`, s.ProxyURL)
	case "static":
		fmt.Fprintf(b, "    root %s;\n    index index.html index.htm;\n", docRootPath(s, p))
		b.WriteString("    location / {\n        try_files $uri $uri/ =404;\n    }\n")
	case "php":
		fmt.Fprintf(b, "    root %s;\n    index index.php index.html;\n", docRootPath(s, p))
		if s.Preset == "wordpress" {
			b.WriteString("    location / {\n        try_files $uri $uri/ /index.php?$args;\n    }\n")
			b.WriteString("    location = /xmlrpc.php {\n        deny all;\n    }\n")
		} else {
			b.WriteString("    location / {\n        try_files $uri $uri/ /index.php?$query_string;\n    }\n")
		}
		fmt.Fprintf(b, `    location ~ \.php$ {
        try_files $uri =404;
        fastcgi_split_path_info ^(.+\.php)(/.+)$;
        fastcgi_pass unix:%s;
        fastcgi_index index.php;
        include fastcgi_params;
        fastcgi_param SCRIPT_FILENAME $realpath_root$fastcgi_script_name;
        fastcgi_param DOCUMENT_ROOT $realpath_root;
        fastcgi_read_timeout %ds;
    }
`, p.FPMSock, fastcgiTimeout(s))
	}
}

// extraBasedir lets PHP reach a data folder kept outside the website folder (sessions, uploads).
func extraBasedir(p SitePaths) string {
	if p.Data == p.Base {
		return ""
	}
	return ":" + p.Data + "/tmp/"
}

// RenderFPMPool builds an isolated PHP-FPM pool running as the site's own Linux user.
func RenderFPMPool(s spec.Site, p SitePaths, nginxUser string) string {
	user := s.User
	owner := nginxUser
	if s.UsesWeb() {
		owner = user // its web server runs as the website's user; nginx keeps access as the group
	}
	return iniHeader + fmt.Sprintf(`[kp-%[1]s]
user = %[2]s
group = %[2]s
listen = %[3]s
listen.owner = %[10]s
listen.group = %[4]s
listen.mode = 0660
pm = ondemand
pm.max_children = %[9]d
pm.process_idle_timeout = 30s
pm.max_requests = 500
chdir = /
php_admin_value[open_basedir] = %[5]s/%[8]s
php_admin_value[upload_tmp_dir] = %[7]s/tmp
php_admin_value[sys_temp_dir] = %[7]s/tmp
php_admin_value[session.save_path] = %[7]s/tmp
php_admin_value[upload_max_filesize] = %[6]dM
php_admin_value[post_max_size] = %[6]dM
php_admin_value[error_log] = %[7]s/logs/php-error.log
php_admin_flag[log_errors] = on
`, s.Domain, user, p.FPMSock, nginxUser, p.Base, s.UploadMB, p.Data, extraBasedir(p), phpMaxChildren(s), owner) + phpOverrides(s)
}

// PlaceholderPage is the page a new app website's sample app serves.
func PlaceholderPage(domain string) string {
	return `<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>` + domain + `</title><style>body{font-family:system-ui,sans-serif;display:grid;place-items:center;min-height:100vh;margin:0;background:#f6f6fb;color:#1b1c33}
main{text-align:center}h1{font-size:1.6rem;margin:0 0 .5rem}p{color:#585a73}</style></head>
<body><main><h1>` + domain + ` is ready</h1><p>This website works. Upload your own files to replace this page. Managed by KitePanel.</p></main></body></html>
`
}

// errorPages points nginx's own errors at the site's pages. Without *_intercept_errors,
// error_page applies only to responses nginx makes itself: a 404 or 500 from PHP or the
// app reaches the visitor unchanged.
func errorPages(b *strings.Builder, s spec.Site, p SitePaths) bool {
	dir := ErrorDir(s, p)
	if dir == "" {
		return false
	}
	for _, c := range spec.ErrorCodes {
		fmt.Fprintf(b, "    error_page %d %s%d.html;\n", c, spec.ErrorPageURI, c)
	}
	fmt.Fprintf(b, "    location ^~ %s {\n        internal;\n        alias %s/;\n        add_header Cache-Control \"no-store\" always;\n    }\n", spec.ErrorPageURI, dir)
	return true
}

// ErrorDir is the folder nginx serves a site's error pages from, or "" when they are off.
func ErrorDir(s spec.Site, p SitePaths) string {
	switch {
	case p.Errors == "" || s.ErrorPages == spec.ErrorPagesOff:
		return ""
	case s.ErrorPages == spec.ErrorPagesCustom:
		return filepath.Join(filepath.Dir(p.Errors), "sites", s.Domain)
	}
	return p.Errors
}

func docRoot(s spec.Site) string {
	if s.DocRoot == "" {
		return spec.DefaultDocRoot
	}
	return s.DocRoot
}

// docRootPath is the absolute folder nginx serves.
func docRootPath(s spec.Site, p SitePaths) string {
	if d := docRoot(s); d != "." {
		return p.Base + "/" + d
	}
	return p.Base
}

// SiteVhost is the nginx config written for a site: the admin's own, or the generated one.
// snippetPath is the file of nginx directives an admin added to a website.
func snippetPath(domain string) string { return spec.SnippetDir + "/" + domain + ".conf" }

func SiteVhost(s spec.Site, p SitePaths, withSSL bool) string {
	if s.NginxConf != "" {
		return s.NginxConf
	}
	return RenderVhost(s, p, withSSL)
}
