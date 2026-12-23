package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
)

var ErrConflict = errors.New("already exists")

type InstalledApp struct {
	ID      string `json:"id"`
	Version string `json:"version"`
	Status  string `json:"status,omitempty"`
	Port    int    `json:"port,omitempty"`
}

type Server struct {
	ID           string         `json:"id"`
	Name         string         `json:"name"`
	SecretHash   string         `json:"-"`
	Hostname     string         `json:"hostname"`
	OS           string         `json:"os"`
	OSVersion    string         `json:"os_version"`
	Arch         string         `json:"arch"`
	AgentVersion string         `json:"agent_version"`
	IP           string         `json:"ip"`
	CPUs         int            `json:"cpus"`
	MemTotal     int64          `json:"mem_total"`
	Apps         []InstalledApp `json:"apps"`
	LastSeenAt   *int64         `json:"last_seen_at"`
	CreatedAt    int64          `json:"created_at"`
	Online       bool           `json:"online"`
	Enrolled     bool           `json:"enrolled"`
}

const serverCols = `id, name, secret_hash, hostname, os, os_version, arch, agent_version, ip, cpus, mem_total, apps, last_seen_at, created_at`

func scanServer(row interface{ Scan(...any) error }) (*Server, error) {
	sv := &Server{}
	var seen sql.NullInt64
	var apps string
	err := row.Scan(&sv.ID, &sv.Name, &sv.SecretHash, &sv.Hostname, &sv.OS, &sv.OSVersion, &sv.Arch, &sv.AgentVersion, &sv.IP, &sv.CPUs, &sv.MemTotal, &apps, &seen, &sv.CreatedAt)
	if err != nil {
		return nil, notFound(err)
	}
	if seen.Valid {
		sv.LastSeenAt = &seen.Int64
	}
	sv.Enrolled = sv.SecretHash != ""
	if json.Unmarshal([]byte(apps), &sv.Apps) != nil || sv.Apps == nil {
		sv.Apps = []InstalledApp{}
	}
	return sv, nil
}

// ListServers returns all servers, or only ids in allow when allow is non-nil.
func (s *Store) ListServers(ctx context.Context, allow []string) ([]*Server, error) {
	q := `SELECT ` + serverCols + ` FROM servers`
	args := []any{}
	if allow != nil {
		if len(allow) == 0 {
			return []*Server{}, nil
		}
		q += ` WHERE id IN (?` + strings.Repeat(",?", len(allow)-1) + `)`
		for _, id := range allow {
			args = append(args, id)
		}
	}
	rows, err := s.DB.QueryContext(ctx, q+` ORDER BY name`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Server{}
	for rows.Next() {
		sv, err := scanServer(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sv)
	}
	return out, rows.Err()
}

func (s *Store) ServerByID(ctx context.Context, id string) (*Server, error) {
	return scanServer(s.DB.QueryRowContext(ctx, `SELECT `+serverCols+` FROM servers WHERE id=?`, id))
}

func (s *Store) CreateServer(ctx context.Context, sv *Server) error {
	sv.ID = NewID()
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO servers(id, name, created_at) VALUES(?,?,?)`, sv.ID, sv.Name, now()); err != nil {
		return err
	}
	sv.CreatedAt = now()
	sv.Apps = []InstalledApp{}
	return nil
}

func (s *Store) SetServerSecret(ctx context.Context, id string, secretHash string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE servers SET secret_hash=? WHERE id=?`, secretHash, id)
	return err
}

type AgentInfo struct {
	Hostname, OS, OSVersion, Arch, AgentVersion, IP string
	CPUs                                            int
	MemTotal                                        int64
}

func (s *Store) UpdateServerInfo(ctx context.Context, id string, a AgentInfo) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE servers SET hostname=?, os=?, os_version=?, arch=?, agent_version=?, ip=?, cpus=?, mem_total=?, last_seen_at=? WHERE id=?`,
		a.Hostname, a.OS, a.OSVersion, a.Arch, a.AgentVersion, a.IP, a.CPUs, a.MemTotal, now(), id)
	return err
}

func (s *Store) SetServerApps(ctx context.Context, id string, apps []InstalledApp) error {
	b, _ := json.Marshal(apps)
	_, err := s.DB.ExecContext(ctx, `UPDATE servers SET apps=?, last_seen_at=? WHERE id=?`, string(b), now(), id)
	return err
}

func (s *Store) TouchServer(ctx context.Context, id string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE servers SET last_seen_at=? WHERE id=?`, now(), id)
	return err
}

// Enrollment tokens are single use and short lived.

func (s *Store) CreateEnrollToken(ctx context.Context, serverID string, tokenHash string, expiresAt int64) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM enroll_tokens WHERE server_id=?`, serverID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO enroll_tokens(token_hash, server_id, expires_at) VALUES(?,?,?)`, tokenHash, serverID, expiresAt); err != nil {
		return err
	}
	return tx.Commit()
}

// ConsumeEnrollToken deletes the token and returns its server id.
func (s *Store) ConsumeEnrollToken(ctx context.Context, tokenHash string) (string, error) {
	var id string
	err := s.DB.QueryRowContext(ctx, `DELETE FROM enroll_tokens WHERE token_hash=? AND expires_at>? RETURNING server_id`, tokenHash, now()).Scan(&id)
	return id, notFound(err)
}

// ServerBySecretHash finds an enrolled server by its agent secret (agents enrolled before UUID ids).
func (s *Store) ServerBySecretHash(ctx context.Context, hash string) (*Server, error) {
	if hash == "" {
		return nil, ErrNotFound
	}
	return scanServer(s.DB.QueryRowContext(ctx, `SELECT `+serverCols+` FROM servers WHERE secret_hash=?`, hash))
}

// LocalServer returns the host the panel manages (the first enrolled agent).
func (s *Store) LocalServer(ctx context.Context) (*Server, error) {
	return scanServer(s.DB.QueryRowContext(ctx, `SELECT `+serverCols+` FROM servers ORDER BY id LIMIT 1`))
}
