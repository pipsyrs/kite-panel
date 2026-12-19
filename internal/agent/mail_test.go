package agent

import (
	"archive/tar"
	"context"
	"strings"
	"testing"

	"github.com/kitepanel/kitepanel/internal/spec"
)

var testMail = spec.MailState{Hostname: "mail.a.com", MaxMessageMB: 25, Domains: []string{"a.com", "b.com"},
	Mailboxes: []spec.Mailbox{{Address: "ana@a.com", Hash: "HASH", QuotaMB: 500}, {Address: "bob@b.com", Hash: "HASH"}},
	Aliases:   []spec.MailAlias{{Address: "info@a.com", To: []string{"ana@a.com", "x@gmail.com"}}, {Address: "@b.com", To: []string{"ana@a.com"}}}}

func TestMailTables(t *testing.T) {
	tab := renderMailTables(testMail)
	has := func(name, line string) {
		t.Helper()
		if !strings.Contains("\n"+tab[name], "\n"+line+"\n") {
			t.Errorf("%s misses %q:\n%s", name, line, tab[name])
		}
	}
	has("domains", "a.com OK")
	has("mailboxes", "ana@a.com OK")
	has("aliases", "info@a.com ana@a.com, x@gmail.com")
	has("aliases", "bob@b.com bob@b.com") // keeps its mail although the domain has a catch-all
	has("senders", "info@a.com ana@a.com")
	has("senders", "ana@a.com ana@a.com")
	if strings.Contains(tab["senders"], "gmail") || strings.Contains(tab["aliases"], "ana@a.com ana@a.com") {
		t.Errorf("unexpected entries:\n%s%s", tab["senders"], tab["aliases"])
	}
}

func TestDovecotConfigVersions(t *testing.T) {
	old, v24, err := renderDovecot("2.3.21 (47349e2482)\n", "/c", "/k")
	if err != nil || v24 || !strings.Contains(old, "mail_location = ") || !strings.Contains(old, "ssl_cert = </c") {
		t.Errorf("2.3: %v %v", v24, err)
	}
	cur, v24, err := renderDovecot("2.4.1-4 (7d8c0e5759)", "/c", "/k")
	if err != nil || !v24 || !strings.HasPrefix(strings.TrimPrefix(cur, managedHeader), "dovecot_config_version = 2.4.1\n") || strings.Contains(cur, "mail_location") {
		t.Errorf("2.4: %v %v", v24, err)
	}
	if _, _, err := renderDovecot("", "/c", "/k"); err == nil {
		t.Error("unknown version accepted")
	}
	if u := renderMailUsers(testMail, false); !strings.HasPrefix(u, "ana@a.com:{BLF-CRYPT}HASH::::"+spec.MailRoot+"/a.com/ana::userdb_quota_rule=*:storage=500M\n") {
		t.Errorf("users file:\n%s", u)
	}
}

// Sending through this server always needs a login, except from the server itself.
func TestPostfixIsNoOpenRelay(t *testing.T) {
	main := strings.Join(postfixMain("mail.a.com", testMail, "/c", "/k"), "\n")
	for _, want := range []string{"reject_unauth_destination", "mynetworks=127.0.0.0/8 [::ffff:127.0.0.0]/104 [::1]/128", "smtpd_sasl_auth_enable=no", "smtpd_tls_auth_only=yes"} {
		if !strings.Contains(main, want) {
			t.Errorf("missing %s", want)
		}
	}
	_, opts := postfixSubmission()
	for _, p := range []string{"465", "587"} {
		for _, o := range []string{"smtpd_client_restrictions=permit_sasl_authenticated,reject", "smtpd_sender_restrictions=reject_sender_login_mismatch"} {
			if !strings.Contains(strings.Join(opts, "\n"), p+"/inet/"+o) {
				t.Errorf("port %s misses %s", p, o)
			}
		}
	}
}

func TestMailMemberAllowed(t *testing.T) {
	root := strings.TrimPrefix(spec.MailRoot, "/")
	for name, want := range map[string]bool{
		root + "/a.com/ana/Maildir/cur/1": true, "etc/kitepanel/mail/state.json": true, "etc/kitepanel/mail/dkim/a.com.key": true,
		"etc/passwd": false, root + "/../x": false, "/" + root + "/a": false, "etc/kitepanel/mail/users": false,
	} {
		if got := mailMemberAllowed(&tar.Header{Name: name, Typeflag: tar.TypeReg}); got != want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestParseQuota(t *testing.T) {
	use := parseQuota("username\tquota name\ttype\tvalue\tlimit\t%\nana@a.com\tUser quota\tSTORAGE\t12\t512000\t0\nana@a.com\tUser quota\tMESSAGE\t3\t-\t0\n")
	if use["ana@a.com"] != 12*1024 || len(use) != 1 {
		t.Errorf("%v", use)
	}
}

func TestMailDryRun(t *testing.T) {
	var log []string
	e := NewExecutor(OSInfo{ID: "ubuntu"}, true, func(l string) { log = append(log, l) })
	s := testMail
	s.Mailboxes = nil
	if err := e.MailSync(context.Background(), spec.MailJob{State: s, DropMailbox: "ana@a.com"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(log, "\n"), "delete "+spec.MailRoot+"/a.com/ana") {
		t.Error("mailbox not deleted")
	}
}
