package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
	"github.com/kitepanel/kitepanel/internal/store"
)

// Mail server: the panel keeps domains, mailboxes and forwarders, and sends the complete
// state to the agent after each change. Mailbox passwords are hashed here and never stored.

const (
	mailSettingKey = "mail"
	mailSyncedKey  = "mail_synced" // panel version whose state the server has; "" = not yet
	mailPassCost   = 10
)

// mailMu orders changes: two at once would each send a state without the other's.
var mailMu sync.Mutex

type mailSettings struct {
	Hostname     string `json:"hostname"`
	MaxMessageMB int    `json:"max_message_mb"`
	Email        string `json:"email"` // certificate expiry notices
}

func (s *Server) loadMail(ctx context.Context) (mailSettings, error) {
	m := mailSettings{MaxMessageMB: 25}
	kv, err := s.store.Settings(ctx)
	if err != nil {
		return m, err
	}
	if raw := kv[mailSettingKey]; raw != "" {
		err = json.Unmarshal([]byte(raw), &m)
	}
	return m, err
}

func (s *Server) mailState(ctx context.Context) (spec.MailState, error) {
	set, err := s.loadMail(ctx)
	if err != nil {
		return spec.MailState{}, err
	}
	st := spec.MailState{Hostname: set.Hostname, MaxMessageMB: set.MaxMessageMB, Domains: []string{}, Mailboxes: []spec.Mailbox{}, Aliases: []spec.MailAlias{}}
	domains, err := s.store.MailDomains(ctx)
	if err != nil {
		return st, err
	}
	boxes, err := s.store.Mailboxes(ctx)
	if err != nil {
		return st, err
	}
	aliases, err := s.store.MailAliases(ctx)
	if err != nil {
		return st, err
	}
	for _, d := range domains {
		st.Domains = append(st.Domains, d.Domain)
	}
	for _, m := range boxes {
		st.Mailboxes = append(st.Mailboxes, spec.Mailbox{Address: m.Address, Hash: m.Hash, QuotaMB: m.QuotaMB})
	}
	for _, a := range aliases {
		st.Aliases = append(st.Aliases, spec.MailAlias{Address: a.Address, To: a.To})
	}
	return st, st.Validate()
}

// syncMail queues a job with the complete state; drop names mail to delete with it.
func (s *Server) syncMail(ctx context.Context, userID *string, title string, drop spec.MailJob) (*store.Job, error) {
	st, err := s.mailState(ctx)
	if err != nil {
		return nil, err
	}
	drop.State = st
	_ = s.store.SetSettings(ctx, map[string]string{mailSyncedKey: ""}) // until the job is done
	return s.queueJob(ctx, userID, nil, spec.ActionMailSync, title, "", drop)
}

func (s *Server) mailDone(ctx context.Context, res protocol.JobResult) {
	if res.OK {
		_ = s.store.SetSettings(ctx, map[string]string{mailSyncedKey: s.version})
	}
}

// resyncMail repeats a change the agent missed, and writes the files anew after an update.
func (s *Server) resyncMail(ctx context.Context) {
	mailMu.Lock()
	defer mailMu.Unlock()
	sv, ok := s.local(ctx)
	if !ok || !hasApp(sv, spec.MailApp, "") {
		return
	}
	kv, err := s.store.Settings(ctx)
	if err != nil || kv[mailSyncedKey] == s.version {
		return
	}
	if list, err := s.store.MailDomains(ctx); err != nil || len(list) == 0 && kv[mailSettingKey] == "" {
		return // nothing to write
	}
	if _, err := s.syncMail(ctx, nil, "Update mail server", spec.MailJob{}); err != nil {
		slog.Warn("mail sync deferred", "err", err)
	}
}

// mailReady refuses changes while the mail server is missing or the agent is offline.
func (s *Server) mailReady(w http.ResponseWriter, r *http.Request) bool {
	sv, err := s.onlineHost(r.Context())
	if err != nil {
		jobErr(w, r, err)
		return false
	}
	if !hasApp(sv, spec.MailApp, "") {
		writeErr(w, 409, "the mail server is not installed: install it from the App Store")
		return false
	}
	return true
}

// mailChange runs change and sends the new state; undo reverts the record when that fails.
func (s *Server) mailChange(w http.ResponseWriter, r *http.Request, title string, drop spec.MailJob, change func() error, undo func(context.Context) error) (*store.Job, bool) {
	mailMu.Lock()
	defer mailMu.Unlock()
	if !s.mailReady(w, r) {
		return nil, false
	}
	if err := change(); err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeErr(w, 409, "this address or domain already exists")
		} else {
			internalErr(w, r, err)
		}
		return nil, false
	}
	job, err := s.syncMail(r.Context(), actorID(r), title, drop)
	if err != nil {
		if undo != nil {
			if uerr := undo(context.WithoutCancel(r.Context())); uerr != nil {
				slog.Error("mail: undo a change", "err", uerr)
			}
		}
		jobErr(w, r, err)
		return nil, false
	}
	return job, true
}

func (s *Server) getMail(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	set, err := s.loadMail(ctx)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	domains, err := s.store.MailDomains(ctx)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	boxes, err := s.store.Mailboxes(ctx)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	aliases, err := s.store.MailAliases(ctx)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	sv, ok := s.local(ctx)
	writeJSON(w, 200, map[string]any{"installed": ok && hasApp(sv, spec.MailApp, ""), "certbot": ok && hasApp(sv, "certbot", ""),
		"settings": set, "domains": domains, "mailboxes": boxes, "aliases": aliases})
}

func (s *Server) getMailStatus(w http.ResponseWriter, r *http.Request) {
	if data, ok := s.fileCall(w, r, protocol.ReqMailStatus, map[string]any{"probe": r.URL.Query().Get("probe") == "1"}); ok {
		writeJSON(w, 200, data)
	}
}

func (s *Server) putMailSettings(w http.ResponseWriter, r *http.Request) {
	var in mailSettings
	if !readJSON(w, r, &in) {
		return
	}
	in.Hostname, in.Email = spec.NormalizeDomain(in.Hostname), strings.TrimSpace(in.Email)
	st := spec.MailState{Hostname: in.Hostname, MaxMessageMB: in.MaxMessageMB}
	if err := (&spec.MailJob{State: st, Email: in.Email}).Validate(); err != nil {
		writeErr(w, 422, err.Error())
		return
	}
	old, err := s.loadMail(r.Context())
	if err != nil {
		internalErr(w, r, err)
		return
	}
	save := func(ctx context.Context, m mailSettings) error {
		raw, _ := json.Marshal(m)
		return s.store.SetSettings(ctx, map[string]string{mailSettingKey: string(raw)})
	}
	job, ok := s.mailChange(w, r, "Change mail server settings", spec.MailJob{},
		func() error { return save(r.Context(), in) }, func(ctx context.Context) error { return save(ctx, old) })
	if !ok {
		return
	}
	s.audit(r, "mail.settings_changed", in.Hostname)
	writeJSON(w, 202, job)
}

func (s *Server) mailCertificate(w http.ResponseWriter, r *http.Request) {
	if !s.mailReady(w, r) {
		return
	}
	set, err := s.loadMail(r.Context())
	if err != nil {
		internalErr(w, r, err)
		return
	}
	if set.Hostname == "" {
		writeErr(w, 422, "set the mail server's name first")
		return
	}
	st, err := s.mailState(r.Context())
	if err != nil {
		internalErr(w, r, err)
		return
	}
	job, err := s.queueJobOnce(r.Context(), actorID(r), nil, spec.ActionMailCert, "Get a certificate for "+set.Hostname, "", spec.MailJob{State: st, Email: set.Email}, nil)
	if err != nil {
		jobErr(w, r, err)
		return
	}
	s.audit(r, "mail.certificate_requested", set.Hostname)
	writeJSON(w, 202, job)
}

// Domains

func (s *Server) createMailDomain(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Domain string `json:"domain"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	in.Domain = spec.NormalizeDomain(in.Domain)
	if !spec.ValidDomain(in.Domain) {
		writeErr(w, 422, "invalid domain")
		return
	}
	var d *store.MailDomain
	job, ok := s.mailChange(w, r, "Add mail domain "+in.Domain, spec.MailJob{},
		func() (err error) { d, err = s.store.CreateMailDomain(r.Context(), in.Domain); return err },
		func(ctx context.Context) error { return s.store.DeleteMailDomain(ctx, d.ID) })
	if !ok {
		return
	}
	s.audit(r, "mail.domain_added", in.Domain)
	writeJSON(w, 201, map[string]any{"domain": d, "job": job})
}

func (s *Server) loadMailDomain(w http.ResponseWriter, r *http.Request, id string) (*store.MailDomain, bool) {
	if store.ValidID(id) {
		if d, err := s.store.MailDomainByID(r.Context(), id); err == nil {
			return d, true
		}
	}
	writeErr(w, 404, "mail domain not found")
	return nil, false
}

// deleteMailDomain also deletes its mailboxes with their mail, so the name must be typed.
func (s *Server) deleteMailDomain(w http.ResponseWriter, r *http.Request) {
	d, ok := s.loadMailDomain(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	if r.URL.Query().Get("confirm") != d.Domain {
		writeErr(w, 422, "type the domain to confirm")
		return
	}
	// Kept until the agent has the job: without it nothing on the server would change.
	if !s.agentOnline(w, r) {
		return
	}
	job, ok := s.mailChange(w, r, "Delete mail domain "+d.Domain, spec.MailJob{DropDomain: d.Domain},
		func() error { return s.store.DeleteMailDomain(r.Context(), d.ID) }, nil)
	if !ok {
		return
	}
	s.audit(r, "mail.domain_deleted", d.Domain)
	writeJSON(w, 202, job)
}

func (s *Server) agentOnline(w http.ResponseWriter, r *http.Request) bool {
	if _, err := s.onlineHost(r.Context()); err != nil {
		jobErr(w, r, err)
		return false
	}
	return true
}

// Mailboxes

type mailboxInput struct {
	DomainID string `json:"domain_id"`
	Local    string `json:"local"`
	Password string `json:"password"`
	QuotaMB  int    `json:"quota_mb"`
	Note     string `json:"note"`
}

func (in *mailboxInput) check(w http.ResponseWriter) bool {
	in.Note = strings.TrimSpace(in.Note)
	switch {
	case in.QuotaMB < 0 || in.QuotaMB > 1<<20:
		writeErr(w, 422, "the mailbox size must be between 0 and 1048576 MB")
	case len(in.Note) > 255:
		writeErr(w, 422, "note is too long")
	default:
		return true
	}
	return false
}

// hashMailPassword returns the password (a generated one when empty) and its hash.
func hashMailPassword(w http.ResponseWriter, r *http.Request, pw string) (string, string, bool) {
	if pw == "" {
		pw = randomPassword()
	}
	if !spec.ValidFTPPassword(pw) {
		writeErr(w, 422, "password must be 12-64 characters: letters, digits and !@#%^*_+=.,:~-")
		return "", "", false
	}
	h, err := bcrypt.GenerateFromPassword([]byte(pw), mailPassCost)
	if err != nil {
		internalErr(w, r, err)
		return "", "", false
	}
	return pw, string(h), true
}

func (s *Server) createMailbox(w http.ResponseWriter, r *http.Request) {
	var in mailboxInput
	if !readJSON(w, r, &in) || !in.check(w) {
		return
	}
	d, ok := s.loadMailDomain(w, r, in.DomainID)
	if !ok {
		return
	}
	in.Local = strings.ToLower(strings.TrimSpace(in.Local))
	if !spec.ValidMailLocal(in.Local) {
		writeErr(w, 422, "a mailbox name may hold letters, digits, dots, - and _")
		return
	}
	pw, hash, ok := hashMailPassword(w, r, in.Password)
	if !ok {
		return
	}
	m := &store.Mailbox{DomainID: d.ID, Address: in.Local + "@" + d.Domain, Local: in.Local, Hash: hash, QuotaMB: in.QuotaMB, Note: in.Note}
	job, ok := s.mailChange(w, r, "Create mailbox "+m.Address, spec.MailJob{},
		func() error { return s.store.CreateMailbox(r.Context(), m) },
		func(ctx context.Context) error { return s.store.DeleteMailbox(ctx, m.ID) })
	if !ok {
		return
	}
	s.audit(r, "mail.mailbox_created", m.Address)
	writeJSON(w, 201, map[string]any{"mailbox": m, "password": pw, "job": job})
}

func (s *Server) loadMailbox(w http.ResponseWriter, r *http.Request) (*store.Mailbox, bool) {
	if id, ok := pathID(r); ok {
		if m, err := s.store.MailboxByID(r.Context(), id); err == nil {
			return m, true
		}
	}
	writeErr(w, 404, "mailbox not found")
	return nil, false
}

func (s *Server) updateMailbox(w http.ResponseWriter, r *http.Request) {
	var in mailboxInput
	if !readJSON(w, r, &in) || !in.check(w) {
		return
	}
	m, ok := s.loadMailbox(w, r)
	if !ok {
		return
	}
	old := *m
	m.QuotaMB, m.Note = in.QuotaMB, in.Note
	job, ok := s.mailChange(w, r, "Change mailbox "+m.Address, spec.MailJob{},
		func() error { return s.store.UpdateMailbox(r.Context(), m) },
		func(ctx context.Context) error { return s.store.UpdateMailbox(ctx, &old) })
	if !ok {
		return
	}
	s.audit(r, "mail.mailbox_changed", m.Address)
	writeJSON(w, 202, job)
}

func (s *Server) mailboxPassword(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Password string `json:"password"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	m, ok := s.loadMailbox(w, r)
	if !ok {
		return
	}
	old := *m
	pw, hash, ok := hashMailPassword(w, r, in.Password)
	if !ok {
		return
	}
	m.Hash = hash
	job, ok := s.mailChange(w, r, "Reset password of mailbox "+m.Address, spec.MailJob{},
		func() error { return s.store.UpdateMailbox(r.Context(), m) },
		func(ctx context.Context) error { return s.store.UpdateMailbox(ctx, &old) })
	if !ok {
		return
	}
	s.audit(r, "mail.password_reset", m.Address)
	writeJSON(w, 202, map[string]any{"password": pw, "job": job})
}

func (s *Server) deleteMailbox(w http.ResponseWriter, r *http.Request) {
	m, ok := s.loadMailbox(w, r)
	if !ok || !s.agentOnline(w, r) {
		return
	}
	job, ok := s.mailChange(w, r, "Delete mailbox "+m.Address, spec.MailJob{DropMailbox: m.Address},
		func() error { return s.store.DeleteMailbox(r.Context(), m.ID) }, nil)
	if !ok {
		return
	}
	s.audit(r, "mail.mailbox_deleted", m.Address)
	writeJSON(w, 202, job)
}

// Forwarders

type mailAliasInput struct {
	DomainID string   `json:"domain_id"`
	Local    string   `json:"local"` // "" = every address without a mailbox
	To       []string `json:"to"`
}

func (in *mailAliasInput) targets(w http.ResponseWriter) ([]string, bool) {
	var out []string
	for _, t := range in.To {
		if t = strings.TrimSpace(t); t == "" {
			continue
		}
		local, d, _ := strings.Cut(t, "@")
		t = local + "@" + spec.NormalizeDomain(d)
		if !spec.ValidMailTarget(t) {
			writeErr(w, 422, "invalid destination: "+t)
			return nil, false
		}
		if !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	if len(out) == 0 || len(out) > 50 {
		writeErr(w, 422, "a forwarder needs 1 to 50 destinations")
		return nil, false
	}
	return out, true
}

func (s *Server) createMailAlias(w http.ResponseWriter, r *http.Request) {
	var in mailAliasInput
	if !readJSON(w, r, &in) {
		return
	}
	d, ok := s.loadMailDomain(w, r, in.DomainID)
	if !ok {
		return
	}
	in.Local = strings.ToLower(strings.TrimSpace(in.Local))
	if in.Local != "" && !spec.ValidMailLocal(in.Local) {
		writeErr(w, 422, "a mailbox name may hold letters, digits, dots, - and _")
		return
	}
	to, ok := in.targets(w)
	if !ok {
		return
	}
	a := &store.MailAlias{DomainID: d.ID, Address: in.Local + "@" + d.Domain, Local: in.Local, To: to}
	job, ok := s.mailChange(w, r, "Add forwarder "+a.Address, spec.MailJob{},
		func() error { return s.store.CreateMailAlias(r.Context(), a) },
		func(ctx context.Context) error { return s.store.DeleteMailAlias(ctx, a.ID) })
	if !ok {
		return
	}
	s.audit(r, "mail.forwarder_added", a.Address+" → "+strings.Join(to, ", "))
	writeJSON(w, 201, map[string]any{"alias": a, "job": job})
}

func (s *Server) loadMailAlias(w http.ResponseWriter, r *http.Request) (*store.MailAlias, bool) {
	if id, ok := pathID(r); ok {
		if a, err := s.store.MailAliasByID(r.Context(), id); err == nil {
			return a, true
		}
	}
	writeErr(w, 404, "forwarder not found")
	return nil, false
}

func (s *Server) updateMailAlias(w http.ResponseWriter, r *http.Request) {
	var in mailAliasInput
	if !readJSON(w, r, &in) {
		return
	}
	a, ok := s.loadMailAlias(w, r)
	if !ok {
		return
	}
	to, ok := in.targets(w)
	if !ok {
		return
	}
	old := *a
	a.To = to
	job, ok := s.mailChange(w, r, "Change forwarder "+a.Address, spec.MailJob{},
		func() error { return s.store.UpdateMailAlias(r.Context(), a) },
		func(ctx context.Context) error { return s.store.UpdateMailAlias(ctx, &old) })
	if !ok {
		return
	}
	s.audit(r, "mail.forwarder_changed", a.Address+" → "+strings.Join(to, ", "))
	writeJSON(w, 202, job)
}

func (s *Server) deleteMailAlias(w http.ResponseWriter, r *http.Request) {
	a, ok := s.loadMailAlias(w, r)
	if !ok || !s.agentOnline(w, r) {
		return
	}
	job, ok := s.mailChange(w, r, "Delete forwarder "+a.Address, spec.MailJob{},
		func() error { return s.store.DeleteMailAlias(r.Context(), a.ID) }, nil)
	if !ok {
		return
	}
	s.audit(r, "mail.forwarder_deleted", a.Address)
	writeJSON(w, 202, job)
}

// DNS records

type mailRecord struct {
	Purpose string   `json:"purpose"` // host | mx | spf | dkim | dmarc | ptr
	Type    string   `json:"type"`
	Name    string   `json:"name"`
	Value   string   `json:"value"`
	State   string   `json:"state"` // ok | missing | different | unknown
	Found   []string `json:"found,omitempty"`
}

// mailDNS lists the records a mail domain needs and what DNS answers now.
func (s *Server) mailDNS(w http.ResponseWriter, r *http.Request) {
	d, ok := s.loadMailDomain(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	data, ok := s.fileCall(w, r, protocol.ReqMailStatus, map[string]any{})
	if !ok {
		return
	}
	var st struct {
		Host string            `json:"host"`
		IP   string            `json:"ip"`
		DKIM map[string]string `json:"dkim"`
	}
	_ = json.Unmarshal(data, &st)
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	recs := mailRecords(d.Domain, st.Host, st.IP, st.DKIM[d.Domain])
	var wg sync.WaitGroup
	for i := range recs {
		wg.Go(func() { checkRecord(ctx, net.DefaultResolver, &recs[i]) })
	}
	wg.Wait()
	writeJSON(w, 200, map[string]any{"host": st.Host, "records": recs})
}

func mailRecords(domain, host, ip, dkim string) []mailRecord {
	recs := []mailRecord{
		{Purpose: "host", Type: "A", Name: host, Value: ip},
		{Purpose: "mx", Type: "MX", Name: domain, Value: "10 " + host},
		{Purpose: "spf", Type: "TXT", Name: domain, Value: "v=spf1 mx ~all"},
		{Purpose: "dkim", Type: "TXT", Name: spec.MailSelector + "._domainkey." + domain, Value: dkim},
		{Purpose: "dmarc", Type: "TXT", Name: "_dmarc." + domain, Value: "v=DMARC1; p=quarantine"},
	}
	if ip != "" {
		recs = append(recs, mailRecord{Purpose: "ptr", Type: "PTR", Name: ip, Value: host})
	}
	return recs
}

type mailResolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
	LookupMX(ctx context.Context, name string) ([]*net.MX, error)
	LookupTXT(ctx context.Context, name string) ([]string, error)
	LookupAddr(ctx context.Context, addr string) ([]string, error)
}

// checkRecord compares one record with what DNS answers.
func checkRecord(ctx context.Context, dns mailResolver, rec *mailRecord) {
	var err error
	match := func(string) bool { return false }
	same := func(v string) bool { return strings.EqualFold(strings.TrimSuffix(v, "."), rec.Value) }
	switch rec.Purpose {
	case "host":
		var ips []netip.Addr
		ips, err = dns.LookupNetIP(ctx, "ip4", rec.Name)
		for _, ip := range ips {
			rec.Found = append(rec.Found, ip.Unmap().String())
		}
		match = func(v string) bool { return rec.Value == "" || v == rec.Value } // behind NAT the address is unknown
	case "mx":
		var mx []*net.MX
		mx, err = dns.LookupMX(ctx, rec.Name)
		for _, m := range mx {
			rec.Found = append(rec.Found, strings.TrimSuffix(m.Host, "."))
		}
		match = func(v string) bool { return strings.EqualFold("10 "+v, rec.Value) } // any priority will do
	case "ptr":
		rec.Found, err = dns.LookupAddr(ctx, rec.Name)
		match = same
	default:
		var txt []string
		txt, err = dns.LookupTXT(ctx, rec.Name)
		tag, _, _ := strings.Cut(rec.Value, " ") // v=spf1, v=DMARC1;, v=DKIM1;
		for _, t := range txt {
			if strings.HasPrefix(strings.ToLower(t), strings.ToLower(strings.TrimSuffix(tag, ";"))) || rec.Purpose == "dkim" {
				rec.Found = append(rec.Found, t)
			}
		}
		switch rec.Purpose {
		case "spf":
			match = func(v string) bool { return slices.Contains(strings.Fields(strings.ToLower(v)), "mx") }
		case "dmarc":
			match = func(string) bool { return true } // any policy of their own is fine
		case "dkim":
			_, key, _ := strings.Cut(rec.Value, "p=")
			match = func(v string) bool { return key != "" && strings.Contains(strings.ReplaceAll(v, " ", ""), "p="+key) }
		}
	}
	var nf *net.DNSError
	switch {
	case slices.ContainsFunc(rec.Found, match):
		rec.State = "ok"
	case len(rec.Found) > 0:
		rec.State = "different"
	case err == nil || errors.As(err, &nf) && nf.IsNotFound:
		rec.State = "missing"
	default:
		rec.State = "unknown"
	}
}

// Full server backups

type mailBundle struct {
	Domains   []map[string]any `json:"domains"`
	Mailboxes []map[string]any `json:"mailboxes"`
	Aliases   []map[string]any `json:"aliases"`
	Settings  *mailSettings    `json:"settings,omitempty"`
}

// mailForBackup returns the panel's mail records, or nil without a mail server.
func (s *Server) mailForBackup(ctx context.Context) *spec.FullMail {
	if sv, ok := s.local(ctx); !ok || !hasApp(sv, spec.MailApp, "") {
		return nil
	}
	list := func(table string) []map[string]any {
		out := []map[string]any{}
		rows, _ := s.store.ExportRows(ctx, table)
		for _, r := range rows {
			out = append(out, r)
		}
		return out
	}
	b := mailBundle{Domains: list("mail_domains"), Mailboxes: list("mailboxes"), Aliases: list("mail_aliases")}
	if set, err := s.loadMail(ctx); err == nil {
		b.Settings = &set
	}
	raw, _ := json.Marshal(b)
	return &spec.FullMail{Records: raw}
}

// mailRestored makes the panel's records those of the backup, like the files the agent
// restored, then sends them so that both sides agree.
func (s *Server) mailRestored(ctx context.Context, m *spec.FullMail) {
	if m == nil || len(m.Records) == 0 {
		return
	}
	var b mailBundle
	dec := json.NewDecoder(strings.NewReader(string(m.Records)))
	dec.UseNumber()
	if err := dec.Decode(&b); err != nil {
		slog.Error("full restore: mail records", "err", err)
		return
	}
	mailMu.Lock()
	defer mailMu.Unlock()
	old, err := s.store.MailDomains(ctx)
	if err != nil {
		return
	}
	for _, d := range old {
		_ = s.store.DeleteMailDomain(ctx, d.ID)
	}
	for _, t := range []struct {
		table string
		rows  []map[string]any
	}{{"mail_domains", b.Domains}, {"mailboxes", b.Mailboxes}, {"mail_aliases", b.Aliases}} {
		for _, r := range t.rows {
			if err := s.store.ImportRow(ctx, t.table, r); err != nil {
				slog.Error("full restore: re-adding mail record", "table", t.table, "err", err)
			}
		}
	}
	if b.Settings != nil {
		raw, _ := json.Marshal(b.Settings)
		_ = s.store.SetSettings(ctx, map[string]string{mailSettingKey: string(raw)})
	}
	if _, err := s.syncMail(ctx, nil, "Update mail server", spec.MailJob{}); err != nil {
		slog.Warn("mail sync after full restore", "err", err)
	}
}

// forgetMail drops the records after the mail server was deleted with its data.
func (s *Server) forgetMail(ctx context.Context) {
	mailMu.Lock()
	defer mailMu.Unlock()
	list, err := s.store.MailDomains(ctx)
	if err != nil {
		slog.Error("forget mail domains", "err", err)
		return
	}
	for _, d := range list {
		_ = s.store.DeleteMailDomain(ctx, d.ID)
	}
	_ = s.store.SetSettings(ctx, map[string]string{mailSettingKey: "", mailSyncedKey: ""})
}
