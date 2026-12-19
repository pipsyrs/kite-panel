package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
)

// Rows of these tables travel in full server backups, so a deleted website or database
// comes back in the panel when its files are restored.
var rowTables = map[string]bool{"sites": true, "databases": true, "crons": true, "ftp_accounts": true, "backup_schedules": true,
	"mail_domains": true, "mailboxes": true, "mail_aliases": true}

// ExportRows returns every column of every row of table, by id.
func (s *Store) ExportRows(ctx context.Context, table string) (map[string]map[string]any, error) {
	if !rowTables[table] {
		return nil, errors.New("table not exportable")
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT * FROM `+table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	out := map[string]map[string]any{}
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		row := map[string]any{}
		for i, c := range cols {
			if b, ok := vals[i].([]byte); ok {
				vals[i] = string(b)
			}
			row[c] = vals[i]
		}
		if id, ok := row["id"].(string); ok {
			out[id] = row
		}
	}
	return out, rows.Err()
}

// ImportRow inserts a row made by ExportRows. Columns this schema does not have are
// dropped, missing ones take their defaults. ErrConflict when the id or name is taken.
func (s *Store) ImportRow(ctx context.Context, table string, row map[string]any) error {
	if !rowTables[table] {
		return errors.New("table not importable")
	}
	known, err := s.columns(ctx, table)
	if err != nil {
		return err
	}
	var cols, marks []string
	var args []any
	for c, v := range row {
		if !known[c] {
			continue
		}
		if n, ok := v.(json.Number); ok {
			if i, err := n.Int64(); err == nil {
				v = i
			} else if f, err := n.Float64(); err == nil {
				v = f
			}
		}
		switch v.(type) {
		case nil, string, int64, float64, bool:
		default:
			return errors.New("invalid value in column " + c)
		}
		cols, marks, args = append(cols, `"`+c+`"`), append(marks, "?"), append(args, v)
	}
	if len(cols) == 0 {
		return errors.New("empty row")
	}
	_, err = s.DB.ExecContext(ctx, `INSERT INTO `+table+`(`+strings.Join(cols, ",")+`) VALUES(`+strings.Join(marks, ",")+`)`, args...)
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return ErrConflict
	}
	return err
}

func (s *Store) columns(ctx context.Context, table string) (map[string]bool, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out[n] = true
	}
	return out, rows.Err()
}

// SiteAccess lists, by website, the users given access to it.
func (s *Store) SiteAccess(ctx context.Context) (map[string][]string, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT site_id, user_id FROM user_sites ORDER BY user_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var site, user string
		if err := rows.Scan(&site, &user); err != nil {
			return nil, err
		}
		out[site] = append(out[site], user)
	}
	return out, rows.Err()
}

// GrantSiteAccess gives a user access to a website when both exist.
func (s *Store) GrantSiteAccess(ctx context.Context, userID, siteID string) error {
	_, err := s.DB.ExecContext(ctx, `INSERT OR IGNORE INTO user_sites(user_id, site_id)
		SELECT u.id, s.id FROM users u, sites s WHERE u.id=? AND s.id=?`, userID, siteID)
	return err
}
