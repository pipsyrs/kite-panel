package spec

import (
	"errors"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
)

const ActionSecurity = "security.job"

type FirewallRule struct {
	Action  string `json:"action"`         // allow | deny | limit
	Port    string `json:"port"`           // 80 or 8000:8100
	Proto   string `json:"proto"`          // tcp | udp | any
	From    string `json:"from,omitempty"` // IP or CIDR; empty = anywhere
	Comment string `json:"comment,omitempty"`
}

var (
	portSpecRe = regexp.MustCompile(`^[0-9]{1,5}(:[0-9]{1,5})?$`)
	commentRe  = regexp.MustCompile(`^[A-Za-z0-9 ._,:()/-]{0,64}$`)
)

func validPort(s string) bool {
	n, err := strconv.Atoi(s)
	return err == nil && n >= 1 && n <= 65535
}

func (r FirewallRule) Validate() error {
	if r.Action != "allow" && r.Action != "deny" && r.Action != "limit" {
		return errors.New("action must be allow, deny or limit")
	}
	if !portSpecRe.MatchString(r.Port) {
		return errors.New("port must be a number or a range like 8000:8100")
	}
	lo, hi, rng := strings.Cut(r.Port, ":")
	a, _ := strconv.Atoi(lo)
	b, _ := strconv.Atoi(hi)
	if !validPort(lo) || (rng && (!validPort(hi) || b <= a)) {
		return errors.New("port out of range")
	}
	if r.Proto != "tcp" && r.Proto != "udp" && r.Proto != "any" {
		return errors.New("protocol must be tcp, udp or any")
	}
	if rng && r.Proto == "any" {
		return errors.New("port ranges need tcp or udp")
	}
	if r.From != "" && !ValidIPOrCIDR(r.From) {
		return errors.New("source must be an IP address or CIDR")
	}
	if !commentRe.MatchString(r.Comment) {
		return errors.New("comment may use letters, digits and . _ , : ( ) / - (max 64)")
	}
	return nil
}

// ValidIPOrCIDR accepts a single IP or a network in CIDR form.
func ValidIPOrCIDR(s string) bool {
	if _, _, err := net.ParseCIDR(s); err == nil {
		return true
	}
	return net.ParseIP(s) != nil
}

type SSHConfig struct {
	Port            int    `json:"port"`
	PermitRootLogin string `json:"permit_root_login"` // no | prohibit-password | yes
	PasswordAuth    bool   `json:"password_auth"`
	MaxAuthTries    int    `json:"max_auth_tries"`
}

func (c SSHConfig) Validate() error {
	if c.Port < 1 || c.Port > 65535 {
		return errors.New("SSH port must be 1-65535")
	}
	if c.PermitRootLogin != "no" && c.PermitRootLogin != "prohibit-password" && c.PermitRootLogin != "yes" {
		return errors.New("invalid root login setting")
	}
	if c.MaxAuthTries < 1 || c.MaxAuthTries > 10 {
		return errors.New("max auth tries must be 1-10")
	}
	return nil
}

type JailConfig struct {
	Enabled  bool `json:"enabled"`
	MaxRetry int  `json:"max_retry"` // failures within FindTime
	FindTime int  `json:"find_time"` // seconds
	BanTime  int  `json:"ban_time"`  // seconds; -1 = forever
}

func (j JailConfig) Validate() error {
	if j.MaxRetry < 1 || j.MaxRetry > 100 || j.FindTime < 60 || j.FindTime > 86400*7 || (j.BanTime != -1 && (j.BanTime < 60 || j.BanTime > 86400*365)) {
		return errors.New("invalid Fail2ban limits")
	}
	return nil
}

// SecurityJob is the payload of security.job.
type SecurityJob struct {
	Op string `json:"op"` // ufw_enable | ufw_disable | ufw_add | ufw_delete | ufw_default | ssh | jail | fix | clamav_install
	// KeepPorts are always allowed before the firewall is enabled (SSH and panel ports).
	KeepPorts []int         `json:"keep_ports,omitempty"`
	Rule      *FirewallRule `json:"rule,omitempty"`
	Number    int           `json:"number,omitempty"` // ufw_delete: rule number...
	Expect    string        `json:"expect,omitempty"` // ...and its text, re-checked before deleting
	Incoming  string        `json:"incoming,omitempty"`
	SSH       *SSHConfig    `json:"ssh,omitempty"`
	Jail      *JailConfig   `json:"jail,omitempty"`
	Fixes     []string      `json:"fixes,omitempty"` // fix: ids of failed checks
}

func (j SecurityJob) Validate() error {
	for _, p := range j.KeepPorts {
		if p < 1 || p > 65535 {
			return errors.New("invalid port")
		}
	}
	switch j.Op {
	case "ufw_enable", "ufw_disable", "clamav_install":
	case "ufw_add":
		if j.Rule == nil {
			return errors.New("missing rule")
		}
		return j.Rule.Validate()
	case "ufw_delete":
		if j.Number < 1 || j.Number > 10000 || j.Expect == "" || len(j.Expect) > 300 {
			return errors.New("invalid rule")
		}
	case "ufw_default":
		if j.Incoming != "allow" && j.Incoming != "deny" && j.Incoming != "reject" {
			return errors.New("invalid default policy")
		}
	case "ssh":
		if j.SSH == nil {
			return errors.New("missing SSH settings")
		}
		return j.SSH.Validate()
	case "jail":
		if j.Jail == nil {
			return errors.New("missing jail settings")
		}
		return j.Jail.Validate()
	case "fix":
		if len(j.Fixes) == 0 || len(j.Fixes) > len(SecurityFixes) {
			return errors.New("choose what to repair")
		}
		for _, id := range j.Fixes {
			if _, ok := SecurityFixes[id]; !ok {
				return errors.New("this risk has no automatic repair")
			}
		}
	default:
		return errors.New("unknown security operation")
	}
	return nil
}

// SSHSummary is a short human description for the audit log.
func SSHSummary(c SSHConfig) string {
	return fmt.Sprintf("port %d, root login %s, passwords %t, max tries %d", c.Port, c.PermitRootLogin, c.PasswordAuth, c.MaxAuthTries)
}

// SecCheck is one thing the panel checks on the server.
type SecCheck struct {
	ID     string `json:"id"`
	Area   string `json:"area"`  // network | ssh | system | updates | access | malware | sites
	Level  string `json:"level"` // high | medium | low
	OK     bool   `json:"ok"`
	Title  string `json:"title"`            // when all is well
	Risk   string `json:"risk"`             // when it is not
	Hint   string `json:"hint"`             // what to do about it
	Detail string `json:"detail,omitempty"` // what exactly was found; not translated
	Fix    string `json:"fix,omitempty"`    // auto | confirm; "" = by hand
	Link   string `json:"link,omitempty"`   // page of the panel to change it on
}

// SecurityFixes are the checks the agent can repair. "auto" ones are part of the one-click repair;
// "confirm" ones can cut off visitors or restart services, so each is confirmed on its own.
var SecurityFixes = map[string]string{
	"fail2ban": "auto", "ssh_tries": "auto", "auto_updates": "auto", "kernel": "auto", "file_perms": "auto",
	"firewall": "confirm", "firewall_in": "confirm", "updates": "confirm",
}

// QuickScanPaths are where malware starts or hides most often; the quick scan reads only these.
var QuickScanPaths = []string{"/etc", "/home", "/root", "/tmp", "/var/tmp", "/dev/shm", "/var/spool/cron", "/usr/local/bin", "/usr/local/sbin", "/var/www", WebRoot}
