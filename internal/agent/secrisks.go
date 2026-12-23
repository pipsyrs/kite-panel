package agent

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/kitepanel/kitepanel/internal/spec"
)

// The server's security checks and their repairs.

// safeAuthTries is what the repair sets; more than this per connection is reported.
const safeAuthTries = 4

// privatePorts should never be reachable from the internet.
var privatePorts = map[int]string{3306: "MySQL/MariaDB", 5432: "PostgreSQL", 6379: "Redis", 11211: "Memcached", 27017: "MongoDB", 9200: "Elasticsearch", 2375: "Docker API"}

// hostFacts are the findings that need more than the state the panel already reads.
type hostFacts struct {
	Kernel   []string // kernel settings that are not safe
	Perms    []string // system files others can change or read
	Root     []string // other accounts with full rights
	Password []string // accounts without a password
}

func securityRisks(ctx context.Context, _ secReq) (any, error) {
	return securityChecks(readSecurity(ctx), readHostFacts("/")), nil
}

func readHostFacts(root string) hostFacts {
	f := hostFacts{Kernel: unsafeKernel(root)}
	for _, p := range loosePerms(root) {
		f.Perms = append(f.Perms, p.path)
	}
	passwd, _ := os.ReadFile(filepath.Join(root, "etc/passwd"))
	shadow, _ := os.ReadFile(filepath.Join(root, "etc/shadow"))
	f.Root, f.Password = riskyAccounts(string(passwd), string(shadow))
	return f
}

// openPorts lists private services that can be reached from outside.
func openPorts(s securityState) []string {
	var out []string
	for _, l := range s.Listeners {
		name := privatePorts[l.Port]
		if l.Port == 9000 && strings.HasPrefix(l.Process, "php") {
			name = "PHP-FPM"
		}
		if name == "" || !l.Public {
			continue
		}
		// Ports published by Docker go around UFW.
		open := !s.UFW.Active || s.UFW.Incoming == "allow" || l.Process == "docker-proxy"
		for _, r := range s.UFW.Rules {
			to, _, _ := strings.Cut(strings.Fields(r.To + " ")[0], "/")
			open = open || strings.HasPrefix(r.Action, "ALLOW") && strings.HasPrefix(r.From, "Anywhere") && slices.Contains(strings.Split(to, ","), strconv.Itoa(l.Port))
		}
		if label := fmt.Sprintf("%s (:%d)", name, l.Port); open && !slices.Contains(out, label) {
			out = append(out, label)
		}
	}
	return out
}

func securityChecks(s securityState, h hostFacts) []spec.SecCheck {
	open := openPorts(s)
	f2b, f2bLink := "Enable the Fail2ban SSH jail.", "/security?tab=fail2ban"
	if !s.Fail2ban.Installed {
		f2b, f2bLink = "Install Fail2ban from the App Store.", "/apps"
	} else if s.Fail2ban.NoBlock {
		f2b = "Fail2ban counts failed logins but cannot block anyone: the firewall program it uses is missing. Save the SSH jail to install it."
	}
	fw, fwLink := "Turn on UFW so only the ports you allow are reachable.", "/security?tab=firewall"
	if !s.UFW.Installed {
		fw, fwLink = "Install UFW from the App Store, then turn it on.", "/apps"
	}
	pending := ""
	if s.PendingUpdates > 0 {
		pending = strconv.Itoa(s.PendingUpdates)
	}
	sshJail := s.Fail2ban.Running && !s.Fail2ban.NoBlock && slices.ContainsFunc(s.Fail2ban.Jails, func(j Jail) bool { return j.Name == "sshd" })
	list := []spec.SecCheck{
		{ID: "firewall", Area: "network", Level: "high", OK: s.UFW.Active, Title: "Firewall is on", Risk: "The firewall is off", Hint: fw, Link: fwLink},
		{ID: "firewall_in", Area: "network", Level: "high", OK: !s.UFW.Active || s.UFW.Incoming != "allow", Title: "Incoming traffic is denied by default", Risk: "The firewall lets everything in by default", Hint: "Set the default incoming policy to deny.", Link: "/security?tab=firewall"},
		{ID: "databases", Area: "network", Level: "high", OK: len(open) == 0, Title: "Databases are not exposed", Risk: "Private services are open to the internet", Hint: "These services can be reached from the internet. Bind them to 127.0.0.1 or block them in the firewall.", Detail: strings.Join(open, ", "), Link: "/security?tab=firewall"},
		{ID: "ssh_root", Area: "ssh", Level: "high", OK: s.SSH.PermitRootLogin != "yes", Title: "Root cannot log in with a password", Risk: "Root can log in with a password", Hint: "Set root login to “keys only” or “no”.", Link: "/security?tab=ssh"},
		{ID: "ssh_password", Area: "ssh", Level: "medium", OK: !s.SSH.PasswordAuth, Title: "SSH uses keys, not passwords", Risk: "SSH accepts passwords", Hint: "Add an SSH key, then turn off password logins.", Link: "/security?tab=ssh"},
		{ID: "ssh_tries", Area: "ssh", Level: "low", OK: s.SSH.MaxAuthTries <= safeAuthTries, Title: "Few SSH attempts per connection", Risk: "Many SSH attempts per connection", Hint: "Lower “max auth tries” to 3 or 4.", Link: "/security?tab=ssh"},
		{ID: "fail2ban", Area: "ssh", Level: "medium", OK: sshJail, Title: "Brute-force protection is active", Risk: "No brute-force protection for SSH", Hint: f2b, Link: f2bLink},
		{ID: "root_accounts", Area: "access", Level: "high", OK: len(h.Root) == 0, Title: "Only root has full rights", Risk: "Other accounts with root rights", Hint: "These accounts have the same rights as root (user id 0). Remove them unless you created them yourself.", Detail: strings.Join(h.Root, ", ")},
		{ID: "empty_password", Area: "access", Level: "high", OK: len(h.Password) == 0, Title: "Every account has a password", Risk: "Accounts without a password", Hint: "These accounts can log in without a password. Set one with “passwd NAME” in the Terminal, or lock them with “passwd -l NAME”.", Detail: strings.Join(h.Password, ", ")},
		{ID: "file_perms", Area: "system", Level: "medium", OK: len(h.Perms) == 0, Title: "System files are protected", Risk: "System files are open to other users", Hint: "Other users can change or read these system files. The repair takes only those rights away.", Detail: strings.Join(h.Perms, "\n")},
		{ID: "kernel", Area: "system", Level: "low", OK: len(h.Kernel) == 0, Title: "Kernel protections are on", Risk: "Weak kernel settings", Hint: "These kernel settings are weaker than recommended. The repair writes them to /etc/sysctl.d.", Detail: strings.Join(h.Kernel, "\n")},
		{ID: "auto_updates", Area: "updates", Level: "medium", OK: s.Unattended, Title: "Security updates install automatically", Risk: "Security updates are not installed automatically", Hint: "Turn on unattended-upgrades, so security updates of the system are installed every day."},
		{ID: "updates", Area: "updates", Level: "low", OK: s.PendingUpdates == 0, Title: "Packages are up to date", Risk: "Package updates are waiting", Hint: "Package updates are waiting.", Detail: pending},
		{ID: "reboot", Area: "updates", Level: "low", OK: !s.RebootRequired, Title: "No reboot pending", Risk: "A reboot is pending", Hint: "Updates are waiting for a reboot (usually a new kernel)."},
	}
	if s.NoSSH { // nothing to attack, and nothing to repair
		list = slices.DeleteFunc(list, func(c spec.SecCheck) bool { return c.Area == "ssh" })
	}
	for i, c := range list {
		if c.OK {
			list[i].Detail = ""
			continue
		}
		// Nothing to repair while the program itself is missing.
		if c.ID == "firewall" && !s.UFW.Installed || c.ID == "fail2ban" && !s.Fail2ban.Installed {
			continue
		}
		list[i].Fix = spec.SecurityFixes[c.ID]
	}
	return list
}

// --- accounts ---

func riskyAccounts(passwd, shadow string) (root, empty []string) {
	shells := map[string]string{}
	for l := range strings.Lines(passwd) {
		f := strings.Split(strings.TrimSpace(l), ":")
		if len(f) < 7 {
			continue
		}
		shells[f[0]] = f[6]
		if f[2] == "0" && f[0] != "root" {
			root = append(root, f[0])
		}
		if f[1] == "" {
			empty = append(empty, f[0])
		}
	}
	for l := range strings.Lines(shadow) {
		f := strings.Split(strings.TrimSpace(l), ":")
		sh := shells[f[0]]
		if len(f) > 1 && f[1] == "" && !strings.HasSuffix(sh, "/nologin") && !strings.HasSuffix(sh, "/false") && !slices.Contains(empty, f[0]) {
			empty = append(empty, f[0])
		}
	}
	return root, empty
}

// --- system files ---

type loosePerm struct {
	path string
	drop fs.FileMode // rights to take away
}

// tighten works on the open file: in a folder others can write to, its name could become a link
// to another file at any moment.
func (l loosePerm) tighten(log func(string)) error {
	f, err := os.OpenFile(l.path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	mode := fi.Mode() & (fs.ModePerm | fs.ModeSetuid | fs.ModeSetgid | fs.ModeSticky) &^ l.drop
	log(fmt.Sprintf("chmod %s %s", mode, l.path))
	return f.Chmod(mode)
}

// loosePerms finds system files with more rights than they need.
func loosePerms(root string) []loosePerm {
	var out []loosePerm
	check := func(p string, extra fs.FileMode) {
		fi, err := os.Lstat(p)
		if err != nil || fi.Mode()&fs.ModeSymlink != 0 || fi.IsDir() && fi.Mode()&fs.ModeSticky != 0 || len(out) >= 200 {
			return
		}
		if fi.Mode().Perm()&extra != 0 {
			out = append(out, loosePerm{p, extra})
		}
	}
	for pattern, extra := range map[string]fs.FileMode{
		"etc/passwd": 0o022, "etc/group": 0o022, "etc/shadow": 0o037, "etc/gshadow": 0o037, "etc/sudoers": 0o027, "etc/sudoers.d/*": 0o022,
		"etc/crontab": 0o022, "etc/ssh/sshd_config": 0o022, "etc/ssh/ssh_host_*_key": 0o077, "root/.ssh/authorized_keys": 0o022,
	} {
		files, _ := filepath.Glob(filepath.Join(root, pattern))
		for _, p := range files {
			check(p, extra)
		}
	}
	for _, d := range []string{"etc/cron.d", "etc/cron.hourly", "etc/cron.daily", "etc/cron.weekly", "etc/cron.monthly", "etc/systemd/system", "etc/profile.d", "etc/sudoers.d",
		"usr/local/bin", "usr/local/sbin", "usr/bin", "usr/sbin"} {
		dir := filepath.Join(root, d)
		check(dir, 0o002)
		list, _ := os.ReadDir(dir)
		for _, x := range list {
			check(filepath.Join(dir, x.Name()), 0o002)
		}
	}
	slices.SortFunc(out, func(a, b loosePerm) int { return strings.Compare(a.path, b.path) })
	return slices.CompactFunc(out, func(a, b loosePerm) bool { return a.path == b.path })
}

// --- kernel ---

var safeKernel = []struct {
	key  string
	want string
	also string // accepted too
}{
	{"net.ipv4.tcp_syncookies", "1", "2"},
	{"net.ipv4.conf.all.accept_redirects", "0", ""},
	{"net.ipv6.conf.all.accept_redirects", "0", ""},
	{"net.ipv4.conf.all.accept_source_route", "0", ""},
	{"kernel.randomize_va_space", "2", ""},
	{"fs.protected_symlinks", "1", ""},
	{"fs.protected_hardlinks", "1", ""},
	{"fs.suid_dumpable", "0", "2"},
}

func unsafeKernel(root string) []string {
	var out []string
	for _, k := range safeKernel {
		raw, err := os.ReadFile(filepath.Join(root, "proc/sys", strings.ReplaceAll(k.key, ".", "/")))
		if v := strings.TrimSpace(string(raw)); err == nil && v != k.want && (k.also == "" || v != k.also) {
			out = append(out, k.key+" = "+v)
		}
	}
	return out
}

const (
	kernelConf  = "/etc/sysctl.d/90-kitepanel-security.conf"
	autoUpgrade = "/etc/apt/apt.conf.d/20auto-upgrades"
)

// --- updates ---

var autoUpgradeRe = regexp.MustCompile(`(?m)^\s*APT::Periodic::Unattended-Upgrade\s+"([^"]*)"`)

func autoUpdatesOn(ctx context.Context) bool {
	if !haveCmd("unattended-upgrade") {
		return false
	}
	out, err := output(ctx, "apt-config", "dump", "APT::Periodic::Unattended-Upgrade")
	return err == nil && parseAutoUpgrade(out)
}

func parseAutoUpgrade(conf string) bool {
	m := autoUpgradeRe.FindStringSubmatch(conf)
	return m != nil && m[1] != "" && m[1] != "0"
}

// --- repairs ---

// securityFix repairs each check on its own: one that fails does not stop the others.
func (e *Executor) securityFix(ctx context.Context, j spec.SecurityJob, keep func() error) error {
	var failed []error
	for _, id := range j.Fixes {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := e.fixOne(ctx, id, j.KeepPorts, keep); err != nil {
			e.Log(id + ": " + err.Error())
			failed = append(failed, err)
		}
	}
	return errors.Join(failed...)
}

func (e *Executor) fixOne(ctx context.Context, id string, ports []int, keep func() error) error {
	switch id {
	case "firewall", "firewall_in":
		if !e.DryRun && !haveCmd("ufw") {
			return errors.New("UFW is not installed: install it from the App Store")
		}
		if err := keep(); err != nil {
			return err
		}
		if id == "firewall_in" {
			return e.cmd(ctx, "ufw", "default", "deny", "incoming")
		}
		return e.cmd(ctx, "ufw", "--force", "enable")
	case "ssh_tries":
		if e.DryRun {
			return nil
		}
		c := sshStatus(ctx).SSHConfig
		if c.MaxAuthTries <= safeAuthTries {
			return nil
		}
		c.MaxAuthTries = safeAuthTries
		if err := c.Validate(); err != nil {
			return err
		}
		return e.applySSH(ctx, c, ports)
	case "fail2ban":
		if !e.DryRun && !haveCmd("fail2ban-client") {
			return errors.New("Fail2ban is not installed: install it from the App Store")
		}
		jail := spec.JailConfig{Enabled: true, MaxRetry: 5, FindTime: 600, BanTime: 3600}
		if cur := readJailConfig(); cur != nil && !e.DryRun {
			cur.Enabled = true
			if cur.Validate() == nil {
				jail = *cur
			}
		}
		return e.applyJail(ctx, jail, e.sshPort(ctx), "restart")
	case "auto_updates":
		if e.DryRun || !haveCmd("unattended-upgrade") {
			_ = e.cmd(ctx, "apt-get", "update") // one broken source must not stop the install
			if err := e.cmd(ctx, "apt-get", "install", "-y", "--no-install-recommends", "unattended-upgrades"); err != nil {
				return errors.New("could not install unattended-upgrades")
			}
		}
		return e.writeFile(autoUpgrade, []byte("APT::Periodic::Update-Package-Lists \"1\";\nAPT::Periodic::Unattended-Upgrade \"1\";\n"), 0o644)
	case "updates":
		if err := e.cmd(ctx, "apt-get", "update"); err != nil {
			return errors.New("could not read the package lists")
		}
		return e.cmd(ctx, "apt-get", "upgrade", "-y")
	case "kernel":
		b := strings.Builder{}
		b.WriteString("# Managed by KitePanel\n")
		for _, k := range safeKernel {
			if e.DryRun || fileExists("/proc/sys/"+strings.ReplaceAll(k.key, ".", "/")) {
				fmt.Fprintf(&b, "%s = %s\n", k.key, k.want)
			}
		}
		if err := e.writeFile(kernelConf, []byte(b.String()), 0o644); err != nil {
			return err
		}
		return e.cmd(ctx, "sysctl", "-e", "-p", kernelConf)
	case "file_perms":
		if e.DryRun {
			return nil
		}
		for _, p := range loosePerms("/") {
			if err := p.tighten(e.Log); err != nil {
				return err
			}
		}
		return nil
	}
	return errors.New("this risk has no automatic repair")
}
