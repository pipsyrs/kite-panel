package spec

import (
	"strings"
	"testing"
)

func TestMailStateValidate(t *testing.T) {
	hash := "$2a$10$" + strings.Repeat("a", 53)
	ok := func() MailState {
		return MailState{Hostname: "mail.a.com", MaxMessageMB: 25, Domains: []string{"a.com"},
			Mailboxes: []Mailbox{{Address: "ana@a.com", Hash: hash}},
			Aliases:   []MailAlias{{Address: "@a.com", To: []string{"John.Doe+x@gmail.com"}}}}
	}
	if s := ok(); s.Validate() != nil {
		t.Fatal(s.Validate())
	}
	for name, change := range map[string]func(*MailState){
		"traversal":       func(s *MailState) { s.Mailboxes[0].Address = "../x@a.com" },
		"hidden folder":   func(s *MailState) { s.Mailboxes[0].Address = ".x@a.com" },
		"newline":         func(s *MailState) { s.Mailboxes[0].Address = "x\ny@a.com" },
		"foreign domain":  func(s *MailState) { s.Mailboxes[0].Address = "x@b.com" },
		"plain password":  func(s *MailState) { s.Mailboxes[0].Hash = "secret" },
		"duplicate":       func(s *MailState) { s.Mailboxes = append(s.Mailboxes, s.Mailboxes[0]) },
		"command target":  func(s *MailState) { s.Aliases[0].To = []string{"|/bin/sh@a.com"} },
		"include target":  func(s *MailState) { s.Aliases[0].To = []string{":include:/etc/passwd"} },
		"two in one":      func(s *MailState) { s.Aliases[0].To = []string{"a@b.com, c@d.com"} },
		"file target":     func(s *MailState) { s.Aliases[0].To = []string{"/etc/x@a.com"} },
		"no target":       func(s *MailState) { s.Aliases[0].To = nil },
		"hostname":        func(s *MailState) { s.Hostname = "a b" },
		"uppercase name":  func(s *MailState) { s.Domains = []string{"A.com"} },
		"message too big": func(s *MailState) { s.MaxMessageMB = 5000 },
	} {
		s := ok()
		change(&s)
		if s.Validate() == nil {
			t.Errorf("%s accepted", name)
		}
	}
}
