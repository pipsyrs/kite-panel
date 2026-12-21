package agent

import (
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

func TestMySQLSanitizer(t *testing.T) {
	big := strings.Repeat("x", 3<<20) // longer than one read piece
	in := "-- dump\n" +
		"SET @MYSQLDUMP_TEMP_LOG_BIN = @@SESSION.SQL_LOG_BIN;\n" +
		"SET @@SESSION.SQL_LOG_BIN= 0;\n" +
		"SET @@GLOBAL.GTID_PURGED=/*!80000 '+'*/ 'a:1-5,\n" +
		"b:1-3';\n" +
		"CREATE TABLE t (v text);\n" +
		"/*!50013 DEFINER=`old_user`@`%` SQL SECURITY DEFINER */\n" +
		"/*!50003 CREATE*/ /*!50017 DEFINER=`root`@`localhost`*/ /*!50003 TRIGGER x */;;\n" +
		"CREATE DEFINER='o'@'127.0.0.1' PROCEDURE p() SELECT 1;\n" +
		"INSERT INTO t VALUES ('" + big + "');\n" +
		"INSERT INTO t VALUES ('SET @@SESSION.SQL_LOG_BIN stays inside data');\n" +
		"SET @@SESSION.SQL_LOG_BIN = @MYSQLDUMP_TEMP_LOG_BIN;\n" +
		"-- end"
	for name, r := range map[string]io.Reader{"whole": strings.NewReader(in), "one byte": iotest.OneByteReader(strings.NewReader(in))} {
		out, err := io.ReadAll(newMySQLSanitizer(r))
		if err != nil {
			t.Fatal(name, err)
		}
		got := string(out)
		for _, gone := range []string{"GTID_PURGED", "b:1-3", "SET @MYSQLDUMP_TEMP_LOG_BIN", "SET @@SESSION.SQL_LOG_BIN= 0", "old_user", "`root`", "'o'@"} {
			if strings.Contains(got, gone) {
				t.Errorf("%s: %q kept", name, gone)
			}
		}
		for _, kept := range []string{"-- dump\n", "CREATE TABLE t (v text);\n", "/*!50013 DEFINER=CURRENT_USER SQL SECURITY DEFINER */", "/*!50017 DEFINER=CURRENT_USER*/",
			"CREATE DEFINER=CURRENT_USER PROCEDURE", big, "('SET @@SESSION.SQL_LOG_BIN stays inside data')", "-- end"} {
			if !strings.Contains(got, kept) {
				t.Errorf("%s: missing %.60q", name, kept)
			}
		}
	}
}

func TestDBClientAs(t *testing.T) {
	l := dbLogin{Engine: "postgresql", Name: "shop", User: "shop", Password: "Secret123456!", Port: 5433}
	name, args, env := dbClientAs(l, true)
	if name != "pg_restore" || !strings.Contains(strings.Join(args, " "), "-h 127.0.0.1 -p 5433 -U shop -d shop") || !strings.Contains(strings.Join(env, " "), "PGPASSWORD=Secret123456!") {
		t.Fatalf("%s %v %v", name, args, env)
	}
	if strings.Contains(strings.Join(args, " "), "Secret") {
		t.Fatal("password on the command line")
	}
	name, args, _ = dbClientAs(dbLogin{Engine: "mysql", Name: "shop", User: "shop", Password: "x"}, false)
	if !strings.HasSuffix(name, "mysql") && !strings.HasSuffix(name, "mariadb") || args[len(args)-1] != "shop" || !strings.Contains(strings.Join(args, " "), "--binary-mode") {
		t.Fatalf("%s %v", name, args)
	}
}
