package spec

import (
	"errors"
	"strings"
	"unicode/utf8"
)

// Nginx always answers visitors (ports 80/443, SSL, WAF, logs). A PHP or static website may
// choose another web server behind it: one process of its own, under the website's Linux user,
// with its own config. A broken config or a busy website never touches the others.

const WebNginx = "nginx"

// WebServers maps the other web servers a website can choose (App Store ids) to their names.
var WebServers = map[string]string{"apache": "Apache", "caddy": "Caddy"}

// Local ports handed out to the websites' own web servers: below the ephemeral range.
const (
	WebPortMin = 20000
	WebPortMax = 29999
)

const MaxWebConf = 64 << 10

// CanChooseWeb reports whether a website type can use another web server: apps and proxies
// already run a server of their own.
func CanChooseWeb(siteType string) bool { return siteType == "php" || siteType == "static" }

// UsesWeb reports whether the website runs its own web server behind nginx.
func (s *Site) UsesWeb() bool { return WebServers[s.WebServer] != "" }

func (s *Site) normalizeWeb() {
	if s.WebServer == "" || !CanChooseWeb(s.Type) {
		s.WebServer = WebNginx
	}
	if s.WebServer == WebNginx {
		s.WebPort, s.WebConf = 0, ""
	}
	s.WebConf = strings.ReplaceAll(s.WebConf, "\r\n", "\n")
}

func (s *Site) validateWeb() error {
	if s.WebServer == WebNginx {
		return nil
	}
	if !s.UsesWeb() {
		return errors.New("web server must be nginx, apache or caddy")
	}
	if s.WebPort < WebPortMin || s.WebPort > WebPortMax {
		return errors.New("invalid web server port")
	}
	if len(s.WebConf) > MaxWebConf || !utf8.ValidString(s.WebConf) || strings.ContainsRune(s.WebConf, 0) {
		return errors.New("the web server config must be UTF-8 text of at most 64 KB")
	}
	return nil
}
