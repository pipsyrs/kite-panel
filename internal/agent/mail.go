package agent

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
)

func mailInstalled() bool { return fileExists(mailMarker) }

// mailStep is the App Store recipe's own step: "setup" after the packages are installed,
// "remove" after they are gone. Mailboxes stay until the app is deleted with its data.
func (e *Executor) mailStep(ctx context.Context, action string) error {
	switch action {
	case "setup":
		return e.mailSetup(ctx)
	case "remove":
		for _, p := range []string{dovecotDropIn, dkimDropIn, mailVhost, mailJail, mailCertHook, mailMarker} {
			if err := e.removeFile(p); err != nil {
				return err
			}
		}
		if !e.DryRun {
			_ = os.RemoveAll(mailDKIMSock)
			if ufwStatus(ctx).Active {
				for _, p := range mailPorts {
					_ = e.cmd(ctx, "ufw", "delete", "allow", p+"/tcp")
				}
			}
		}
		_ = e.cmd(ctx, "systemctl", "daemon-reload")
		if haveCmd("nginx") && e.cmd(ctx, "nginx", "-t") == nil {
			_ = e.cmd(ctx, "systemctl", "reload", "nginx")
		}
		if haveCmd("fail2ban-client") {
			_ = e.cmd(ctx, "fail2ban-client", "reload")
		}
		return nil
	}
	return errors.New("unknown mail server step")
}

func (e *Executor) mailSetup(ctx context.Context) error {
	if !e.DryRun {
		if _, err := user.Lookup(mailUser); err != nil {
			if err := e.cmd(ctx, "useradd", "--system", "--user-group", "--home-dir", spec.MailRoot, "--no-create-home", "--shell", "/usr/sbin/nologin", mailUser); err != nil {
				return errors.New("could not create the mail user")
			}
		}
	}
	// The socket folder is inside Postfix's chroot; Postfix reaches it through the group.
	if err := e.cmd(ctx, "usermod", "-aG", "opendkim", "postfix"); err != nil {
		return err
	}
	for _, d := range []struct {
		path, owner string
		mode        os.FileMode
	}{{mailDir, "root", 0o711}, {mailDKIMDir, "opendkim", 0o700}, {mailDKIMSock, "opendkim", 0o750}, {spec.MailRoot, mailUser, 0o700}} {
		if err := e.mkdirOwned(d.path, d.mode, d.owner); err != nil {
			return err
		}
	}
	for p, body := range map[string]string{dovecotDropIn: dovecotUnit, dkimDropIn: dkimUnit} {
		if err := e.writeFile(p, []byte(body), 0o644); err != nil {
			return err
		}
	}
	if err := e.cmd(ctx, "systemctl", "daemon-reload"); err != nil {
		return err
	}
	if !e.DryRun {
		if ufwStatus(ctx).Active {
			for _, p := range mailPorts {
				_ = e.cmd(ctx, "ufw", "allow", p+"/tcp", "comment", "Mail")
			}
		}
	}
	state := savedMailState() // kept when the app was removed without its data
	if err := e.applyMail(ctx, state); err != nil {
		return err
	}
	return e.writeFile(mailMarker, []byte("mailserver\n"), 0o644)
}

// savedMailState is the last state written here, or an empty one.
func savedMailState() spec.MailState {
	s := spec.MailState{MaxMessageMB: 25}
	if b, err := os.ReadFile(mailStateFile); err == nil {
		var saved spec.MailState
		if json.Unmarshal(b, &saved) == nil && saved.Validate() == nil {
			return saved
		}
	}
	return s
}

// MailSync writes the complete state, then deletes what the panel asked to.
func (e *Executor) MailSync(ctx context.Context, j spec.MailJob) error {
	if err := j.Validate(); err != nil {
		return err
	}
	if !e.DryRun && !mailInstalled() {
		return errors.New("the mail server is not installed: install it from the App Store")
	}
	if err := e.applyMail(ctx, j.State); err != nil {
		return err
	}
	if j.DropMailbox != "" && !slices.ContainsFunc(j.State.Mailboxes, func(m spec.Mailbox) bool { return m.Address == j.DropMailbox }) {
		local, d, _ := strings.Cut(j.DropMailbox, "@")
		if err := e.dropMail(spec.MailRoot + "/" + d + "/" + local); err != nil {
			return err
		}
	}
	if j.DropDomain != "" && !slices.Contains(j.State.Domains, j.DropDomain) {
		if err := e.dropMail(spec.MailRoot + "/" + j.DropDomain); err != nil {
			return err
		}
		return e.removeFile(mailDKIMDir + "/" + j.DropDomain + ".key")
	}
	return nil
}

func (e *Executor) dropMail(p string) error {
	e.Log("delete " + p)
	if e.DryRun {
		return nil
	}
	return os.RemoveAll(p)
}

// mailHost is the name the server introduces itself with.
func mailHost(s spec.MailState) string {
	if s.Hostname != "" {
		return s.Hostname
	}
	h, _ := os.Hostname()
	if h = spec.NormalizeDomain(h); spec.ValidDomain(h) {
		return h
	}
	return "localhost.localdomain"
}

func (e *Executor) applyMail(ctx context.Context, s spec.MailState) error {
	host := mailHost(s)
	crt, key, err := e.mailCert(host)
	if err != nil {
		return err
	}
	ver := "2.3.0"
	if !e.DryRun {
		if ver, err = output(ctx, "dovecot", "--version"); err != nil {
			return errors.New("Dovecot is not installed")
		}
	}
	dovecot, v24, err := renderDovecot(ver, crt, key)
	if err != nil {
		return err
	}
	for _, d := range s.Domains {
		if err := e.ensureDKIM(d); err != nil {
			return fmt.Errorf("DKIM key of %s: %w", d, err)
		}
	}
	keys, signing := renderDKIMTables(s.Domains)
	files := map[string]string{mailDir + "/dkim.keys": keys, mailDir + "/dkim.signing": signing, mailOpenDKIM: renderOpenDKIM(), mailDovecot: dovecot, mailCertHook: mailHookScript}
	for n, body := range renderMailTables(s) {
		files[mailDir+"/"+n] = body
	}
	for p, body := range files {
		mode := os.FileMode(0o644)
		if p == mailCertHook {
			mode = 0o755
		}
		if err := e.writeFile(p, []byte(body), mode); err != nil {
			return err
		}
	}
	if err := e.writeSecret(mailUsers, []byte(renderMailUsers(s, v24)), "dovecot"); err != nil {
		return err
	}
	if err := e.cmd(ctx, "postconf", append([]string{"-e"}, postfixMain(host, s, crt, key)...)...); err != nil {
		return errors.New("could not set up Postfix")
	}
	services, options := postfixSubmission()
	if err := e.cmd(ctx, "postconf", append([]string{"-M", "-e"}, services...)...); err != nil {
		return errors.New("could not set up Postfix")
	}
	if err := e.cmd(ctx, "postconf", append([]string{"-P", "-e"}, options...)...); err != nil {
		return errors.New("could not set up Postfix")
	}
	if err := e.cmd(ctx, "postfix", "check"); err != nil {
		return errors.New("Postfix refused the configuration; see the log above")
	}
	if !e.DryRun {
		if out, err := output(ctx, "doveconf", "-c", mailDovecot, "-n"); err != nil {
			e.logOutput(out)
			return errors.New("Dovecot refused the configuration; see the log above")
		}
	}
	for _, svc := range []string{"opendkim", "dovecot", "postfix"} {
		if err := e.cmd(ctx, "systemctl", "enable", svc); err != nil {
			return err
		}
		// OpenDKIM has no useful reload, and a package starts the others with its own config.
		op := "reload-or-restart"
		if svc == "opendkim" || !mailInstalled() {
			op = "restart"
		}
		if err := e.cmd(ctx, "systemctl", op, svc); err != nil {
			e.logJournal(ctx, svc)
			return fmt.Errorf("%s did not start; see the log above", svc)
		}
	}
	e.mailBans(ctx)
	b, _ := json.Marshal(s)
	return e.writeSecret(mailStateFile, b, "root")
}

// mailBans adds the Fail2ban rules once Fail2ban is installed.
func (e *Executor) mailBans(ctx context.Context) {
	if e.DryRun || !haveCmd("fail2ban-client") {
		return
	}
	if cur, _ := os.ReadFile(mailJail); string(cur) == mailJailConf {
		return
	}
	if err := e.writeFile(mailJail, []byte(mailJailConf), 0o644); err == nil {
		if e.cmd(ctx, "fail2ban-client", "reload") != nil {
			_ = os.Remove(mailJail)
			_ = e.cmd(ctx, "fail2ban-client", "reload")
		}
	}
}

// writeSecret writes a file that only root and one group may read. Its content is not logged.
func (e *Executor) writeSecret(p string, data []byte, group string) error {
	e.Log("write " + p)
	if e.DryRun {
		return nil
	}
	gid := 0
	if group != "root" {
		g, err := user.LookupGroup(group)
		if err != nil {
			return err
		}
		gid, _ = strconv.Atoi(g.Gid)
	}
	f, err := os.CreateTemp(filepath.Dir(p), ".kp-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err == nil {
		err = f.Chown(0, gid)
	}
	if err == nil {
		err = f.Chmod(0o640)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), p)
}

// --- DKIM ---

// ensureDKIM makes a domain's signing key once: changing it would need new DNS records.
func (e *Executor) ensureDKIM(domain string) error {
	p := mailDKIMDir + "/" + domain + ".key"
	if e.DryRun {
		e.Log("would make a DKIM key for " + domain)
		return nil
	}
	if fileExists(p) {
		return nil
	}
	e.Log("make a DKIM key for " + domain)
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return err
	}
	if err := os.WriteFile(p, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k)}), 0o600); err != nil {
		return err
	}
	uid, gid, err := lookupIDs("opendkim")
	if err != nil {
		return err
	}
	return os.Chown(p, uid, gid)
}

// dkimRecord is the public half, as the value of the DNS record.
func dkimRecord(domain string) string {
	b, err := os.ReadFile(mailDKIMDir + "/" + domain + ".key")
	if err != nil {
		return ""
	}
	block, _ := pem.Decode(b)
	if block == nil {
		return ""
	}
	k, err := x509.ParsePKCS1PrivateKey(block.Bytes)
	if err != nil {
		return ""
	}
	pub, err := x509.MarshalPKIXPublicKey(&k.PublicKey)
	if err != nil {
		return ""
	}
	return "v=DKIM1; k=rsa; p=" + base64.StdEncoding.EncodeToString(pub)
}

// --- certificate ---

// readCert returns the first certificate of a PEM file.
func readCert(p string) *x509.Certificate {
	b, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	block, _ := pem.Decode(b)
	if block == nil {
		return nil
	}
	c, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil
	}
	return c
}

// letsEncryptFor finds a valid Let's Encrypt certificate for host: its own, or a website's.
func letsEncryptFor(host string) (crt, key string) {
	var until time.Time
	dirs, _ := filepath.Glob(etcRoot + "/letsencrypt/live/*")
	for _, d := range dirs {
		c := readCert(d + "/fullchain.pem")
		if c == nil || c.VerifyHostname(host) != nil || time.Now().After(c.NotAfter) || !c.NotAfter.After(until) || !fileExists(d+"/privkey.pem") {
			continue
		}
		crt, key, until = d+"/fullchain.pem", d+"/privkey.pem", c.NotAfter
	}
	return crt, key
}

// mailCert picks the certificate for host; a self-signed one until there is a real one.
func (e *Executor) mailCert(host string) (crt, key string, err error) {
	if crt, key = letsEncryptFor(host); crt != "" {
		return crt, key, nil
	}
	if !e.DryRun && (!fileExists(mailSelfCert) || !fileExists(mailSelfKey)) {
		if err := writeSelfSigned(mailSelfCert, mailSelfKey); err != nil {
			return "", "", err
		}
	}
	return mailSelfCert, mailSelfKey, nil
}

// MailCert gets a Let's Encrypt certificate for the mail server's name.
func (e *Executor) MailCert(ctx context.Context, j spec.MailJob) error {
	if err := j.Validate(); err != nil {
		return err
	}
	host := j.State.Hostname
	if host == "" {
		return errors.New("set the mail server's name first")
	}
	if !e.DryRun {
		if !mailInstalled() {
			return errors.New("the mail server is not installed: install it from the App Store")
		}
		if !haveCmd("certbot") {
			return errors.New("certbot is not installed: install it from the App Store")
		}
	}
	args := []string{"certonly", "--cert-name", host, "-d", host, "--non-interactive", "--agree-tos", "--keep-until-expiring"}
	if j.Email != "" {
		args = append(args, "-m", j.Email)
	} else {
		args = append(args, "--register-unsafely-without-email")
	}
	if e.DryRun || haveCmd("nginx") {
		if err := e.mkdirOwned(spec.ACMERoot, 0o755, "root"); err != nil {
			return err
		}
		if !nginxServes(host) {
			if err := e.withRollback(ctx, mailVhost, []byte(renderMailVhost(host)), 0o644, []string{"nginx", "-t"}, []string{"systemctl", "reload", "nginx"}); err != nil {
				return err
			}
		}
		args = append(args, "--webroot", "-w", spec.ACMERoot)
	} else {
		args = append(args, "--standalone")
	}
	if err := e.cmd(ctx, "certbot", args...); err != nil {
		return errors.New("certificate request failed: check that " + host + " points to this server and port 80 is reachable")
	}
	return e.applyMail(ctx, j.State)
}

// nginxServes reports whether a website already answers for host, and so for its checks.
func nginxServes(host string) bool {
	re := regexp.MustCompile(`(?m)^\s*server_name\s[^;]*\b` + regexp.QuoteMeta(host) + `[\s;]`)
	confs, _ := filepath.Glob("/etc/nginx/conf.d/kp-*.conf")
	for _, c := range confs {
		if b, err := os.ReadFile(c); err == nil && re.Match(b) {
			return true
		}
	}
	return false
}

// --- status ---

type mailStatus struct {
	Host        string            `json:"host"`
	IP          string            `json:"ip,omitempty"` // public IPv4, "" behind NAT
	Services    map[string]string `json:"services"`
	Certificate string            `json:"certificate"` // letsencrypt | self-signed
	CertExpires int64             `json:"cert_expires"`
	DKIM        map[string]string `json:"dkim"`  // domain -> DNS record value
	Usage       map[string]int64  `json:"usage"` // mailbox -> bytes
	Queue       int               `json:"queue"` // messages waiting to be sent
	Port25      string            `json:"port25,omitempty"`
}

// probeHost receives mail for half the world: if it cannot be reached on port 25, nobody can.
const probeHost = "gmail-smtp-in.l.google.com:25"

func (r *RPC) mailStatus(ctx context.Context, req protocol.Request) (any, error) {
	var q struct {
		Probe bool `json:"probe"` // also try outgoing port 25, which many providers block
	}
	if err := params(req, &q); err != nil {
		return nil, err
	}
	st := mailStatus{Services: map[string]string{}, DKIM: map[string]string{}, Usage: map[string]int64{}, Certificate: "self-signed"}
	if r.DryRun || !mailInstalled() {
		return st, nil
	}
	s := savedMailState()
	st.Host, st.IP = mailHost(s), publicIPv4()
	out, _ := output(ctx, "systemctl", append([]string{"is-active"}, mailUnits(ctx)...)...)
	for i, l := range strings.Fields(out) {
		if i < len(mailServices) {
			st.Services[mailServices[i]] = l
		}
	}
	crt, _ := letsEncryptFor(st.Host)
	if crt != "" {
		st.Certificate = "letsencrypt"
	} else {
		crt = mailSelfCert
	}
	if c := readCert(crt); c != nil {
		st.CertExpires = c.NotAfter.Unix()
	}
	for _, d := range s.Domains {
		st.DKIM[d] = dkimRecord(d)
	}
	if len(s.Mailboxes) > 0 {
		out, _ := output(ctx, "doveadm", "-c", mailDovecot, "-f", "tab", "quota", "get", "-A")
		st.Usage = parseQuota(out)
	}
	if out, err := output(ctx, "postqueue", "-j"); err == nil {
		st.Queue = strings.Count(out, "\"queue_id\"")
	}
	if q.Probe {
		st.Port25 = "blocked"
		if c, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp4", probeHost); err == nil {
			c.Close()
			st.Port25 = "open"
		}
	}
	return st, nil
}

// publicIPv4 is the address this server sends from; nothing is sent to find out.
func publicIPv4() string {
	c, err := net.Dial("udp4", "192.0.2.1:9")
	if err != nil {
		return ""
	}
	defer c.Close()
	a, ok := c.LocalAddr().(*net.UDPAddr)
	if !ok || a.IP.IsPrivate() || !a.IP.IsGlobalUnicast() {
		return ""
	}
	return a.IP.String()
}

// parseQuota reads `doveadm -f tab quota get -A`: user, quota name, type, value (KB), limit, %.
func parseQuota(out string) map[string]int64 {
	use := map[string]int64{}
	for _, l := range strings.Split(out, "\n") {
		f := strings.Split(strings.TrimRight(l, "\r"), "\t")
		if len(f) < 4 || f[2] != "STORAGE" {
			continue
		}
		if kb, err := strconv.ParseInt(f[3], 10, 64); err == nil {
			use[f[0]] = kb * 1024
		}
	}
	return use
}

// --- full server backup ---

const mailMember = "mail.tar.gz"

// backupMail archives the mailboxes, DKIM keys and settings.
func (e *Executor) backupMail(ctx context.Context, dst string) error {
	if e.DryRun {
		e.Log("would archive the mail server")
		return os.WriteFile(dst, []byte("dry-run mail\n"), 0o600)
	}
	if !mailInstalled() {
		return errors.New("the mail server is not installed")
	}
	rel := func(p string) string { return strings.TrimPrefix(p, "/") }
	if err := e.cmdQuietTar(ctx, "--create", "--gzip", "--file", dst, "--warning=no-file-changed", "--warning=no-file-removed", "--ignore-failed-read",
		"--hard-dereference", // Dovecot links one message for several mailboxes; each gets its own copy
		"-C", "/", rel(mailStateFile), rel(mailDKIMDir), rel(spec.MailRoot)); err != nil {
		return err
	}
	return os.Chmod(dst, 0o600)
}

// mailMemberAllowed accepts the state, DKIM keys and mail folders.
func mailMemberAllowed(h *tar.Header) bool {
	name := path.Clean(h.Name)
	for _, p := range []string{mailStateFile, mailDKIMDir, spec.MailRoot} {
		p = strings.TrimPrefix(p, "/")
		if name == p || strings.HasPrefix(name, p+"/") {
			return true
		}
	}
	return false
}

// restoreMail replaces the mail server's data and sets it up with the saved state.
func (e *Executor) restoreMail(ctx context.Context, r io.Reader) error {
	if e.DryRun {
		e.Log("would restore the mail server")
		return nil
	}
	if !mailInstalled() {
		return errors.New("the mail server could not be installed")
	}
	stage, err := os.MkdirTemp(filepath.Dir(spec.MailRoot), ".kp-mail-restore-") // same disk as the mail
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	gz, err := gzip.NewReader(r)
	if err != nil {
		return errors.New("damaged mail archive")
	}
	root, err := os.OpenRoot(stage) // nothing can be written outside of it
	if err != nil {
		return err
	}
	defer root.Close()
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return errors.New("damaged mail archive")
		}
		if !mailMemberAllowed(h) {
			return fmt.Errorf("refusing %q: not a mail file", h.Name)
		}
		if h.Typeflag != tar.TypeReg && h.Typeflag != tar.TypeDir {
			e.Log("skipped " + h.Name + ": not a plain file")
			continue
		}
		if err := extractMember(root, path.Clean(h.Name), h, tr); err != nil {
			return err
		}
	}
	b, err := os.ReadFile(stage + mailStateFile)
	var s spec.MailState
	if err != nil || json.Unmarshal(b, &s) != nil {
		return errors.New("the mail settings are missing in the backup")
	}
	if err := s.Validate(); err != nil {
		return err
	}
	_ = e.cmd(ctx, "systemctl", "stop", "postfix", "dovecot")
	defer func() { // also when something below fails
		cctx, cancel := cleanupContext(ctx)
		defer cancel()
		_ = e.cmd(cctx, "systemctl", "start", "dovecot", "postfix")
	}()
	// User ids differ between servers, so ownership is set anew.
	for _, d := range []struct{ path, owner string }{{spec.MailRoot, mailUser}, {mailDKIMDir, "opendkim"}} {
		if !fileExists(stage + d.path) {
			continue
		}
		if err := e.cmd(ctx, "chown", "-R", d.owner+":"+d.owner, stage+d.path); err != nil {
			return err
		}
		if err := os.Chmod(stage+d.path, 0o700); err != nil {
			return err
		}
		old := d.path + ".kp-old"
		_ = os.RemoveAll(old)
		if err := os.Rename(d.path, old); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := e.cmd(ctx, "mv", "-T", "--", stage+d.path, d.path); err != nil { // may cross disks
			_ = os.RemoveAll(d.path)
			_ = os.Rename(old, d.path)
			return errors.New("the mail files could not be moved into place; the previous ones were kept")
		}
		_ = os.RemoveAll(old)
	}
	return e.applyMail(ctx, s)
}

func extractMember(root *os.Root, name string, h *tar.Header, r io.Reader) error {
	if h.Typeflag == tar.TypeDir {
		return root.MkdirAll(name, 0o700)
	}
	if err := root.MkdirAll(path.Dir(name), 0o700); err != nil {
		return err
	}
	f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return root.Chtimes(name, h.ModTime, h.ModTime) // the date mail programs show
}

// mailRunning is the worst state of the mail server's programs, for the App Store.
func mailRunning(ctx context.Context) string {
	out, _ := exec.CommandContext(ctx, "systemctl", append([]string{"is-active"}, mailUnits(ctx)...)...).Output()
	for _, s := range strings.Fields(string(out)) {
		if s != "active" {
			return s
		}
	}
	return "active"
}
