package spec

import (
	"errors"
	"regexp"
	"slices"
	"strings"
)

var ftpUserRe = regexp.MustCompile(`^[a-z][a-z0-9_]{2,31}$`)

type FTPAccount struct {
	Username string `json:"username"`
	SiteUser string `json:"site_user"`
	Domain   string `json:"domain"`
	SFTP     bool   `json:"sftp"`
	FTP      bool   `json:"ftp"`
}

func (a FTPAccount) Validate() error {
	if !ftpUserRe.MatchString(a.Username) || reserved[a.Username] || strings.HasPrefix(a.Username, "kp") {
		return errors.New("username must be 3-32 lowercase letters, digits or _, start with a letter and not start with kp")
	}
	if !ValidSysUser(a.SiteUser) || !ValidDomain(a.Domain) {
		return errors.New("invalid website")
	}
	if !a.SFTP && !a.FTP {
		return errors.New("enable SFTP, FTP or both")
	}
	return nil
}

// serviceUsers are accounts that system packages create or look up by name. An SFTP login
// with such a name shares a website's UID, and the package would run its service as it.
var serviceUsers = strings.Fields(`
	daemon bin sync games man lp mail news uucp proxy www backup list irc gnats nobody apt
	messagebus syslog tcpdump sshd ssh ntp ntpsec chrony avahi polkitd rtkit tss uuidd landscape
	nginx apache apache2 httpd caddy lsadm litespeed openlitespeed haproxy varnish tomcat
	mariadb mongodb mongod redis valkey keydb memcache memcached elasticsearch opensearch
	rabbitmq couchdb influxdb clickhouse pgadmin pgbouncer phpmyadmin
	postfix postdrop dovecot dovenull vmail opendkim opendmarc rspamd spamd amavis clamav exim
	ftp ftpuser pureftpd proftpd vsftpd bind named unbound dnsmasq certbot
	docker containerd git gitea gitlab jenkins grafana prometheus loki telegraf zabbix netdata
	supervisor fail2ban crowdsec node ubuntu debian sudo adm wheel staff users
	kitepanel`)

// ValidateNew also refuses names kept for system services; accounts made before that rule
// can still be changed and deleted.
func (a FTPAccount) ValidateNew() error {
	if err := a.Validate(); err != nil {
		return err
	}
	if slices.Contains(serviceUsers, a.Username) {
		return errors.New("that name is reserved")
	}
	return nil
}

// FTPJob creates, re-passwords or deletes one account; All is every account after the change
// (used to rebuild the SSH configuration).
type FTPJob struct {
	Op       string       `json:"op"` // create | password | delete
	Account  FTPAccount   `json:"account"`
	Password string       `json:"password,omitempty"`
	All      []FTPAccount `json:"all"`
}

func (j FTPJob) Validate() error {
	if j.Op != "create" && j.Op != "password" && j.Op != "delete" {
		return errors.New("invalid operation")
	}
	check := j.Account.Validate
	if j.Op == "create" {
		check = j.Account.ValidateNew
	}
	if err := check(); err != nil {
		return err
	}
	if j.Op != "delete" && !ValidFTPPassword(j.Password) {
		return errors.New("password must be 12-64 characters: letters, digits and !@#%^*_+=.,:~-")
	}
	for _, a := range j.All {
		if err := a.Validate(); err != nil {
			return err
		}
	}
	return nil
}

func ValidFTPPassword(p string) bool { return passRe.MatchString(p) }

// FTPServer configures Pure-FTPd (passive ports, TLS).
type FTPServer struct {
	PassiveFrom int `json:"passive_from"`
	PassiveTo   int `json:"passive_to"`
}

func (f FTPServer) Validate() error {
	if f.PassiveFrom < 1024 || f.PassiveTo > 65535 || f.PassiveTo-f.PassiveFrom < 10 || f.PassiveTo-f.PassiveFrom > 10000 {
		return errors.New("passive ports: a range of 10-10000 ports between 1024 and 65535")
	}
	return nil
}
