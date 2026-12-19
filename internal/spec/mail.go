package spec

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// Mail server: Postfix, Dovecot and OpenDKIM. The panel always sends the complete state and
// the agent writes it out, so a missed change is repaired by the next one.

const (
	ActionMailSync  = "mail.sync"
	ActionMailCert  = "mail.cert"
	MailApp         = "mailserver"
	MailSelector    = "kite" // DKIM selector: kite._domainkey.<domain>
	MailRoot        = "/var/lib/kitepanel-mail"
	maxMailItems    = 20000
	maxDestinations = 50
)

type Mailbox struct {
	Address string `json:"address"`
	Hash    string `json:"hash"`     // bcrypt, never the password
	QuotaMB int    `json:"quota_mb"` // 0 = no limit
}

// MailAlias forwards mail. Address "@example.com" catches everything without a mailbox.
type MailAlias struct {
	Address string   `json:"address"`
	To      []string `json:"to"`
}

type MailState struct {
	Hostname     string      `json:"hostname"` // "" = the server's own name
	MaxMessageMB int         `json:"max_message_mb"`
	Domains      []string    `json:"domains"`
	Mailboxes    []Mailbox   `json:"mailboxes"`
	Aliases      []MailAlias `json:"aliases"`
}

type MailJob struct {
	State MailState `json:"state"`
	// DropMailbox deletes one mailbox's mail, DropDomain a domain's mail and DKIM key.
	DropMailbox string `json:"drop_mailbox,omitempty"`
	DropDomain  string `json:"drop_domain,omitempty"`
	// Email for certificate expiry notices (mail.cert).
	Email string `json:"email,omitempty"`
}

var mailLocalRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9_-]|\.[a-z0-9_-]){0,62}$`)

// ValidMailLocal accepts the part before the @ of a mailbox on this server. It is also a
// folder name, so it cannot start with a dot or hold "..".
func ValidMailLocal(s string) bool { return len(s) <= 64 && mailLocalRe.MatchString(s) }

// remoteLocalRe is what other servers' addresses may hold, without anything that has a
// meaning in Postfix's tables (spaces, commas, quotes, colons, pipes).
var remoteLocalRe = regexp.MustCompile(`^[A-Za-z0-9!#$%&'*+/=?^_{}~-]+(\.[A-Za-z0-9!#$%&'*+/=?^_{}~-]+)*$`)

// ValidMailTarget accepts any address mail may be forwarded to.
func ValidMailTarget(a string) bool {
	local, domain, ok := strings.Cut(a, "@")
	return ok && len(local) <= 64 && remoteLocalRe.MatchString(local) && !strings.HasPrefix(local, "/") && ValidDomain(domain)
}

func (s *MailState) Validate() error {
	if s.Hostname != "" && !ValidDomain(s.Hostname) {
		return errors.New("invalid mail server name")
	}
	if s.MaxMessageMB < 1 || s.MaxMessageMB > 500 {
		return errors.New("the largest message must be between 1 and 500 MB")
	}
	if len(s.Domains)+len(s.Mailboxes)+len(s.Aliases) > maxMailItems {
		return errors.New("too many items")
	}
	domains := map[string]bool{}
	for _, d := range s.Domains {
		if !ValidDomain(d) || d != NormalizeDomain(d) || domains[d] {
			return fmt.Errorf("invalid mail domain %q", d)
		}
		domains[d] = true
	}
	own := func(addr string, catchAll bool) bool {
		local, d, ok := strings.Cut(addr, "@")
		return ok && domains[d] && (ValidMailLocal(local) || catchAll && local == "")
	}
	seen := map[string]bool{}
	for _, m := range s.Mailboxes {
		if !own(m.Address, false) || seen[m.Address] {
			return fmt.Errorf("invalid mailbox %q", m.Address)
		}
		seen[m.Address] = true
		if !bcryptRe.MatchString(m.Hash) {
			return fmt.Errorf("mailbox %s has no valid password", m.Address)
		}
		if m.QuotaMB < 0 || m.QuotaMB > 1<<20 {
			return errors.New("the mailbox size must be between 0 and 1048576 MB")
		}
	}
	seen = map[string]bool{}
	for _, a := range s.Aliases {
		if !own(a.Address, true) || seen[a.Address] {
			return fmt.Errorf("invalid forwarder %q", a.Address)
		}
		seen[a.Address] = true
		if len(a.To) == 0 || len(a.To) > maxDestinations {
			return errors.New("a forwarder needs 1 to 50 destinations")
		}
		for _, t := range a.To {
			if !ValidMailTarget(t) {
				return fmt.Errorf("invalid destination %q", t)
			}
		}
	}
	return nil
}

func (j *MailJob) Validate() error {
	if err := j.State.Validate(); err != nil {
		return err
	}
	if j.DropDomain != "" && !ValidDomain(j.DropDomain) {
		return errors.New("invalid mail domain")
	}
	if j.DropMailbox != "" {
		local, d, _ := strings.Cut(j.DropMailbox, "@")
		if !ValidMailLocal(local) || !ValidDomain(d) {
			return errors.New("invalid mailbox")
		}
	}
	if j.Email != "" && !ValidMailTarget(j.Email) {
		return errors.New("invalid email address")
	}
	return nil
}
