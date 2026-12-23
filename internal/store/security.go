package store

import (
	"context"
	"errors"
	"time"
)

// MalwareScan is one run of the malware scanner.
type MalwareScan struct {
	ID         string `json:"id"`
	StartedAt  int64  `json:"started_at"`
	FinishedAt int64  `json:"finished_at"`
	Status     string `json:"status"` // running | done | stopped | failed
	Quick      bool   `json:"quick"`
	Auto       bool   `json:"auto"`
	Files      int64  `json:"files"`
	Checked    int64  `json:"checked"`
	Bytes      int64  `json:"bytes"`
	Findings   int    `json:"findings"`
	ClamAV     string `json:"clamav"`
	Error      string `json:"error"`
}

const scanCols = `id, started_at, finished_at, status, quick, auto, files, checked, bytes, findings, clamav, error`

func (s *Store) ListMalwareScans(ctx context.Context, limit int) ([]*MalwareScan, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+scanCols+` FROM malware_scans ORDER BY started_at DESC, id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*MalwareScan{}
	for rows.Next() {
		x := &MalwareScan{}
		if err := rows.Scan(&x.ID, &x.StartedAt, &x.FinishedAt, &x.Status, &x.Quick, &x.Auto, &x.Files, &x.Checked, &x.Bytes, &x.Findings, &x.ClamAV, &x.Error); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// SaveMalwareScan inserts or updates a scan; the newest 200 are kept.
func (s *Store) SaveMalwareScan(ctx context.Context, x *MalwareScan) error {
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO malware_scans(`+scanCols+`) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET finished_at=excluded.finished_at, status=excluded.status, files=excluded.files, checked=excluded.checked,
		bytes=excluded.bytes, findings=excluded.findings, clamav=excluded.clamav, error=excluded.error`,
		x.ID, x.StartedAt, x.FinishedAt, x.Status, x.Quick, x.Auto, x.Files, x.Checked, x.Bytes, x.Findings, x.ClamAV, x.Error); err != nil {
		return err
	}
	if x.Status == "running" {
		return nil
	}
	_, err := s.DB.ExecContext(ctx, `DELETE FROM malware_scans WHERE id NOT IN (SELECT id FROM malware_scans ORDER BY started_at DESC, id DESC LIMIT 200)`)
	return err
}

// MalwareFinding is something the scanner found and that is still there.
type MalwareFinding struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Path      string `json:"path"`
	Rule      string `json:"rule"`
	Name      string `json:"name"`
	Level     string `json:"level"`
	Detail    string `json:"detail"`
	SHA256    string `json:"sha256"`
	Size      int64  `json:"size"`
	MTime     int64  `json:"mtime"`
	Owner     string `json:"owner"`
	Movable   bool   `json:"movable"`
	Ignored   bool   `json:"ignored"`
	FirstSeen int64  `json:"first_seen"`
}

const findingCols = `id, kind, path, rule, name, level, detail, sha256, size, mtime, owner, movable, ignored, first_seen`

func scanFinding(row interface{ Scan(...any) error }) (*MalwareFinding, error) {
	f := &MalwareFinding{}
	return f, notFound(row.Scan(&f.ID, &f.Kind, &f.Path, &f.Rule, &f.Name, &f.Level, &f.Detail, &f.SHA256, &f.Size, &f.MTime, &f.Owner, &f.Movable, &f.Ignored, &f.FirstSeen))
}

// NoteMalware stores findings of a scan and returns the new ones. An ignored file is reported
// again when its content changed.
func (s *Store) NoteMalware(ctx context.Context, scan string, list []MalwareFinding) ([]MalwareFinding, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	fresh := []MalwareFinding{}
	for _, f := range list {
		old, err := scanFinding(tx.QueryRowContext(ctx, `SELECT `+findingCols+` FROM malware_findings WHERE kind=? AND path=? AND rule=?`, f.Kind, f.Path, f.Rule))
		if err != nil && !errors.Is(err, ErrNotFound) {
			return nil, err
		}
		if err != nil {
			f.ID, f.FirstSeen = NewID(), now()
		} else {
			f.ID, f.FirstSeen, f.Ignored = old.ID, old.FirstSeen, old.Ignored && old.SHA256 == f.SHA256
		}
		if err != nil || old.Ignored && !f.Ignored {
			fresh = append(fresh, f)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO malware_findings(`+findingCols+`, last_scan) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
			ON CONFLICT(id) DO UPDATE SET name=excluded.name, level=excluded.level, detail=excluded.detail, sha256=excluded.sha256, size=excluded.size,
			mtime=excluded.mtime, owner=excluded.owner, movable=excluded.movable, ignored=excluded.ignored, last_scan=excluded.last_scan`,
			f.ID, f.Kind, f.Path, f.Rule, f.Name, f.Level, f.Detail, f.SHA256, f.Size, f.MTime, f.Owner, f.Movable, f.Ignored, f.FirstSeen, scan); err != nil {
			return nil, err
		}
	}
	return fresh, tx.Commit()
}

// ForgetMalware removes what a finished scan did not find again, in the folders it looked at
// (none = everywhere).
func (s *Store) ForgetMalware(ctx context.Context, scan string, folders []string) error {
	where, args := "", []any{scan}
	for i, d := range folders {
		if i > 0 {
			where += " OR "
		}
		where += `substr(path, 1, ?) = ?`
		args = append(args, len([]rune(d))+1, d+"/")
	}
	if where != "" {
		where = " AND (kind <> 'file' OR " + where + ")"
	}
	_, err := s.DB.ExecContext(ctx, `DELETE FROM malware_findings WHERE last_scan <> ?`+where, args...)
	return err
}

type MalwareFilter struct {
	Ignored bool
	Level   string
	Q       string
}

func (s *Store) ListMalware(ctx context.Context, f MalwareFilter, limit, offset int) ([]*MalwareFinding, int, error) {
	where, args := `ignored=?`, []any{f.Ignored}
	if f.Level != "" {
		where += ` AND level=?`
		args = append(args, f.Level)
	}
	if f.Q != "" {
		like := likePattern(f.Q)
		where += ` AND (path LIKE ? ESCAPE '\' OR name LIKE ? ESCAPE '\' OR detail LIKE ? ESCAPE '\')`
		args = append(args, like, like, like)
	}
	var total int
	if err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM malware_findings WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT `+findingCols+` FROM malware_findings WHERE `+where+` ORDER BY level='high' DESC, first_seen DESC, path LIMIT ? OFFSET ?`, append(args, limit, offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []*MalwareFinding{}
	for rows.Next() {
		x, err := scanFinding(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, x)
	}
	return out, total, rows.Err()
}

func (s *Store) MalwareByID(ctx context.Context, id string) (*MalwareFinding, error) {
	return scanFinding(s.DB.QueryRowContext(ctx, `SELECT `+findingCols+` FROM malware_findings WHERE id=?`, id))
}

func (s *Store) IgnoreMalware(ctx context.Context, id string, on bool) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE malware_findings SET ignored=? WHERE id=?`, on, id)
	return err
}

func (s *Store) DeleteMalware(ctx context.Context, id string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM malware_findings WHERE id=?`, id)
	return err
}

// MalwareCounts are the open findings per level, and the ignored ones.
func (s *Store) MalwareCounts(ctx context.Context) (high, medium, ignored int, err error) {
	err = s.DB.QueryRowContext(ctx, `SELECT COALESCE(SUM(ignored=0 AND level='high'),0), COALESCE(SUM(ignored=0 AND level<>'high'),0), COALESCE(SUM(ignored),0) FROM malware_findings`).Scan(&high, &medium, &ignored)
	return
}

// Quarantined is a file the panel moved away.
type Quarantined struct {
	ID     string `json:"id"`
	Path   string `json:"path"`
	Rule   string `json:"rule"`
	Name   string `json:"name"`
	Level  string `json:"level"`
	Detail string `json:"detail"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
	Owner  string `json:"owner"`
	At     int64  `json:"at"`
	By     string `json:"by"`
}

const quarantineCols = `id, path, rule, name, level, detail, sha256, size, owner, at, by`

func (s *Store) AddQuarantined(ctx context.Context, q *Quarantined) error {
	_, err := s.DB.ExecContext(ctx, `INSERT INTO quarantine(`+quarantineCols+`) VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
		q.ID, q.Path, q.Rule, q.Name, q.Level, q.Detail, q.SHA256, q.Size, q.Owner, q.At, q.By)
	return err
}

func (s *Store) DeleteQuarantined(ctx context.Context, id string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM quarantine WHERE id=?`, id)
	return err
}

func scanQuarantined(row interface{ Scan(...any) error }) (*Quarantined, error) {
	q := &Quarantined{}
	return q, notFound(row.Scan(&q.ID, &q.Path, &q.Rule, &q.Name, &q.Level, &q.Detail, &q.SHA256, &q.Size, &q.Owner, &q.At, &q.By))
}

func (s *Store) QuarantinedByID(ctx context.Context, id string) (*Quarantined, error) {
	return scanQuarantined(s.DB.QueryRowContext(ctx, `SELECT `+quarantineCols+` FROM quarantine WHERE id=?`, id))
}

func (s *Store) ListQuarantined(ctx context.Context, limit, offset int) ([]*Quarantined, int, error) {
	var total int
	if err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM quarantine`).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT `+quarantineCols+` FROM quarantine ORDER BY at DESC, id DESC LIMIT ? OFFSET ?`, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []*Quarantined{}
	for rows.Next() {
		q, err := scanQuarantined(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, q)
	}
	return out, total, rows.Err()
}

// IgnoredRisk is a check the owner decided not to follow.
type IgnoredRisk struct {
	ID   string `json:"id"`
	Note string `json:"note"`
	By   string `json:"by"`
	At   int64  `json:"at"`
}

func (s *Store) IgnoredRisks(ctx context.Context) (map[string]IgnoredRisk, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, note, by, at FROM security_ignored`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]IgnoredRisk{}
	for rows.Next() {
		var x IgnoredRisk
		if err := rows.Scan(&x.ID, &x.Note, &x.By, &x.At); err != nil {
			return nil, err
		}
		out[x.ID] = x
	}
	return out, rows.Err()
}

func (s *Store) IgnoreRisk(ctx context.Context, x IgnoredRisk) error {
	_, err := s.DB.ExecContext(ctx, `INSERT INTO security_ignored(id, note, by, at) VALUES(?,?,?,?) ON CONFLICT(id) DO UPDATE SET note=excluded.note, by=excluded.by, at=excluded.at`, x.ID, x.Note, x.By, now())
	return err
}

func (s *Store) UnignoreRisk(ctx context.Context, id string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM security_ignored WHERE id=?`, id)
	return err
}

// SecurityDay is the security score at the end of a day.
type SecurityDay struct {
	Day    string `json:"day"`
	Score  int    `json:"score"`
	High   int    `json:"high"`
	Medium int    `json:"medium"`
	Low    int    `json:"low"`
}

// NoteSecurityDay keeps today's score; days older than a year are dropped.
func (s *Store) NoteSecurityDay(ctx context.Context, d SecurityDay) error {
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO security_history(day, score, high, medium, low) VALUES(?,?,?,?,?)
		ON CONFLICT(day) DO UPDATE SET score=excluded.score, high=excluded.high, medium=excluded.medium, low=excluded.low`, d.Day, d.Score, d.High, d.Medium, d.Low); err != nil {
		return err
	}
	_, err := s.DB.ExecContext(ctx, `DELETE FROM security_history WHERE day < ?`, time.Now().AddDate(-1, 0, 0).Format(time.DateOnly))
	return err
}

func (s *Store) SecurityHistory(ctx context.Context, from string) ([]SecurityDay, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT day, score, high, medium, low FROM security_history WHERE day >= ? ORDER BY day`, from)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SecurityDay{}
	for rows.Next() {
		var d SecurityDay
		if err := rows.Scan(&d.Day, &d.Score, &d.High, &d.Medium, &d.Low); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// SiteSoftware is the stored result of a website's check (JSON).
type SiteSoftware struct {
	SiteID    string
	CheckedAt int64
	Data      string
}

func (s *Store) SaveSiteSoftware(ctx context.Context, siteID, data string) error {
	_, err := s.DB.ExecContext(ctx, `INSERT INTO site_software(site_id, checked_at, data) VALUES(?,?,?) ON CONFLICT(site_id) DO UPDATE SET checked_at=excluded.checked_at, data=excluded.data`, siteID, now(), data)
	return err
}

func (s *Store) ListSiteSoftware(ctx context.Context) (map[string]SiteSoftware, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT site_id, checked_at, data FROM site_software`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]SiteSoftware{}
	for rows.Next() {
		var x SiteSoftware
		if err := rows.Scan(&x.SiteID, &x.CheckedAt, &x.Data); err != nil {
			return nil, err
		}
		out[x.SiteID] = x
	}
	return out, rows.Err()
}
