package store

import (
	"context"
	"database/sql"
	"strings"
)

// WAF history copied from the websites' logs, kept for good: counters of every block, and the
// details of the first WAFKeepEvents per website and day.

const (
	WAFFine   = 300   // fresh series rows
	WAFHour   = 3600  // series after two days; fresh key rows
	WAFDay    = 86400 // key rows after two days
	wafFoldAt = 2 * WAFDay
	// WAFKeepIPs caps the IPs kept per website and day in the folded summary.
	WAFKeepIPs = 1000
	// WAFKeepEvents caps the stored details per website and day: visitors decide how many blocks
	// there are, and must not be able to fill the disk. The counters still count all of them.
	WAFKeepEvents = 20_000
	// WAFMaxSeek is the deepest row an event page may reach, and the cap of a filtered count.
	WAFMaxSeek = 10_000
)

type WAFEvent struct {
	ID      int64  `json:"id"`
	Site    string `json:"site"`
	Time    int64  `json:"time"`
	IP      string `json:"ip"`
	Country string `json:"country,omitempty"`
	Rule    string `json:"result,omitempty"`
	RuleID  string `json:"rule_id,omitempty"`
	Method  string `json:"method,omitempty"`
	Path    string `json:"path,omitempty"`
	Status  int    `json:"status,omitempty"`
	UA      string `json:"ua,omitempty"`
	Hits    int    `json:"hits"`
}

// WAFChunk is what one read of a log added: events (waf.log) or requests per 5 minutes (access.log).
type WAFChunk struct {
	Events   []WAFEvent
	Requests map[int64]int
	Traffic  map[int64]WAFTraffic
}

// WAFTraffic sums up requests: bytes sent, answers by class, sampled response times.
type WAFTraffic struct {
	Bytes          int64
	S2, S3, S4, S5 int
	Millis         int64
	Samples        int
}

// WAFImport is the progress through one rotated copy during the first import.
type WAFImport struct {
	Inode uint64
	Lines int
	Done  bool
}

func (s *Store) WAFImportProgress(ctx context.Context, site, kind string, inode uint64) (WAFImport, error) {
	im := WAFImport{Inode: inode}
	err := s.DB.QueryRowContext(ctx, `SELECT lines, done FROM waf_imports WHERE site=? AND kind=? AND inode=?`, site, kind, int64(inode)).Scan(&im.Lines, &im.Done)
	if err == sql.ErrNoRows {
		return im, nil
	}
	return im, err
}

// WAFHistorySites lists the websites with stored WAF events, including deleted ones.
func (s *Store) WAFHistorySites(ctx context.Context) ([]string, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT DISTINCT site FROM waf_events`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

type WAFCursor struct {
	Inode    uint64
	Pos      int64
	Imported bool
}

func (s *Store) WAFCursor(ctx context.Context, site, kind string) (WAFCursor, error) {
	var c WAFCursor
	var ino int64
	err := s.DB.QueryRowContext(ctx, `SELECT inode, pos, imported FROM waf_cursors WHERE site=? AND kind=?`, site, kind).Scan(&ino, &c.Pos, &c.Imported)
	if err == sql.ErrNoRows {
		return WAFCursor{}, nil
	}
	c.Inode = uint64(ino)
	return c, err
}

func (s *Store) MarkWAFImported(ctx context.Context, site, kind string) error {
	_, err := s.DB.ExecContext(ctx, `INSERT INTO waf_cursors(site, kind, imported) VALUES(?,?,1)
		ON CONFLICT(site, kind) DO UPDATE SET imported=1`, site, kind)
	return err
}

// SaveWAFChunk adds a chunk and moves the cursor (live file) or the import progress (rotated copy)
// in the same transaction: a chunk is never counted twice, even if the panel stops halfway.
func (s *Store) SaveWAFChunk(ctx context.Context, site, kind string, ch WAFChunk, cur *WAFCursor, imp ...WAFImport) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	blocked := map[int64]int{}
	type kk struct {
		t         int64
		kind, key string
		extra     string
	}
	keys := map[kk]int{}
	if len(ch.Events) > 0 {
		ins, err := tx.PrepareContext(ctx, `INSERT INTO waf_events(site, t, ip, country, rule, method, path, status, ua, hits, rule_id) VALUES(?,?,?,?,?,?,?,?,?,?,?)`)
		if err != nil {
			return err
		}
		defer ins.Close()
		stored := map[int64]int{} // rows per day
		for _, e := range ch.Events {
			day := e.Time - e.Time%WAFDay
			n, known := stored[day]
			if !known {
				if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM (SELECT 1 FROM waf_events WHERE site=? AND t>=? AND t<? LIMIT ?)`,
					site, day, day+WAFDay, WAFKeepEvents).Scan(&n); err != nil {
					return err
				}
				stored[day] = n
			}
			if n < WAFKeepEvents {
				if _, err := ins.ExecContext(ctx, site, e.Time, e.IP, e.Country, e.Rule, e.Method, e.Path, e.Status, e.UA, e.Hits, e.RuleID); err != nil {
					return err
				}
				stored[day] = n + 1
			}
			blocked[e.Time-e.Time%WAFFine] += e.Hits
			h := e.Time - e.Time%WAFHour
			keys[kk{h, "rule", e.Rule, ""}] += e.Hits
			keys[kk{h, "ip", e.IP, e.Country}] += e.Hits
			if e.RuleID != "" {
				keys[kk{h, "custom", e.RuleID, ""}] += e.Hits
			}
			if e.Country != "" {
				keys[kk{h, "country", e.Country, ""}] += e.Hits
			}
		}
	}
	series, err := tx.PrepareContext(ctx, `INSERT INTO waf_series(site, span, t, requests, blocked) VALUES(?,?,?,?,?)
		ON CONFLICT(site, span, t) DO UPDATE SET requests=requests+excluded.requests, blocked=blocked+excluded.blocked`)
	if err != nil {
		return err
	}
	defer series.Close()
	for t, n := range ch.Requests {
		if _, err := series.ExecContext(ctx, site, WAFFine, t-t%WAFFine, n, 0); err != nil {
			return err
		}
	}
	for t, n := range blocked {
		if _, err := series.ExecContext(ctx, site, WAFFine, t, 0, n); err != nil {
			return err
		}
	}
	for t, x := range ch.Traffic {
		if _, err := tx.ExecContext(ctx, `INSERT INTO waf_series(site, span, t, bytes, s2, s3, s4, s5, millis, samples) VALUES(?,?,?,?,?,?,?,?,?,?)
			ON CONFLICT(site, span, t) DO UPDATE SET bytes=bytes+excluded.bytes, s2=s2+excluded.s2, s3=s3+excluded.s3, s4=s4+excluded.s4,
				s5=s5+excluded.s5, millis=millis+excluded.millis, samples=samples+excluded.samples`,
			site, WAFFine, t-t%WAFFine, x.Bytes, x.S2, x.S3, x.S4, x.S5, x.Millis, x.Samples); err != nil {
			return err
		}
	}
	if len(keys) > 0 {
		up, err := tx.PrepareContext(ctx, `INSERT INTO waf_keys(site, span, t, kind, key, n, extra) VALUES(?,?,?,?,?,?,?)
			ON CONFLICT(site, span, t, kind, key) DO UPDATE SET n=n+excluded.n, extra=CASE WHEN excluded.extra='' THEN extra ELSE excluded.extra END`)
		if err != nil {
			return err
		}
		defer up.Close()
		for k, n := range keys {
			if _, err := up.ExecContext(ctx, site, WAFHour, k.t, k.kind, k.key, n, k.extra); err != nil {
				return err
			}
		}
	}
	if cur != nil {
		if _, err := tx.ExecContext(ctx, `INSERT INTO waf_cursors(site, kind, inode, pos) VALUES(?,?,?,?)
			ON CONFLICT(site, kind) DO UPDATE SET inode=excluded.inode, pos=excluded.pos`, site, kind, int64(cur.Inode), cur.Pos); err != nil {
			return err
		}
	}
	for _, im := range imp {
		if _, err := tx.ExecContext(ctx, `INSERT INTO waf_imports(site, kind, inode, lines, done) VALUES(?,?,?,?,?)
			ON CONFLICT(site, kind, inode) DO UPDATE SET lines=excluded.lines, done=excluded.done`, site, kind, int64(im.Inode), im.Lines, im.Done); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// FoldWAF merges rows older than two days into coarser ones; only the long tail of IPs per day is dropped.
// It works one day per transaction, so a long backlog never holds the database for long.
func (s *Store) FoldWAF(ctx context.Context, now int64) error {
	hourCut := (now - wafFoldAt) - (now-wafFoldAt)%WAFHour
	dayCut := (now - wafFoldAt) - (now-wafFoldAt)%WAFDay
	for _, f := range []struct {
		table      string
		from, to   int64 // spans
		cut        int64
		keys, sums string
	}{
		{"waf_series", WAFFine, WAFHour, hourCut, "site", "SUM(requests), SUM(blocked), SUM(bytes), SUM(s2), SUM(s3), SUM(s4), SUM(s5), SUM(millis), SUM(samples)"},
		{"waf_keys", WAFHour, WAFDay, dayCut, "site, kind, key", "SUM(n), MAX(extra)"},
	} {
		var first sql.NullInt64
		if err := s.DB.QueryRowContext(ctx, `SELECT MIN(t) FROM `+f.table+` WHERE span=? AND t<?`, f.from, f.cut).Scan(&first); err != nil {
			return err
		}
		if !first.Valid {
			continue
		}
		for w := first.Int64 - first.Int64%WAFDay; w < f.cut; w += WAFDay {
			if err := s.foldWindow(ctx, f.table, f.from, f.to, w, min(w+WAFDay, f.cut), f.keys, f.sums); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Store) foldWindow(ctx context.Context, table string, from, to, start, end int64, keys, sums string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	cols := "site, span, t, requests, blocked, bytes, s2, s3, s4, s5, millis, samples"
	set := "requests=requests+excluded.requests, blocked=blocked+excluded.blocked, bytes=bytes+excluded.bytes, s2=s2+excluded.s2, " +
		"s3=s3+excluded.s3, s4=s4+excluded.s4, s5=s5+excluded.s5, millis=millis+excluded.millis, samples=samples+excluded.samples"
	conflict := "site, span, t"
	if table == "waf_keys" {
		cols, set = "site, span, t, kind, key, n, extra", "n=n+excluded.n, extra=CASE WHEN excluded.extra='' THEN extra ELSE excluded.extra END"
		conflict = "site, span, t, kind, key"
	}
	head, _, _ := strings.Cut(keys, ",")
	sel := head + ", ?, t - t % ?" + strings.TrimPrefix(keys, head) + ", " + sums
	if _, err := tx.ExecContext(ctx, `INSERT INTO `+table+`(`+cols+`) SELECT `+sel+` FROM `+table+` WHERE span=? AND t>=? AND t<? GROUP BY `+keys+`, t - t % ?
		ON CONFLICT(`+conflict+`) DO UPDATE SET `+set, to, to, from, start, end, to); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE span=? AND t>=? AND t<?`, from, start, end); err != nil {
		return err
	}
	if table == "waf_keys" {
		if err := trimWAFIPs(ctx, tx, start-start%WAFDay, end); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// trimWAFIPs keeps the WAFKeepIPs busiest IPs of each folded website-day; only days over the cap are touched.
func trimWAFIPs(ctx context.Context, tx *sql.Tx, from, to int64) error {
	rows, err := tx.QueryContext(ctx, `SELECT site, t FROM waf_keys WHERE span=? AND t>=? AND t<? AND kind='ip' GROUP BY site, t HAVING COUNT(*)>?`, WAFDay, from, to, WAFKeepIPs)
	if err != nil {
		return err
	}
	type day struct {
		site string
		t    int64
	}
	var over []day
	for rows.Next() {
		var d day
		if err := rows.Scan(&d.site, &d.t); err != nil {
			rows.Close()
			return err
		}
		over = append(over, d)
	}
	rows.Close()
	for _, d := range over {
		// The last row kept, in the same order as the summary: more blocks first, then by IP.
		var n int64
		var key string
		if err := tx.QueryRowContext(ctx, `SELECT n, key FROM waf_keys WHERE site=? AND span=? AND t=? AND kind='ip' ORDER BY n DESC, key LIMIT 1 OFFSET ?`,
			d.site, WAFDay, d.t, WAFKeepIPs-1).Scan(&n, &key); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM waf_keys WHERE site=? AND span=? AND t=? AND kind='ip' AND (n<? OR (n=? AND key>?))`,
			d.site, WAFDay, d.t, n, n, key); err != nil {
			return err
		}
	}
	return nil
}

type WAFBucket struct {
	T        int64 `json:"t"`
	Requests int   `json:"requests"`
	Blocked  int   `json:"blocked"`
	Bytes    int64 `json:"bytes"`
	S2       int   `json:"s2"`
	S3       int   `json:"s3"`
	S4       int   `json:"s4"`
	S5       int   `json:"s5"`
	Millis   int64 `json:"-"`
	Samples  int   `json:"-"`
	Avg      *int  `json:"avg"` // milliseconds; null = no sample
}

type WAFCount struct {
	Key     string `json:"key"`
	Count   int    `json:"count"`
	Country string `json:"country,omitempty"`
}

func inSites(sites []string) (string, []any) {
	if len(sites) == 0 {
		return "0", nil // no website: nothing matches
	}
	args := make([]any, len(sites))
	for i, d := range sites {
		args[i] = d
	}
	return "site IN (?" + strings.Repeat(",?", len(sites)-1) + ")", args
}

// WAFSeries sums requests and blocks per bucket from since on.
func (s *Store) WAFSeries(ctx context.Context, sites []string, since, bucket int64) ([]WAFBucket, error) {
	where, args := inSites(sites)
	rows, err := s.DB.QueryContext(ctx, `SELECT t - t % ? AS b, SUM(requests), SUM(blocked), SUM(bytes), SUM(s2), SUM(s3), SUM(s4), SUM(s5), SUM(millis), SUM(samples) FROM waf_series WHERE `+where+` AND t>=? GROUP BY b ORDER BY b`,
		append(append([]any{bucket}, args...), since)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WAFBucket
	for rows.Next() {
		var b WAFBucket
		if err := rows.Scan(&b.T, &b.Requests, &b.Blocked, &b.Bytes, &b.S2, &b.S3, &b.S4, &b.S5, &b.Millis, &b.Samples); err != nil {
			return nil, err
		}
		if b.Samples > 0 {
			avg := int(b.Millis / int64(b.Samples))
			b.Avg = &avg
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// WAFTotals sums requests and blocks in [from, to).
func (s *Store) WAFTotals(ctx context.Context, sites []string, from, to int64) (requests, blocked int, err error) {
	where, args := inSites(sites)
	err = s.DB.QueryRowContext(ctx, `SELECT COALESCE(SUM(requests),0), COALESCE(SUM(blocked),0) FROM waf_series WHERE `+where+` AND t>=? AND t<?`,
		append(args, from, to)...).Scan(&requests, &blocked)
	return requests, blocked, err
}

// WAFSiteTotals counts blocks per website from since on.
func (s *Store) WAFSiteTotals(ctx context.Context, sites []string, since int64, limit int) ([]WAFCount, error) {
	where, args := inSites(sites)
	return s.wafCounts(ctx, `SELECT site, SUM(blocked), '' FROM waf_series WHERE `+where+` AND t>=? GROUP BY site HAVING SUM(blocked)>0 ORDER BY 2 DESC, 1 LIMIT ?`,
		append(args, since, limit)...)
}

// WAFTop counts blocks per rule, country or IP: from the summary, or for short ranges from the events.
func (s *Store) WAFTop(ctx context.Context, sites []string, kind string, since int64, fromEvents bool, limit int) ([]WAFCount, error) {
	where, args := inSites(sites)
	if fromEvents {
		col, extra := map[string]string{"rule": "rule", "country": "country", "ip": "ip"}[kind], "''"
		if col == "" {
			return nil, nil
		}
		if kind == "ip" {
			extra = "MAX(country)"
		}
		return s.wafCounts(ctx, `SELECT `+col+`, SUM(hits), `+extra+` FROM waf_events WHERE `+where+` AND t>=? AND `+col+`<>'' GROUP BY `+col+` ORDER BY 2 DESC, 1 LIMIT ?`,
			append(args, since, limit)...)
	}
	return s.wafCounts(ctx, `SELECT key, SUM(n), MAX(extra) FROM waf_keys WHERE kind=? AND `+where+` AND t>=? AND key<>'' GROUP BY key ORDER BY 2 DESC, 1 LIMIT ?`,
		append(append([]any{kind}, args...), since, limit)...)
}

func (s *Store) wafCounts(ctx context.Context, q string, args ...any) ([]WAFCount, error) {
	rows, err := s.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WAFCount{}
	for rows.Next() {
		var c WAFCount
		if err := rows.Scan(&c.Key, &c.Count, &c.Country); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

type WAFEventFilter struct {
	Sites  []string
	Since  int64
	Rule   string
	Q      string // part of the IP, path, website, user agent or country
	Limit  int
	Offset int
}

func wafWhere(f WAFEventFilter) (string, []any) {
	where, args := inSites(f.Sites)
	where += " AND t>=?"
	args = append(args, f.Since)
	if f.Rule != "" {
		where += " AND rule=?"
		args = append(args, f.Rule)
	}
	if f.Q != "" {
		like := likePattern(f.Q)
		where += ` AND (ip LIKE ? ESCAPE '\' OR path LIKE ? ESCAPE '\' OR site LIKE ? ESCAPE '\' OR ua LIKE ? ESCAPE '\' OR country LIKE ? ESCAPE '\')`
		args = append(args, like, like, like, like, like)
	}
	return where, args
}

// ListWAFEvents pages events newest first; total stops counting at WAFMaxSeek (capped).
func (s *Store) ListWAFEvents(ctx context.Context, f WAFEventFilter) (out []WAFEvent, total int, capped bool, err error) {
	where, args := wafWhere(f)
	if err = s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM (SELECT 1 FROM waf_events WHERE `+where+` LIMIT ?)`, append(args, WAFMaxSeek+1)...).Scan(&total); err != nil {
		return nil, 0, false, err
	}
	if total > WAFMaxSeek {
		total, capped = WAFMaxSeek, true
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT id, site, t, ip, country, rule, rule_id, method, path, status, ua, hits FROM waf_events WHERE `+where+
		` ORDER BY t DESC, id DESC LIMIT ? OFFSET ?`, append(args, f.Limit, f.Offset)...)
	if err != nil {
		return nil, 0, false, err
	}
	defer rows.Close()
	out = []WAFEvent{}
	for rows.Next() {
		var e WAFEvent
		if err = rows.Scan(&e.ID, &e.Site, &e.Time, &e.IP, &e.Country, &e.Rule, &e.RuleID, &e.Method, &e.Path, &e.Status, &e.UA, &e.Hits); err != nil {
			return nil, 0, false, err
		}
		out = append(out, e)
	}
	return out, total, capped, rows.Err()
}
