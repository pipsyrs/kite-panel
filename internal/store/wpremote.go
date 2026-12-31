package store

import (
	"context"
	"database/sql"
	"errors"
)

// WPRemote is a connected WordPress on another server.
type WPRemote struct {
	ID        string
	URL       string
	RemoteID  string
	Key       string // sealed
	CreatedAt int64
	CheckedAt int64
	Data      string // JSON, "" when it never answered
	Error     string
}

const wpRemoteCols = `id, url, remote_id, key, created_at, checked_at, data, error`

func (x *WPRemote) scan(row interface{ Scan(...any) error }) error {
	return row.Scan(&x.ID, &x.URL, &x.RemoteID, &x.Key, &x.CreatedAt, &x.CheckedAt, &x.Data, &x.Error)
}

func (s *Store) ListWPRemotes(ctx context.Context) ([]*WPRemote, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+wpRemoteCols+` FROM wp_remotes ORDER BY url`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*WPRemote{}
	for rows.Next() {
		x := &WPRemote{}
		if err := x.scan(rows); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func (s *Store) WPRemoteByID(ctx context.Context, id string) (*WPRemote, error) {
	x := &WPRemote{}
	err := x.scan(s.DB.QueryRowContext(ctx, `SELECT `+wpRemoteCols+` FROM wp_remotes WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return x, err
}

// SaveWPRemote adds a connection. One made again for the same address replaces the old one.
func (s *Store) SaveWPRemote(ctx context.Context, x *WPRemote) error {
	return s.DB.QueryRowContext(ctx, `INSERT INTO wp_remotes(id, url, remote_id, key, created_at) VALUES(?,?,?,?,?)
		ON CONFLICT(url) DO UPDATE SET remote_id=excluded.remote_id, key=excluded.key, error='' RETURNING id, created_at`,
		NewID(), x.URL, x.RemoteID, x.Key, now()).Scan(&x.ID, &x.CreatedAt)
}

// SetWPRemoteInfo records an answer. With a failure the last good data stays.
func (s *Store) SetWPRemoteInfo(ctx context.Context, id, data, failure string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE wp_remotes SET checked_at=?1, error=?2, data=CASE ?3 WHEN '' THEN data ELSE ?3 END WHERE id=?4`, now(), failure, data, id)
	return err
}

func (s *Store) DeleteWPRemote(ctx context.Context, id string) error {
	res, err := s.DB.ExecContext(ctx, `DELETE FROM wp_remotes WHERE id=?`, id)
	return setErr(res, err)
}
