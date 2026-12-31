package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"

	"github.com/kitepanel/kitepanel/internal/spec"
)

// FTP / SFTP accounts

type FTPAccount struct {
	ID        string `json:"id"`
	SiteID    string `json:"site_id"`
	Domain    string `json:"domain"`
	SiteUser  string `json:"-"`
	Username  string `json:"username"`
	SFTP      bool   `json:"sftp"`
	FTP       bool   `json:"ftp"`
	Note      string `json:"note"`
	Status    string `json:"status"` // pending | active | error | deleting
	CreatedAt int64  `json:"created_at"`
}

const ftpSelect = `SELECT f.id, f.site_id, s.domain, s.sys_user, f.username, f.sftp, f.ftp, f.note, f.status, f.created_at
	FROM ftp_accounts f JOIN sites s ON s.id = f.site_id`

func scanFTP(row interface{ Scan(...any) error }) (*FTPAccount, error) {
	a := &FTPAccount{}
	if err := row.Scan(&a.ID, &a.SiteID, &a.Domain, &a.SiteUser, &a.Username, &a.SFTP, &a.FTP, &a.Note, &a.Status, &a.CreatedAt); err != nil {
		return nil, notFound(err)
	}
	return a, nil
}

// ListFTP returns all accounts, or only those of the given websites when allowSites != nil.
func (s *Store) ListFTP(ctx context.Context, allowSites []string) ([]*FTPAccount, error) {
	q, args := ftpSelect, []any{}
	if allowSites != nil {
		q += ` WHERE f.site_id IN (SELECT value FROM json_each(?))`
		args = append(args, idsJSON(allowSites))
	}
	rows, err := s.DB.QueryContext(ctx, q+` ORDER BY s.domain, f.username`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*FTPAccount{}
	for rows.Next() {
		a, err := scanFTP(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) FTPByID(ctx context.Context, id string) (*FTPAccount, error) {
	return scanFTP(s.DB.QueryRowContext(ctx, ftpSelect+` WHERE f.id=?`, id))
}

func (s *Store) CreateFTP(ctx context.Context, a *FTPAccount) error {
	a.ID = NewID()
	_, err := s.DB.ExecContext(ctx, `INSERT INTO ftp_accounts(id, site_id, username, sftp, ftp, note, status, created_at) VALUES(?,?,?,?,?,?,?,?)`,
		a.ID, a.SiteID, a.Username, a.SFTP, a.FTP, a.Note, "pending", now())
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return ErrConflict
		}
		return err
	}
	a.Status, a.CreatedAt = "pending", now()
	return nil
}

func (s *Store) SetFTPStatus(ctx context.Context, id string, status string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE ftp_accounts SET status=? WHERE id=?`, status, id)
	return err
}

func (s *Store) DeleteFTP(ctx context.Context, id string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM ftp_accounts WHERE id=?`, id)
	return err
}

// DropFTPLogins forgets every FTP login after the FTP server's own data is gone. Accounts
// that also have SFTP keep that.
func (s *Store) DropFTPLogins(ctx context.Context) error {
	if _, err := s.DB.ExecContext(ctx, `DELETE FROM ftp_accounts WHERE ftp=1 AND sftp=0`); err != nil {
		return err
	}
	_, err := s.DB.ExecContext(ctx, `UPDATE ftp_accounts SET ftp=0 WHERE ftp=1`)
	return err
}

// Backup schedules

type BackupSchedule struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`      // site | database | panel
	TargetID  string `json:"target_id"` // site or database id; 0 for panel
	Frequency string `json:"frequency"` // daily | weekly
	Hour      int    `json:"hour"`
	Weekday   int    `json:"weekday"` // 0 = Sunday
	Keep      int    `json:"keep"`
	Format    string `json:"format"` // websites: "" (tar.gz) or zip
	// Include: what a website's backup holds besides the files; nil for the files alone.
	Include   *spec.BackupInclude `json:"include"`
	Enabled   bool                `json:"enabled"`
	LastRun   *int64              `json:"last_run"`
	CreatedAt int64               `json:"created_at"`
}

const schedCols = `id, kind, target_id, frequency, hour, weekday, keep, format, include, enabled, last_run, created_at`

func (s *Store) ListBackupSchedules(ctx context.Context) ([]*BackupSchedule, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+schedCols+` FROM backup_schedules ORDER BY kind, target_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*BackupSchedule{}
	for rows.Next() {
		b := &BackupSchedule{}
		var last sql.NullInt64
		var include string
		if err := rows.Scan(&b.ID, &b.Kind, &b.TargetID, &b.Frequency, &b.Hour, &b.Weekday, &b.Keep, &b.Format, &include, &b.Enabled, &last, &b.CreatedAt); err != nil {
			return nil, err
		}
		if include != "" {
			if err := json.Unmarshal([]byte(include), &b.Include); err != nil {
				return nil, err
			}
		}
		if last.Valid {
			b.LastRun = &last.Int64
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// SaveBackupSchedule creates or replaces the schedule of one target.
func (s *Store) SaveBackupSchedule(ctx context.Context, b *BackupSchedule) error {
	include := ""
	if !b.Include.Empty() {
		raw, err := json.Marshal(b.Include)
		if err != nil {
			return err
		}
		include = string(raw)
	}
	_, err := s.DB.ExecContext(ctx, `INSERT INTO backup_schedules(id, kind, target_id, frequency, hour, weekday, keep, format, include, enabled, created_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(kind, target_id) DO UPDATE SET frequency=excluded.frequency, hour=excluded.hour,
		weekday=excluded.weekday, keep=excluded.keep, format=excluded.format, include=excluded.include, enabled=excluded.enabled`,
		NewID(), b.Kind, b.TargetID, b.Frequency, b.Hour, b.Weekday, b.Keep, b.Format, include, b.Enabled, now())
	return err
}

func (s *Store) DeleteBackupSchedule(ctx context.Context, id string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM backup_schedules WHERE id=?`, id)
	return err
}

func (s *Store) SetBackupLastRun(ctx context.Context, id string, at int64) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE backup_schedules SET last_run=? WHERE id=?`, at, id)
	return err
}

// DeleteBackupSchedulesFor removes schedules of a deleted website or database.
func (s *Store) DeleteBackupSchedulesFor(ctx context.Context, kind, targetID string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM backup_schedules WHERE kind=? AND target_id=?`, kind, targetID)
	return err
}

// Snapshot writes a consistent copy of the database to path (which must not exist).
func (s *Store) Snapshot(ctx context.Context, path string) error {
	_, err := s.DB.ExecContext(ctx, `VACUUM INTO ?`, path)
	return err
}
