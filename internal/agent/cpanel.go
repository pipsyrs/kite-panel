package agent

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/crypto/ssh"

	"github.com/kitepanel/kitepanel/internal/offsite"
	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
)

// Migration from a cPanel server: read over SSH with cPanel's own commands. Nothing is changed
// there. Everything it answers is input from outside and checked before use.

const cpanelMaxAnswer = 16 << 20

type cpanelHost struct {
	login spec.CpanelLogin
	start startFunc
	close func()
}

// startFunc runs a script on the server and streams what it prints; wait returns how it ended.
type startFunc func(script, stdin string) (out io.Reader, wait func() error, err error)

func cpanelSSH(l spec.CpanelLogin) offsite.SFTPConfig {
	return offsite.SFTPConfig{Host: hostPort(l.Host, l.Port), User: l.User, Password: l.Password, PrivateKey: l.Key, HostKey: l.HostKey}
}

func hostPort(host string, port int) string {
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return host + ":" + strconv.Itoa(port)
}

func dialCpanel(ctx context.Context, l spec.CpanelLogin) (*cpanelHost, func(), error) {
	c, done, err := offsite.Dial(ctx, cpanelSSH(l))
	if err != nil {
		var hk offsite.ErrHostKey
		if errors.As(err, &hk) {
			return nil, nil, errors.New("the SSH host key of the cPanel server has changed: connect again and compare it")
		}
		return nil, nil, err
	}
	return &cpanelHost{login: l, start: overSSH(c), close: done}, done, nil
}

// shq quotes one word for sh.
func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func shqAll(l ...string) string {
	out := make([]string, len(l))
	for i, s := range l {
		out[i] = shq(s)
	}
	return strings.Join(out, " ")
}

// script is what runs a sh script on the server whatever the login's own shell is.
func script(s string) string {
	return "sh -c " + shq("PATH=$PATH:/usr/local/cpanel/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin; LC_ALL=C; export PATH LC_ALL; "+s)
}

// as makes a script run with the account's own rights: a folder its owner linked somewhere else
// must not be read as root.
func (h *cpanelHost) as(account, s string) string {
	if h.login.Root() {
		return "exec runuser -u " + shq(account) + " -- sh -c " + shq(s)
	}
	return s
}

func overSSH(c *ssh.Client) startFunc {
	return func(s, stdin string) (io.Reader, func() error, error) {
		x, err := c.NewSession()
		if err != nil {
			return nil, nil, errors.New("the cPanel server refused another session")
		}
		var stderr bytes.Buffer
		x.Stdin, x.Stderr = strings.NewReader(stdin), &limitBuf{b: &stderr, n: 8 << 10}
		out, err := x.StdoutPipe()
		if err == nil {
			err = x.Start(script(s))
		}
		if err != nil {
			x.Close()
			return nil, nil, errors.New("commands cannot be run on the cPanel server: is SSH access turned on for this user?")
		}
		return out, func() error {
			defer x.Close()
			err := x.Wait()
			var code *ssh.ExitError
			switch {
			case err == nil:
				return nil
			case errors.As(err, &code):
				return &remoteExit{code.ExitStatus(), clipTo(strings.Join(strings.Fields(strings.ToValidUTF8(stderr.String(), "")), " "), 400)}
			}
			return errors.New("the connection to the cPanel server was lost")
		}, nil
	}
}

type remoteExit struct {
	code int
	msg  string
}

func (e *remoteExit) Error() string {
	return cmp.Or(e.msg, "the command ended with code "+strconv.Itoa(e.code))
}

func (h *cpanelHost) run(s string) ([]byte, error) {
	out, wait, err := h.start(s, "")
	if err != nil {
		return nil, err
	}
	b, rerr := io.ReadAll(io.LimitReader(out, cpanelMaxAnswer))
	_, _ = io.Copy(io.Discard, out)
	return b, cmp.Or(wait(), rerr)
}

// uapi asks cPanel about one account.
func (h *cpanelHost) uapi(account, call string, out any) error {
	user := ""
	if h.login.Root() {
		user = " --user=" + shq(account)
	}
	b, err := h.run("uapi --output=json" + user + " " + call)
	if err != nil {
		return err
	}
	var r struct {
		Result struct {
			Status json.Number     `json:"status"`
			Errors []string        `json:"errors"`
			Data   json.RawMessage `json:"data"`
		} `json:"result"`
	}
	if json.Unmarshal(b, &r) != nil {
		return errors.New("cPanel gave an answer the panel cannot read")
	}
	if r.Result.Status != "1" {
		return errors.New(cmp.Or(clipTo(strings.Join(r.Result.Errors, "; "), 300), "cPanel refused "+call))
	}
	if json.Unmarshal(r.Result.Data, out) != nil {
		return errors.New("cPanel gave an answer the panel cannot read")
	}
	return nil
}

func (r *RPC) cpanel(ctx context.Context, req protocol.Request) (any, error) {
	var q struct {
		Op      string           `json:"op"` // hostkey | accounts | scan
		Login   spec.CpanelLogin `json:"login"`
		Account string           `json:"account"`
	}
	if err := params(req, &q); err != nil {
		return nil, err
	}
	if err := q.Login.Validate(); err != nil {
		return nil, userErr(err.Error())
	}
	if q.Op == "hostkey" {
		if r.DryRun {
			return map[string]string{"host_key": "SHA256:" + strings.Repeat("0", 43)}, nil
		}
		fp, err := offsite.HostKeyOf(ctx, cpanelSSH(q.Login))
		if err != nil {
			return nil, userErr(err.Error())
		}
		return map[string]string{"host_key": fp}, nil
	}
	if q.Login.HostKey == "" {
		return nil, userErr("confirm the server's host key first")
	}
	if q.Op == "scan" && (!spec.ValidCpanelUser(q.Account) || !q.Login.Root() && q.Login.User != q.Account) {
		return nil, userErr("invalid cPanel account")
	}
	if r.DryRun {
		return fakeCpanel(q.Op, q.Account), nil
	}
	h, done, err := dialCpanel(ctx, q.Login)
	if err != nil {
		return nil, userErr(err.Error())
	}
	defer done()
	var out any
	switch q.Op {
	case "accounts":
		out, err = h.accounts()
	case "scan":
		out, err = h.scan(q.Account)
	default:
		err = errors.New("unknown operation")
	}
	if ctx.Err() != nil {
		return nil, userErr("the cPanel server did not answer in time")
	}
	if err != nil {
		return nil, userErr(err.Error())
	}
	return out, nil
}

func fakeCpanel(op, account string) any {
	if op == "accounts" {
		return []spec.CpanelAccount{{User: "demo", Domain: "cpanel-demo.test", Disk: "120M"}}
	}
	return &spec.CpanelScan{Account: account, Manual: map[string]int{"mailboxes": 2, "cron_jobs": 1}, Domains: []spec.CpanelDomain{{Name: "cpanel-demo.test", Kind: "main", Dir: "/home/demo/public_html", PHP: "8.2",
		Databases: []spec.CpanelDB{{Name: "demo_wp", User: "demo_wp"}}}}}
}

func (h *cpanelHost) accounts() ([]spec.CpanelAccount, error) {
	if _, err := h.run("command -v uapi"); err != nil {
		var exit *remoteExit
		if errors.As(err, &exit) {
			return nil, errors.New("cPanel was not found on this server (or this user's shell is limited)")
		}
		return nil, err
	}
	if !h.login.Root() {
		var d cpanelDomains
		if err := h.uapi(h.login.User, "DomainInfo domains_data format=hash", &d); err != nil {
			return nil, err
		}
		return []spec.CpanelAccount{{User: h.login.User, Domain: spec.NormalizeDomain(d.Main.Domain)}}, nil
	}
	b, err := h.run("whmapi1 --output=json listaccts")
	if err != nil {
		return nil, err
	}
	var r struct {
		Data struct {
			Acct []struct {
				User      string      `json:"user"`
				Domain    string      `json:"domain"`
				Disk      string      `json:"diskused"`
				Suspended json.Number `json:"suspended"`
			} `json:"acct"`
		} `json:"data"`
	}
	if json.Unmarshal(b, &r) != nil {
		return nil, errors.New("WHM gave an answer the panel cannot read")
	}
	out := []spec.CpanelAccount{}
	for _, a := range r.Data.Acct {
		if d := spec.NormalizeDomain(a.Domain); spec.ValidCpanelUser(a.User) && spec.ValidDomain(d) {
			out = append(out, spec.CpanelAccount{User: a.User, Domain: d, Disk: clipTo(a.Disk, 20), Suspended: a.Suspended == "1"})
		}
	}
	slices.SortFunc(out, func(a, b spec.CpanelAccount) int { return strings.Compare(a.Domain, b.Domain) })
	return out, nil
}

type cpanelDomain struct {
	Domain string `json:"domain"`
	Root   string `json:"documentroot"`
	Home   string `json:"homedir"`
	PHP    string `json:"phpversion"`
}

type cpanelDomains struct {
	Main   cpanelDomain      `json:"main_domain"`
	Addon  []cpanelDomain    `json:"addon_domains"`
	Sub    []cpanelDomain    `json:"sub_domains"`
	Parked []json.RawMessage `json:"parked_domains"`
}

var (
	cpanelPHPRe  = regexp.MustCompile(`(?:^|php)(\d)\.?(\d)$`)
	cpanelConfig = []string{"wp-config.php", ".env", "configuration.php", "config.php", "config.inc.php", "includes/config.php", "include/config.php", "app/etc/env.php",
		"sites/default/settings.php", "application/config/database.php", "app/config/parameters.php", "app/config/database.php", "config/database.php", "config/settings.inc.php"}
)

func cpanelPHP(v string) string {
	if m := cpanelPHPRe.FindStringSubmatch(v); m != nil {
		return m[1] + "." + m[2]
	}
	return ""
}

func (h *cpanelHost) scan(account string) (*spec.CpanelScan, error) {
	var d cpanelDomains
	if err := h.uapi(account, "DomainInfo domains_data format=hash", &d); err != nil {
		return nil, err
	}
	s := &spec.CpanelScan{Account: account, Domains: []spec.CpanelDomain{}, Manual: map[string]int{}}
	home := path.Clean(d.Main.Home)
	add := func(kind string, l ...cpanelDomain) {
		for _, x := range l {
			name, root := spec.NormalizeDomain(x.Domain), path.Clean(x.Root)
			if !spec.ValidDomain(name) || !spec.ValidCpanelDir(root) || root == home {
				s.Warnings = append(s.Warnings, clipTo(x.Domain, 100)+" was left out: its name or folder cannot be used")
				continue
			}
			// cPanel makes a subdomain for every addon domain, with the same folder.
			if slices.ContainsFunc(s.Domains, func(o spec.CpanelDomain) bool {
				return o.Name == name || kind == "sub" && o.Kind == "addon" && o.Dir == root
			}) {
				continue
			}
			s.Domains = append(s.Domains, spec.CpanelDomain{Name: name, Kind: kind, Dir: root, PHP: cpanelPHP(x.PHP)})
		}
	}
	add("main", d.Main)
	add("addon", d.Addon...)
	add("sub", d.Sub...)
	if len(s.Domains) == 0 {
		return nil, errors.New("this account has no websites the panel can read")
	}
	if len(s.Domains) > 300 {
		s.Domains = s.Domains[:300]
		s.Warnings = append(s.Warnings, "only the first 300 domains are shown")
	}
	texts, err := h.look(account, home, s.Domains)
	if err != nil {
		return nil, err
	}
	for i := range s.Domains { // after look: it may have moved a folder up
		x := &s.Domains[i]
		for _, o := range s.Domains {
			if rest, ok := strings.CutPrefix(o.Dir, x.Dir+"/"); ok && !slices.Contains(x.Exclude, rest) {
				x.Exclude = append(x.Exclude, rest)
			}
		}
	}
	var dbs []struct {
		Database string      `json:"database"`
		Disk     json.Number `json:"disk_usage"`
		Users    []string    `json:"users"`
	}
	if err := h.uapi(account, "Mysql list_databases", &dbs); err != nil {
		s.Warnings = append(s.Warnings, "the databases could not be read: "+err.Error())
	}
	for _, x := range dbs {
		db := spec.CpanelDB{Name: x.Database}
		db.Bytes, _ = x.Disk.Int64()
		if len(x.Users) > 0 && spec.ValidPleskName(x.Users[0]) {
			db.User = x.Users[0]
		}
		if !spec.ValidPleskName(db.Name) {
			s.Warnings = append(s.Warnings, "the database "+clipTo(db.Name, 64)+" was left out: its name cannot be used")
			continue
		}
		used := false
		for i := range s.Domains {
			if hasWord(texts[i], db.Name) {
				s.Domains[i].Databases = append(s.Domains[i].Databases, db)
				used = true
			}
		}
		if !used {
			db.Loose = true
			s.Domains[0].Databases = append(s.Domains[0].Databases, db)
		}
	}
	h.manual(account, s)
	if n := len(d.Parked); n > 0 {
		s.Manual["domain_aliases"] = n
	}
	return s, nil
}

// hasWord finds a database name that is not part of a longer one.
func hasWord(text, w string) bool {
	word := func(b byte) bool {
		return b == '_' || b == '-' || b >= '0' && b <= '9' || b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z'
	}
	for from := 0; ; {
		i := strings.Index(text[from:], w)
		if i < 0 {
			return false
		}
		i += from
		if (i == 0 || !word(text[i-1])) && (i+len(w) == len(text) || !word(text[i+len(w)])) {
			return true
		}
		from = i + 1
	}
}

// look reads the size and the configuration files of every website, to tell which databases it
// uses. A Laravel with its public folder as the website is copied whole.
func (h *cpanelHost) look(account, home string, l []spec.CpanelDomain) ([]string, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "set -- %s\n", shqAll(cpanelConfig...))
	for i, x := range l {
		up := ""
		if p := path.Dir(x.Dir); p != home && strings.HasPrefix(p, home+"/") {
			up = p
		}
		fmt.Fprintf(&b, `d=%s; u=%s; if [ -n "$u" ] && [ -f "$u/artisan" ]; then d=$u; printf '\n@@KP %d up\n'; fi
for f; do if [ -f "$d/$f" ]; then printf '\n@@KP %d text\n'; head -c 65536 "$d/$f"; fi; done
printf '\n@@KP %d size '; timeout 8 du -sk "$d" 2>/dev/null | cut -f1
`, shq(x.Dir), shq(up), i, i, i)
	}
	b.WriteString("exit 0\n")
	raw, err := h.run(h.as(account, b.String()))
	if err != nil {
		return nil, fmt.Errorf("the websites' folders could not be read: %w", err)
	}
	texts := make([]string, len(l))
	for _, part := range strings.Split(string(raw), "\n@@KP ") {
		head, body, _ := strings.Cut(part, "\n")
		w := strings.Fields(head)
		if len(w) < 2 {
			continue
		}
		i, err := strconv.Atoi(w[0])
		if err != nil || i < 0 || i >= len(l) {
			continue
		}
		switch x := &l[i]; {
		case w[1] == "text":
			texts[i] += body + "\n"
		case w[1] == "up" && x.WWWRoot == "" && path.Dir(x.Dir) != home:
			x.WWWRoot, x.Dir = path.Base(x.Dir), path.Dir(x.Dir)
		case w[1] == "size" && len(w) == 3:
			kb, _ := strconv.ParseInt(w[2], 10, 64)
			x.Bytes = min(max(kb, 0), 1<<50) << 10
		}
	}
	return texts, nil
}

// manual counts what is not migrated. What cannot be read is left out.
func (h *cpanelHost) manual(account string, s *spec.CpanelScan) {
	count := func(key, call string, keep func(map[string]any) bool) {
		var l []map[string]any
		if h.uapi(account, call, &l) != nil {
			return
		}
		for _, x := range l {
			if keep == nil || keep(x) {
				s.Manual[key]++
			}
		}
	}
	count("mailboxes", "Email list_pops", func(x map[string]any) bool { m, _ := x["email"].(string); return strings.Contains(m, "@") })
	count("ftp_accounts", "Ftp list_ftp", func(x map[string]any) bool { return x["type"] == "sub" })
	count("postgresql", "Postgresql list_databases", nil)
	cron := "crontab -l"
	if h.login.Root() {
		cron += " -u " + shq(account)
	}
	if b, err := h.run(cron); err == nil {
		for l := range strings.Lines(string(b)) {
			if l = strings.TrimSpace(l); l != "" && (l[0] == '*' || l[0] == '@' || l[0] >= '0' && l[0] <= '9') {
				s.Manual["cron_jobs"]++
			}
		}
	}
}

// CpanelImport copies one website and its databases from a cPanel server.
func (e *Executor) CpanelImport(ctx context.Context, p spec.CpanelImport) (json.RawMessage, error) {
	if err := p.Validate(); err != nil {
		return nil, err
	}
	var done spec.SiteCloneResult
	err := e.cpanelImport(ctx, p, &done)
	b, _ := json.Marshal(done)
	return b, err
}

func (e *Executor) cpanelImport(ctx context.Context, p spec.CpanelImport, done *spec.SiteCloneResult) error {
	h := &cpanelHost{login: p.Login}
	if !e.DryRun {
		if err := folderEmpty(spec.SiteBase(p.Site.Domain)); err != nil {
			return err
		}
		if err := roomFor(p.Domain); err != nil {
			return err
		}
		c, end, err := dialCpanel(ctx, p.Login) // before anything is made here
		if err != nil {
			return err
		}
		defer end()
		h = c
	}
	return e.importSite(ctx, p.Site, p.SSL, p.Databases, importSource{
		files:  func(ctx context.Context, site spec.Site) error { return e.cpanelFiles(ctx, h, p, site) },
		dump:   func(ctx context.Context, d spec.CloneDB) error { return e.cpanelDump(ctx, h, d) },
		manual: func() {},
	}, done)
}

// roomFor refuses a website that would fill the disk.
func roomFor(d spec.CpanelDomain) error {
	need := d.Bytes
	for _, x := range d.Databases {
		need += x.Bytes
	}
	var st syscall.Statfs_t
	if syscall.Statfs("/", &st) != nil {
		return nil
	}
	if free := int64(st.Bavail) * int64(st.Bsize); free < need+need/10+(1<<30) {
		return fmt.Errorf("not enough free space: %s needs about %d MB plus 1 GB to spare, and %d MB are free", d.Name, need>>20, free>>20)
	}
	return nil
}

// progress counts what is read towards the current step.
type progress struct {
	io.Reader
	e    *Executor
	n    int64
	size int64
}

func (p *progress) Read(b []byte) (int, error) {
	n, err := p.Reader.Read(b)
	p.n += int64(n)
	p.e.stepDone(p.n, p.size)
	return n, err
}

func (e *Executor) cpanelFiles(ctx context.Context, h *cpanelHost, p spec.CpanelImport, site spec.Site) error {
	d := p.Domain
	e.Log("copy " + d.Dir + " from " + p.Login.Host)
	if e.DryRun {
		return nil
	}
	args := []string{"tar", "-C", d.Dir, "--anchored", "--no-wildcards"}
	for _, x := range d.Exclude {
		e.Log("without " + x + ": it belongs to another domain")
		args = append(args, "--exclude=./"+x)
	}
	raw, wait, err := h.start(h.as(p.Account, "exec "+shqAll(append(args, "-czf", "-", ".")...)), "")
	if err != nil {
		return err
	}
	r, _, err := e.decompress(ctx, raw)
	if err == nil {
		br := bufio.NewReaderSize(r, 1<<16)
		if b, _ := br.Peek(1); len(b) == 0 || b[0] == 0 { // no files came: the reason is what it ended with
			_, _ = io.Copy(io.Discard, raw)
			return fmt.Errorf("could not read %s: %w", d.Dir, cmp.Or(ctx.Err(), wait(), errors.New("it gave no files")))
		}
		err = e.extractInto(ctx, &progress{Reader: br, e: e, size: d.Bytes}, d.Dir, "", site)
	}
	if err == nil {
		_, _ = io.Copy(io.Discard, raw)
	} else {
		h.close() // ends tar on the other side; what went wrong is known
	}
	werr := wait()
	var exit *remoteExit
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case err != nil:
		if errors.As(werr, &exit) && exit.msg != "" {
			e.Log("the cPanel server says: " + exit.msg)
		}
		return fmt.Errorf("could not copy the files: %w", err)
	case errors.As(werr, &exit) && exit.code == 1: // tar: a file changed while it was read
		e.Log("NOTE: some files changed while they were copied: " + exit.msg)
	case errors.As(werr, &exit) && exit.code == 2:
		e.Log("NOTE: some files could not be read and are missing: " + exit.msg)
	case werr != nil:
		return fmt.Errorf("could not copy the files: %w", werr)
	}
	return nil
}

func (e *Executor) cpanelDump(ctx context.Context, h *cpanelHost, d spec.CloneDB) error {
	e.Log("copy the database " + d.From.Name + " from " + h.login.Host)
	if e.DryRun {
		return nil
	}
	dump := "$(command -v mariadb-dump || echo mysqldump) --single-transaction --quick --no-tablespaces --routines --triggers --default-character-set=utf8mb4 " + shq(d.From.Name)
	stdin := ""
	if !h.login.Root() { // an account's own login opens all its databases; the password is not in the process list
		dump = "IFS= read -r MYSQL_PWD; export MYSQL_PWD; exec " + dump
		stdin = h.login.Password + "\n"
	} else {
		dump = "exec " + dump
	}
	raw, wait, err := h.start(dump, stdin)
	if err != nil {
		return err
	}
	br := bufio.NewReaderSize(raw, 1<<16)
	if _, err := br.Peek(1); err != nil { // nothing came: the reason is what it ended with
		if werr := wait(); werr != nil {
			return fmt.Errorf("could not read the database %s: %w", d.From.Name, werr)
		}
		return fmt.Errorf("the database %s gave no data", d.From.Name)
	}
	ierr := e.importOwned(ctx, loginFor(d.To, d.Port), br, d.From.Name+".sql")
	if ierr != nil {
		h.close()
	}
	werr := wait()
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case ierr != nil:
		return fmt.Errorf("could not import into %s (see log)", d.To.Name)
	case werr != nil: // half a dump is no copy
		return fmt.Errorf("could not read all of the database %s: %w", d.From.Name, werr)
	}
	return nil
}
