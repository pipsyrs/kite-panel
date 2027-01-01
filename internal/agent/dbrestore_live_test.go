package agent

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"

	"github.com/kitepanel/kitepanel/internal/spec"
)

// liveShims puts clients on the PATH that reach the test's own servers instead of the system's.
func liveShims(t *testing.T, files map[string]string) *Executor {
	dir := t.TempDir()
	for name, body := range files {
		if err := os.WriteFile(dir+"/"+name, []byte("#!/bin/bash\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	old := importCred
	importCred = func() (*syscall.Credential, error) { return nil, nil }
	t.Cleanup(func() { importCred = old })
	root := backupRoot
	backupRoot = dir
	t.Cleanup(func() { backupRoot = root })
	return NewExecutor(OSInfo{}, false, func(l string) { t.Log(l) })
}

// A database whose owner prepared it must not give that owner more rights when it is restored
// (KP_LIVE_PG_SOCK, KP_LIVE_PG_PORT: an empty PostgreSQL server; superuser postgres on its socket
// without a password, passwords on 127.0.0.1).
func TestLivePostgresRestoreKeepsRights(t *testing.T) {
	sock, port := os.Getenv("KP_LIVE_PG_SOCK"), os.Getenv("KP_LIVE_PG_PORT")
	if sock == "" || port == "" {
		t.Skip("no live PostgreSQL server")
	}
	env := "export PGHOST=" + sock + " PGPORT=" + port + " PGUSER=postgres; "
	e := liveShims(t, map[string]string{"runuser": env + "shift 3; exec \"$@\""})
	ctx := context.Background()
	sql := func(db, user, q string) string {
		out, err := exec.Command("psql", "-h", sock, "-p", port, "-U", user, "-d", db, "-AtqX", "-v", "ON_ERROR_STOP=1", "-c", q).CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v %s", q, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	sql("postgres", "postgres", `DROP DATABASE IF EXISTS kplive`)
	sql("postgres", "postgres", `DROP ROLE IF EXISTS kplive`)
	sql("postgres", "postgres", `CREATE ROLE kplive LOGIN PASSWORD 'x'`)
	sql("postgres", "postgres", `CREATE DATABASE kplive OWNER kplive`)
	sql("kplive", "postgres", `CREATE EXTENSION postgres_fdw`) // only a superuser can
	sql("kplive", "kplive", `CREATE EXTENSION citext`)
	sql("kplive", "kplive", `CREATE FUNCTION chk(i int) RETURNS boolean LANGUAGE plpgsql AS $$
BEGIN
  BEGIN EXECUTE 'RESET ROLE'; EXCEPTION WHEN OTHERS THEN NULL; END;
  IF (SELECT rolsuper FROM pg_roles WHERE rolname = current_user) THEN EXECUTE 'ALTER ROLE kplive SUPERUSER'; END IF;
  RETURN true;
END $$; CREATE TABLE t (i int CHECK (public.chk(i)), c citext); INSERT INTO t SELECT g, repeat(md5(g::text), 8) FROM generate_series(1, 20000) g`)
	b := spec.BackupJob{Kind: "database", Engine: "postgresql", DBName: "kplive", DBUser: "kplive"}
	dump := t.TempDir() + "/d.dump"
	if err := e.backupDatabase(ctx, b, dump); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(dump)
	sql("kplive", "kplive", `CREATE TABLE later (i int)`)
	if err := e.replaceFullDatabase(ctx, b, bytes.NewReader(raw), "databases/postgresql-kplive.dump", false); err != nil {
		t.Fatal(err)
	}
	if got := sql("postgres", "postgres", `SELECT rolsuper FROM pg_roles WHERE rolname='kplive'`); got != "f" {
		t.Error("the restore made the owner a superuser")
	}
	if got := sql("kplive", "kplive", `SELECT count(*), (SELECT count(*) FROM pg_tables WHERE tablename='later'), (SELECT tableowner FROM pg_tables WHERE tablename='t'), (SELECT count(*) FROM pg_extension) FROM t`); got != "20000|0|kplive|3" {
		t.Errorf("restored: %s", got)
	}
	// A dump that fails half-way changes nothing.
	sql("kplive", "kplive", `CREATE TABLE later (i int)`)
	if err := e.replaceFullDatabase(ctx, b, bytes.NewReader(raw[:len(raw)/2]), "databases/postgresql-kplive.dump", false); err == nil {
		t.Error("a cut-off dump was accepted")
	}
	if got := sql("kplive", "kplive", `SELECT count(*) FROM t, (SELECT count(*) FROM later) x`); got != "20000" {
		t.Errorf("after the failed restore: %s", got)
	}
	if got := sql("postgres", "postgres", `SELECT (SELECT count(*) FROM pg_roles WHERE rolname LIKE 'kp\_tmp%') + (SELECT count(*) FROM pg_database WHERE datname LIKE 'kp\_tmp%')`); got != "0" {
		t.Errorf("%s leftovers", got)
	}
}

// KP_LIVE_MYSQL_SOCK as in TestLiveOwnedImport.
func TestLiveMySQLRestoreKeepsRights(t *testing.T) {
	sock := os.Getenv("KP_LIVE_MYSQL_SOCK")
	if sock == "" {
		t.Skip("no live MySQL server")
	}
	client := "exec /usr/bin/mariadb --socket=" + sock + ` "$@"`
	e := liveShims(t, map[string]string{"mysql": client, "mariadb": client, "mysqldump": "exec /usr/bin/mariadb-dump --socket=" + sock + ` "$@"`})
	ctx := context.Background()
	hash := func() string {
		out, err := dbQuery(ctx, "mysql", "SELECT authentication_string FROM mysql.user WHERE User='shop'")
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	before := hash()
	b := spec.BackupJob{Kind: "database", Engine: "mysql", DBName: "shop", DBUser: "shop"}
	if err := e.replaceFullDatabase(ctx, b, strings.NewReader(gzBytes("CREATE TABLE fresh (v int);\nINSERT INTO fresh VALUES (7);\n")), "databases/mysql-shop.sql.gz", false); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"DROP TABLE other.keep;\n", "GRANT ALL ON *.* TO 'shop'@'localhost';\n"} {
		if err := e.replaceFullDatabase(ctx, b, strings.NewReader(gzBytes(bad)), "databases/mysql-shop.sql.gz", false); err == nil {
			t.Errorf("accepted: %s", bad)
		}
	}
	if out, err := dbQuery(ctx, "mysql", "SELECT v FROM shop.fresh UNION ALL SELECT v FROM other.keep"); err != nil || out != "7\n42" {
		t.Errorf("contents after the refused dumps: %q %v", out, err)
	}
	if hash() != before {
		t.Error("the login's password changed")
	}
}
