package agent

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/kitepanel/kitepanel/internal/secure"
	"github.com/kitepanel/kitepanel/internal/spec"
)

// A backup holds what the database's owner put in it, and loading it runs that: a CHECK constraint
// calls its function for every row, and under "SET ROLE" that function can go back to the
// superuser. So a dump is loaded in a session that has the owner's rights and no more, also when
// the owner's password is not known.

const restoreTemp = "kp_tmp_" // prefix of what exists only during a restore

func tempName() string { return restoreTemp + strings.ToLower(rand.Text()[:16]) }

// tempPassword passes the usual password rules of a database server.
func tempPassword() string { return "kP1-" + secure.Token(24) }

// importAsOwner loads a dump with the rights of a database's owner, without the owner's password.
func (e *Executor) importAsOwner(ctx context.Context, b spec.BackupJob, r io.Reader, name string) error {
	if b.Engine == "postgresql" {
		return e.importPostgresAsOwner(ctx, b, r, name)
	}
	return e.importMySQLAsOwner(ctx, b, r, name)
}

// importPostgresAsOwner signs in as a new role that is only a member of the owner and acts as the
// owner from the start, so "RESET ROLE" leads nowhere.
func (e *Executor) importPostgresAsOwner(ctx context.Context, b spec.BackupJob, r io.Reader, name string) error {
	out, err := dbQuery(ctx, b.Engine, "SHOW port")
	port, perr := strconv.Atoi(strings.TrimSpace(out))
	if err != nil || perr != nil {
		return errors.New("cannot reach the database server")
	}
	l := dbLogin{Engine: b.Engine, Name: b.DBName, User: tempName(), Password: tempPassword(), Port: port}
	var extra []string
	if strings.HasSuffix(name, ".dump") {
		list, rest, cleanup, err := e.adminExtensions(ctx, b, r)
		if err != nil {
			return err
		}
		defer cleanup()
		if r = rest; list != "" {
			extra = []string{"-L", list}
		}
	}
	client, args := dbClient(b.Engine)
	defer func() {
		cctx, cancel := cleanupContext(ctx)
		defer cancel()
		_ = e.sqlExec(cctx, client, args, []string{fmt.Sprintf(`DROP ROLE IF EXISTS "%s";`, l.User)})
	}()
	if err := e.sqlExec(ctx, client, args, postgresStandIn(l, b.DBUser, time.Now().Add(24*time.Hour))); err != nil {
		return err
	}
	return e.importOwned(ctx, l, r, name, extra...)
}

// postgresStandIn creates the role; it stops working by itself if the agent dies before the end.
func postgresStandIn(l dbLogin, owner string, until time.Time) []string {
	return []string{
		fmt.Sprintf(`CREATE ROLE "%s" LOGIN PASSWORD '%s' VALID UNTIL '%s' IN ROLE "%s";`, l.User, l.Password, until.UTC().Format(time.RFC3339), owner),
		fmt.Sprintf(`ALTER ROLE "%s" SET role = '%s';`, l.User, owner),
	}
}

var tocExtensionRe = regexp.MustCompile(`^\d+; \d+ \d+ (?:EXTENSION - |COMMENT - EXTENSION )([A-Za-z0-9_-]{1,63})(?: |$)`)

// adminExtensions creates the extensions of a dump that only a superuser can (PostGIS, say) and
// returns a table of contents without them ("" when there are none), and the dump from its start.
func (e *Executor) adminExtensions(ctx context.Context, b spec.BackupJob, r io.Reader) (list string, rest io.Reader, cleanup func(), err error) {
	cleanup = func() {}
	cred, err := importCred()
	if err != nil {
		return "", nil, cleanup, err
	}
	var head, toc bytes.Buffer // pg_restore reads no further than the table of contents
	c := exec.CommandContext(ctx, "pg_restore", "-l")
	c.Env = []string{"PATH=/usr/local/bin:/usr/bin:/bin", "LC_ALL=C.UTF-8"}
	c.SysProcAttr = &syscall.SysProcAttr{Credential: cred}
	c.Stdin, c.Stdout = io.TeeReader(r, &head), &toc
	if c.Run() != nil {
		return "", nil, cleanup, errors.New("the backup is not a valid PostgreSQL dump")
	}
	rest = io.MultiReader(&head, r)
	lines := strings.Split(toc.String(), "\n")
	var names []string
	for _, l := range lines {
		if m := tocExtensionRe.FindStringSubmatch(l); m != nil {
			names = append(names, "'"+m[1]+"'")
		}
	}
	if len(names) == 0 {
		return "", rest, cleanup, nil
	}
	out, err := dbQuery(ctx, b.Engine, "SELECT DISTINCT name FROM pg_available_extension_versions WHERE superuser AND NOT trusted AND name IN ("+strings.Join(names, ",")+")")
	admin := strings.Fields(out)
	if err != nil || len(admin) == 0 { // the owner may create the others
		return "", rest, cleanup, nil
	}
	sql := []string{fmt.Sprintf(`\connect "%s"`, b.DBName)}
	own := map[string]bool{}
	for _, x := range admin {
		own[x] = true
		sql = append(sql, fmt.Sprintf(`CREATE EXTENSION IF NOT EXISTS "%s";`, x))
	}
	// The database is new: these are the extensions' own tables, whose added rows the dump has.
	sql = append(sql, fmt.Sprintf(`GRANT INSERT ON ALL TABLES IN SCHEMA public TO "%s";`, b.DBUser))
	client, args := dbClient(b.Engine)
	if err := e.sqlExec(ctx, client, args, sql); err != nil {
		return "", nil, cleanup, errors.New("could not create the database's extensions")
	}
	f, err := os.CreateTemp("", "kp-toc-")
	if err != nil {
		return "", nil, cleanup, err
	}
	cleanup = func() { _ = os.Remove(f.Name()) }
	for _, l := range lines {
		if m := tocExtensionRe.FindStringSubmatch(l); m == nil || !own[m[1]] {
			_, _ = f.WriteString(l + "\n")
		}
	}
	if cred != nil {
		err = f.Chown(int(cred.Uid), int(cred.Gid))
	}
	return f.Name(), rest, cleanup, errors.Join(err, f.Close())
}

// importMySQLAsOwner lends the owner a new password for the import: objects in the dump must
// belong to this login, and MySQL has no roles that could stand in for it.
func (e *Executor) importMySQLAsOwner(ctx context.Context, b spec.BackupJob, r io.Reader, name string) (err error) {
	was, err := e.captureDBUser(ctx, spec.FullDB{Engine: b.Engine, Name: b.DBName, User: b.DBUser})
	if err != nil {
		return errors.New("could not read the login " + b.DBUser + ": reset its password in Databases first")
	}
	back, err := loginSQL("ALTER", *was, mysqlIsMariaDB(ctx))
	if err != nil {
		return err
	}
	l := dbLogin{Engine: b.Engine, Name: b.DBName, User: b.DBUser, Password: tempPassword()}
	client, args := dbClient(b.Engine)
	defer func() {
		cctx, cancel := cleanupContext(ctx)
		defer cancel()
		if berr := e.sqlExec(cctx, client, args, []string{back}); berr != nil {
			err = errors.Join(err, errors.New("the password of "+b.DBUser+" could not be put back: reset it in Databases"))
		}
	}()
	if err := e.sqlExec(ctx, client, args, dbStatements(spec.ActionDBPassword, spec.Database{Engine: b.Engine, Name: b.DBName, User: b.DBUser, Password: l.Password})); err != nil {
		return err
	}
	return e.importOwned(ctx, l, r, name)
}

// replacePostgres loads a dump into a new database; the old one is kept under another name until
// that worked, and comes back untouched when it did not.
func (e *Executor) replacePostgres(ctx context.Context, b spec.BackupJob, r io.Reader, name string, load loadFunc) error {
	client, args := dbClient(b.Engine)
	old := tempName()
	setAside := []string{
		fmt.Sprintf(`ALTER DATABASE "%s" WITH ALLOW_CONNECTIONS false;`, b.DBName),
		fmt.Sprintf(`DO $$ BEGIN PERFORM pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = '%s'; END $$;`, b.DBName),
		fmt.Sprintf(`ALTER DATABASE "%s" RENAME TO "%s";`, b.DBName, old),
	}
	allow := fmt.Sprintf(`ALTER DATABASE "%s" WITH ALLOW_CONNECTIONS true;`, b.DBName)
	if err := e.sqlExec(ctx, client, args, setAside); err != nil {
		cctx, cancel := cleanupContext(ctx)
		defer cancel()
		_ = e.sqlExec(cctx, client, args, []string{allow})
		return errors.New("the database is in use and could not be replaced: nothing was changed")
	}
	err := e.emptyDatabase(ctx, b)
	if err == nil {
		err = load(ctx, r, name)
	}
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Minute) // also after a stopped job
	defer cancel()
	if err == nil {
		if derr := e.sqlExec(cctx, client, args, []string{fmt.Sprintf(`DROP DATABASE "%s" WITH (FORCE);`, old)}); derr != nil {
			e.Log("the previous contents are still there as the database " + old + ": delete it by hand")
		}
		return nil
	}
	e.Log("putting the previous contents back")
	if e.sqlExec(cctx, client, args, []string{
		fmt.Sprintf(`DROP DATABASE IF EXISTS "%s" WITH (FORCE);`, b.DBName),
		fmt.Sprintf(`ALTER DATABASE "%s" RENAME TO "%s";`, old, b.DBName), allow,
	}) != nil {
		return errors.New("the import failed and the previous contents could not be put back: they are in the database " + old)
	}
	return errors.New("the import failed, so the previous contents were put back; see the log above")
}
