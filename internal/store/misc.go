package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
)

// Settings

func (s *Store) Settings(ctx context.Context) (map[string]string, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT key, value FROM settings`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

func (s *Store) SetSettings(ctx context.Context, kv map[string]string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for k, v := range kv {
		if _, err := tx.ExecContext(ctx, `INSERT INTO settings(key, value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, k, v); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Jobs

type Job struct {
	ID         string  `json:"id"`
	ServerID   string  `json:"server_id"`
	SiteID     *string `json:"site_id"`
	UserID     *string `json:"user_id"`
	Action     string  `json:"action"`
	Params     string  `json:"params"`
	Status     string  `json:"status"`
	Output     string  `json:"output,omitempty"`
	Error      string  `json:"error"`
	CreatedAt  int64   `json:"created_at"`
	FinishedAt *int64  `json:"finished_at"`
	Step       string  `json:"step,omitempty"` // last "==> [i/n] ..." line of an open job
}

// Job states: queued, running and paused are open; success, failed and stopped are final.
const (
	JobQueued  = "queued"
	JobRunning = "running"
	JobPaused  = "paused"
	JobSuccess = "success"
	JobFailed  = "failed"
	JobStopped = "stopped"
)

// JobOpen reports whether a job can still change.
func JobOpen(status string) bool {
	return status == JobQueued || status == JobRunning || status == JobPaused
}

func (s *Store) CreateJob(ctx context.Context, j *Job) error {
	j.ID = NewID()
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO jobs(id, server_id, site_id, user_id, action, params, status, created_at) VALUES(?,?,?,?,?,?,?,?)`,
		j.ID, j.ServerID, j.SiteID, j.UserID, j.Action, j.Params, "queued", now()); err != nil {
		return err
	}
	j.Status = "queued"
	j.CreatedAt = now()
	return nil
}

func (s *Store) SetJobStatus(ctx context.Context, id string, status string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE jobs SET status=? WHERE id=?`, status, id)
	return err
}

// AppendJobOutput keeps at most ~256 KiB of log per job.
func (s *Store) AppendJobOutput(ctx context.Context, id string, line string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE jobs SET output = substr(output || ? || char(10), -262144) WHERE id=?`, line, id)
	return err
}

func (s *Store) FinishJob(ctx context.Context, id string, ok bool, errMsg string) error {
	status := JobSuccess
	if !ok {
		status = JobFailed
	}
	return s.FinishJobAs(ctx, id, status, errMsg)
}

// FinishJobAs ends a job. A job that wrote no log gets a line with its outcome, so Activity always has one.
func (s *Store) FinishJobAs(ctx context.Context, id, status, errMsg string) error {
	line := "done"
	if status != JobSuccess {
		line = strings.TrimSuffix(status+": "+errMsg, ": ")
	}
	_, err := s.DB.ExecContext(ctx, `UPDATE jobs SET status=?, error=?, finished_at=?, output = CASE WHEN output = ''
		THEN '==> ' || COALESCE(CASE WHEN json_valid(params) THEN json_extract(params, '$.title') END, action) || ': ' || ? || char(10)
		ELSE output END WHERE id=?`, status, errMsg, now(), line, id)
	return err
}

// FailOpenJob marks a job as failed unless it has ended already; ok is false then.
func (s *Store) FailOpenJob(ctx context.Context, id, reason string) (ok bool, err error) {
	res, err := s.DB.ExecContext(ctx, `UPDATE jobs SET status='failed', error=?, finished_at=?, output = output || 'ERROR: ' || ? || char(10)
		WHERE id=? AND status IN ('queued','running','paused')`, reason, now(), reason, id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// OpenJobs returns a server's queued, running and paused jobs.
func (s *Store) OpenJobs(ctx context.Context, serverID string) ([]*Job, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id FROM jobs WHERE server_id=? AND status IN ('queued','running','paused')`, serverID)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	var out []*Job
	for _, id := range ids {
		if j, err := s.JobByID(ctx, id); err == nil {
			out = append(out, j)
		}
	}
	return out, nil
}

// openTail is the end of an open job's log, where its current step is.
const openTail = `CASE WHEN status IN ('queued','running','paused') THEN substr(output, -8192) ELSE '' END`

// ListJobs returns the newest jobs; allowSites != nil restricts to jobs of those websites,
// siteID and action narrow the list when not empty, and open leaves out finished jobs.
func (s *Store) ListJobs(ctx context.Context, allowSites []string, siteID, action string, open bool, limit int) ([]*Job, error) {
	q := `SELECT id, server_id, site_id, user_id, action, params, status, error, created_at, finished_at, ` + openTail + ` FROM jobs WHERE 1=1`
	args := []any{}
	if siteID != "" {
		q += ` AND site_id=?`
		args = append(args, siteID)
	}
	if action != "" {
		q += ` AND action=?`
		args = append(args, action)
	}
	if open {
		q += ` AND status IN ('queued','running','paused')`
	}
	if allowSites != nil {
		q += ` AND site_id IN (SELECT value FROM json_each(?))`
		args = append(args, idsJSON(allowSites))
	}
	q += ` ORDER BY id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Job{}
	for rows.Next() {
		j := &Job{}
		var uid, site sql.NullString
		var fin sql.NullInt64
		var tail string
		if err := rows.Scan(&j.ID, &j.ServerID, &site, &uid, &j.Action, &j.Params, &j.Status, &j.Error, &j.CreatedAt, &fin, &tail); err != nil {
			return nil, err
		}
		if site.Valid {
			j.SiteID = &site.String
		}
		if uid.Valid {
			j.UserID = &uid.String
		}
		if fin.Valid {
			j.FinishedAt = &fin.Int64
		}
		j.Step = lastStep(tail)
		out = append(out, j)
	}
	return out, rows.Err()
}

// ListAppJobs returns the latest App Store and agent update jobs, with the current step of open ones.
func (s *Store) ListAppJobs(ctx context.Context, limit int) ([]*Job, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, server_id, user_id, action, params, status, error, created_at, finished_at, `+openTail+`
		FROM jobs WHERE action LIKE 'app.%' OR action = 'agent.update' ORDER BY created_at DESC, id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Job{}
	for rows.Next() {
		j := &Job{}
		var uid sql.NullString
		var fin sql.NullInt64
		var tail string
		if err := rows.Scan(&j.ID, &j.ServerID, &uid, &j.Action, &j.Params, &j.Status, &j.Error, &j.CreatedAt, &fin, &tail); err != nil {
			return nil, err
		}
		if uid.Valid {
			j.UserID = &uid.String
		}
		if fin.Valid {
			j.FinishedAt = &fin.Int64
		}
		j.Step = lastStep(tail)
		out = append(out, j)
	}
	return out, rows.Err()
}

// lastStep finds the newest "==> [i/n] ..." progress line in a job log.
func lastStep(log string) string {
	lines := strings.Split(log, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); strings.HasPrefix(l, "==> [") {
			return l[len("==> "):]
		}
	}
	return ""
}

func (s *Store) JobByID(ctx context.Context, id string) (*Job, error) {
	j := &Job{}
	var uid, site sql.NullString
	var fin sql.NullInt64
	err := s.DB.QueryRowContext(ctx, `SELECT id, server_id, site_id, user_id, action, params, status, output, error, created_at, finished_at FROM jobs WHERE id=?`, id).
		Scan(&j.ID, &j.ServerID, &site, &uid, &j.Action, &j.Params, &j.Status, &j.Output, &j.Error, &j.CreatedAt, &fin)
	if err != nil {
		return nil, notFound(err)
	}
	if site.Valid {
		j.SiteID = &site.String
	}
	if uid.Valid {
		j.UserID = &uid.String
	}
	if fin.Valid {
		j.FinishedAt = &fin.Int64
	}
	return j, nil
}

// Metrics history (one row per server per minute).

type MetricPoint struct {
	TS    int64   `json:"ts"`
	CPU   float64 `json:"cpu"`
	Mem   float64 `json:"mem"`
	Disk  float64 `json:"disk"`
	Load1 float64 `json:"load1"`
	NetRx float64 `json:"net_rx"`
	NetTx float64 `json:"net_tx"`
}

func (s *Store) InsertMetric(ctx context.Context, serverID string, p MetricPoint) error {
	_, err := s.DB.ExecContext(ctx, `INSERT OR REPLACE INTO metrics(server_id, ts, cpu, mem, disk, load1, net_rx, net_tx) VALUES(?,?,?,?,?,?,?,?)`,
		serverID, p.TS, p.CPU, p.Mem, p.Disk, p.Load1, p.NetRx, p.NetTx)
	return err
}

// MetricHistory returns points since `since`, averaged into `bucket`-second buckets.
func (s *Store) MetricHistory(ctx context.Context, serverID string, since, bucket int64) ([]MetricPoint, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT (ts/?)*? AS b, AVG(cpu), AVG(mem), AVG(disk), AVG(load1), AVG(net_rx), AVG(net_tx)
		FROM metrics WHERE server_id=? AND ts>=? GROUP BY b ORDER BY b`, bucket, bucket, serverID, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MetricPoint{}
	for rows.Next() {
		var p MetricPoint
		if err := rows.Scan(&p.TS, &p.CPU, &p.Mem, &p.Disk, &p.Load1, &p.NetRx, &p.NetTx); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) PurgeMetrics(ctx context.Context, before int64) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM metrics WHERE ts<?`, before)
	return err
}

// Upstream version cache

type AppVersion struct {
	AppID     string `json:"app_id"`
	Branch    string `json:"branch"`
	Latest    string `json:"latest"`
	EOL       bool   `json:"eol"`
	CheckedAt int64  `json:"checked_at"`
}

func (s *Store) SaveAppVersions(ctx context.Context, vs []AppVersion) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, v := range vs {
		if _, err := tx.ExecContext(ctx, `INSERT INTO app_versions(app_id, branch, latest, eol, checked_at) VALUES(?,?,?,?,?)
			ON CONFLICT(app_id, branch) DO UPDATE SET latest=excluded.latest, eol=excluded.eol, checked_at=excluded.checked_at`,
			v.AppID, v.Branch, v.Latest, v.EOL, now()); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) AppVersions(ctx context.Context) ([]AppVersion, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT app_id, branch, latest, eol, checked_at FROM app_versions`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AppVersion{}
	for rows.Next() {
		var v AppVersion
		if err := rows.Scan(&v.AppID, &v.Branch, &v.Latest, &v.EOL, &v.CheckedAt); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// Audit log

type AuditEntry struct {
	ID        string  `json:"id"`
	UserID    *string `json:"user_id"`
	Username  string  `json:"username"`
	Action    string  `json:"action"`
	Target    string  `json:"target"`
	IP        string  `json:"ip"`
	CreatedAt int64   `json:"created_at"`
}

func (s *Store) Audit(ctx context.Context, userID *string, username, action, target, ip string) {
	// Audit failures must never break the request.
	_, err := s.DB.ExecContext(ctx, `INSERT INTO audit_logs(id, user_id, username, action, target, ip, created_at) VALUES(?,?,?,?,?,?,?)`,
		NewID(), userID, username, action, target, ip, now())
	if err == nil && s.OnAudit != nil {
		s.OnAudit()
	}
}

// SeenLoginIP reports whether a user signed in from ip before.
func (s *Store) SeenLoginIP(ctx context.Context, userID, ip string) (bool, error) {
	var n int
	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM (SELECT 1 FROM audit_logs WHERE user_id=? AND action='auth.login' AND ip=? LIMIT 1)`, userID, ip).Scan(&n)
	return n > 0, err
}

// AuditFilter narrows ListAudit; zero values mean "any".
type AuditFilter struct {
	Query  string // matches username, action, target or IP
	User   string
	Action string // prefix, e.g. "site."
	Since  int64
	Until  int64
}

func (f AuditFilter) where() (string, []any) {
	w, args := []string{"1=1"}, []any{}
	if f.Query != "" {
		like := "%" + likeEscape(f.Query) + "%"
		w = append(w, `(username LIKE ? ESCAPE '\' OR action LIKE ? ESCAPE '\' OR target LIKE ? ESCAPE '\' OR ip LIKE ? ESCAPE '\')`)
		args = append(args, like, like, like, like)
	}
	if f.User != "" {
		w, args = append(w, "username = ?"), append(args, f.User)
	}
	if f.Action != "" {
		w, args = append(w, `action LIKE ? ESCAPE '\'`), append(args, likeEscape(f.Action)+"%")
	}
	if f.Since > 0 {
		w, args = append(w, "created_at >= ?"), append(args, f.Since)
	}
	if f.Until > 0 {
		w, args = append(w, "created_at < ?"), append(args, f.Until)
	}
	return strings.Join(w, " AND "), args
}

func likeEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(s)
}

func (s *Store) ListAudit(ctx context.Context, f AuditFilter, limit, offset int) ([]*AuditEntry, int, error) {
	where, args := f.where()
	var total int
	if err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_logs WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT id, user_id, username, action, target, ip, created_at FROM audit_logs WHERE `+where+` ORDER BY id DESC LIMIT ? OFFSET ?`,
		append(args, limit, offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []*AuditEntry{}
	for rows.Next() {
		e := &AuditEntry{}
		var uid sql.NullString
		if err := rows.Scan(&e.ID, &uid, &e.Username, &e.Action, &e.Target, &e.IP, &e.CreatedAt); err != nil {
			return nil, 0, err
		}
		if uid.Valid {
			e.UserID = &uid.String
		}
		out = append(out, e)
	}
	return out, total, rows.Err()
}

func idsJSON(ids []string) string {
	if ids == nil {
		ids = []string{}
	}
	b, _ := json.Marshal(ids)
	return string(b)
}
