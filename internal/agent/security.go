package agent

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
)

// Server security: UFW firewall, SSH daemon settings and Fail2ban.
// Changes are jobs; reads, bans and unbans are quick requests.

const (
	sshDropIn  = "/etc/ssh/sshd_config.d/00-kitepanel.conf"
	jailConfig = "/etc/fail2ban/jail.d/kitepanel.local"
)

func output(ctx context.Context, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, name, args...)
	c.Env = append(os.Environ(), "LC_ALL=C")
	out, err := c.CombinedOutput()
	return string(out), err
}

func haveCmd(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

// --- UFW ---

type UFWRule struct {
	Number  int    `json:"number"`
	To      string `json:"to"`
	Action  string `json:"action"`
	From    string `json:"from"`
	Comment string `json:"comment,omitempty"`
	V6      bool   `json:"v6"`
	Text    string `json:"text"` // exact line, used to confirm deletes
}

type UFWStatus struct {
	Installed bool      `json:"installed"`
	Active    bool      `json:"active"`
	Incoming  string    `json:"incoming"`
	Outgoing  string    `json:"outgoing"`
	Rules     []UFWRule `json:"rules"`
}

var (
	ufwRuleRe    = regexp.MustCompile(`^\[\s*(\d+)\]\s+(.+?)\s{2,}((?:ALLOW|DENY|REJECT|LIMIT)(?: IN| OUT| FWD)?)\s+(.+?)(?:\s+#\s*(.*))?$`)
	ufwDefaultRe = regexp.MustCompile(`Default: (\w+) \(incoming\), (\w+) \(outgoing\)`)
)

func parseUFW(numbered, verbose string) UFWStatus {
	st := UFWStatus{Installed: true, Rules: []UFWRule{}}
	st.Active = strings.Contains(verbose, "Status: active")
	if m := ufwDefaultRe.FindStringSubmatch(verbose); m != nil {
		st.Incoming, st.Outgoing = m[1], m[2]
	}
	for _, line := range strings.Split(numbered, "\n") {
		line = strings.TrimRight(line, " ")
		m := ufwRuleRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		n, _ := strconv.Atoi(m[1])
		st.Rules = append(st.Rules, UFWRule{Number: n, To: m[2], Action: m[3], From: strings.TrimSpace(m[4]), Comment: m[5],
			V6: strings.Contains(m[2], "(v6)"), Text: strings.TrimSpace(line[strings.Index(line, "]")+1:])})
	}
	return st
}

func ufwStatus(ctx context.Context) UFWStatus {
	if !haveCmd("ufw") {
		return UFWStatus{Rules: []UFWRule{}}
	}
	numbered, _ := output(ctx, "ufw", "status", "numbered")
	verbose, _ := output(ctx, "ufw", "status", "verbose")
	return parseUFW(numbered, verbose)
}

// --- SSH ---

type SSHStatus struct {
	spec.SSHConfig
	PubkeyAuth bool `json:"pubkey_auth"`
	Socket     bool `json:"socket"` // started by ssh.socket (Ubuntu 22.10+)
	Managed    bool `json:"managed"`
}

func parseSSHD(t string) SSHStatus {
	st := SSHStatus{SSHConfig: spec.SSHConfig{Port: 22, PermitRootLogin: "prohibit-password", MaxAuthTries: 6}, PubkeyAuth: true}
	for _, line := range strings.Split(t, "\n") {
		k, v, _ := strings.Cut(strings.TrimSpace(line), " ")
		switch k {
		case "port":
			if p, err := strconv.Atoi(v); err == nil {
				st.Port = p
			}
		case "permitrootlogin":
			if v == "without-password" {
				v = "prohibit-password"
			}
			st.PermitRootLogin = v
		case "passwordauthentication":
			st.PasswordAuth = v == "yes"
		case "pubkeyauthentication":
			st.PubkeyAuth = v == "yes"
		case "maxauthtries":
			st.MaxAuthTries, _ = strconv.Atoi(v)
		}
	}
	return st
}

func sshStatus(ctx context.Context) SSHStatus {
	t, _ := output(ctx, "sshd", "-T", "-C", "user=root,host=localhost,addr=127.0.0.1")
	st := parseSSHD(t)
	_, err := output(ctx, "systemctl", "is-active", "--quiet", "ssh.socket")
	st.Socket = err == nil
	st.Managed = fileExists(sshDropIn)
	return st
}

func RenderSSHDropIn(c spec.SSHConfig) string {
	yn := map[bool]string{true: "yes", false: "no"}
	return fmt.Sprintf("# Managed by KitePanel. Loaded before other files, so these values win.\nPort %d\nPermitRootLogin %s\nPasswordAuthentication %s\nKbdInteractiveAuthentication no\nPubkeyAuthentication yes\nMaxAuthTries %d\n",
		c.Port, c.PermitRootLogin, yn[c.PasswordAuth], c.MaxAuthTries)
}

// --- Fail2ban ---

type Jail struct {
	Name          string   `json:"name"`
	CurrentFailed int      `json:"current_failed"`
	TotalFailed   int      `json:"total_failed"`
	CurrentBanned int      `json:"current_banned"`
	TotalBanned   int      `json:"total_banned"`
	Banned        []string `json:"banned"`
}

type F2BStatus struct {
	Installed bool             `json:"installed"`
	Running   bool             `json:"running"`
	Jails     []Jail           `json:"jails"`
	NoBlock   bool             `json:"no_block"`           // bans are counted, but the program that blocks is missing
	SSHJail   *spec.JailConfig `json:"ssh_jail,omitempty"` // our managed settings, if any
}

func parseJail(name, out string) Jail {
	j := Jail{Name: name, Banned: []string{}}
	for _, line := range strings.Split(out, "\n") {
		_, rest, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		rest = strings.TrimSpace(rest)
		n, _ := strconv.Atoi(rest)
		switch {
		case strings.Contains(line, "Currently failed"):
			j.CurrentFailed = n
		case strings.Contains(line, "Total failed"):
			j.TotalFailed = n
		case strings.Contains(line, "Currently banned"):
			j.CurrentBanned = n
		case strings.Contains(line, "Total banned"):
			j.TotalBanned = n
		case strings.Contains(line, "Banned IP list"):
			for _, ip := range strings.Fields(rest) {
				if net.ParseIP(ip) != nil {
					j.Banned = append(j.Banned, ip)
				}
			}
		}
	}
	return j
}

var jailNameRe = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

func f2bStatus(ctx context.Context) F2BStatus {
	st := F2BStatus{Jails: []Jail{}}
	if !haveCmd("fail2ban-client") {
		return st
	}
	st.Installed = true
	out, err := output(ctx, "fail2ban-client", "status")
	if err != nil {
		return st
	}
	st.Running = true
	for _, line := range strings.Split(out, "\n") {
		if _, list, ok := strings.Cut(line, "Jail list:"); ok {
			for _, name := range strings.Split(list, ",") {
				name = strings.TrimSpace(name)
				if !jailNameRe.MatchString(name) {
					continue
				}
				jo, _ := output(ctx, "fail2ban-client", "status", name)
				st.Jails = append(st.Jails, parseJail(name, jo))
			}
		}
	}
	st.SSHJail = readJailConfig()
	if slices.ContainsFunc(st.Jails, func(j Jail) bool { return j.Name == "sshd" }) {
		actions, _ := output(ctx, "fail2ban-client", "get", "sshd", "actions")
		st.NoBlock = cannotBan(actions, haveCmd)
	}
	return st
}

// banTools are the programs Fail2ban's standard actions block with, and their packages.
// Which one it uses depends on the distribution.
var banTools = []struct{ cmd, pkg, action string }{{"nft", "nftables", "nftables"}, {"iptables", "iptables", "iptables"}}

// cannotBan reports whether a jail's actions need a program that is not installed. Fail2ban
// itself lists such an IP as banned and only logs an error.
func cannotBan(actions string, have func(string) bool) bool {
	for _, t := range banTools {
		if strings.Contains(actions, t.action) && !have(t.cmd) {
			return true
		}
	}
	return false
}

// RenderJail names the SSH port: a ban only closes the ports of its jail, by default 22.
func RenderJail(j spec.JailConfig, port int) string {
	return fmt.Sprintf("# Managed by KitePanel\n[sshd]\nenabled = %t\nport = %d\nbackend = systemd\nmaxretry = %d\nfindtime = %d\nbantime = %d\n", j.Enabled, port, j.MaxRetry, j.FindTime, j.BanTime)
}

func readJailConfig() *spec.JailConfig {
	b, err := os.ReadFile(jailConfig)
	if err != nil {
		return nil
	}
	j := &spec.JailConfig{}
	for _, line := range strings.Split(string(b), "\n") {
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		n, _ := strconv.Atoi(v)
		switch strings.TrimSpace(k) {
		case "enabled":
			j.Enabled = v == "true"
		case "maxretry":
			j.MaxRetry = n
		case "findtime":
			j.FindTime = n
		case "bantime":
			j.BanTime = n
		}
	}
	return j
}

// --- listening ports ---

type Listener struct {
	Proto   string `json:"proto"`
	Address string `json:"address"`
	Port    int    `json:"port"`
	Process string `json:"process"`
	Public  bool   `json:"public"`
}

var ssProcRe = regexp.MustCompile(`\(\("([^"]+)"`)

func parseSS(out string) []Listener {
	seen := map[string]bool{}
	list := []Listener{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 5 {
			continue
		}
		i := strings.LastIndex(f[4], ":")
		if i < 0 {
			continue
		}
		port, err := strconv.Atoi(f[4][i+1:])
		if err != nil {
			continue
		}
		addr := strings.Trim(f[4][:i], "[]")
		if j := strings.Index(addr, "%"); j >= 0 {
			addr = addr[:j]
		}
		l := Listener{Proto: f[0], Address: addr, Port: port}
		if m := ssProcRe.FindStringSubmatch(line); m != nil {
			l.Process = m[1]
		}
		ip := net.ParseIP(addr)
		l.Public = addr == "*" || ip == nil || !ip.IsLoopback()
		key := fmt.Sprintf("%s/%d/%t/%s", l.Proto, l.Port, l.Public, l.Process)
		if !seen[key] {
			seen[key] = true
			list = append(list, l)
		}
	}
	slices.SortFunc(list, func(a, b Listener) int { return a.Port - b.Port })
	return list
}

// --- RPC ---

type secReq struct {
	Jail string `json:"jail"`
	IP   string `json:"ip"`
}

func (r *RPC) security(fn func(context.Context, secReq) (any, error)) rpcHandler {
	return func(ctx context.Context, req protocol.Request) (any, error) {
		var q secReq
		if err := params(req, &q); err != nil {
			return nil, err
		}
		if q.Jail != "" && !jailNameRe.MatchString(q.Jail) {
			return nil, userErr("invalid jail")
		}
		if q.IP != "" && net.ParseIP(q.IP) == nil {
			return nil, userErr("invalid IP address")
		}
		if r.DryRun {
			return fakeSec.handle(req.Kind, q)
		}
		return fn(ctx, q)
	}
}

// securityState is what the panel shows of the firewall, SSH, Fail2ban and updates.
type securityState struct {
	UFW            UFWStatus  `json:"ufw"`
	SSH            SSHStatus  `json:"ssh"`
	Fail2ban       F2BStatus  `json:"fail2ban"`
	Listeners      []Listener `json:"listeners"`
	PendingUpdates int        `json:"pending_updates"`
	Unattended     bool       `json:"unattended"`
	RebootRequired bool       `json:"reboot_required"`
	NoSSH          bool       `json:"no_ssh"` // no SSH server is installed
}

func securityOverview(ctx context.Context, _ secReq) (any, error) { return readSecurity(ctx), nil }

func readSecurity(ctx context.Context) securityState {
	ss, _ := output(ctx, "ss", "-H", "-ltnup")
	upd, _ := output(ctx, "sh", "-c", "apt-get -s -o Debug::NoLocking=1 upgrade 2>/dev/null | grep -c '^Inst' || true")
	pending, _ := strconv.Atoi(strings.TrimSpace(upd))
	return securityState{UFW: ufwStatus(ctx), SSH: sshStatus(ctx), Fail2ban: f2bStatus(ctx), Listeners: parseSS(ss),
		PendingUpdates: pending, Unattended: autoUpdatesOn(ctx), RebootRequired: fileExists("/var/run/reboot-required"), NoSSH: !haveCmd("sshd")}
}

func f2bBan(op string) func(context.Context, secReq) (any, error) {
	return func(ctx context.Context, q secReq) (any, error) {
		if q.Jail == "" || q.IP == "" {
			return nil, userErr("jail and IP are required")
		}
		if out, err := output(ctx, "fail2ban-client", "set", q.Jail, op, q.IP); err != nil {
			return nil, userErr("Fail2ban: " + firstLine(out))
		}
		return map[string]any{"ok": true}, nil
	}
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

// --- jobs ---

func (e *Executor) SecurityRun(ctx context.Context, j spec.SecurityJob) error {
	if err := j.Validate(); err != nil {
		return err
	}
	if e.DryRun {
		fakeSec.apply(j)
	} else if !slices.Contains(j.KeepPorts, 0) {
		// The live SSH port is always kept reachable, whatever the panel sent.
		j.KeepPorts = append(j.KeepPorts, sshStatus(ctx).Port)
	}
	keep := func() error {
		for _, p := range j.KeepPorts {
			if err := e.cmd(ctx, "ufw", "allow", strconv.Itoa(p)+"/tcp", "comment", "KitePanel keep"); err != nil {
				return err
			}
		}
		return nil
	}
	switch j.Op {
	case "ufw_enable":
		if !e.DryRun && !haveCmd("ufw") {
			return errors.New("UFW is not installed: install it from the App Store")
		}
		if err := keep(); err != nil {
			return err
		}
		return e.cmd(ctx, "ufw", "--force", "enable")
	case "ufw_disable":
		return e.cmd(ctx, "ufw", "disable")
	case "ufw_default":
		// Closing incoming traffic must not cut off SSH or the panel.
		if j.Incoming != "allow" {
			if err := keep(); err != nil {
				return err
			}
		}
		return e.cmd(ctx, "ufw", "default", j.Incoming, "incoming")
	case "ufw_add":
		r := j.Rule
		args := []string{r.Action}
		if r.From == "" && r.Proto == "any" {
			args = append(args, r.Port)
		} else if r.From == "" {
			args = append(args, r.Port+"/"+r.Proto)
		} else {
			if r.Proto != "any" {
				args = append(args, "proto", r.Proto)
			}
			args = append(args, "from", r.From, "to", "any", "port", r.Port)
		}
		if r.Comment != "" {
			args = append(args, "comment", r.Comment)
		}
		return e.cmd(ctx, "ufw", args...)
	case "ufw_delete":
		if !e.DryRun {
			// Numbers shift after every delete: only delete if the line still matches.
			cur := ufwStatus(ctx)
			i := slices.IndexFunc(cur.Rules, func(r UFWRule) bool { return r.Number == j.Number })
			if i < 0 || cur.Rules[i].Text != j.Expect {
				return errors.New("the firewall rules changed meanwhile; reload and try again")
			}
			if cur.Active && keepsAccess(cur.Rules[i], j.KeepPorts) {
				return errors.New("this rule keeps SSH or the panel reachable and cannot be deleted here")
			}
		}
		return e.cmd(ctx, "ufw", "--force", "delete", strconv.Itoa(j.Number))
	case "ssh":
		return e.applySSH(ctx, *j.SSH, j.KeepPorts)
	case "jail":
		return e.applyJail(ctx, *j.Jail, e.sshPort(ctx), "restart")
	case "fix":
		return e.securityFix(ctx, j, keep)
	case "clamav_install":
		return e.installClam(ctx)
	}
	return nil
}

// keepsAccess reports whether rule is the only thing allowing one of the keep ports.
func keepsAccess(r UFWRule, ports []int) bool {
	if !strings.HasPrefix(r.Action, "ALLOW") && !strings.HasPrefix(r.Action, "LIMIT") {
		return false
	}
	to := strings.Fields(r.To)[0]
	for _, p := range ports {
		if to == strconv.Itoa(p) || to == strconv.Itoa(p)+"/tcp" {
			return true
		}
	}
	return false
}

// applyJail writes the SSH jail and restarts Fail2ban (verb: restart, or try-restart to leave a
// stopped one alone). A reload would not put IPs that are banned already on the new port.
func (e *Executor) applyJail(ctx context.Context, j spec.JailConfig, port int, verb string) error {
	var missing []string
	for _, t := range banTools {
		if j.Enabled && !e.DryRun && !haveCmd(t.cmd) {
			missing = append(missing, t.pkg)
		}
	}
	if len(missing) > 0 {
		_ = e.cmd(ctx, "apt-get", "update") // one broken source must not stop the install
		if err := e.cmd(ctx, "apt-get", append([]string{"install", "-y", "--no-install-recommends"}, missing...)...); err != nil {
			return errors.New("could not install " + strings.Join(missing, " and ") + ", which Fail2ban needs to block an IP")
		}
	}
	return e.withRollback(ctx, jailConfig, []byte(RenderJail(j, port)), 0o644, []string{"fail2ban-client", "-t"}, []string{"systemctl", verb, "fail2ban"})
}

func (e *Executor) sshPort(ctx context.Context) int {
	if e.DryRun {
		fakeSec.Lock()
		defer fakeSec.Unlock()
		return fakeSec.ssh.Port
	}
	return sshStatus(ctx).Port
}

func (e *Executor) applySSH(ctx context.Context, c spec.SSHConfig, keep []int) error {
	if !e.DryRun {
		if !c.PasswordAuth {
			if !hasAuthorizedKey("/", c.PermitRootLogin != "no") {
				return errors.New("no SSH key found of a user who may log in: add a key before turning off passwords")
			}
		}
		if ufw := ufwStatus(ctx); ufw.Active {
			if err := e.cmd(ctx, "ufw", "allow", strconv.Itoa(c.Port)+"/tcp", "comment", "SSH"); err != nil {
				return err
			}
		}
	}
	old, _ := os.ReadFile(sshDropIn)
	if err := e.writeFile(sshDropIn, []byte(RenderSSHDropIn(c)), 0o644); err != nil {
		return err
	}
	if err := e.cmd(ctx, "sshd", "-t"); err != nil {
		// Never leave a config that would stop sshd from starting.
		if !e.DryRun {
			if old != nil {
				_ = os.WriteFile(sshDropIn, old, 0o644)
			} else {
				_ = os.Remove(sshDropIn)
			}
		}
		return errors.New("sshd rejected the new settings; nothing was changed")
	}
	if _, err := output(ctx, "systemctl", "is-active", "--quiet", "ssh.socket"); err == nil {
		// Socket activation takes the port from a generator: reload units, then the socket.
		if err := e.cmd(ctx, "systemctl", "daemon-reload"); err != nil {
			return err
		}
		if err := e.cmd(ctx, "systemctl", "restart", "ssh.socket"); err != nil {
			return err
		}
	} else if err := e.cmd(ctx, "systemctl", "reload", "ssh"); err != nil {
		return err
	}
	// Bans must follow SSH to its new port.
	if jail := readJailConfig(); jail != nil && !e.DryRun && haveCmd("fail2ban-client") {
		if err := e.applyJail(ctx, *jail, c.Port, "try-restart"); err != nil {
			return errors.New("the SSH settings are saved, but Fail2ban did not take over the port: save its SSH jail again")
		}
	}
	return nil
}

// hasAuthorizedKey looks for an SSH key of a user who may log in (root only when allowed).
func hasAuthorizedKey(fsRoot string, rootLogin bool) bool {
	paths, _ := filepath.Glob(filepath.Join(fsRoot, "home/*/.ssh/authorized_keys"))
	if rootLogin {
		paths = append(paths, filepath.Join(fsRoot, "root/.ssh/authorized_keys"))
	}
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		for l := range strings.Lines(string(b)) {
			if l = strings.TrimSpace(l); !strings.HasPrefix(l, "#") && (strings.Contains(l, "ssh-") || strings.Contains(l, "ecdsa-") || strings.Contains(l, "sk-")) {
				return true
			}
		}
	}
	return false
}

// --- dry-run fake ---

type fakeSecurity struct {
	sync.Mutex
	ufw    UFWStatus
	ssh    SSHStatus
	jail   spec.JailConfig
	banned []string

	pending    int
	unattended bool
	host       hostFacts
}

var fakeSec = &fakeSecurity{
	ufw: UFWStatus{Installed: true, Active: false, Incoming: "deny", Outgoing: "allow", Rules: []UFWRule{
		{Number: 1, To: "22/tcp", Action: "ALLOW IN", From: "Anywhere", Text: "22/tcp                     ALLOW IN    Anywhere"},
		{Number: 2, To: "80,443/tcp", Action: "ALLOW IN", From: "Anywhere", Comment: "web", Text: "80,443/tcp                 ALLOW IN    Anywhere                   # web"},
	}},
	ssh:    SSHStatus{SSHConfig: spec.SSHConfig{Port: 22, PermitRootLogin: "yes", PasswordAuth: true, MaxAuthTries: 6}, PubkeyAuth: true},
	jail:   spec.JailConfig{Enabled: true, MaxRetry: 5, FindTime: 600, BanTime: 3600},
	banned: []string{"203.0.113.7", "198.51.100.23"}, pending: 4,
	host: hostFacts{Kernel: []string{"net.ipv4.conf.all.accept_redirects"}, Perms: []string{"/etc/cron.d/backup"}},
}

func (f *fakeSecurity) state() securityState {
	jail := f.jail
	return securityState{UFW: f.ufw, SSH: f.ssh, Fail2ban: F2BStatus{Installed: true, Running: true, SSHJail: &jail, Jails: []Jail{{Name: "sshd", CurrentFailed: 3, TotalFailed: 148,
		CurrentBanned: len(f.banned), TotalBanned: 31, Banned: slices.Clone(f.banned)}}},
		Listeners: []Listener{{Proto: "tcp", Address: "0.0.0.0", Port: 22, Process: "sshd", Public: true}, {Proto: "tcp", Address: "0.0.0.0", Port: 80, Process: "nginx", Public: true},
			{Proto: "tcp", Address: "0.0.0.0", Port: 443, Process: "nginx", Public: true}, {Proto: "tcp", Address: "127.0.0.1", Port: 3306, Process: "mariadbd"},
			{Proto: "tcp", Address: "*", Port: 7800, Process: "kitepanel", Public: true}},
		PendingUpdates: f.pending, Unattended: f.unattended}
}

func (f *fakeSecurity) handle(kind string, q secReq) (any, error) {
	f.Lock()
	defer f.Unlock()
	switch kind {
	case protocol.ReqSecurityOverview:
		return f.state(), nil
	case protocol.ReqSecurityRisks:
		return securityChecks(f.state(), f.host), nil
	case protocol.ReqSecurityBan:
		if !slices.Contains(f.banned, q.IP) {
			f.banned = append(f.banned, q.IP)
		}
		return map[string]any{"ok": true}, nil
	case protocol.ReqSecurityUnban:
		f.banned = slices.DeleteFunc(f.banned, func(s string) bool { return s == q.IP })
		return map[string]any{"ok": true}, nil
	}
	return nil, userErr(protocol.UnknownRequest)
}

func (f *fakeSecurity) apply(j spec.SecurityJob) {
	f.Lock()
	defer f.Unlock()
	switch j.Op {
	case "ufw_enable":
		f.ufw.Active = true
	case "ufw_disable":
		f.ufw.Active = false
	case "ufw_default":
		f.ufw.Incoming = j.Incoming
	case "ufw_add":
		r := j.Rule
		to := r.Port
		if r.Proto != "any" {
			to += "/" + r.Proto
		}
		from := r.From
		if from == "" {
			from = "Anywhere"
		}
		act := strings.ToUpper(r.Action) + " IN"
		text := fmt.Sprintf("%-26s %-11s %s", to, act, from)
		if r.Comment != "" {
			text += "  # " + r.Comment
		}
		f.ufw.Rules = append(f.ufw.Rules, UFWRule{Number: len(f.ufw.Rules) + 1, To: to, Action: act, From: from, Comment: r.Comment, Text: text})
	case "ufw_delete":
		i := slices.IndexFunc(f.ufw.Rules, func(r UFWRule) bool { return r.Number == j.Number && r.Text == j.Expect })
		if i >= 0 {
			f.ufw.Rules = slices.Delete(f.ufw.Rules, i, i+1)
			for k := range f.ufw.Rules {
				f.ufw.Rules[k].Number = k + 1
			}
		}
	case "ssh":
		f.ssh.SSHConfig, f.ssh.Managed = *j.SSH, true
	case "jail":
		f.jail = *j.Jail
	case "fix":
		for _, id := range j.Fixes {
			switch id {
			case "fail2ban":
				f.jail.Enabled = true
			case "ssh_tries":
				f.ssh.MaxAuthTries = safeAuthTries
			case "auto_updates":
				f.unattended = true
			case "kernel":
				f.host.Kernel = nil
			case "file_perms":
				f.host.Perms = nil
			case "firewall":
				f.ufw.Active = true
			case "firewall_in":
				f.ufw.Incoming = "deny"
			case "updates":
				f.pending = 0
			}
		}
	}
}
