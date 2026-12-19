package api

import (
	"context"
	"encoding/json"
	"net"
	"net/netip"
	"testing"

	"github.com/kitepanel/kitepanel/internal/spec"
	"github.com/kitepanel/kitepanel/internal/store"
)

type fakeDNS struct {
	a   []netip.Addr
	mx  []*net.MX
	txt map[string][]string
	ptr []string
}

func (f fakeDNS) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) { return f.a, nil }
func (f fakeDNS) LookupMX(context.Context, string) ([]*net.MX, error)               { return f.mx, nil }
func (f fakeDNS) LookupAddr(context.Context, string) ([]string, error)              { return f.ptr, nil }
func (f fakeDNS) LookupTXT(_ context.Context, n string) ([]string, error) {
	if v, ok := f.txt[n]; ok {
		return v, nil
	}
	return nil, &net.DNSError{IsNotFound: true}
}

func TestMailDNSRecords(t *testing.T) {
	states := func(f fakeDNS) map[string]string {
		out := map[string]string{}
		for _, r := range mailRecords("a.com", "mail.a.com", "203.0.113.5", "v=DKIM1; k=rsa; p=ABC") {
			checkRecord(context.Background(), f, &r)
			out[r.Purpose] = r.State
		}
		return out
	}
	good := states(fakeDNS{a: []netip.Addr{netip.MustParseAddr("203.0.113.5")}, mx: []*net.MX{{Host: "mail.a.com.", Pref: 5}}, ptr: []string{"mail.a.com."},
		txt: map[string][]string{"a.com": {"google-site-verification=x", "v=spf1 mx include:x.com -all"}, "kite._domainkey.a.com": {"v=DKIM1; k=rsa; p=ABC"}, "_dmarc.a.com": {"v=DMARC1; p=none"}}})
	for k, v := range good {
		if v != "ok" {
			t.Errorf("%s: %s", k, v)
		}
	}
	bad := states(fakeDNS{a: []netip.Addr{netip.MustParseAddr("198.51.100.1")}, mx: []*net.MX{{Host: "mx.google.com."}},
		txt: map[string][]string{"a.com": {"v=spf1 include:_spf.google.com ~all"}, "kite._domainkey.a.com": {"v=DKIM1; k=rsa; p=OLD"}}})
	for k, want := range map[string]string{"host": "different", "mx": "different", "spf": "different", "dkim": "different", "dmarc": "missing", "ptr": "missing"} {
		if bad[k] != want {
			t.Errorf("%s: %s, want %s", k, bad[k], want)
		}
	}
}

// A full restore makes the panel's mail records those of the backup.
func TestMailBackupRecords(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	d, _ := st.CreateMailDomain(ctx, "a.com")
	if err := st.CreateMailbox(ctx, &store.Mailbox{DomainID: d.ID, Local: "ana", Hash: "$2a$10$x", QuotaMB: 100}); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateMailAlias(ctx, &store.MailAlias{DomainID: d.ID, To: []string{"ana@a.com"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateMailDomain(ctx, "a.com"); err != store.ErrConflict {
		t.Fatalf("same domain twice: %v", err)
	}
	var b mailBundle
	for table, dst := range map[string]*[]map[string]any{"mail_domains": &b.Domains, "mailboxes": &b.Mailboxes, "mail_aliases": &b.Aliases} {
		rows, err := st.ExportRows(ctx, table)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			*dst = append(*dst, r)
		}
	}
	raw, _ := json.Marshal(b)

	_ = st.DeleteMailDomain(ctx, d.ID)
	if list, _ := st.Mailboxes(ctx); len(list) != 0 {
		t.Fatal("mailboxes outlive their domain")
	}
	_, _ = st.CreateMailDomain(ctx, "later.com")            // made after the backup
	s := &Server{store: st, settings: newSettingsCache(st)} // no agent: the sync waits for it
	s.mailRestored(ctx, &spec.FullMail{Records: raw})
	domains, _ := st.MailDomains(ctx)
	boxes, _ := st.Mailboxes(ctx)
	aliases, _ := st.MailAliases(ctx)
	if len(domains) != 1 || domains[0].Domain != "a.com" || len(boxes) != 1 || boxes[0].Address != "ana@a.com" || boxes[0].QuotaMB != 100 || len(aliases) != 1 || aliases[0].Address != "@a.com" {
		t.Fatalf("%v %v %v", domains, boxes, aliases)
	}
}
