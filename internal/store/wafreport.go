package store

import "context"

// WAF reports cover a closed period [from, to): a month or a year, from the summaries that are
// kept for good (series and key rows), so they reach back as far as the history does.

// WAFSiteTotal is one website's requests and blocks in a period.
type WAFSiteTotal struct {
	Site     string `json:"site"`
	Requests int    `json:"requests"`
	Blocked  int    `json:"blocked"`
}

// WAFDays sums requests and blocks per UTC day.
func (s *Store) WAFDays(ctx context.Context, sites []string, from, to int64) ([]WAFBucket, error) {
	where, args := inSites(sites)
	rows, err := s.DB.QueryContext(ctx, `SELECT t - t % ? AS b, SUM(requests), SUM(blocked) FROM waf_series WHERE `+where+` AND t>=? AND t<? GROUP BY b ORDER BY b`,
		append(append([]any{int64(WAFDay)}, args...), from, to)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WAFBucket
	for rows.Next() {
		var b WAFBucket
		if err := rows.Scan(&b.T, &b.Requests, &b.Blocked); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// WAFSitesIn sums requests and blocks per website, most blocked first.
func (s *Store) WAFSitesIn(ctx context.Context, sites []string, from, to int64) ([]WAFSiteTotal, error) {
	where, args := inSites(sites)
	rows, err := s.DB.QueryContext(ctx, `SELECT site, SUM(requests), SUM(blocked) FROM waf_series WHERE `+where+` AND t>=? AND t<? GROUP BY site ORDER BY 3 DESC, 2 DESC, 1`,
		append(args, from, to)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WAFSiteTotal{}
	for rows.Next() {
		var t WAFSiteTotal
		if err := rows.Scan(&t.Site, &t.Requests, &t.Blocked); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// WAFTopIn counts blocks per rule, country or IP in a period, from the summary.
func (s *Store) WAFTopIn(ctx context.Context, sites []string, kind string, from, to int64, limit int) ([]WAFCount, error) {
	where, args := inSites(sites)
	return s.wafCounts(ctx, `SELECT key, SUM(n), MAX(extra) FROM waf_keys WHERE kind=? AND `+where+` AND t>=? AND t<? AND key<>'' GROUP BY key ORDER BY 2 DESC, 1 LIMIT ?`,
		append(append([]any{kind}, args...), from, to, limit)...)
}
