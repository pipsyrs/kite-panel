package agent

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"

	"github.com/kitepanel/kitepanel/internal/spec"
)

// Restores, website copies and imports load a dump as the database's own login, from a client
// running as nobody: whatever the file holds (USE other_db, GRANT, psql's \! or \c) reaches
// only that database. Full server restores do not know the passwords: see importAsOwner.

// importCred is the user the clients run as; tests replace it.
var importCred = func() (*syscall.Credential, error) { return userCred("nobody") }

// dbLogin is the database a dump goes into, with the login that may write it.
type dbLogin struct {
	Engine, Name, User, Password string
	Port                         int
}

func loginOf(b spec.BackupJob) dbLogin {
	return dbLogin{Engine: b.Engine, Name: b.DBName, User: b.DBUser, Password: b.DBPassword, Port: b.DBPort}
}

func loginFor(d spec.Database, port int) dbLogin {
	return dbLogin{Engine: d.Engine, Name: d.Name, User: d.User, Password: d.Password, Port: port}
}

// dbClientAs builds the client command for a login; input is SQL, or pg_restore's format with
// custom set.
func dbClientAs(l dbLogin, custom bool) (string, []string, []string) {
	env := []string{"PATH=/usr/local/bin:/usr/bin:/bin", "LC_ALL=C.UTF-8", "HOME=/nonexistent"}
	if l.Engine == "mysql" {
		// Binary mode turns the client's own commands (\! and the like) off.
		return mysqlCLI(), []string{"--protocol=socket", "-u" + l.User, "--binary-mode", "--default-character-set=utf8mb4", l.Name},
			append(env, "MYSQL_PWD="+l.Password)
	}
	conn := []string{"-h", "127.0.0.1", "-p", strconv.Itoa(l.Port), "-U", l.User, "-d", l.Name}
	env = append(env, "PGPASSWORD="+l.Password, "PGCONNECT_TIMEOUT=10")
	if custom {
		return "pg_restore", append([]string{"--clean", "--if-exists", "--no-owner", "--no-privileges", "--single-transaction", "-w"}, conn...), env
	}
	return "psql", append([]string{"-X", "-q", "-v", "ON_ERROR_STOP=1", "--single-transaction", "-w"}, conn...), env
}

// checkLogin signs in once, so a wrong password is found before anything is changed.
func (e *Executor) checkLogin(ctx context.Context, l dbLogin) error {
	if e.DryRun {
		return nil
	}
	cred, err := importCred()
	if err != nil {
		return err
	}
	name, args, env := dbClientAs(l, false)
	if l.Engine == "mysql" {
		args = append(args[:len(args)-1], "-e", "SELECT 1", l.Name)
	} else {
		args = append(args, "-c", "SELECT 1")
	}
	if err := e.cmdInputAs(ctx, env, cred, nil, name, args...); err != nil {
		return errors.New("could not sign in to " + l.Name + " as " + l.User + ": if its password was changed outside the panel, reset it in Databases first")
	}
	return nil
}

// importOwned loads a dump (.sql, .sql.gz or PostgreSQL .dump, by name) as the database's login;
// extra are more options for the client.
func (e *Executor) importOwned(ctx context.Context, l dbLogin, r io.Reader, name string, extra ...string) error {
	if strings.HasSuffix(name, ".gz") {
		gz, err := gzip.NewReader(r)
		if err != nil {
			return errors.New("the backup is not a valid gzip file")
		}
		defer gz.Close()
		r = gz
	}
	custom := l.Engine == "postgresql" && strings.HasSuffix(name, ".dump")
	cmd, args, env := dbClientAs(l, custom)
	args = append(extra, args...)
	e.Log("$ " + cmd + " " + strings.Join(args, " ") + " < " + filepath.Base(name))
	if e.DryRun {
		return nil
	}
	if l.Engine == "mysql" {
		r = newMySQLSanitizer(skipSandboxLine(r))
	}
	cred, err := importCred()
	if err != nil {
		return err
	}
	pr, pw, err := os.Pipe()
	if err != nil {
		return err
	}
	copied := make(chan error, 1)
	go func() {
		_, err := io.Copy(pw, r)
		pw.Close()
		copied <- err
	}()
	err = e.cmdInputAs(ctx, env, cred, pr, cmd, args...)
	pr.Close() // a client that stopped early ends the copy
	cerr := <-copied
	if err != nil {
		return errors.New("restore failed; see the log above")
	}
	if cerr != nil {
		return errors.New("could not read the backup: " + cerr.Error())
	}
	return nil
}

// mysqlSanitizer makes a dump loadable without the superuser's rights: DEFINER clauses name
// the current login, and the statements dumps of replicated servers start with (GTID,
// binary log) are left out. Lines are read in pieces, so a huge line is never held whole.
type mysqlSanitizer struct {
	br        *bufio.Reader
	out       []byte
	lineStart bool
	skipping  bool
	err       error
}

func newMySQLSanitizer(r io.Reader) *mysqlSanitizer {
	return &mysqlSanitizer{br: bufio.NewReaderSize(r, 1<<20), lineStart: true}
}

var (
	definerRe    = regexp.MustCompile("(?i)DEFINER\\s*=\\s*(`[^`\n]{1,80}`|'[^'\n]{1,80}'|[A-Za-z0-9_.$-]{1,80})@(`[^`\n]{1,255}`|'[^'\n]{1,255}'|[A-Za-z0-9_.%:$-]{1,255})")
	skipPrefixes = [][]byte{[]byte("SET @@GLOBAL.GTID_PURGED"), []byte("SET @@SESSION.SQL_LOG_BIN"), []byte("SET @MYSQLDUMP_TEMP_LOG_BIN")}
)

func skippedStatement(line []byte) bool {
	line = bytes.TrimLeft(line, " \t")
	for _, p := range skipPrefixes {
		if len(line) >= len(p) && bytes.EqualFold(line[:len(p)], p) {
			return true
		}
	}
	return false
}

func (s *mysqlSanitizer) Read(p []byte) (int, error) {
	for len(s.out) == 0 {
		if s.err != nil {
			return 0, s.err
		}
		piece, err := s.br.ReadSlice('\n')
		if err != nil && err != bufio.ErrBufferFull {
			s.err = err
		}
		if len(piece) == 0 {
			continue
		}
		start, whole := s.lineStart, piece[len(piece)-1] == '\n'
		s.lineStart = whole
		if start && skippedStatement(piece) {
			s.skipping = true
		}
		if s.skipping {
			// Up to the end of the statement, which may go on over more lines.
			if whole && bytes.HasSuffix(bytes.TrimRight(piece, " \t\r\n"), []byte(";")) {
				s.skipping = false
			}
			continue
		}
		if bytes.Contains(piece, []byte("DEFINER")) || bytes.Contains(piece, []byte("definer")) {
			s.out = definerRe.ReplaceAll(piece, []byte("DEFINER=CURRENT_USER"))
		} else {
			s.out = append(s.out[:0:0], piece...) // ReadSlice reuses its buffer
		}
	}
	n := copy(p, s.out)
	s.out = s.out[n:]
	return n, nil
}
