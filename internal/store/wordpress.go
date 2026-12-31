package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"

	"github.com/kitepanel/kitepanel/internal/spec"
)

// WPSite is what a website's WordPress said about itself at CheckedAt.
type WPSite struct {
	SiteID    string
	CheckedAt int64
	Data      string // JSON, "" when it never answered
	Error     string
}

func (s *Store) ListWPSites(ctx context.Context) (map[string]WPSite, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT site_id, checked_at, data, error FROM wp_sites`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]WPSite{}
	for rows.Next() {
		var x WPSite
		if err := rows.Scan(&x.SiteID, &x.CheckedAt, &x.Data, &x.Error); err != nil {
			return nil, err
		}
		out[x.SiteID] = x
	}
	return out, rows.Err()
}

// SaveWPSite records an answer. With a failure the last good data stays.
func (s *Store) SaveWPSite(ctx context.Context, siteID, data, failure string) error {
	_, err := s.DB.ExecContext(ctx, `INSERT INTO wp_sites(site_id, checked_at, data, error) VALUES(?,?,?,?)
		ON CONFLICT(site_id) DO UPDATE SET checked_at=excluded.checked_at, error=excluded.error, data=CASE excluded.data WHEN '' THEN data ELSE excluded.data END`,
		siteID, now(), data, failure)
	return err
}

// ForgetWPSite makes a website count as not looked at yet.
func (s *Store) ForgetWPSite(ctx context.Context, siteID string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM wp_sites WHERE site_id=?`, siteID)
	return err
}

type WPSet struct {
	ID        string           `json:"id"`
	Name      string           `json:"name"`
	Items     []spec.WPSetItem `json:"items"`
	CreatedAt int64            `json:"created_at"`
}

func (s *Store) ListWPSets(ctx context.Context) ([]*WPSet, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, name, items, created_at FROM wp_sets ORDER BY name COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*WPSet{}
	for rows.Next() {
		var x WPSet
		var items string
		if err := rows.Scan(&x.ID, &x.Name, &items, &x.CreatedAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(items), &x.Items); err != nil {
			return nil, err
		}
		out = append(out, &x)
	}
	return out, rows.Err()
}

func (s *Store) CreateWPSet(ctx context.Context, x *WPSet) error {
	items, err := json.Marshal(x.Items)
	if err != nil {
		return err
	}
	x.ID, x.CreatedAt = NewID(), now()
	_, err = s.DB.ExecContext(ctx, `INSERT INTO wp_sets(id, name, items, created_at) VALUES(?,?,?,?)`, x.ID, x.Name, string(items), x.CreatedAt)
	return setErr(nil, err)
}

func (s *Store) UpdateWPSet(ctx context.Context, x *WPSet) error {
	items, err := json.Marshal(x.Items)
	if err != nil {
		return err
	}
	res, err := s.DB.ExecContext(ctx, `UPDATE wp_sets SET name=?, items=? WHERE id=?`, x.Name, string(items), x.ID)
	return setErr(res, err)
}

func (s *Store) DeleteWPSet(ctx context.Context, id string) error {
	res, err := s.DB.ExecContext(ctx, `DELETE FROM wp_sets WHERE id=?`, id)
	return setErr(res, err)
}

// setErr turns a taken name and a missing set into the store's own errors.
func setErr(res sql.Result, err error) error {
	switch {
	case err != nil && strings.Contains(err.Error(), "UNIQUE"):
		return ErrConflict
	case err != nil || res == nil:
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
