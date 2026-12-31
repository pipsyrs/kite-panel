package spec

import (
	"errors"
	"path"
	"regexp"
	"strings"
	"unicode"
)

// Migration from a cPanel server over SSH: websites and their MySQL databases. The rest (mail,
// DNS, cron jobs, FTP accounts) is listed for the admin to set up again.

const (
	ActionCpanelImport = "site.cpanel_import"
	MaxCpanelDomains   = 100 // imported at once
)

var (
	cpanelUserRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
	sshHostRe    = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,252}[A-Za-z0-9])?$|^[0-9A-Fa-f:]{2,45}$`)
)

// CpanelLogin is how to reach the cPanel server: root sees every account, any other user its own.
type CpanelLogin struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	User     string `json:"user"`
	Password string `json:"password,omitempty"` // an account's own one also opens its databases
	Key      string `json:"key,omitempty"`      // PEM; tried before the password
	HostKey  string `json:"host_key"`           // SHA256:..., confirmed by the admin
}

func (l CpanelLogin) Root() bool { return l.User == "root" }

// Validate checks everything but the host key, which is empty until the server has shown it.
func (l *CpanelLogin) Validate() error {
	l.Host, l.User = strings.TrimSpace(l.Host), strings.TrimSpace(l.User)
	if l.Port == 0 {
		l.Port = 22
	}
	switch {
	case !sshHostRe.MatchString(l.Host):
		return errors.New("enter the address of the cPanel server, without https://")
	case l.Port < 1 || l.Port > 65535:
		return errors.New("invalid port")
	case !cpanelUserRe.MatchString(l.User):
		return errors.New("invalid SSH user name")
	case l.Password == "" && l.Key == "":
		return errors.New("enter the password or a private key")
	case len(l.Password) > 1000 || strings.ContainsAny(l.Password, "\r\n\x00") || len(l.Key) > 20000:
		return errors.New("invalid password or key")
	case l.HostKey != "" && !hostKeyRe.MatchString(l.HostKey):
		return errors.New("invalid host key")
	}
	return nil
}

type CpanelAccount struct {
	User      string `json:"user"`
	Domain    string `json:"domain"`
	Disk      string `json:"disk,omitempty"` // as cPanel says it: 14M
	Suspended bool   `json:"suspended,omitempty"`
}

// CpanelScan is what one account holds.
type CpanelScan struct {
	Account  string         `json:"account"`
	Domains  []CpanelDomain `json:"domains"`
	Manual   map[string]int `json:"manual,omitempty"` // what is set up again by hand
	Warnings []string       `json:"warnings,omitempty"`
}

type CpanelDomain struct {
	Name      string     `json:"name"`
	Kind      string     `json:"kind"`               // main | addon | sub
	Dir       string     `json:"dir"`                // folder that is copied
	WWWRoot   string     `json:"www_root,omitempty"` // below Dir ("" = Dir itself)
	Exclude   []string   `json:"exclude,omitempty"`  // folders below Dir that belong to other domains
	PHP       string     `json:"php,omitempty"`      // 8.2
	Bytes     int64      `json:"bytes,omitempty"`
	Databases []CpanelDB `json:"databases,omitempty"`
}

type CpanelDB struct {
	Name  string `json:"name"`
	User  string `json:"user,omitempty"`
	Bytes int64  `json:"bytes,omitempty"`
	Loose bool   `json:"loose,omitempty"` // no website's configuration names it
}

// CpanelImport creates one website, with its databases, from a cPanel account.
type CpanelImport struct {
	Login     CpanelLogin  `json:"login"`
	Account   string       `json:"account"`
	Domain    CpanelDomain `json:"domain"`
	Site      Site         `json:"site"`
	SSL       bool         `json:"ssl"`
	Databases []CloneDB    `json:"databases,omitempty"` // From: as named on the cPanel server
}

func ValidCpanelUser(u string) bool { return cpanelUserRe.MatchString(u) && u != "root" }

// ValidCpanelDir checks a folder path the other server names.
func ValidCpanelDir(p string) bool {
	return len(p) <= 1000 && strings.HasPrefix(p, "/") && path.Clean(p) == p && strings.Count(p, "/") >= 2 && !strings.ContainsFunc(p, unicode.IsControl)
}

func (p *CpanelImport) Validate() error {
	if err := p.Login.Validate(); err != nil {
		return err
	}
	if p.Login.HostKey == "" || !ValidCpanelUser(p.Account) || !p.Login.Root() && p.Login.User != p.Account {
		return errors.New("invalid cPanel account")
	}
	if !ValidCpanelDir(p.Domain.Dir) {
		return errors.New("invalid folder on the cPanel server")
	}
	for _, x := range p.Domain.Exclude {
		if !ValidCpanelDir("/x/" + x) {
			return errors.New("invalid folder on the cPanel server")
		}
	}
	return validImport(&p.Site, p.Domain.Name, p.Databases)
}
