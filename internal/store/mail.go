package store

import (
	"context"
	"encoding/json"
	"strings"
)

// Mail server records. Passwords are kept as bcrypt hashes only.

type MailDomain struct {
	ID        string `json:"id"`
	Domain    string `json:"domain"`
	CreatedAt int64  `json:"created_at"`
}

type Mailbox struct {
	ID        string `json:"id"`
	DomainID  string `json:"domain_id"`
	Address   string `json:"address"`
	Local     string `json:"-"`
	Hash      string `json:"-"`
	QuotaMB   int    `json:"quota_mb"`
	Note      string `json:"note"`
	CreatedAt int64  `json:"created_at"`
}

type MailAlias struct {
	ID        string   `json:"id"`
	DomainID  string   `json:"domain_id"`
	Address   string   `json:"address"` // "@domain" catches everything else
	Local     string   `json:"-"`
	To        []string `json:"to"`
	CreatedAt int64    `json:"created_at"`
}

func uniqueErr(err error) error {
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return ErrConflict
	}
	return err
}

func (s *Store) MailDomains(ctx context.Context) ([]*MailDomain, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, domain, created_at FROM mail_domains ORDER BY domain`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*MailDomain{}
	for rows.Next() {
		d := &MailDomain{}
		if err := rows.Scan(&d.ID, &d.Domain, &d.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) MailDomainByID(ctx context.Context, id string) (*MailDomain, error) {
	d := &MailDomain{}
	err := s.DB.QueryRowContext(ctx, `SELECT id, domain, created_at FROM mail_domains WHERE id=?`, id).Scan(&d.ID, &d.Domain, &d.CreatedAt)
	if err != nil {
		return nil, notFound(err)
	}
	return d, nil
}

func (s *Store) CreateMailDomain(ctx context.Context, domain string) (*MailDomain, error) {
	d := &MailDomain{ID: NewID(), Domain: domain, CreatedAt: now()}
	_, err := s.DB.ExecContext(ctx, `INSERT INTO mail_domains(id, domain, created_at) VALUES(?,?,?)`, d.ID, d.Domain, d.CreatedAt)
	return d, uniqueErr(err)
}

// DeleteMailDomain also removes its mailboxes and forwarders.
func (s *Store) DeleteMailDomain(ctx context.Context, id string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM mail_domains WHERE id=?`, id)
	return err
}

const mailboxSelect = `SELECT m.id, m.domain_id, d.domain, m.local, m.hash, m.quota_mb, m.note, m.created_at FROM mailboxes m JOIN mail_domains d ON d.id=m.domain_id`

func scanMailbox(r interface{ Scan(...any) error }) (*Mailbox, error) {
	m := &Mailbox{}
	var domain string
	if err := r.Scan(&m.ID, &m.DomainID, &domain, &m.Local, &m.Hash, &m.QuotaMB, &m.Note, &m.CreatedAt); err != nil {
		return nil, notFound(err)
	}
	m.Address = m.Local + "@" + domain
	return m, nil
}

func (s *Store) Mailboxes(ctx context.Context) ([]*Mailbox, error) {
	rows, err := s.DB.QueryContext(ctx, mailboxSelect+` ORDER BY d.domain, m.local`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Mailbox{}
	for rows.Next() {
		m, err := scanMailbox(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) MailboxByID(ctx context.Context, id string) (*Mailbox, error) {
	return scanMailbox(s.DB.QueryRowContext(ctx, mailboxSelect+` WHERE m.id=?`, id))
}

func (s *Store) CreateMailbox(ctx context.Context, m *Mailbox) error {
	m.ID, m.CreatedAt = NewID(), now()
	_, err := s.DB.ExecContext(ctx, `INSERT INTO mailboxes(id, domain_id, local, hash, quota_mb, note, created_at) VALUES(?,?,?,?,?,?,?)`,
		m.ID, m.DomainID, m.Local, m.Hash, m.QuotaMB, m.Note, m.CreatedAt)
	return uniqueErr(err)
}

func (s *Store) UpdateMailbox(ctx context.Context, m *Mailbox) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE mailboxes SET hash=?, quota_mb=?, note=? WHERE id=?`, m.Hash, m.QuotaMB, m.Note, m.ID)
	return err
}

func (s *Store) DeleteMailbox(ctx context.Context, id string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM mailboxes WHERE id=?`, id)
	return err
}

const mailAliasSelect = `SELECT a.id, a.domain_id, d.domain, a.local, a.targets, a.created_at FROM mail_aliases a JOIN mail_domains d ON d.id=a.domain_id`

func scanMailAlias(r interface{ Scan(...any) error }) (*MailAlias, error) {
	a := &MailAlias{}
	var domain, to string
	if err := r.Scan(&a.ID, &a.DomainID, &domain, &a.Local, &to, &a.CreatedAt); err != nil {
		return nil, notFound(err)
	}
	a.Address = a.Local + "@" + domain
	return a, json.Unmarshal([]byte(to), &a.To)
}

func (s *Store) MailAliases(ctx context.Context) ([]*MailAlias, error) {
	rows, err := s.DB.QueryContext(ctx, mailAliasSelect+` ORDER BY d.domain, a.local`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*MailAlias{}
	for rows.Next() {
		a, err := scanMailAlias(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) MailAliasByID(ctx context.Context, id string) (*MailAlias, error) {
	return scanMailAlias(s.DB.QueryRowContext(ctx, mailAliasSelect+` WHERE a.id=?`, id))
}

func (s *Store) CreateMailAlias(ctx context.Context, a *MailAlias) error {
	a.ID, a.CreatedAt = NewID(), now()
	to, _ := json.Marshal(a.To)
	_, err := s.DB.ExecContext(ctx, `INSERT INTO mail_aliases(id, domain_id, local, targets, created_at) VALUES(?,?,?,?,?)`, a.ID, a.DomainID, a.Local, string(to), a.CreatedAt)
	return uniqueErr(err)
}

func (s *Store) UpdateMailAlias(ctx context.Context, a *MailAlias) error {
	to, _ := json.Marshal(a.To)
	_, err := s.DB.ExecContext(ctx, `UPDATE mail_aliases SET targets=? WHERE id=?`, string(to), a.ID)
	return err
}

func (s *Store) DeleteMailAlias(ctx context.Context, id string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM mail_aliases WHERE id=?`, id)
	return err
}
