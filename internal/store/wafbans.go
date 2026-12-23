package store

import (
	"context"
	"strings"
	"time"
)

// WAFBan is one temporary block of an address.
type WAFBan struct {
	IP       string `json:"ip"`
	Since    int64  `json:"since"`
	Until    int64  `json:"until"`
	Hits     int    `json:"hits"`
	Site     string `json:"site"`
	Rule     string `json:"rule"`
	Country  string `json:"country,omitempty"`
	Released int64  `json:"released,omitempty"`
}

// Kept for a year and at most this many: visitors decide how many there are.
const (
	wafBanDays = 366
	wafBanRows = 100_000
)

// NoteWAFBans records current blocks; known ones are left alone.
func (s *Store) NoteWAFBans(ctx context.Context, bans []WAFBan) error {
	if len(bans) == 0 {
		return nil
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	added := int64(0)
	for _, b := range bans {
		res, err := tx.ExecContext(ctx, `INSERT INTO waf_bans(ip, since, until, hits, site, rule, country)
			VALUES(?,?,?,?,?,?, COALESCE((SELECT country FROM waf_events WHERE site=? AND t>=? AND ip=? LIMIT 1), '')) ON CONFLICT(ip, since) DO NOTHING`,
			b.IP, b.Since, b.Until, b.Hits, b.Site, b.Rule, b.Site, b.Since-300, b.IP)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		added += n
	}
	if added > 0 {
		if _, err := tx.ExecContext(ctx, `DELETE FROM waf_bans WHERE since < ? OR since < (SELECT since FROM waf_bans ORDER BY since DESC LIMIT 1 OFFSET ?)`,
			time.Now().Unix()-wafBanDays*WAFDay, wafBanRows); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ReleaseWAFBan marks an address's current block as ended early.
func (s *Store) ReleaseWAFBan(ctx context.Context, ip string, now int64) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE waf_bans SET released=? WHERE ip=? AND until>? AND released=0`, now, ip, now)
	return err
}

func (s *Store) ListWAFBans(ctx context.Context, q string, limit, offset int) ([]WAFBan, int, error) {
	where, args := "1", []any{}
	if q != "" {
		like := likePattern(q)
		where = `(ip LIKE ? ESCAPE '\' OR site LIKE ? ESCAPE '\')`
		args = append(args, like, like)
	}
	var total int
	if err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM waf_bans WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT ip, since, until, hits, site, rule, country, released FROM waf_bans WHERE `+where+
		` ORDER BY since DESC, ip LIMIT ? OFFSET ?`, append(args, limit, offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []WAFBan{}
	for rows.Next() {
		var b WAFBan
		if err := rows.Scan(&b.IP, &b.Since, &b.Until, &b.Hits, &b.Site, &b.Rule, &b.Country, &b.Released); err != nil {
			return nil, 0, err
		}
		out = append(out, b)
	}
	return out, total, rows.Err()
}

func likePattern(q string) string {
	return "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(q) + "%"
}

// WAFRank is one row of the ranking: an address, or a page without its query.
type WAFRank struct {
	Key     string `json:"key"`
	Country string `json:"country,omitempty"`
	Count   int    `json:"count"`
	Others  int    `json:"others"` // by ip: different pages; by uri: different addresses
	Rules   string `json:"rules"`  // comma-separated
	Last    int64  `json:"last"`
}

// WAFRanking counts the stored blocked requests per address or page.
func (s *Store) WAFRanking(ctx context.Context, f WAFEventFilter, by string, limit int) ([]WAFRank, error) {
	const page = `CASE WHEN instr(path,'?')>0 THEN substr(path,1,instr(path,'?')-1) ELSE path END`
	key, other, country := "ip", page, "MAX(country)"
	if by == "uri" {
		key, other, country = page, "ip", "''"
	}
	where, args := wafWhere(f)
	rows, err := s.DB.QueryContext(ctx, `SELECT `+key+` AS k, `+country+`, SUM(hits), COUNT(DISTINCT `+other+`), GROUP_CONCAT(DISTINCT rule), MAX(t)
		FROM waf_events WHERE `+where+` GROUP BY k ORDER BY 3 DESC, 1 LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WAFRank{}
	for rows.Next() {
		var x WAFRank
		if err := rows.Scan(&x.Key, &x.Country, &x.Count, &x.Others, &x.Rules, &x.Last); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// ClearWAFEvents deletes the details of blocked requests; the counters stay.
func (s *Store) ClearWAFEvents(ctx context.Context) (int64, error) {
	res, err := s.DB.ExecContext(ctx, `DELETE FROM waf_events`)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
