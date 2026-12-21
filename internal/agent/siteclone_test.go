package agent

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"os/exec"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/kitepanel/kitepanel/internal/spec"
)

func TestReplaceReaderAcrossReads(t *testing.T) {
	old, repl := "DEFINER=`kp_a`@", "DEFINER=`kp_bbbb`@"
	src := strings.Repeat("x", 70000) + old + "middle" + old + strings.Repeat("y", 65530) + old
	for name, r := range map[string]io.Reader{"whole": strings.NewReader(src), "one byte": iotest.OneByteReader(strings.NewReader(src))} {
		got, err := io.ReadAll(newReplaceReader(r, []byte(old), []byte(repl)))
		if err != nil {
			t.Fatal(name, err)
		}
		if want := strings.ReplaceAll(src, old, repl); string(got) != want {
			t.Fatalf("%s: %d bytes, want %d; replaced %d", name, len(got), len(want), bytes.Count(got, []byte(repl)))
		}
	}
}

func TestRewriteWPConfig(t *testing.T) {
	cfg := `<?php
define( 'DB_NAME', 'shop' );
define("DB_USER", "shop");
define( 'DB_PASSWORD', 'o\'ld"pass' );
define( 'DB_HOST', 'localhost' );
define( 'WP_HOME', 'https://www.example.com' );
define( 'WP_SITEURL', 'https://example.com/wp' );
`
	if got := wpDefine(cfg, "DB_NAME"); got != "shop" {
		t.Fatalf("DB_NAME = %q", got)
	}
	d := spec.CloneDB{To: spec.Database{Name: "shop_copy", User: "shop_copy", Password: "Abcdefgh1234!x"}}
	out := rewriteWPConfig(cfg, d, "example.com", "staging.example.com")
	for _, want := range []string{"define( 'DB_NAME', 'shop_copy' )", "define( 'DB_USER', 'shop_copy' )", "define( 'DB_PASSWORD', 'Abcdefgh1234!x' )",
		"'https://staging.example.com'", "'https://staging.example.com/wp'", "define( 'DB_HOST', 'localhost' )"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	if strings.Contains(out, "o\\'ld") {
		t.Error("old password kept")
	}
}

func TestURLPairsAndEnv(t *testing.T) {
	p := urlPairs("example.com", "https://staging.example.com")
	if p["http://www.example.com"] != "https://staging.example.com" || p[`https:\/\/example.com`] != `https:\/\/staging.example.com` {
		t.Fatalf("pairs %v", p)
	}
	env := "APP_URL=https://example.com\nDB_DATABASE=shop\n# DB_PASSWORD=x\nDB_PASSWORD=\"old\"\n"
	if envValue(env, "DB_DATABASE") != "shop" || envValue(env, "DB_PASSWORD") != "old" {
		t.Fatal("envValue")
	}
	out := setEnvLines(env, [][2]string{{"APP_URL", "https://s.example.com"}, {"DB_PASSWORD", envQuote("n$w")}, {"NEW", "1"}})
	want := "APP_URL=https://s.example.com\nDB_DATABASE=shop\n# DB_PASSWORD=x\nDB_PASSWORD=\"n\\$w\"\nNEW=1\n"
	if out != want {
		t.Fatalf("got %q", out)
	}
}

// TestWPReplaceSerialized runs the replace functions in PHP, when it is installed.
func TestWPReplaceSerialized(t *testing.T) {
	php, err := exec.LookPath("php")
	if err != nil {
		t.Skip("php not installed")
	}
	pairs, _ := json.Marshal(urlPairs("example.com", "https://staging.example.com"))
	script := "<?php\n" + wpReplaceFuncs + `
$pairs = json_decode(base64_decode('` + base64.StdEncoding.EncodeToString(pairs) + `'), true);
$in = serialize(['home' => 'https://example.com/shop', 'n' => [1, 'http://www.example.com'], 'o' => (object) ['u' => 'https://example.com']]);
$out = kp_fix($in, $pairs);
$u = unserialize($out);
echo json_encode([$u['home'], $u['n'][1], $u['o']->u, kp_fix('{"u":"https:\/\/example.com\/a"}', $pairs), kp_fix('see http://example.com', $pairs),
    kp_fix(serialize('https://example.com'), $pairs), kp_fix('b:0;', $pairs)]);
`
	c := exec.Command(php, "-n")
	c.Stdin = strings.NewReader(script)
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	var got []string
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("%s", out)
	}
	want := []string{"https://staging.example.com/shop", "https://staging.example.com", "https://example.com", `{"u":"https:\/\/staging.example.com\/a"}`,
		"see https://staging.example.com", `s:27:"https://staging.example.com";`, "b:0;"}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%d: got %q, want %q", i, got[i], want[i])
		}
	}
}

func TestWPReplaceScriptParses(t *testing.T) {
	php, err := exec.LookPath("php")
	if err != nil {
		t.Skip("php not installed")
	}
	for name, src := range map[string]string{"replace": wpReplacePHP, "sso": pmaSSOPHP, "signon": pmaSignonPHP, "roundcube": renderRCConfig("abcdefghijklmnopqrstuvwx")} {
		c := exec.Command(php, "-n", "-l")
		c.Stdin = strings.NewReader(src)
		if out, err := c.CombinedOutput(); err != nil {
			t.Errorf("%s: %v: %s", name, err, out)
		}
	}
}
