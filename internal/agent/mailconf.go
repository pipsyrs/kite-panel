package agent

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/kitepanel/kitepanel/internal/spec"
)

// Files of the mail server. Dovecot and OpenDKIM run with KitePanel's own config files through
// systemd drop-ins, so the packages' files stay untouched; Postfix is set up with postconf.
const (
	mailDir       = "/etc/kitepanel/mail"
	mailMarker    = mailDir + "/installed" // the App Store's detection file
	mailStateFile = mailDir + "/state.json"
	mailUsers     = mailDir + "/users"
	mailDovecot   = mailDir + "/dovecot.conf"
	mailOpenDKIM  = mailDir + "/opendkim.conf"
	mailDKIMDir   = mailDir + "/dkim"
	mailSelfCert  = mailDir + "/self.crt"
	mailSelfKey   = mailDir + "/self.key"
	mailUser      = "kpmail"
	mailVhost     = "/etc/nginx/conf.d/kitepanel-mail.conf"
	mailJail      = "/etc/fail2ban/jail.d/kitepanel-mail.local"
	mailCertHook  = "/etc/letsencrypt/renewal-hooks/deploy/kitepanel-mail"
	mailDKIMSock  = "/var/spool/postfix/opendkim"
	dovecotDropIn = "/etc/systemd/system/dovecot.service.d/kitepanel.conf"
	dkimDropIn    = "/etc/systemd/system/opendkim.service.d/kitepanel.conf"
)

var mailServices = []string{"postfix", "dovecot", "opendkim"}

// mailUnits are the units whose state counts. On Debian 12 and Ubuntu 24.04 postfix.service is
// an empty wrapper that is always active; the program runs in postfix@-.
func mailUnits(ctx context.Context) []string {
	if sub, _ := output(ctx, "systemctl", "show", "postfix", "-p", "SubState", "--value"); strings.TrimSpace(sub) == "exited" {
		return append([]string{"postfix@-"}, mailServices[1:]...)
	}
	return mailServices
}

// mailPorts are opened in the firewall: delivery, sending with TLS (two ways) and IMAP over TLS.
var mailPorts = []string{"25", "465", "587", "993"}

// renderMailTables builds Postfix's lookup tables. texthash tables need no database files
// and are read again on reload.
func renderMailTables(s spec.MailState) map[string]string {
	var domains, boxes, aliases, senders strings.Builder
	for _, b := range []*strings.Builder{&domains, &boxes, &aliases, &senders} {
		b.WriteString(managedHeader)
	}
	for _, d := range s.Domains {
		fmt.Fprintf(&domains, "%s OK\n", d)
	}
	// Who may send as an address: its own mailbox, and mailboxes a forwarder delivers to.
	owners := map[string][]string{}
	isBox := map[string]bool{}
	for _, m := range s.Mailboxes {
		fmt.Fprintf(&boxes, "%s OK\n", m.Address)
		isBox[m.Address] = true
		owners[m.Address] = append(owners[m.Address], m.Address)
	}
	forwarded, catchAll := map[string]bool{}, map[string]bool{}
	for _, a := range s.Aliases {
		fmt.Fprintf(&aliases, "%s %s\n", a.Address, strings.Join(a.To, ", "))
		forwarded[a.Address] = true
		if d, ok := strings.CutPrefix(a.Address, "@"); ok {
			catchAll[d] = true
			continue
		}
		for _, t := range a.To {
			if isBox[t] && !slices.Contains(owners[a.Address], t) {
				owners[a.Address] = append(owners[a.Address], t)
			}
		}
	}
	for _, m := range s.Mailboxes {
		// Without its own line, a mailbox of a catch-all domain would lose its mail to it.
		if _, d, _ := strings.Cut(m.Address, "@"); catchAll[d] && !forwarded[m.Address] {
			fmt.Fprintf(&aliases, "%s %s\n", m.Address, m.Address)
		}
	}
	addrs := make([]string, 0, len(owners))
	for a := range owners {
		addrs = append(addrs, a)
	}
	slices.Sort(addrs)
	for _, a := range addrs {
		fmt.Fprintf(&senders, "%s %s\n", a, strings.Join(owners[a], ", "))
	}
	return map[string]string{"domains": domains.String(), "mailboxes": boxes.String(), "aliases": aliases.String(), "senders": senders.String()}
}

// renderMailUsers is Dovecot's passwd-file. The home folder is <domain>/<local>.
func renderMailUsers(s spec.MailState, v24 bool) string {
	var b strings.Builder
	for _, m := range s.Mailboxes {
		local, d, _ := strings.Cut(m.Address, "@")
		extra := ""
		if m.QuotaMB > 0 && v24 {
			extra = fmt.Sprintf("userdb_quota_storage_size=%dM", m.QuotaMB)
		} else if m.QuotaMB > 0 {
			extra = fmt.Sprintf("userdb_quota_rule=*:storage=%dM", m.QuotaMB)
		}
		// user:password:uid:gid:gecos:home:shell:extra
		fmt.Fprintf(&b, "%s:{BLF-CRYPT}%s::::%s/%s/%s::%s\n", m.Address, m.Hash, spec.MailRoot, d, local, extra)
	}
	return b.String()
}

var dovecotVerRe = regexp.MustCompile(`^(\d+)\.(\d+)\.(\d+)`)

// renderDovecot builds the whole config. Dovecot 2.4 (Debian 13) renamed most settings.
func renderDovecot(version, crt, key string) (conf string, v24 bool, err error) {
	m := dovecotVerRe.FindStringSubmatch(strings.TrimSpace(version))
	if m == nil {
		return "", false, fmt.Errorf("unknown Dovecot version %q", version)
	}
	v24 = m[1] != "2" || len(m[2]) > 1 || m[2] >= "4"
	common := `protocols = imap lmtp
listen = *, ::
mail_privileged_group =
first_valid_uid = 1

service imap-login {
  inet_listener imap {
    port = 0
  }
  inet_listener imaps {
    port = 993
    ssl = yes
  }
}
service auth {
  unix_listener /var/spool/postfix/private/auth {
    mode = 0660
    user = postfix
    group = postfix
  }
}
service lmtp {
  unix_listener /var/spool/postfix/private/dovecot-lmtp {
    mode = 0600
    user = postfix
    group = postfix
  }
}
namespace inbox {
  inbox = yes
  mailbox Drafts {
    auto = subscribe
    special_use = \Drafts
  }
  mailbox Sent {
    auto = subscribe
    special_use = \Sent
  }
  mailbox Trash {
    auto = subscribe
    special_use = \Trash
  }
  mailbox Junk {
    auto = subscribe
    special_use = \Junk
  }
}
`
	if v24 {
		return managedHeader + fmt.Sprintf(`dovecot_config_version = %s
dovecot_storage_version = 2.4.0

%s
mail_driver = maildir
mail_path = ~/Maildir
mail_uid = %s
mail_gid = %s
ssl = required
ssl_min_protocol = TLSv1.2
ssl_server_cert_file = %s
ssl_server_key_file = %s
auth_allow_cleartext = no
auth_mechanisms = plain login

passdb passwd-file {
  passwd_file_path = %s
  default_password_scheme = BLF-CRYPT
}
userdb passwd-file {
  passwd_file_path = %s
}

mail_plugins {
  quota = yes
}
protocol imap {
  mail_plugins {
    imap_quota = yes
  }
}
quota "User quota" {
  driver = count
}
quota_storage_grace = 0
quota_full_tempfail = no
`, m[0], common, mailUser, mailUser, crt, key, mailUsers, mailUsers), true, nil
	}
	return managedHeader + fmt.Sprintf(`%s
mail_location = maildir:~/Maildir
mail_uid = %s
mail_gid = %s
ssl = required
ssl_min_protocol = TLSv1.2
ssl_cert = <%s
ssl_key = <%s
disable_plaintext_auth = yes
auth_mechanisms = plain login

passdb {
  driver = passwd-file
  args = scheme=BLF-CRYPT username_format=%%u %s
}
userdb {
  driver = passwd-file
  args = username_format=%%u %s
}

mail_plugins = quota
protocol imap {
  mail_plugins = quota imap_quota
}
plugin {
  quota = count:User quota
  quota_vsizes = yes
  quota_grace = 0%%
}
quota_full_tempfail = no
`, common, mailUser, mailUser, crt, key, mailUsers, mailUsers), false, nil
}

func renderOpenDKIM() string {
	return managedHeader + `Syslog yes
SyslogSuccess yes
Mode sv
Canonicalization relaxed/simple
OversignHeaders From
UserID opendkim
UMask 007
Socket local:` + mailDKIMSock + `/opendkim.sock
KeyTable file:` + mailDir + `/dkim.keys
SigningTable refile:` + mailDir + `/dkim.signing
InternalHosts 127.0.0.1, ::1, localhost
`
}

func renderDKIMTables(domains []string) (keys, signing string) {
	var k, s strings.Builder
	for _, d := range domains {
		fmt.Fprintf(&k, "%[1]s._domainkey.%[2]s %[2]s:%[1]s:%[3]s/%[2]s.key\n", spec.MailSelector, d, mailDKIMDir)
		fmt.Fprintf(&s, "*@%[2]s %[1]s._domainkey.%[2]s\n", spec.MailSelector, d)
	}
	return k.String(), s.String()
}

// postfixMain are the main.cf settings KitePanel manages.
func postfixMain(host string, s spec.MailState, crt, key string) []string {
	tab := func(n string) string { return "texthash:" + mailDir + "/" + n }
	local := "localhost, localhost.localdomain"
	if !slices.Contains(s.Domains, host) {
		local = "$myhostname, " + local // mail to root, such as cron's
	}
	return []string{
		"myhostname=" + host,
		"myorigin=$myhostname",
		"mydestination=" + local,
		"mynetworks=127.0.0.0/8 [::ffff:127.0.0.0]/104 [::1]/128", // nobody else may send without a login
		"inet_interfaces=all",
		"smtp_address_preference=ipv4", // many servers have IPv6 without a reverse name, which large providers refuse
		"smtpd_banner=$myhostname ESMTP",
		"virtual_mailbox_domains=" + tab("domains"),
		"virtual_mailbox_maps=" + tab("mailboxes"),
		"virtual_alias_maps=" + tab("aliases"),
		"virtual_transport=lmtp:unix:private/dovecot-lmtp",
		"smtpd_sender_login_maps=" + tab("senders"),
		fmt.Sprintf("message_size_limit=%d", s.MaxMessageMB<<20),
		"mailbox_size_limit=0",
		"recipient_delimiter=+",
		"smtpd_tls_cert_file=" + crt,
		"smtpd_tls_key_file=" + key,
		"smtpd_tls_security_level=may",
		"smtpd_tls_auth_only=yes",
		"smtpd_tls_protocols=!SSLv2, !SSLv3, !TLSv1, !TLSv1.1",
		"smtpd_tls_mandatory_protocols=!SSLv2, !SSLv3, !TLSv1, !TLSv1.1",
		"smtp_tls_security_level=may",
		"smtpd_sasl_type=dovecot",
		"smtpd_sasl_path=private/auth",
		"smtpd_sasl_auth_enable=no", // only on 465 and 587
		"disable_vrfy_command=yes",
		"smtpd_helo_required=yes",
		"smtpd_helo_restrictions=permit_mynetworks, reject_invalid_helo_hostname, reject_non_fqdn_helo_hostname",
		"smtpd_sender_restrictions=reject_non_fqdn_sender, reject_unknown_sender_domain",
		"smtpd_relay_restrictions=permit_mynetworks, permit_sasl_authenticated, reject_unauth_destination",
		"smtpd_recipient_restrictions=reject_non_fqdn_recipient, reject_unknown_recipient_domain",
		"smtpd_milters=unix:opendkim/opendkim.sock",
		"non_smtpd_milters=$smtpd_milters",
		"milter_default_action=accept", // mail still flows, unsigned, while OpenDKIM is down
	}
}

// postfixSubmission are the two ports mail programs send through: a login and TLS are required,
// and a mailbox may only use its own addresses.
func postfixSubmission() (services, options []string) {
	for _, p := range []struct{ port, tls string }{{"587", "smtpd_tls_security_level=encrypt"}, {"465", "smtpd_tls_wrappermode=yes"}} {
		services = append(services, p.port+"/inet="+p.port+" inet n - y - - smtpd")
		for _, o := range []string{p.tls, "syslog_name=postfix/submission", "smtpd_sasl_auth_enable=yes",
			"smtpd_client_restrictions=permit_sasl_authenticated,reject", "smtpd_helo_restrictions=",
			"smtpd_sender_restrictions=reject_sender_login_mismatch", "smtpd_relay_restrictions=permit_sasl_authenticated,reject",
			"smtpd_client_auth_rate_limit=20", "milter_macro_daemon_name=ORIGINATING"} {
			options = append(options, p.port+"/inet/"+o)
		}
	}
	return services, options
}

const dovecotUnit = `# Managed by KitePanel.
[Service]
ExecStart=
ExecStart=/usr/sbin/dovecot -F -c ` + mailDovecot + `
ExecReload=
ExecReload=/usr/bin/doveadm -c ` + mailDovecot + ` reload
`

const dkimUnit = `# Managed by KitePanel.
[Service]
Type=simple
PIDFile=
ExecStart=
ExecStart=/usr/sbin/opendkim -f -x ` + mailOpenDKIM + `
Restart=on-failure
`

// A wrong password costs time on every try; after these the address is banned.
const mailJailConf = `# Managed by KitePanel.
[postfix-sasl]
enabled = true
backend = systemd
port = 465,587
maxretry = 5
findtime = 10m
bantime = 1h

[dovecot]
enabled = true
backend = systemd
port = 993
maxretry = 5
findtime = 10m
bantime = 1h
`

const mailHookScript = `#!/bin/sh
# Managed by KitePanel: the mail server reads a renewed certificate on reload.
systemctl reload postfix dovecot 2>/dev/null || true
`

func renderMailVhost(host string) string {
	return managedHeader + fmt.Sprintf(`# Let's Encrypt checks for the mail server's name.
server {
    listen 80;
    listen [::]:80;
    server_name %s;
    location ^~ /.well-known/acme-challenge/ {
        root %s;
        default_type text/plain;
    }
    location / {
        return 404;
    }
}
`, host, spec.ACMERoot)
}
