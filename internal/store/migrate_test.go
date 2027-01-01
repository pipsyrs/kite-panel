package store

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"sort"
	"testing"
	"testing/fstest"
)

func schemaOf(t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.Query(`SELECT type || ' ' || name || ' ' || tbl_name FROM sqlite_master WHERE name NOT LIKE 'sqlite_%'
		UNION ALL SELECT m.name || '.' || c.name || ' ' || c.type || ' ' || c."notnull" || ' ' || COALESCE(c.dflt_value,'') FROM sqlite_master m, pragma_table_info(m.name) c WHERE m.type='table' ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

// partial makes a database as a version with only the first n migrations left it.
func partial(t *testing.T, dir string, n int) *Store {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "kitepanel.db")+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	s := &Store{DB: db}
	if _, err := db.Exec(`CREATE TABLE schema_migrations (name TEXT PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	files, _ := fs.Glob(migrations, "migrations/*.sql")
	sort.Strings(files)
	if err := s.runMigrations(context.Background(), migrations, files[:n]); err != nil {
		t.Fatal(n, err)
	}
	return s
}

// An update from any version ends with the same tables as a new install, and keeps the rows.
func TestUpgradeFromEveryVersion(t *testing.T) {
	fresh, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()
	want := schemaOf(t, fresh.DB)
	files, _ := fs.Glob(migrations, "migrations/*.sql")
	for n := 1; n < len(files); n++ {
		dir := t.TempDir()
		old := partial(t, dir, n)
		for _, q := range []string{
			`INSERT INTO users(id, username, password_hash, role, created_at) VALUES(1,'admin','x','owner',1700000000)`,
			`INSERT INTO servers(id, name, secret_hash, created_at) VALUES(1,'local','h',1700000000)`,
			`INSERT INTO settings(key, value) VALUES('panel_name','X')`,
		} {
			if _, err := old.DB.Exec(q); err != nil {
				t.Fatalf("after %d: %s: %v", n, q, err)
			}
		}
		if n > 1 {
			q := `INSERT INTO sites(id, domain, type, created_at) VALUES(7,'a.com','php',1700000000)`
			if n > 5 {
				q = `INSERT INTO sites(id, domain, type, sys_user, created_at) VALUES(7,'a.com','php','kp7',1700000000)`
			}
			if _, err := old.DB.Exec(q); err != nil {
				t.Fatalf("after %d: %v", n, err)
			}
		}
		old.Close()
		s, err := Open(dir)
		if err != nil {
			t.Fatalf("from %d migrations: %v", n, err)
		}
		if got := schemaOf(t, s.DB); !slices.Equal(got, want) {
			t.Errorf("from %d migrations the schema differs", n)
		}
		var users, sites, fk int
		_ = s.DB.QueryRow(`SELECT (SELECT COUNT(*) FROM users), (SELECT COUNT(*) FROM sites), (SELECT foreign_keys FROM pragma_foreign_keys)`).Scan(&users, &sites, &fk)
		if users != 1 || (n > 1 && sites != 1) || fk != 1 {
			t.Errorf("from %d migrations: users %d sites %d foreign keys %d", n, users, sites, fk)
		}
		s.Close()
	}
}

// When one of several migrations fails, the database is as the previous version left it.
func TestFailedUpgradeChangesNothing(t *testing.T) {
	files, _ := fs.Glob(migrations, "migrations/*.sql")
	s := partial(t, t.TempDir(), len(files))
	defer s.Close()
	before := schemaOf(t, s.DB)
	err := s.runMigrations(context.Background(), fstest.MapFS{
		"1.sql": {Data: []byte(noFKMarker + "\nCREATE TABLE good(id TEXT); DROP TABLE settings;")},
		"2.sql": {Data: []byte("CREATE TABLE users(id TEXT);")},
	}, []string{"1.sql", "2.sql"})
	if err == nil {
		t.Fatal("no error")
	}
	if !slices.Equal(before, schemaOf(t, s.DB)) {
		t.Fatal("the failed update left changes")
	}
	var n int
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&n)
	if n != len(files) {
		t.Fatal(n)
	}
}

func TestOpenReportsFailedUpgrade(t *testing.T) {
	dir := t.TempDir()
	files, _ := fs.Glob(migrations, "migrations/*.sql")
	s := partial(t, dir, len(files)-1)
	if _, err := s.DB.Exec(`ALTER TABLE users ADD COLUMN notifications_seen_at INTEGER`); err != nil { // in the way of the last one
		t.Fatal(err)
	}
	s.Close()
	if _, err := Open(dir); !errors.Is(err, ErrMigration) {
		t.Fatal(err)
	}
}
