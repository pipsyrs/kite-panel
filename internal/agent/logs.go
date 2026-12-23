package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/kitepanel/kitepanel/internal/catalog"
	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
)

// Log queries. Every source is chosen from a fixed list (never a path from the panel)
// and read newest-first with a byte cursor ("before") for paging.

const (
	maxLogLimit = 1000
	maxLineLen  = 16 << 10 // above what nginx accepts in a request line, so requests show whole
	maxScan     = 32 << 20 // bytes examined per query
	// maxPageBytes ends a page early: visitors choose how long a log line is, and an answer
	// must stay below protocol.MaxMessage.
	maxPageBytes = 4 << 20
)

// LogQuery is the input of every log.* request.
type LogQuery struct {
	Domain  string `json:"domain,omitempty"`
	Log     string `json:"log,omitempty"`    // site: access | error | app | waf
	Source  string `json:"source,omitempty"` // system / software source id
	App     string `json:"app,omitempty"`
	Version string `json:"version,omitempty"`
	Limit   int    `json:"limit,omitempty"`
	Before  int64  `json:"before,omitempty"` // file offset (files) or unix µs (journal) to page back from
	Since   int64  `json:"since,omitempty"`  // unix seconds
	Query   string `json:"q,omitempty"`      // case-insensitive substring
	IP      string `json:"ip,omitempty"`
	Status  string `json:"status,omitempty"` // 404, 4xx, success, failed …
	Method  string `json:"method,omitempty"`
	Level   string `json:"level,omitempty"`
}

// LogEntry is one parsed line; fields not known for a source stay empty.
type LogEntry struct {
	Time    int64  `json:"time,omitempty"` // unix seconds
	Level   string `json:"level,omitempty"`
	IP      string `json:"ip,omitempty"`
	Method  string `json:"method,omitempty"`
	Path    string `json:"path,omitempty"`
	Status  int    `json:"status,omitempty"`
	Bytes   int64  `json:"bytes,omitempty"`
	Referer string `json:"referer,omitempty"`
	UA      string `json:"ua,omitempty"`
	User    string `json:"user,omitempty"`
	Result  string `json:"result,omitempty"` // ssh: success | failed; waf: rule
	Rule    string `json:"rule,omitempty"`   // waf: id of the custom or region rule
	Auth    string `json:"auth,omitempty"`   // ssh method
	Host    string `json:"host,omitempty"`
	Unit    string `json:"unit,omitempty"`
	Message string `json:"message,omitempty"`
	Raw     string `json:"raw,omitempty"`
}

type LogPage struct {
	Entries []LogEntry `json:"entries"`
	Before  int64      `json:"before"` // pass back to load older entries; 0 = nothing older
	Source  string     `json:"source,omitempty"`
	size    int        // encoded bytes of the entries
}

// add appends an entry; it returns false once the page is full.
func (p *LogPage) add(e LogEntry, limit int) bool {
	p.Entries = append(p.Entries, e)
	p.size += jsonSize(e)
	return len(p.Entries) < limit && p.size < maxPageBytes
}

// jsonSize is the encoded size of v: "<" and control characters grow to six bytes.
func jsonSize(v any) int {
	b, _ := json.Marshal(v)
	return len(b)
}

func (q *LogQuery) normalize() {
	if q.Limit <= 0 {
		q.Limit = 200
	}
	q.Limit = min(q.Limit, maxLogLimit)
	q.Query = strings.ToLower(strings.TrimSpace(q.Query))
	if len(q.Query) > 200 {
		q.Query = q.Query[:200]
	}
	q.Method = strings.ToUpper(strings.TrimSpace(q.Method))
}

// scanBack calls fn for each line before offset `before` (0 = end of file), newest first.
// It returns the offset to continue from (0 when the start of the file was reached).
func scanBack(path string, before int64, fn func(line []byte, off int64) bool) (int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return 0, err
	}
	end := st.Size()
	if before > 0 && before < end {
		end = before
	}
	pos, scanned := end, int64(0)
	var rest []byte
	for pos > 0 {
		n := min(int64(64*1024), pos)
		pos -= n
		chunk := make([]byte, n)
		if _, err := f.ReadAt(chunk, pos); err != nil && !errors.Is(err, io.EOF) {
			return 0, err
		}
		data := append(chunk, rest...)
		for {
			i := bytes.LastIndexByte(data, '\n')
			if i < 0 {
				break
			}
			line, off := data[i+1:], pos+int64(i)+1
			data = data[:i]
			if len(line) > 0 && !fn(line, off) {
				return off, nil
			}
		}
		rest = data
		scanned += n
		if scanned >= maxScan {
			return pos + int64(len(rest)), nil
		}
	}
	if len(rest) > 0 {
		fn(rest, 0)
	}
	return 0, nil
}

func clip(s string) string {
	if len(s) > maxLineLen {
		return s[:maxLineLen] + "…"
	}
	return s
}

var (
	accessRe = regexp.MustCompile(`^(\S+) \S+ (\S+) \[([^\]]+)\] "([^"]*)" (\d{3}) (\d+|-) "([^"]*)" "([^"]*)"`)
	errorRe  = regexp.MustCompile(`^(\d{4}/\d{2}/\d{2} \d{2}:\d{2}:\d{2}) \[(\w+)\] \d+#\d+: (?:\*\d+ )?(.*)$`)
	clientRe = regexp.MustCompile(`, client: ([0-9a-fA-F.:]+)`)
)

func parseAccess(line string) (LogEntry, bool) {
	m := accessRe.FindStringSubmatch(line)
	if m == nil {
		return LogEntry{Raw: clip(line)}, false
	}
	e := LogEntry{IP: m[1], Referer: clip(m[7]), UA: clip(m[8])}
	if m[2] != "-" {
		e.User = m[2]
	}
	if t, err := time.Parse("02/Jan/2006:15:04:05 -0700", m[3]); err == nil {
		e.Time = t.Unix()
	}
	if parts := strings.SplitN(m[4], " ", 3); len(parts) >= 2 {
		e.Method, e.Path = parts[0], clip(parts[1])
	} else {
		e.Path = clip(m[4])
	}
	e.Status, _ = strconv.Atoi(m[5])
	e.Bytes, _ = strconv.ParseInt(m[6], 10, 64)
	return e, true
}

func parseNginxError(line string) LogEntry {
	m := errorRe.FindStringSubmatch(line)
	if m == nil {
		return LogEntry{Message: clip(line)}
	}
	e := LogEntry{Level: m[2], Message: clip(m[3])}
	if t, err := time.ParseInLocation("2006/01/02 15:04:05", m[1], time.Local); err == nil {
		e.Time = t.Unix()
	}
	if c := clientRe.FindStringSubmatch(m[3]); c != nil {
		e.IP = c[1]
	}
	return e
}

// statusMatch accepts "404", "4xx" or "" (any).
func statusMatch(want string, got int) bool {
	if want == "" {
		return true
	}
	if len(want) == 3 && strings.HasSuffix(want, "xx") {
		return got/100 == int(want[0]-'0')
	}
	n, err := strconv.Atoi(want)
	return err == nil && n == got
}

func (q *LogQuery) textMatch(line []byte) bool {
	return q.Query == "" || bytes.Contains(bytes.ToLower(line), []byte(q.Query))
}

// siteLogQuery reads a website's access, error, app or WAF log.
func (r *RPC) siteLogQuery(_ context.Context, req protocol.Request) (any, error) {
	var q LogQuery
	if err := params(req, &q); err != nil {
		return nil, err
	}
	q.normalize()
	d := spec.NormalizeDomain(q.Domain)
	if !spec.ValidDomain(d) {
		return nil, userErr("invalid domain")
	}
	switch q.Log {
	case "access", "error", "app", "waf":
	default:
		return nil, userErr("invalid log")
	}
	return readSiteLog(DefaultSitePaths(d).LogDir+"/"+q.Log+".log", q)
}

// readSiteLog returns one page of a website log, newest first.
func readSiteLog(path string, q LogQuery) (any, error) {
	page, older := LogPage{Entries: []LogEntry{}}, false
	next, err := scanBack(path, q.Before, func(line []byte, off int64) bool {
		if !q.textMatch(line) {
			return true
		}
		var e LogEntry
		switch q.Log {
		case "access":
			e, _ = parseAccess(string(line))
			if (q.IP != "" && e.IP != q.IP) || !statusMatch(q.Status, e.Status) || (q.Method != "" && e.Method != q.Method) {
				return true
			}
		case "error":
			e = parseNginxError(string(line))
			if (q.IP != "" && e.IP != q.IP) || (q.Level != "" && e.Level != q.Level) {
				return true
			}
		case "waf":
			e = parseWAFLine(line)
			if (q.IP != "" && e.IP != q.IP) || (q.Status != "" && e.Result != q.Status) {
				return true
			}
		default:
			e = LogEntry{Message: clip(string(line))}
		}
		if q.Since > 0 && e.Time > 0 && e.Time < q.Since {
			older = true
			return false
		}
		return page.add(e, q.Limit)
	})
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if older {
		next = 0 // everything before this is older too: no further page
	}
	page.Before = next
	return page, nil
}

// WAF log lines are JSON written by nginx (log_format kp_waf).
func parseWAFLine(line []byte) LogEntry {
	var w struct {
		T    float64 `json:"t"`
		IP   string  `json:"ip"`
		Host string  `json:"host"`
		M    string  `json:"m"`
		U    string  `json:"u"`
		S    int     `json:"s"`
		R    string  `json:"r"`
		ID   string  `json:"id"`
		UA   string  `json:"ua"`
	}
	if json.Unmarshal(line, &w) != nil {
		return LogEntry{Raw: clip(string(line))}
	}
	return LogEntry{Time: int64(w.T), IP: w.IP, Host: w.Host, Method: w.M, Path: clip(w.U), Status: w.S, Result: w.R, Rule: w.ID, UA: clip(w.UA)}
}

// --- journald ---

type journalSel struct {
	Units  []string
	Idents []string
	Kernel bool
}

// journal queries journald newest-first; Before is a unix-µs timestamp cursor.
func journal(ctx context.Context, sel journalSel, q LogQuery, grep string, keep func(*LogEntry) bool) (LogPage, error) {
	args := []string{"--no-pager", "-o", "json", "-r", "-n", strconv.Itoa(q.Limit * 3)}
	for _, u := range sel.Units {
		args = append(args, "-u", u)
	}
	for _, t := range sel.Idents {
		args = append(args, "-t", t)
	}
	if sel.Kernel {
		args = append(args, "-k")
	}
	if q.Before > 0 {
		args = append(args, "--until", "@"+strconv.FormatFloat(float64(q.Before-1)/1e6, 'f', 6, 64))
	}
	if q.Since > 0 {
		args = append(args, "--since", "@"+strconv.FormatInt(q.Since, 10))
	}
	if p, ok := priorities[q.Level]; ok {
		args = append(args, "-p", p)
	}
	if grep != "" {
		args = append(args, "--grep", grep)
	} else if q.Query != "" {
		args = append(args, "--case-sensitive=false", "--grep", regexp.QuoteMeta(q.Query))
	}
	out, err := exec.CommandContext(ctx, "journalctl", args...).Output()
	if errors.Is(err, exec.ErrNotFound) {
		return LogPage{}, userErr("journald is not available on this server")
	}
	// journalctl exits non-zero when nothing matches; that is just an empty page.
	page := LogPage{Entries: []LogEntry{}}
	var last int64
	full := false
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		var j map[string]any
		if json.Unmarshal(sc.Bytes(), &j) != nil {
			continue
		}
		msg, _ := j["MESSAGE"].(string)
		us, _ := strconv.ParseInt(str(j["__REALTIME_TIMESTAMP"]), 10, 64)
		last = us
		e := LogEntry{Time: us / 1e6, Message: clip(msg), Unit: str(j["SYSLOG_IDENTIFIER"]), Level: prioName[str(j["PRIORITY"])]}
		if keep != nil && !keep(&e) {
			continue
		}
		if !page.add(e, q.Limit) {
			full = true
			break
		}
	}
	if full || sc.Err() == nil && last > 0 && countLines(out) >= q.Limit*3 {
		page.Before = last
	}
	return page, nil
}

func countLines(b []byte) int { return bytes.Count(b, []byte{'\n'}) }

func str(v any) string {
	s, _ := v.(string)
	return s
}

var priorities = map[string]string{"emerg": "0", "alert": "0..1", "crit": "0..2", "error": "0..3", "warning": "0..4", "notice": "0..5", "info": "0..6"}
var prioName = map[string]string{"0": "emerg", "1": "alert", "2": "crit", "3": "error", "4": "warning", "5": "notice", "6": "info", "7": "debug"}

// --- SSH logins ---

var sshRe = regexp.MustCompile(`^(Accepted|Failed) (\S+) for (invalid user )?(\S+) from (\S+) port (\d+)`)

func (r *RPC) sshLog(ctx context.Context, req protocol.Request) (any, error) {
	var q LogQuery
	if err := params(req, &q); err != nil {
		return nil, err
	}
	q.normalize()
	if r.DryRun && os.Geteuid() != 0 {
		return sampleSSH(q), nil
	}
	keep := func(e *LogEntry) bool {
		m := sshRe.FindStringSubmatch(e.Message)
		if m == nil {
			return false
		}
		e.Result = map[string]string{"Accepted": "success", "Failed": "failed"}[m[1]]
		e.Auth, e.User, e.IP = m[2], m[4], m[5]
		if m[3] != "" {
			e.Auth += " (invalid user)"
		}
		if (q.Status != "" && q.Status != e.Result) || (q.IP != "" && q.IP != e.IP) {
			return false
		}
		return q.Query == "" || strings.Contains(strings.ToLower(e.Message), q.Query)
	}
	q2 := q
	q2.Query = ""
	return journal(ctx, journalSel{Idents: []string{"sshd", "sshd-session"}}, q2, "^(Accepted|Failed) ", keep)
}

// sampleSSH gives the dev (dry-run, non-root) agent something to show.
func sampleSSH(q LogQuery) LogPage {
	now := time.Now().Unix()
	all := []LogEntry{
		{Time: now - 120, Result: "failed", Auth: "password (invalid user)", User: "admin", IP: "203.0.113.7"},
		{Time: now - 300, Result: "success", Auth: "publickey", User: "root", IP: "198.51.100.20"},
		{Time: now - 900, Result: "failed", Auth: "password", User: "root", IP: "203.0.113.7"},
		{Time: now - 3600, Result: "failed", Auth: "password (invalid user)", User: "oracle", IP: "192.0.2.55"},
	}
	page := LogPage{Entries: []LogEntry{}, Source: "sample"}
	for _, e := range all {
		e.Message = map[string]string{"success": "Accepted ", "failed": "Failed "}[e.Result] + e.Auth + " for " + e.User + " from " + e.IP
		if (q.Status == "" || q.Status == e.Result) && (q.IP == "" || q.IP == e.IP) {
			page.Entries = append(page.Entries, e)
		}
	}
	return page
}

// --- system and software logs ---

// LogSource is a log the panel may read: a file or a journald selection.
type LogSource struct {
	ID     string   `json:"id"`
	Label  string   `json:"label"`
	Path   string   `json:"path,omitempty"`
	Units  []string `json:"units,omitempty"`
	Idents []string `json:"-"`
	Kernel bool     `json:"-"`
}

var systemSources = []LogSource{
	{ID: "journal", Label: "System journal (all)"},
	{ID: "kitepanel", Label: "KitePanel services", Units: []string{"kitepanel", "kite-agent"}},
	{ID: "syslog", Label: "Syslog", Path: "/var/log/syslog"},
	{ID: "auth", Label: "Authentication (auth.log)", Path: "/var/log/auth.log"},
	{ID: "auth-journal", Label: "Authentication (journal)", Idents: []string{"sshd", "sshd-session", "sudo", "su", "systemd-logind", "login"}},
	{ID: "kernel", Label: "Kernel", Kernel: true},
	{ID: "cron", Label: "Cron daemon", Units: []string{"cron"}},
	{ID: "dpkg", Label: "Package changes (dpkg)", Path: "/var/log/dpkg.log"},
	{ID: "apt", Label: "APT history", Path: "/var/log/apt/history.log"},
	{ID: "unattended", Label: "Unattended upgrades", Path: "/var/log/unattended-upgrades/unattended-upgrades.log"},
	{ID: "ufw", Label: "Firewall (UFW)", Path: "/var/log/ufw.log"},
	{ID: "fail2ban", Label: "Fail2ban", Path: "/var/log/fail2ban.log"},
}

// softwareSources lists each app's logs; {version} is expanded. Apps with a systemd
// service also get their journal.
var softwareSources = map[string][]LogSource{
	"nginx":         {{ID: "error", Label: "Error log", Path: "/var/log/nginx/error.log"}, {ID: "access", Label: "Access log (default server)", Path: "/var/log/nginx/access.log"}},
	"apache":        {{ID: "error", Label: "Error log", Path: "/var/log/apache2/error.log"}, {ID: "access", Label: "Access log", Path: "/var/log/apache2/access.log"}},
	"openlitespeed": {{ID: "error", Label: "Error log", Path: "/usr/local/lsws/logs/error.log"}},
	"php":           {{ID: "fpm", Label: "PHP-FPM log", Path: "/var/log/php{version}-fpm.log"}},
	"mariadb":       {{ID: "error", Label: "Error log", Path: "/var/log/mysql/error.log"}},
	"mysql":         {{ID: "error", Label: "Error log", Path: "/var/log/mysql/error.log"}},
	"postgresql":    {{ID: "main", Label: "Server log", Path: "/var/log/postgresql/postgresql-{version}-main.log"}},
	"redis":         {{ID: "server", Label: "Server log", Path: "/var/log/redis/redis-server.log"}},
	"supervisor":    {{ID: "main", Label: "Supervisor log", Path: "/var/log/supervisor/supervisord.log"}},
	"certbot":       {{ID: "main", Label: "Certbot log", Path: "/var/log/letsencrypt/letsencrypt.log"}},
	"fail2ban":      {{ID: "main", Label: "Fail2ban log", Path: "/var/log/fail2ban.log"}},
	"ufw":           {{ID: "main", Label: "Firewall log", Path: "/var/log/ufw.log"}},
}

func softwareSourceList(appID, version string) ([]LogSource, error) {
	app := catalog.Default.App(appID)
	if app == nil || app.Validate(version, nil) != nil {
		return nil, userErr("unknown app or version")
	}
	env := catalog.Env{Version: version}
	var out []LogSource
	for _, s := range softwareSources[appID] {
		s.Path = env.Expand(s.Path)
		out = append(out, s)
	}
	if appID == spec.MailApp {
		return []LogSource{{ID: "service", Label: "Mail log (Postfix, Dovecot, OpenDKIM)", Units: []string{"postfix", "postfix@-", "dovecot", "opendkim"}}}, nil
	}
	if app.Service != "" {
		if unit := env.Expand(app.Service); serviceRe.MatchString(unit) {
			out = append(out, LogSource{ID: "service", Label: "Service journal (" + unit + ")", Units: []string{unit}})
		}
	}
	return out, nil
}

// available marks which sources exist on this host.
func available(list []LogSource) []map[string]any {
	out := []map[string]any{}
	for _, s := range list {
		ok := s.Path == "" || fileExists(s.Path)
		out = append(out, map[string]any{"id": s.ID, "label": s.Label, "path": s.Path, "available": ok})
	}
	return out
}

func (r *RPC) systemSources(context.Context, protocol.Request) (any, error) {
	return available(systemSources), nil
}

func (r *RPC) softwareSources(_ context.Context, req protocol.Request) (any, error) {
	var q LogQuery
	if err := params(req, &q); err != nil {
		return nil, err
	}
	list, err := softwareSourceList(q.App, q.Version)
	if err != nil {
		return nil, err
	}
	return available(list), nil
}

func (r *RPC) systemLog(ctx context.Context, req protocol.Request) (any, error) {
	var q LogQuery
	if err := params(req, &q); err != nil {
		return nil, err
	}
	q.normalize()
	for _, s := range systemSources {
		if s.ID == q.Source {
			return readSource(ctx, s, q)
		}
	}
	return nil, userErr("unknown log source")
}

func (r *RPC) softwareLog(ctx context.Context, req protocol.Request) (any, error) {
	var q LogQuery
	if err := params(req, &q); err != nil {
		return nil, err
	}
	q.normalize()
	list, err := softwareSourceList(q.App, q.Version)
	if err != nil {
		return nil, err
	}
	for _, s := range list {
		if s.ID == q.Source {
			return readSource(ctx, s, q)
		}
	}
	return nil, userErr("unknown log source")
}

func readSource(ctx context.Context, s LogSource, q LogQuery) (any, error) {
	if s.Path == "" {
		p, err := journal(ctx, journalSel{Units: s.Units, Idents: s.Idents, Kernel: s.Kernel}, q, "", nil)
		p.Source = s.ID
		return p, err
	}
	page := LogPage{Entries: []LogEntry{}, Source: s.ID}
	next, err := scanBack(s.Path, q.Before, func(line []byte, _ int64) bool {
		if !q.textMatch(line) {
			return true
		}
		return page.add(LogEntry{Message: clip(string(line))}, q.Limit)
	})
	if err != nil {
		if os.IsNotExist(err) {
			return page, nil
		}
		if os.IsPermission(err) {
			return nil, userErr("permission denied reading " + s.Path)
		}
		return nil, err
	}
	page.Before = next
	return page, nil
}
