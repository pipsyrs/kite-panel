package agent

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/kitepanel/kitepanel/internal/spec"
)

// What the backup of one website (spec.ActionSiteBackup) has beyond a full backup.

const (
	certMember = "cert.tar.gz"
	maxCert    = 4 << 20
)

func certDir(domain string) string { return etcRoot + "/letsencrypt/live/" + domain }

// certPaths are the files certbot keeps for one website, relative to etcRoot. The ACME account
// stays out: a second one makes certbot ask which to use, which fails without a terminal.
func certPaths(domain string) []string {
	return []string{"letsencrypt/live/" + domain, "letsencrypt/archive/" + domain, "letsencrypt/renewal/" + domain + ".conf", "letsencrypt/kitepanel-dns/" + domain + ".ini"}
}

// backupCert archives a website's certificate; false when it has none.
func (e *Executor) backupCert(ctx context.Context, domain, dst string) (bool, error) {
	if !fileExists(certDir(domain)+"/fullchain.pem") || e.DryRun {
		return false, nil
	}
	args := []string{"--create", "--gzip", "--file", dst, "-C", etcRoot}
	for _, p := range certPaths(domain) {
		if fileExists(etcRoot + "/" + p) {
			args = append(args, p)
		}
	}
	if err := e.cmdQuietTar(ctx, args...); err != nil {
		return false, err
	}
	return true, os.Chmod(dst, 0o600)
}

// certAllowed reports whether a member of cert.tar.gz belongs to the website's certificate.
func certAllowed(h *tar.Header, domain string) bool {
	name := path.Clean(h.Name)
	own := func(n string) bool {
		return slices.ContainsFunc(certPaths(domain), func(p string) bool { return n == p || strings.HasPrefix(n, p+"/") })
	}
	switch h.Typeflag {
	case tar.TypeReg, tar.TypeDir:
		return own(name)
	case tar.TypeSymlink:
		return own(name) && !path.IsAbs(h.Linkname) && own(path.Join(path.Dir(name), h.Linkname))
	}
	return false
}

var acmeAccountRe = regexp.MustCompile(`(?m)^account = ([0-9a-f]{32})\s*$`)

// restoreCert puts a website's certificate back when the server has none for it any more.
func (e *Executor) restoreCert(ctx context.Context, domain string, r io.Reader, warn func(string)) error {
	if fileExists(certDir(domain)) {
		e.Log("the certificate on this server is kept")
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(r, maxCert))
	if err != nil {
		return err
	}
	gz, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return errors.New("damaged archive")
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return errors.New("damaged archive")
		}
		if !certAllowed(h, domain) {
			return fmt.Errorf("refusing %q: it is not part of this website's certificate", h.Name)
		}
	}
	if e.DryRun {
		e.Log("would restore the certificate of " + domain)
		return nil
	}
	if err := os.MkdirAll(etcRoot+"/letsencrypt", 0o755); err != nil {
		return err
	}
	if err := e.runInput(ctx, string(raw), "tar", "--extract", "--gzip", "--no-same-owner", "--file", "-", "-C", etcRoot); err != nil {
		return errors.New("could not extract it")
	}
	if err := e.renewHere(ctx, domain); err != nil {
		warn("the SSL certificate was restored but may not renew by itself: issue it again under SSL before it expires (" + err.Error() + ")")
	}
	return nil
}

var (
	acmeServerRe = regexp.MustCompile(`(?m)^server = https://([a-z0-9.-]+)/directory\s*$`)
	dnsPluginRe  = regexp.MustCompile(`(?m)^authenticator = dns-([a-z0-9]+)\s*$`)
)

const certHook = "systemctl reload nginx"

var (
	renewalLineRe = regexp.MustCompile(`^[ \t]*([A-Za-z0-9_.*-]+)[ \t]*=[ \t]*([\x20-\x7e]*?)[ \t]*$`)
	renewalValues = map[string]*regexp.Regexp{
		"version":        regexp.MustCompile(`^[0-9.]+$`),
		"account":        regexp.MustCompile(`^[0-9a-f]{32}$`),
		"server":         regexp.MustCompile(`^https://[a-z0-9.-]+/directory$`),
		"authenticator":  regexp.MustCompile(`^(webroot|dns-[a-z0-9]+)$`),
		"key_type":       regexp.MustCompile(`^[a-z]+$`),
		"elliptic_curve": regexp.MustCompile(`^[a-z0-9]+$`),
		"rsa_key_size":   regexp.MustCompile(`^[0-9]+$`),
		"webroot_path":   regexp.MustCompile(`^` + regexp.QuoteMeta(spec.ACMERoot) + `,?$`),
		"renew_hook":     regexp.MustCompile(`^` + certHook + `$`),
	}
	dnsWaitRe = regexp.MustCompile(`^dns_[a-z0-9]+_propagation_seconds$`)
	dnsCredRe = regexp.MustCompile(`^dns_[a-z0-9]+_credentials$`)
)

// cleanRenewal keeps only what KitePanel's own certificates have in a certbot renewal file:
// certbot runs the hooks in it as root, and the file may come from anywhere. renews is false when
// what is left cannot renew the certificate.
func cleanRenewal(conf []byte, domain string) (out []byte, renews bool) {
	var b bytes.Buffer
	for _, l := range strings.Split(string(conf), "\n") {
		if s := strings.TrimSpace(l); s == "[renewalparams]" || s == "[[webroot_map]]" {
			b.WriteString(s + "\n")
			continue
		}
		m := renewalLineRe.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		k, v := m[1], m[2]
		ok := false
		switch {
		case renewalValues[k] != nil:
			ok = renewalValues[k].MatchString(v)
			renews = renews || ok && k == "authenticator"
		case k == "archive_dir":
			ok = v == "/etc/letsencrypt/archive/"+domain
		case k == "cert" || k == "privkey" || k == "chain" || k == "fullchain":
			ok = v == "/etc/letsencrypt/live/"+domain+"/"+k+".pem"
		case dnsWaitRe.MatchString(k):
			_, err := strconv.Atoi(v)
			ok = err == nil
		case dnsCredRe.MatchString(k):
			ok = v == dnsCredDir+"/"+domain+".ini"
		default: // [[webroot_map]]
			ok = v == spec.ACMERoot && spec.ValidDomain(k)
		}
		if ok {
			b.WriteString(k + " = " + v + "\n")
		}
	}
	return b.Bytes(), renews
}

// renewHere lets this server renew a certificate made on another one: with its own ACME account,
// and with the DNS plugin the certificate needs.
func (e *Executor) renewHere(ctx context.Context, domain string) error {
	file := etcRoot + "/letsencrypt/renewal/" + domain + ".conf"
	conf, err := os.ReadFile(file)
	if err != nil {
		return errors.New("its renewal settings are missing")
	}
	conf, renews := cleanRenewal(conf, domain)
	if err := os.WriteFile(file, conf, 0o600); err != nil {
		return err
	}
	if !renews {
		return errors.New("it was not issued by KitePanel")
	}
	if m := dnsPluginRe.FindSubmatch(conf); m != nil && spec.DNSPlugins[string(m[1])].TokenKey != "" {
		pkg := "python3-certbot-dns-" + string(m[1])
		if _, ok := dpkgInstalledSet(ctx)[pkg]; !ok {
			if err := e.cmd(ctx, "apt-get", "install", "-y", "-q", pkg); err != nil {
				return errors.New("could not install " + pkg)
			}
		}
	}
	acc, srv := acmeAccountRe.FindSubmatch(conf), acmeServerRe.FindSubmatch(conf)
	if acc == nil || srv == nil {
		return nil
	}
	dir := etcRoot + "/letsencrypt/accounts/" + string(srv[1]) + "/directory/"
	if fileExists(dir + string(acc[1])) {
		return nil
	}
	mine, _ := filepath.Glob(dir + "*")
	if len(mine) == 0 {
		if err := e.cmd(ctx, "certbot", "register", "--non-interactive", "--agree-tos", "--register-unsafely-without-email"); err != nil {
			return errors.New("this server has no Let's Encrypt account")
		}
		if mine, _ = filepath.Glob(dir + "*"); len(mine) == 0 {
			return errors.New("this server has no Let's Encrypt account")
		}
	}
	return os.WriteFile(file, acmeAccountRe.ReplaceAll(conf, []byte("account = "+filepath.Base(mine[0]))), 0o600)
}

// dbUserExists reports whether a database server has a login; true when it cannot tell.
func (e *Executor) dbUserExists(ctx context.Context, engine, user string) bool {
	if e.DryRun {
		return false
	}
	if !spec.ValidIdent(user) {
		return true
	}
	q := fmt.Sprintf("SELECT COUNT(*) FROM mysql.user WHERE User='%s'", user)
	if engine == "postgresql" {
		q = fmt.Sprintf("SELECT COUNT(*) FROM pg_roles WHERE rolname='%s'", user)
	}
	out, err := dbQuery(ctx, engine, q)
	return err != nil || strings.TrimSpace(out) != "0"
}

func dbKey(d spec.FullDB) string { return d.Engine + "-" + d.Name }

// asOnServer makes a website's backup fit what the panel has now: a website made again since has
// another user. Restored together with its files, whose configuration names the old login, a
// database gets that login back: the result maps those databases to the user they have now. A
// database restored alone keeps the login it has.
//
// The file may come from anywhere: a login that exists on this server and is not this database's
// own is never taken over. userExists asks the server for one.
func asOnServer(m *fullManifest, j *spec.FullBackupJob, userExists func(engine, user string) bool, warn func(string)) map[string]string {
	for _, s := range j.Sites {
		if m.Sites[0].Flat != s.Flat {
			warn("the website had another folder layout when it was backed up: check its document root")
		}
		m.Sites[0].User, m.Sites[0].Flat = s.User, s.Flat
	}
	back := map[string]string{}
	withFiles := slices.Contains(j.Parts, "sites")
	for i := range m.Databases {
		d := &m.Databases[i]
		k := slices.IndexFunc(j.Databases, func(x spec.FullDB) bool { return dbKey(x) == dbKey(*d) })
		if k < 0 {
			continue
		}
		used := slices.ContainsFunc(j.Databases, func(x spec.FullDB) bool { return x.Engine == d.Engine && x.User == d.User && x.Name != d.Name }) ||
			(&spec.Database{Engine: d.Engine, Name: d.Name, User: d.User}).Validate(false) != nil ||
			d.User != j.Databases[k].User && userExists(d.Engine, d.User)
		if withFiles && !used {
			back[dbKey(*d)] = j.Databases[k].User
			continue
		}
		if withFiles {
			warn("the database user " + d.User + " belongs to another database now: set " + j.Databases[k].User + " in the website's configuration")
		}
		d.User = j.Databases[k].User
	}
	return back
}

// restoreDBLogin gives an existing database's login the password it had in the backup, and removes
// the user it had since when that was another one.
func (e *Executor) restoreDBLogin(ctx context.Context, d spec.FullDB, users []dbUser, old string) error {
	i := slices.IndexFunc(users, func(u dbUser) bool { return u.Engine == d.Engine && u.User == d.User })
	if e.DryRun {
		e.Log("would set the login of " + d.Name + " as in the backup")
		return nil
	}
	if i < 0 {
		return errors.New("its password is not in the backup")
	}
	sql, err := loginSQL("ALTER", users[i], mysqlIsMariaDB(ctx))
	if err != nil {
		return err
	}
	name, args := dbClient(d.Engine)
	if err := e.sqlExec(ctx, name, args, []string{sql}); err != nil {
		return err
	}
	if old != d.User {
		drop := fmt.Sprintf("DROP USER IF EXISTS '%s'@'localhost';", old)
		if d.Engine == "postgresql" {
			drop = fmt.Sprintf(`DROP ROLE IF EXISTS "%s";`, old)
		}
		if err := e.sqlExec(ctx, name, args, []string{drop}); err != nil {
			e.Log("the former user " + old + " was not removed: " + err.Error())
		}
	}
	return nil
}

func mysqlIsMariaDB(ctx context.Context) bool {
	if mysqlCLI() == "" {
		return false
	}
	ver, _ := sqlOut(ctx, mysqlCLI(), "--version")
	return strings.Contains(ver, "MariaDB")
}

var mariaHashRe = regexp.MustCompile(`^[A-Za-z0-9*+/=.$_-]{1,300}$`)

// loginSQL creates ("CREATE") or changes ("ALTER") a database login with a saved password hash.
func loginSQL(verb string, u dbUser, mariaDB bool) (string, error) {
	if !spec.ValidIdent(u.User) {
		return "", errors.New("invalid user in the backup")
	}
	if u.Engine == "postgresql" {
		if !pgHashRe.MatchString(u.Hash) {
			return "", errors.New("its password is not in the backup")
		}
		return fmt.Sprintf(`%s ROLE "%s" LOGIN PASSWORD '%s';`, verb, u.User, u.Hash), nil
	}
	if u.Hash == "" || !authPluginRe.MatchString(u.Plugin) || !hexRe.MatchString(u.Hash) {
		return "", errors.New("its password is not in the backup")
	}
	if verb == "CREATE" {
		verb = "CREATE USER IF NOT EXISTS"
	} else {
		verb += " USER"
	}
	if !mariaDB {
		return fmt.Sprintf("%s '%s'@'localhost' IDENTIFIED WITH %s AS 0x%s;", verb, u.User, u.Plugin, u.Hash), nil
	}
	raw, _ := hex.DecodeString(u.Hash)
	if !mariaHashRe.Match(raw) {
		return "", errors.New("unsupported password hash for " + u.User)
	}
	return fmt.Sprintf("%s '%s'@'localhost' IDENTIFIED VIA %s USING '%s';", verb, u.User, u.Plugin, raw), nil
}

func hasDB(list []spec.FullDB, d spec.FullDB) bool {
	return slices.ContainsFunc(list, func(x spec.FullDB) bool { return x.Engine == d.Engine && x.Name == d.Name })
}

type contentsKey struct {
	path       string
	size, time int64
}

var contentsCache sync.Map // contentsKey -> *spec.BackupContents: the list is read every few seconds

// siteContents reads what a website backup holds; nil when it cannot be read.
func siteContents(p string, fi os.FileInfo) *spec.BackupContents {
	key := contentsKey{p, fi.Size(), fi.ModTime().UnixNano()}
	if c, ok := contentsCache.Load(key); ok {
		return c.(*spec.BackupContents)
	}
	m := peekFull(p)
	if m == nil || len(m.Sites) != 1 {
		return nil
	}
	c := &spec.BackupContents{Databases: []string{}, Settings: m.Settings, SSL: m.Cert}
	for _, d := range m.Databases {
		c.Databases = append(c.Databases, d.Name)
	}
	for _, x := range m.Compose {
		c.Volumes = c.Volumes || len(x.Volumes) > 0
	}
	contentsCache.Store(key, c)
	return c
}
