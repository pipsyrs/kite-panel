package agent

import (
	"bytes"
	"path"
	"regexp"
	"strings"
)

// What the malware scanner looks for. A "~" in a pattern is dropped when the agent starts: without
// it this program would contain the very texts it searches for and report itself.

// malRulesVersion is part of the scan cache: change it with the rules, so every file is read again.
const malRulesVersion = "1"

func plain(s string) string { return strings.ReplaceAll(s, "~", "") }

func plainAll(l ...string) [][]byte {
	out := make([][]byte, len(l))
	for i, s := range l {
		out[i] = []byte(plain(s))
	}
	return out
}

type malRule struct {
	id, name, level string
	any             [][]byte       // one of these (lower case for scripts), a cheap first look
	re              *regexp.Regexp // and this, if set
}

const reqVar = `\$(?:_(?:GET|POST|REQUEST|COOKIE|FILES|SERVER)|HTTP_(?:GET|POST)_VARS)\b`

var phpRules = []malRule{
	{"php-exec-input", "Web shell: runs what a visitor sends", "high", plainAll("$_", "$http_"),
		regexp.MustCompile(plain(`(?i)(?:^|[^>:\w$])(?:ev~al|ass~ert|sys~tem|pass~thru|shell_~exec|ex~ec|po~pen|proc_~open|pcntl_~exec)\s*\(\s*(?:@?\s*(?:base64_decode|stripslashes|gzinflate|str_rot13|urldecode|rawurldecode|trim|hex2bin|strrev)\s*\(\s*)*@?`) + reqVar)},
	{"php-call-input", "Web shell: calls a function named by a visitor", "high", plainAll("$_"),
		regexp.MustCompile(`\$_(?:GET|POST|REQUEST|COOKIE)\s*(?:\[[^\]\n]{1,40}\]|\{[^}\n]{1,40}\})\s*\(`)},
	{"php-callback-input", "Web shell: calls a function named by a visitor", "high", plainAll("$_"),
		regexp.MustCompile(plain(`(?i)(?:\b(?:create_~function|call_user_func(?:_array)?|register_shutdown_function)\s*\(\s*@?` + reqVar +
			`|\barray_map\s*\(\s*@?` + reqVar + `\s*\[[^\]\n]{1,40}\]\s*,|\b(?:array_filter|usort|uasort|uksort)\s*\([^;\n()]{1,80},\s*@?` + reqVar + `)`))},
	{"php-regex-exec", "Web shell: code in a regular expression", "high", plainAll("preg_replace"),
		regexp.MustCompile(`(?i)preg_replace\s*\(\s*['"][^'"\n]{0,200}[/#~|][a-df-z]*e[a-z]*['"]\s*,[^;\n]{0,120}` + reqVar)},
	{"php-packed", "Hidden code: packed several times", "high", plainAll("ev~al", "ass~ert"),
		regexp.MustCompile(plain(`(?i)\b(?:ev~al|ass~ert)\s*\(\s*(?:@?\s*(?:gzinflate|gzuncompress|gzdecode|base64_decode|str_rot13|strrev|rawurldecode|convert_uudecode)\s*\(\s*){2,}`))},
	{"php-encoded", "Hidden code: encoded and then run", "medium", plainAll("ev~al", "ass~ert"),
		regexp.MustCompile(plain(`(?i)\b(?:ev~al|ass~ert)\s*\(\s*@?\s*(?:gzinflate|gzuncompress|gzdecode|base64_decode|str_rot13|strrev|convert_uudecode)\s*\(`))},
}

// Names well-known web shells carry, together with a way to run commands.
var phpShellNames = plainAll("c99~shell", "r57~shell", "files~man", "b37~4k", "weev~ely", "indox~ploit", "p0wn~y", "alfa~ team", "wso~ shell", "madspot~shell", "web shell by~ ", "priv8~ shell")

var phpRunners = regexp.MustCompile(plain(`(?i)\b(?:ev~al|ass~ert|sys~tem|pass~thru|shell_~exec|po~pen|proc_~open)\s*\(`))

// A connection to the outside, a shell, and a way to start it.
var phpSockets, phpShells = plainAll("fsock~open(", "socket_~create(", "stream_socket_~client("), plainAll("/bin/~sh", "/bin/~bash", "cmd.~exe")

var phpOpen = regexp.MustCompile(`(?i)<\?(?:php\b|=)`)

// In binary files the short tag turns up by chance.
var phpLongTag = regexp.MustCompile(`(?i)<\?php[\s/(]`)

type elfRule struct {
	id, name string
	all      [][]byte // every one of these
	any      [][]byte // and one of these, if set
}

var elfRules = []elfRule{
	{"miner-xmrig", "Crypto miner (XMRig)", plainAll("xm~rig"), plainAll("stra~tum+", "donate.v2.xm~rig", "crypto~night", "random~x")},
	{"miner-pool", "Crypto miner", plainAll("stra~tum+tcp"), plainAll("mining.sub~mit", "mining.sub~scribe", "mining.auth~orize")},
	{"kinsing", "Kinsing malware", plainAll("kdevtmp~fsi"), nil},
	{"kinsing", "Kinsing malware", plainAll("main.getMiner~Pid", "main.min~RunCheck"), nil},
	{"mirai", "Mirai botnet", nil, plainAll("/bin/busybox MIR~AI", "MIR~AI: applet not found", "/bin/busybox EC~CHI")},
	{"tsunami", "Tsunami botnet", nil, plainAll(":TSU~NAMI <target>", "NOTICE %s :Kait~en wa goraku")},
	{"gafgyt", "Gafgyt botnet", nil, plainAll("HO~LD Flooding", "JU~NK Flooding", "gay~fgt")},
	{"xorddos", "XorDDoS trojan", nil, plainAll("BB2FA36~AAA9541F0")},
	{"bpfdoor", "BPFDoor backdoor", nil, plainAll("[-] Spawn shell ~failed.")},
	{"rootkit", "Rootkit", nil, plainAll("diamor~phine_init", "diamor~phine_secret", "rept~ile_init", "jyn~x2", "azaz~el.so", "libprocess~hider", "suterusu~_")},
}

type textRule struct {
	id, name, level string
	re              *regexp.Regexp
}

// Commands that have no business in a cron job, service or login script.
var persistRules = []textRule{
	{"reverse-shell", "Reverse shell", "high", regexp.MustCompile(plain(`(?:/dev/~(?:tcp|udp)/[\w.$-]+/|\bnc(?:at)?\s[^\n]{0,80}\s-e\s*/bin/)`))},
	{"decode-run", "Runs hidden commands", "high", regexp.MustCompile(plain(`base64\s+(?:-d|-D|--decode)[^\n]{0~,60}\|\s*(?:sudo\s+)?(?:/bin/)?(?:ba|da|z)?sh\b`))},
	{"download-run-ip", "Downloads and runs a program", "high", regexp.MustCompile(plain(`\b(?:curl|wget)\b[^\n|;]{0,200}(?:https?://)?(?:\d{1,3}\.){3}\d{1,3}[^\n]{0~,200}\|\s*(?:sudo\s+)?(?:/bin/)?(?:ba|da|z)?sh\b`))},
	{"download-run", "Downloads and runs a script", "medium", regexp.MustCompile(plain(`\b(?:curl|wget)\b[^\n|;]{0,300}\|~\s*(?:sudo\s+)?(?:/bin/)?(?:ba|da|z)?sh\b`))},
	{"miner-config", "Crypto miner settings", "high", regexp.MustCompile(plain(`stra~tum\+(?:tcp|ssl|tls)://`))},
}

var eicar = []byte(plain(`X5O!P%@AP[4\PZX54(P^)7CC)7}$EIC~AR-STANDARD-ANTIVIRUS-TEST-FILE!$H+H*`))

// Names malware runs under.
var badProcesses = map[string]bool{plain("kdevtmp~fsi"): true, plain("kin~sing"): true, plain("xm~rig"): true, plain("xm~rig-notls"): true, plain("mine~rd"): true, plain("cpumi~ner"): true}

var scriptExts = map[string]bool{".php": true, ".php3": true, ".php4": true, ".php5": true, ".php7": true, ".php8": true, ".phtml": true, ".phar": true, ".pht": true, ".inc": true, ".module": true}

var imageExts = map[string]bool{".jpg": true, ".jpeg": true, ".png": true, ".gif": true, ".ico": true, ".webp": true, ".svg": true, ".bmp": true, ".avif": true, ".woff": true, ".woff2": true, ".ttf": true}

var uploadDirRe = regexp.MustCompile(`/(?:uploads|storage/app/public|public/(?:storage|upload))/`)

func persistPath(p string) bool {
	for _, d := range []string{"/etc/cron", "/var/spool/cron/", "/etc/systemd/system/", "/run/systemd/system/", "/usr/local/lib/systemd/", "/lib/systemd/system/", "/usr/lib/systemd/system/", "/etc/init.d/", "/etc/profile", "/etc/rc", "/etc/update-motd.d/"} {
		if strings.HasPrefix(p, d) {
			return true
		}
	}
	switch path.Base(p) {
	case ".bashrc", ".bash_profile", ".bash_login", ".profile", ".zshrc", "bash.bashrc":
		return true
	}
	return strings.Contains(p, "/.config/systemd/user/")
}

func tempPath(p string) bool {
	return strings.HasPrefix(p, "/tmp/") || strings.HasPrefix(p, "/var/tmp/") || strings.HasPrefix(p, "/dev/shm/")
}

type malHit struct{ id, name, level, detail string }

func containsAny(b []byte, l [][]byte) bool {
	for _, x := range l {
		if bytes.Contains(b, x) {
			return true
		}
	}
	return false
}

// excerpt is the matching line around a hit, short and printable.
func excerpt(b []byte, at []int) string {
	from, to := max(0, at[0]-20), min(len(b), at[1]+80)
	if i := bytes.LastIndexByte(b[from:at[0]], '\n'); i >= 0 {
		from += i + 1
	}
	if i := bytes.IndexByte(b[at[1]:to], '\n'); i >= 0 {
		to = at[1] + i
	}
	s := strings.Map(func(r rune) rune {
		if r < 32 || r == 127 || r == 0xfffd {
			return ' '
		}
		return r
	}, string(b[from:to]))
	return strings.TrimSpace(clipTo(s, 200))
}

func clipTo(s string, n int) string {
	if len(s) > n {
		return strings.ToValidUTF8(s[:n], "") + "…"
	}
	return s
}

var (
	phpInputVar = regexp.MustCompile(`(?i)\$(\w{1,60})\s*=\s*@?\(?\s*(?:@?(?:base64_decode|stripslashes|trim|urldecode|rawurldecode|hex2bin|str_rot13|strrev|gzinflate)\s*\(\s*)*` + `\$_(?:GET|POST|REQUEST|COOKIE)\b`)
	phpRunsVar  = regexp.MustCompile(plain(`(?i)(?:^|[^>:\w$])(?:ev~al|ass~ert|sys~tem|pass~thru|shell_~exec|ex~ec|po~pen|proc_~open)\s*\(\s*@?\s*\$(\w{1,60})\b`))
)

// inputRun finds a variable that is filled by a visitor and then run as a command or code.
func inputRun(b []byte) []int {
	from := map[string]int{}
	for _, m := range phpInputVar.FindAllSubmatchIndex(b, 200) {
		if n := string(b[m[2]:m[3]]); from[n] == 0 {
			from[n] = m[1]
		}
	}
	if len(from) == 0 {
		return nil
	}
	for _, m := range phpRunsVar.FindAllSubmatchIndex(b, 200) {
		// Close together: in a long file the same name is often another variable.
		if at := from[string(b[m[2]:m[3]])]; at > 0 && m[0] >= at && m[0]-at < 1500 {
			return m[:2]
		}
	}
	return nil
}

// checkPHP looks at a file with PHP code. p decides how unusual the place is.
func checkPHP(p string, b []byte) *malHit {
	low := bytes.ToLower(b)
	var mid *malHit
	for _, r := range phpRules {
		if !containsAny(low, r.any) {
			continue
		}
		if at := r.re.FindIndex(b); at != nil {
			h := &malHit{r.id, r.name, r.level, excerpt(b, at)}
			if r.level == "high" {
				return h
			}
			mid = h
		}
	}
	runs := phpRunners.Match(b)
	if runs && containsAny(low, phpShellNames) {
		return &malHit{"php-shell-name", "Web shell with a known name", "high", ""}
	}
	if runs && containsAny(low, phpSockets) && containsAny(low, phpShells) {
		return &malHit{"php-reverse-shell", "Reverse shell", "high", ""}
	}
	if at := inputRun(b); at != nil {
		return &malHit{"php-exec-input", "Web shell: runs what a visitor sends", "high", excerpt(b, at)}
	}
	if imageExts[strings.ToLower(path.Ext(p))] {
		if runs {
			return &malHit{"php-in-image", "PHP code hidden in an image", "high", ""}
		}
		return &malHit{"php-in-image", "PHP code hidden in an image", "medium", ""}
	}
	if mid != nil {
		return mid
	}
	// An empty index.php that hides the listing is normal there.
	if scriptExts[strings.ToLower(path.Ext(p))] && uploadDirRe.MatchString(p) && len(bytes.TrimSpace(b)) > 120 {
		return &malHit{"php-in-uploads", "PHP file in an upload folder", "medium", ""}
	}
	return nil
}

func checkELF(p string, b []byte) *malHit {
	for _, r := range elfRules {
		ok := len(r.any) == 0 || containsAny(b, r.any)
		for _, x := range r.all {
			ok = ok && bytes.Contains(b, x)
		}
		if ok {
			return &malHit{r.id, r.name, "high", ""}
		}
	}
	if tempPath(p) {
		return &malHit{"elf-in-temp", "Program in a temporary folder", "medium", ""}
	}
	if uploadDirRe.MatchString(p) {
		return &malHit{"elf-in-uploads", "Program in an upload folder", "medium", ""}
	}
	return nil
}

func checkText(b []byte) *malHit {
	for _, r := range persistRules {
		if at := r.re.FindIndex(b); at != nil {
			return &malHit{r.id, r.name, r.level, excerpt(b, at)}
		}
	}
	return nil
}
