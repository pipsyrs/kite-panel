package agent

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"github.com/kitepanel/kitepanel/internal/spec"
)

// Roundcube webmail for the mail server's mailboxes. Its files come from the official release
// on GitHub (checked against the SHA-256 GitHub publishes for the asset); it runs in its
// own PHP pool (kpmail) and is published on the database tools' port under the secret path.

const (
	rcDir      = "/opt/kitepanel/apps/roundcube"
	rcData     = "/var/lib/kitepanel-tools/roundcube"
	rcDB       = rcData + "/roundcube.db"
	rcKeyFile  = rcData + "/des_key"
	rcConfig   = rcDir + "/config/config.inc.php"
	rcRelease  = "https://api.github.com/repos/roundcube/roundcubemail/releases/latest"
	maxRCBytes = 100 << 20
)

// rcExtensions are the PHP extensions Roundcube cannot run without.
var rcExtensions = []string{"pdo_sqlite", "mbstring", "intl", "dom", "openssl", "fileinfo"}

var (
	rcAssetRe   = regexp.MustCompile(`^roundcubemail-([0-9]+\.[0-9]+\.[0-9]+)-complete\.tar\.gz$`)
	rcDigestRe  = regexp.MustCompile(`^sha256:([a-f0-9]{64})$`)
	rcAssetHost = "https://github.com/roundcube/roundcubemail/releases/download/"
)

// roundcubeStep installs, updates or removes Roundcube's files. Publishing (config, database)
// is done with the database tools.
func (e *Executor) roundcubeStep(ctx context.Context, action string) error {
	switch action {
	case "install", "update":
		url, sum, version, err := e.roundcubeRelease(ctx)
		if err != nil {
			return err
		}
		e.Log("Roundcube " + version)
		if e.DryRun {
			e.Log("would download " + url + " (sha256 " + sum[:16] + "…)")
			return nil
		}
		data, err := e.fetch(ctx, url, maxRCBytes)
		if err != nil {
			return err
		}
		got := sha256.Sum256(data)
		if hex.EncodeToString(got[:]) != sum {
			return errors.New("SHA-256 mismatch: download rejected")
		}
		e.Log("checksum OK " + sum[:16] + "…")
		// The config folder is replaced with the release's; ours is written again below and
		// on every publish.
		cfg, _ := os.ReadFile(rcConfig)
		if err := e.extractTarGz(data, rcDir, 1); err != nil {
			return err
		}
		if len(cfg) == 0 {
			return nil // published later with the database tools
		}
		if err := e.writeMailFile(rcConfig, cfg); err != nil {
			return err
		}
		// An update may change the tables: update them with the PHP the tools run on.
		if pools, _ := filepath.Glob(mailPool("*")); len(pools) == 1 && fileExists(rcDB) {
			return e.updateRCDB(ctx, strings.Split(pools[0], "/")[3])
		}
		return nil
	case "remove":
		e.Log("remove " + rcDir)
		if e.DryRun {
			return nil
		}
		return os.RemoveAll(rcDir)
	}
	return fmt.Errorf("unknown roundcube action %q", action)
}

// roundcubeRelease finds the "complete" package of the latest release and its SHA-256.
func (e *Executor) roundcubeRelease(ctx context.Context) (url, sum, version string, err error) {
	raw, err := e.fetch(ctx, rcRelease, 2<<20)
	if err != nil {
		return "", "", "", fmt.Errorf("could not reach GitHub: %w", err)
	}
	var rel struct {
		Tag    string `json:"tag_name"`
		Assets []struct {
			Name   string `json:"name"`
			URL    string `json:"browser_download_url"`
			Digest string `json:"digest"`
		} `json:"assets"`
	}
	if err := json.Unmarshal(raw, &rel); err != nil {
		return "", "", "", errors.New("GitHub sent an unexpected answer")
	}
	for _, a := range rel.Assets {
		m := rcAssetRe.FindStringSubmatch(a.Name)
		d := rcDigestRe.FindStringSubmatch(a.Digest)
		if m == nil || !strings.HasPrefix(a.URL, rcAssetHost) {
			continue
		}
		if d == nil {
			return "", "", "", errors.New("GitHub published no checksum for " + a.Name + ": not installed")
		}
		return a.URL, d[1], m[1], nil
	}
	return "", "", "", errors.New("the latest Roundcube release has no complete package")
}

// renderRCConfig writes Roundcube's config. Logins go to Dovecot (IMAP, 993) and Postfix
// (submission, 587) on this server; their certificate is for the mail host name, not localhost.
func renderRCConfig(desKey string) string {
	local := `['ssl' => ['verify_peer' => false, 'verify_peer_name' => false, 'allow_self_signed' => true]]`
	return `<?php
// Managed by KitePanel. Manual changes are overwritten.
$config = [];
$config['db_dsnw'] = 'sqlite:///` + rcDB + `?mode=0600';
$config['imap_host'] = 'ssl://localhost:993';
$config['imap_conn_options'] = ` + local + `;
$config['smtp_host'] = 'tls://localhost:587';
$config['smtp_user'] = '%u';
$config['smtp_pass'] = '%p';
$config['smtp_conn_options'] = ` + local + `;
$config['des_key'] = '` + desKey + `';
$config['product_name'] = 'Webmail';
$config['support_url'] = '';
$config['skin'] = 'elastic';
$config['plugins'] = ['archive', 'zipdownload'];
$config['temp_dir'] = '` + rcData + `/temp/';
$config['log_dir'] = '` + rcData + `/logs/';
$config['enable_installer'] = false;
$config['use_https'] = true;
$config['ip_check'] = true;
$config['login_rate_limit'] = 5;
$config['session_lifetime'] = 30;
$config['useragent'] = 'Webmail';
$config['x_frame_options'] = 'deny';
`
}

var desKeyRe = regexp.MustCompile(`^[A-Za-z0-9]{24}$`)

// syncRoundcube writes the config, creates the database once and updates its tables.
func (e *Executor) syncRoundcube(ctx context.Context, php string) error {
	if !e.DryRun {
		if !fileExists(rcDir + "/public_html/index.php") {
			return errors.New("Roundcube is not installed")
		}
		if !mailInstalled() {
			return errors.New("webmail needs the Mail Server: install it from the App Store")
		}
		out, err := output(ctx, phpBinRoot+"/php"+php, "-m")
		if err != nil {
			return fmt.Errorf("PHP %s is not installed", php)
		}
		have := strings.Fields(strings.ToLower(out))
		var missing []string
		for _, x := range rcExtensions {
			if !slices.Contains(have, x) {
				missing = append(missing, x)
			}
		}
		if len(missing) > 0 {
			return fmt.Errorf("Roundcube needs the PHP %s extensions %s: add them in the App Store (PHP, Manage)", php, strings.Join(missing, ", "))
		}
	}
	if err := e.moveWebmail(ctx); err != nil {
		return err
	}
	if err := e.appUser(ctx, webmailUser, rcData, "temp", "logs", "sessions"); err != nil {
		return err
	}
	key, err := e.desKey()
	if err != nil {
		return err
	}
	if err := e.writeMailFile(rcConfig, []byte(renderRCConfig(key))); err != nil {
		return err
	}
	cred, err := userCred(webmailUser)
	if err != nil && !e.DryRun {
		return err
	}
	env := []string{"PATH=/usr/local/bin:/usr/bin:/bin", "LC_ALL=C.UTF-8", "HOME=" + rcData}
	bin := phpBinRoot + "/php" + php
	if !fileExists(rcDB) {
		e.Log("$ bin/initdb.sh --dir=SQL (new webmail database)")
		// Roundcube 1.7 creates the tables on its first connection; --update accepts that.
		if err := e.cmdEnvAs(ctx, env, cred, bin, rcDir+"/bin/initdb.sh", "--dir="+rcDir+"/SQL", "--update"); err != nil {
			_ = os.Remove(rcDB)
			return errors.New("could not create the webmail database (see log)")
		}
	} else if err := e.updateRCDB(ctx, php); err != nil {
		return err
	}
	return e.applyFPM(ctx, php, mailPool(php), []byte(RenderMailPool(nginxUser())), "reload-or-restart")
}

// moveWebmail hands the data of a webmail that ran as phpMyAdmin's user (before 0.38) to its own.
func (e *Executor) moveWebmail(ctx context.Context) error {
	fi, err := os.Lstat(rcData)
	if err != nil || !fi.IsDir() {
		return nil // new
	}
	uid, _, err := lookupIDs(toolsUser)
	if err != nil || fi.Sys().(*syscall.Stat_t).Uid != uint32(uid) {
		return nil
	}
	if err := e.appUser(ctx, webmailUser, rcData); err != nil {
		return err
	}
	// -P and -h: links are changed themselves, never what they point to.
	return e.cmd(ctx, "chown", "-R", "-P", "-h", webmailUser+":"+webmailUser, rcData)
}

func (e *Executor) updateRCDB(ctx context.Context, php string) error {
	cred, err := userCred(webmailUser)
	if err != nil && !e.DryRun {
		return err
	}
	env := []string{"PATH=/usr/local/bin:/usr/bin:/bin", "LC_ALL=C.UTF-8", "HOME=" + rcData}
	e.Log("$ bin/updatedb.sh --package=roundcube")
	if err := e.cmdEnvAs(ctx, env, cred, phpBinRoot+"/php"+php, rcDir+"/bin/updatedb.sh", "--package=roundcube", "--dir="+rcDir+"/SQL"); err != nil {
		return errors.New("could not update the webmail database (see log)")
	}
	return nil
}

// desKey returns Roundcube's encryption key, made once and kept with its data. Its folder
// belongs to kpmail, so it is read and written below the root-owned tools folder, never
// through a link.
func (e *Executor) desKey() (string, error) {
	key := rand.Text()[:24] // 26 base32 characters
	if e.DryRun {
		return key, nil
	}
	root, err := os.OpenRoot(toolsData)
	if err != nil {
		return "", err
	}
	defer root.Close()
	rel := strings.TrimPrefix(rcKeyFile, toolsData+"/")
	if f, err := root.OpenFile(rel, os.O_RDONLY|syscall.O_NOFOLLOW, 0); err == nil {
		b, _ := io.ReadAll(io.LimitReader(f, 64))
		f.Close()
		if desKeyRe.Match(b) {
			return string(b), nil
		}
	}
	e.Log("write " + rcKeyFile + " (new key)")
	_ = root.Remove(rel)
	f, err := root.OpenFile(rel, os.O_CREATE|os.O_EXCL|os.O_WRONLY|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return "", err
	}
	_, err = f.WriteString(key)
	if err := errors.Join(err, f.Close()); err != nil {
		return "", err
	}
	return key, nil
}

// writeMailFile writes a root-owned file the webmail's PHP user may read (0640 root:kpmail).
func (e *Executor) writeMailFile(p string, data []byte) error {
	e.Log(fmt.Sprintf("write %s (%d bytes)", p, len(data)))
	if e.DryRun {
		return nil
	}
	_, gid, err := lookupIDs(webmailUser)
	if err != nil {
		return err
	}
	tmp := p + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY|syscall.O_NOFOLLOW, 0o640)
	if err != nil {
		return err
	}
	err = f.Chown(0, gid)
	if err == nil {
		_, err = f.Write(data)
	}
	if err = errors.Join(err, f.Close()); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, p)
}

// webmailVhost is the tools server's location for Roundcube: only public_html is served.
func webmailVhost(t spec.DBTools) string {
	return fmt.Sprintf(`
    location ^~ /%[1]s/webmail/ {
        alias %[2]s/public_html/;
        index index.php;
        location ~ /\. {
            deny all;
        }
        location ~ \.php$ {
            fastcgi_split_path_info ^/%[1]s/webmail(/.+?\.php)(/.*)?$;
            fastcgi_pass unix:%[3]s;
            include fastcgi_params;
            fastcgi_param SCRIPT_FILENAME %[2]s/public_html$fastcgi_script_name;
            fastcgi_param SCRIPT_NAME /%[1]s/webmail$fastcgi_script_name;
            fastcgi_param PATH_INFO $fastcgi_path_info;
            fastcgi_param HTTPS on;
            fastcgi_read_timeout 300s;
        }
    }
`, t.Secret, rcDir, mailSock)
}
