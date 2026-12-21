package agent

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// Loads hostile dumps into real servers as the database's login (KP_LIVE_MYSQL_SOCK: a MariaDB
// socket with databases shop and other and a user shop; KP_LIVE_PG_PORT: PostgreSQL on 127.0.0.1
// with the same). The client runs as the test's user here; on servers it runs as nobody.
func TestLiveOwnedImport(t *testing.T) {
	sock, pgPort := os.Getenv("KP_LIVE_MYSQL_SOCK"), os.Getenv("KP_LIVE_PG_PORT")
	if sock == "" && pgPort == "" {
		t.Skip("no live database servers")
	}
	run := func(l dbLogin, custom bool, extraEnv []string, input string) (string, error) {
		name, args, env := dbClientAs(l, custom)
		if l.Engine == "mysql" {
			args = append([]string{"--socket=" + sock}, args...)
		}
		c := exec.Command(name, args...)
		c.Env = append(env, extraEnv...)
		var in = strings.NewReader(input)
		if l.Engine == "mysql" {
			c.Stdin = newMySQLSanitizer(in)
		} else {
			c.Stdin = in
		}
		out, err := c.CombinedOutput()
		return string(out), err
	}
	if sock != "" {
		l := dbLogin{Engine: "mysql", Name: "shop", User: "shop", Password: "Abcdefgh1234!x"}
		var env []string
		good := "DROP VIEW IF EXISTS vv;\nDROP TABLE IF EXISTS t;\nSET @@SESSION.SQL_LOG_BIN= 0;\nSET @@GLOBAL.GTID_PURGED=/*!80000 '+'*/ 'a:1-2,\nb:1-3';\n" +
			"CREATE TABLE t (v int);\nINSERT INTO t VALUES (1);\n" +
			"DELIMITER ;;\n/*!50003 CREATE*/ /*!50017 DEFINER=`root`@`localhost`*/ /*!50003 TRIGGER tr BEFORE INSERT ON t FOR EACH ROW SET NEW.v = NEW.v */;;\nDELIMITER ;\n" +
			"CREATE DEFINER=`someone`@`%` SQL SECURITY DEFINER VIEW vv AS SELECT v FROM t;\n"
		if out, err := run(l, false, env, good); err != nil {
			t.Fatalf("a normal dump: %v %s", err, out)
		}
		for name, bad := range map[string]string{
			"USE":            "USE other;\nDROP TABLE keep;\n",
			"qualified name": "DROP TABLE other.keep;\n",
			"grant":          "GRANT ALL ON *.* TO 'shop'@'localhost';\n",
			"shell":          "\\! touch " + t.TempDir() + "/pwned\n",
		} {
			out, err := run(l, false, env, bad)
			if name == "shell" {
				if _, serr := os.Stat(strings.TrimSpace(strings.TrimPrefix(bad, "\\! touch "))); serr == nil {
					t.Errorf("shell command ran")
				}
				continue
			}
			if err == nil {
				t.Errorf("%s: accepted: %s", name, out)
			}
		}
		c := exec.Command("mariadb", "-S", sock, "-uroot", "-N", "-e", "SELECT v FROM other.keep")
		if out, err := c.Output(); err != nil || strings.TrimSpace(string(out)) != "42" {
			t.Fatalf("other database changed: %q %v", out, err)
		}
	}
	if pgPort != "" {
		port := 0
		for _, ch := range pgPort {
			port = port*10 + int(ch-'0')
		}
		l := dbLogin{Engine: "postgresql", Name: "shop", User: "shop", Password: "Abcdefgh1234!x", Port: port}
		if out, err := run(l, false, nil, "DROP TABLE IF EXISTS t;\nCREATE TABLE t (v int);\nINSERT INTO t VALUES (1);\n"); err != nil {
			t.Fatalf("a normal dump: %v %s", err, out)
		}
		for name, bad := range map[string]string{
			"connect": "\\c other\nCREATE TABLE pwned (v int);\n",
			"role":    "SET ROLE postgres;\n",
			"super":   "ALTER ROLE shop SUPERUSER;\n",
		} {
			if out, err := run(l, false, nil, bad); err == nil {
				t.Errorf("%s: accepted: %s", name, out)
			}
		}
	}
}

// KP_LIVE_MYSQL_DUMP / KP_LIVE_PG_DUMP: dumps made with KitePanel's own backup commands.
func TestLiveRoundTrip(t *testing.T) {
	sock, my, pg := os.Getenv("KP_LIVE_MYSQL_SOCK"), os.Getenv("KP_LIVE_MYSQL_DUMP"), os.Getenv("KP_LIVE_PG_DUMP")
	if my == "" || pg == "" {
		t.Skip("no dumps")
	}
	f, _ := os.Open(my)
	defer f.Close()
	name, args, env := dbClientAs(dbLogin{Engine: "mysql", Name: "shop", User: "shop", Password: "Abcdefgh1234!x"}, false)
	c := exec.Command(name, append([]string{"--socket=" + sock}, args...)...)
	c.Env, c.Stdin = env, newMySQLSanitizer(skipSandboxLine(f))
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("mysql: %v %s", err, out)
	}
	g, _ := os.Open(pg)
	defer g.Close()
	name, args, env = dbClientAs(dbLogin{Engine: "postgresql", Name: "shop", User: "shop", Password: "Abcdefgh1234!x", Port: 55432}, true)
	c = exec.Command(name, args...)
	c.Env, c.Stdin = env, g
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("pg_restore: %v %s", err, out)
	}
}
