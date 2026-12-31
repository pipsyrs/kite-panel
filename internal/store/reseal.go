package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
)

// sealedTables hold values encrypted with the panel's key, in any text column or inside JSON.
var sealedTables = []string{"users", "sites", "databases", "dropped_databases", "notify_channels", "settings", "wp_remotes"}

// Reseal replaces every encrypted value: fn returns the new form, or false when the text is
// not one of them. extra settings are written in the same transaction.
func (s *Store) Reseal(ctx context.Context, fn func(string) (string, bool), extra map[string]string) (int, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	n := 0
	for _, t := range sealedTables {
		c, err := resealTable(ctx, tx, t, fn)
		if err != nil {
			return 0, fmt.Errorf("%s: %w", t, err)
		}
		n += c
	}
	for k, v := range extra {
		if _, err := tx.ExecContext(ctx, `INSERT INTO settings(key, value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, k, v); err != nil {
			return 0, err
		}
	}
	return n, tx.Commit()
}

type cellChange struct {
	col, val string
	rowid    int64
}

func resealTable(ctx context.Context, tx *sql.Tx, table string, fn func(string) (string, bool)) (int, error) {
	rows, err := tx.QueryContext(ctx, `SELECT rowid AS rowid_, * FROM `+table)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return 0, err
	}
	var todo []cellChange
	n := 0
	for rows.Next() {
		vals := make([]any, len(cols))
		ptr := make([]any, len(cols))
		for i := range vals {
			ptr[i] = &vals[i]
		}
		if err := rows.Scan(ptr...); err != nil {
			return 0, err
		}
		for i := 1; i < len(cols); i++ {
			text, ok := vals[i].(string)
			if !ok || text == "" {
				continue
			}
			if out, c := resealText(text, fn); c > 0 {
				todo = append(todo, cellChange{cols[i], out, vals[0].(int64)})
				n += c
			}
		}
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	rows.Close()
	for _, x := range todo {
		if _, err := tx.ExecContext(ctx, `UPDATE `+table+` SET "`+x.col+`"=? WHERE rowid=?`, x.val, x.rowid); err != nil {
			return 0, err
		}
	}
	return n, nil
}

func resealText(text string, fn func(string) (string, bool)) (string, int) {
	if out, ok := fn(text); ok {
		return out, 1
	}
	if text[0] != '{' && text[0] != '[' {
		return text, 0
	}
	dec := json.NewDecoder(bytes.NewReader([]byte(text)))
	dec.UseNumber()
	var v any
	if dec.Decode(&v) != nil {
		return text, 0
	}
	n := 0
	var walk func(any) any
	walk = func(v any) any {
		switch x := v.(type) {
		case string:
			if out, ok := fn(x); ok {
				n++
				return out
			}
		case []any:
			for i := range x {
				x[i] = walk(x[i])
			}
		case map[string]any:
			for k := range x {
				x[k] = walk(x[k])
			}
		}
		return v
	}
	v = walk(v)
	if n == 0 {
		return text, 0
	}
	b, err := json.Marshal(v)
	if err != nil {
		return text, 0
	}
	return string(b), n
}
