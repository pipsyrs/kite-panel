package store

import (
	"context"
	"database/sql"
	"encoding/json"
)

// APIKey is a read-only key for the /api/v1 log API or, with an mcp.* scope, a Claude connection.
// The token itself is never stored.
type APIKey struct {
	ID         string   `json:"id"`
	UserID     string   `json:"user_id"`
	Username   string   `json:"username"`
	Name       string   `json:"name"`
	Prefix     string   `json:"prefix"`
	TokenHash  string   `json:"-"`
	Scopes     []string `json:"scopes"`
	SiteIDs    []string `json:"site_ids"` // nil = all websites the owner can access
	AllowedIPs string   `json:"allowed_ips"`
	ExpiresAt  *int64   `json:"expires_at"`
	CreatedAt  int64    `json:"created_at"`
	LastUsedAt *int64   `json:"last_used_at"`
	LastUsedIP string   `json:"last_used_ip"`
}

const apiKeyCols = `k.id, k.user_id, u.username, k.name, k.prefix, k.token_hash, k.scopes, k.site_ids, k.allowed_ips, k.expires_at, k.created_at, k.last_used_at, k.last_used_ip`

func scanAPIKey(row interface{ Scan(...any) error }) (*APIKey, error) {
	k := &APIKey{}
	var scopes string
	var sites sql.NullString
	var exp, used sql.NullInt64
	if err := row.Scan(&k.ID, &k.UserID, &k.Username, &k.Name, &k.Prefix, &k.TokenHash, &scopes, &sites, &k.AllowedIPs, &exp, &k.CreatedAt, &used, &k.LastUsedIP); err != nil {
		return nil, notFound(err)
	}
	if json.Unmarshal([]byte(scopes), &k.Scopes) != nil || k.Scopes == nil {
		k.Scopes = []string{}
	}
	if sites.Valid {
		k.SiteIDs = []string{}
		_ = json.Unmarshal([]byte(sites.String), &k.SiteIDs)
	}
	if exp.Valid {
		k.ExpiresAt = &exp.Int64
	}
	if used.Valid {
		k.LastUsedAt = &used.Int64
	}
	return k, nil
}

// ListAPIKeys returns all keys, or only those of userID when it is non-zero.
func (s *Store) ListAPIKeys(ctx context.Context, userID string) ([]*APIKey, error) {
	q := `SELECT ` + apiKeyCols + ` FROM api_keys k JOIN users u ON u.id = k.user_id`
	args := []any{}
	if userID != "" {
		q += ` WHERE k.user_id = ?`
		args = append(args, userID)
	}
	rows, err := s.DB.QueryContext(ctx, q+` ORDER BY k.id DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*APIKey{}
	for rows.Next() {
		k, err := scanAPIKey(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

func (s *Store) APIKeyByHash(ctx context.Context, hash string) (*APIKey, error) {
	return scanAPIKey(s.DB.QueryRowContext(ctx, `SELECT `+apiKeyCols+` FROM api_keys k JOIN users u ON u.id = k.user_id WHERE k.token_hash = ?`, hash))
}

func (s *Store) APIKeyByID(ctx context.Context, id string) (*APIKey, error) {
	return scanAPIKey(s.DB.QueryRowContext(ctx, `SELECT `+apiKeyCols+` FROM api_keys k JOIN users u ON u.id = k.user_id WHERE k.id = ?`, id))
}

func (s *Store) CreateAPIKey(ctx context.Context, k *APIKey) error {
	scopes, _ := json.Marshal(k.Scopes)
	var sites any
	if k.SiteIDs != nil {
		sites = idsJSON(k.SiteIDs)
	}
	k.ID = NewID()
	_, err := s.DB.ExecContext(ctx, `INSERT INTO api_keys(id, user_id, name, prefix, token_hash, scopes, site_ids, allowed_ips, expires_at, created_at) VALUES(?,?,?,?,?,?,?,?,?,?)`,
		k.ID, k.UserID, k.Name, k.Prefix, k.TokenHash, string(scopes), sites, k.AllowedIPs, k.ExpiresAt, now())
	if err != nil {
		return err
	}
	k.CreatedAt = now()
	return nil
}

func (s *Store) DeleteAPIKey(ctx context.Context, id string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM api_keys WHERE id = ?`, id)
	return err
}

// TouchAPIKey records the last use (at most once a minute per key, to limit writes).
func (s *Store) TouchAPIKey(ctx context.Context, id string, ip string) {
	_, _ = s.DB.ExecContext(ctx, `UPDATE api_keys SET last_used_at = ?, last_used_ip = ? WHERE id = ? AND (last_used_at IS NULL OR last_used_at < ? OR last_used_ip <> ?)`,
		now(), ip, id, now()-60, ip)
}
