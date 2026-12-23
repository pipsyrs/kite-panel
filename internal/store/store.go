// Package store is the SQLite persistence layer of the controller.
package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed migrations/*.sql
var migrations embed.FS

var ErrNotFound = errors.New("not found")

type Store struct {
	DB *sql.DB
	// OnAudit, when set, is called after each audit entry is written (live log views).
	OnAudit func()
}

func Open(dataDir string) (*Store, error) {
	dsn := "file:" + filepath.Join(dataDir, "kitepanel.db") +
		"?_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // SQLite: one writer avoids SQLITE_BUSY under load
	s := &Store{DB: db}
	if err := s.migrate(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.DB.Close() }

// ErrMigration means the database could not be brought to this version. Nothing was changed.
var ErrMigration = errors.New("database update failed")

func (s *Store) migrate(ctx context.Context) error {
	if _, err := s.DB.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (name TEXT PRIMARY KEY)`); err != nil {
		return err
	}
	files, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		return err
	}
	sort.Strings(files)
	var pending []string
	for _, f := range files {
		var n int
		if err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations WHERE name=?`, f).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			pending = append(pending, f)
		}
	}
	if len(pending) == 0 {
		return nil
	}
	if err := s.runMigrations(ctx, migrations, pending); err != nil {
		return fmt.Errorf("%w: %w", ErrMigration, err)
	}
	return nil
}

// noFKMarker lets a migration rebuild a table: SQLite's DROP TABLE would otherwise
// cascade into referencing rows. Foreign keys are re-checked before commit.
const noFKMarker = "-- kitepanel:no-foreign-keys"

// runMigrations applies all files or none, so the previous version can go on when one fails.
func (s *Store) runMigrations(ctx context.Context, from fs.FS, files []string) error {
	bodies := make([]string, len(files))
	noFK := false
	for i, f := range files {
		b, err := fs.ReadFile(from, f)
		if err != nil {
			return err
		}
		bodies[i] = string(b)
		noFK = noFK || strings.HasPrefix(bodies[i], noFKMarker)
	}
	if noFK {
		// Only one connection exists (SetMaxOpenConns(1)), so the pragma applies to the tx below.
		if _, err := s.DB.ExecContext(ctx, `PRAGMA foreign_keys=OFF`); err != nil {
			return err
		}
		defer s.DB.ExecContext(context.WithoutCancel(ctx), `PRAGMA foreign_keys=ON`)
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for i, f := range files {
		if _, err := tx.ExecContext(ctx, bodies[i]); err != nil {
			return fmt.Errorf("migration %s: %w", f, err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations(name) VALUES(?)`, f); err != nil {
			return err
		}
	}
	if noFK {
		rows, err := tx.QueryContext(ctx, `PRAGMA foreign_key_check`)
		if err != nil {
			return err
		}
		bad := rows.Next()
		rows.Close()
		if bad {
			return errors.New("foreign key check failed")
		}
	}
	return tx.Commit()
}

func now() int64 { return time.Now().Unix() }

// NewID returns a UUIDv7: random, but sorted by creation time.
func NewID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	ms := uint64(time.Now().UnixMilli())
	b[0], b[1], b[2], b[3], b[4], b[5] = byte(ms>>40), byte(ms>>32), byte(ms>>24), byte(ms>>16), byte(ms>>8), byte(ms)
	b[6] = b[6]&0x0f | 0x70
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

var idRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// SysUserFor names a new website's Linux user from its id ("kp" + 12 random hex digits).
func SysUserFor(id string) string { return "kp" + id[len(id)-12:] }

// ValidID reports whether s looks like a record id.
func ValidID(s string) bool { return idRe.MatchString(s) }

func notFound(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}
