package store

import (
	"cmp"
	"context"
	"database/sql"
	"slices"
)

// Notification is one entry of the top bar's list: an alert or a task that ended.
type Notification struct {
	ID    string `json:"id"`
	At    int64  `json:"at"`
	Alert *Alert `json:"alert,omitempty"`
	Job   *Job   `json:"job,omitempty"`
}

// Notifications returns the newest alerts and ended tasks since a time, newest first.
// allowSites != nil restricts both to those websites; allAlerts lifts that for alerts.
func (s *Store) Notifications(ctx context.Context, allowSites []string, allAlerts bool, since int64, limit int) ([]Notification, error) {
	out := []Notification{}
	ids := idsJSON(allowSites)
	rows, err := s.DB.QueryContext(ctx, `SELECT `+alertCols+` FROM alerts
		WHERE COALESCE(resolved_at, created_at) >= ? AND (? OR site_id IN (SELECT value FROM json_each(?)))
		ORDER BY COALESCE(resolved_at, created_at) DESC LIMIT ?`, since, allAlerts || allowSites == nil, ids, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		a, err := scanAlert(rows)
		if err != nil {
			return nil, err
		}
		at := a.CreatedAt
		if a.ResolvedAt != nil {
			at = *a.ResolvedAt
		}
		out = append(out, Notification{ID: a.ID, At: at, Alert: a})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Automatic tasks (cron, scheduled backups) are only worth a notice when they fail.
	jobs, err := s.DB.QueryContext(ctx, `SELECT id, server_id, site_id, user_id, action, params, status, error, created_at, finished_at FROM jobs
		WHERE finished_at >= ? AND status IN ('success','failed') AND (user_id IS NOT NULL OR status='failed' OR error<>'')
		AND (? OR site_id IN (SELECT value FROM json_each(?)))
		ORDER BY finished_at DESC LIMIT ?`, since, allowSites == nil, ids, limit)
	if err != nil {
		return nil, err
	}
	defer jobs.Close()
	for jobs.Next() {
		j := &Job{}
		var site, user sql.NullString
		var fin int64
		if err := jobs.Scan(&j.ID, &j.ServerID, &site, &user, &j.Action, &j.Params, &j.Status, &j.Error, &j.CreatedAt, &fin); err != nil {
			return nil, err
		}
		if site.Valid {
			j.SiteID = &site.String
		}
		if user.Valid {
			j.UserID = &user.String
		}
		j.FinishedAt = &fin
		out = append(out, Notification{ID: j.ID, At: fin, Job: j})
	}
	if err := jobs.Err(); err != nil {
		return nil, err
	}
	slices.SortStableFunc(out, func(a, b Notification) int { return cmp.Compare(b.At, a.At) })
	return out[:min(len(out), limit)], nil
}

// NotificationsSeen is the time up to which the user has seen the notifications.
func (s *Store) NotificationsSeen(ctx context.Context, userID string) (at int64, err error) {
	err = s.DB.QueryRowContext(ctx, `SELECT MAX(notifications_seen_at, created_at) FROM users WHERE id=?`, userID).Scan(&at)
	return at, notFound(err)
}

// SeeNotifications marks everything up to a time as seen; it never goes back.
func (s *Store) SeeNotifications(ctx context.Context, userID string, at int64) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE users SET notifications_seen_at=MAX(notifications_seen_at, ?) WHERE id=?`, min(at, now()), userID)
	return err
}
