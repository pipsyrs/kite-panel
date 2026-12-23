package agent

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/kitepanel/kitepanel/internal/spec"
)

// Database tools (phpMyAdmin, pgAdmin) are served by nginx on their own HTTPS port under
// a secret path, like other hosting panels do, so they never share the panel's origin.
const (
	toolsVhost  = nginxConfDir + "/kitepanel-tools.conf"
	toolsTLSDir = "/etc/kitepanel/tools"
	toolsUser   = "kptools" // phpMyAdmin
	webmailUser = "kpmail"  // webmail
	pmaDir      = "/opt/kitepanel/apps/phpmyadmin"
	pmaData     = "/var/lib/kitepanel-tools/phpmyadmin"
	pmaSock     = "/run/php/kp-tools.sock"
	mailSock    = "/run/php/kp-mail.sock"
	pgaVenv     = "/opt/kitepanel/apps/pgadmin4"
	pgaPython   = "3.12"
	pgaPkg      = pgaVenv + "/lib/python" + pgaPython + "/site-packages/pgadmin4"
	pgaData     = "/var/lib/pgadmin"
	pgaLog      = "/var/log/pgadmin"
	pgaUnit     = "/etc/systemd/system/kp-pgadmin.service"
	pgaAddr     = "127.0.0.1:5050"
)

func pmaPool(version string) string  { return poolDir(version) + "kp-tools.conf" }
func mailPool(version string) string { return poolDir(version) + "kp-mail.conf" }

var poolGlob = poolDir("*") // a variable for tests

func poolDir(version string) string { return "/etc/php/" + version + "/fpm/pool.d/" }

// RenderToolsVhost builds the nginx server for the database tools.
func RenderToolsVhost(t spec.DBTools) string {
	var b strings.Builder
	fmt.Fprintf(&b, `%sserver {
    listen %[2]d ssl;
    listen [::]:%[2]d ssl;
    server_name _;
    ssl_certificate %[3]s/tls.crt;
    ssl_certificate_key %[3]s/tls.key;
    ssl_protocols TLSv1.2 TLSv1.3;
    server_tokens off;
    client_max_body_size 512m;
    add_header X-Robots-Tag "noindex, nofollow" always;
    add_header Referrer-Policy "no-referrer" always;
    add_header X-Content-Type-Options "nosniff" always;
    access_log /var/log/nginx/kitepanel-tools.access.log;
    error_log /var/log/nginx/kitepanel-tools.error.log;

    location / {
        return 404;
    }
`, managedHeader, t.Port, toolsTLSDir)
	if t.PhpMyAdmin {
		fmt.Fprintf(&b, `
    location ^~ /%[1]s/phpmyadmin/ {
        alias %[2]s/;
        index index.php;
        location ~ ^/%[1]s/phpmyadmin/(libraries|templates|setup|sql|vendor|src|config|doc)/ {
            return 404;
        }
        location ~ \.php$ {
            fastcgi_split_path_info ^/%[1]s/phpmyadmin(/.+?\.php)(/.*)?$;
            fastcgi_pass unix:%[3]s;
            include fastcgi_params;
            fastcgi_param SCRIPT_FILENAME %[2]s$fastcgi_script_name;
            # phpMyAdmin builds its links and post-login redirect from SCRIPT_NAME: keep the
            # secret prefix, or it sends the browser to /index.php (404).
            fastcgi_param SCRIPT_NAME /%[1]s/phpmyadmin$fastcgi_script_name;
            fastcgi_param PATH_INFO $fastcgi_path_info;
            fastcgi_param HTTPS on;
            fastcgi_read_timeout 600s;
        }
    }
`, t.Secret, pmaDir, pmaSock)
	}
	if t.Webmail {
		b.WriteString(webmailVhost(t))
	}
	if t.PgAdmin {
		fmt.Fprintf(&b, `
    location ^~ /%[1]s/pgadmin4/ {
        proxy_pass http://%[2]s/;
        proxy_set_header X-Script-Name /%[1]s/pgadmin4;
        proxy_set_header X-Scheme https;
        proxy_set_header Host $http_host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_redirect off;
        proxy_read_timeout 600s;
    }
`, t.Secret, pgaAddr)
	}
	b.WriteString("}\n")
	return b.String()
}

// RenderToolsPool runs phpMyAdmin in its own PHP-FPM pool as an unprivileged user.
func RenderToolsPool(nginxUser string) string {
	return renderAppPool("kp-tools", toolsUser, pmaSock, nginxUser, pmaDir, pmaData, pmaData+"/tmp")
}

// RenderMailPool runs the webmail as another user, so that a flaw in one of the two
// applications cannot read the sessions of the other.
func RenderMailPool(nginxUser string) string {
	return renderAppPool("kp-mail", webmailUser, mailSock, nginxUser, rcDir, rcData, rcData+"/temp")
}

func renderAppPool(name, user, sock, nginxUser, app, data, tmp string) string {
	return iniHeader + fmt.Sprintf(`[%[7]s]
user = %[1]s
group = %[1]s
listen = %[2]s
listen.owner = %[3]s
listen.group = %[3]s
listen.mode = 0660
pm = ondemand
pm.max_children = 5
pm.process_idle_timeout = 30s
chdir = /
php_admin_value[open_basedir] = %[4]s/:%[5]s/
php_admin_value[upload_tmp_dir] = %[6]s
php_admin_value[sys_temp_dir] = %[6]s
php_admin_value[session.save_path] = %[5]s/sessions
php_admin_value[upload_max_filesize] = 512M
php_admin_value[post_max_size] = 512M
php_admin_value[max_execution_time] = 600
php_admin_flag[expose_php] = off
`, user, sock, nginxUser, app, data, tmp, name)
}

func renderPMAConfig() (string, error) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return "", err
	}
	return fmt.Sprintf(`<?php
// Managed by KitePanel.
$cfg['blowfish_secret'] = sodium_hex2bin('%s');
$cfg['TempDir'] = '%s/tmp';
$cfg['Servers'][1]['auth_type'] = 'cookie';
$cfg['Servers'][1]['host'] = 'localhost';
$cfg['Servers'][1]['AllowNoPassword'] = false;
$cfg['Servers'][1]['AllowRoot'] = false;
$cfg['LoginCookieValidity'] = 3600;
$cfg['VersionCheck'] = false;
$cfg['SendErrorReports'] = 'never';
`, hex.EncodeToString(key), pmaData), nil
}

const pgaConfigLocal = `# Managed by KitePanel.
SERVER_MODE = True
DATA_DIR = '` + pgaData + `'
LOG_FILE = '` + pgaLog + `/pgadmin4.log'
SQLITE_PATH = '` + pgaData + `/pgadmin4.db'
SESSION_DB_PATH = '` + pgaData + `/sessions'
STORAGE_DIR = '` + pgaData + `/storage'
AZURE_CREDENTIAL_CACHE_DIR = '` + pgaData + `/azurecredentialcache'
KERBEROS_CCACHE_DIR = '` + pgaData + `/kerberoscache'
UPGRADE_CHECK_ENABLED = False
ENHANCED_COOKIE_PROTECTION = True
`

const pgaUnitFile = `# Managed by KitePanel.
[Unit]
Description=pgAdmin 4 (KitePanel)
After=network.target

[Service]
User=pgadmin
Group=pgadmin
Environment=HOME=` + pgaData + `
WorkingDirectory=` + pgaPkg + `
ExecStart=` + pgaVenv + `/bin/gunicorn --bind ` + pgaAddr + ` --workers 1 --threads 25 --timeout 600 --chdir ` + pgaPkg + ` pgAdmin4:app
Restart=on-failure
NoNewPrivileges=yes
PrivateTmp=yes
ProtectHome=yes
ProtectSystem=strict
ReadWritePaths=` + pgaData + ` ` + pgaLog + `

[Install]
WantedBy=multi-user.target
`

// pgAdminStep installs, updates or removes pgAdmin 4 from PyPI into its own venv.
func (e *Executor) pgAdminStep(ctx context.Context, action string) error {
	uv := "/opt/kitepanel/bin/uv"
	env := append(os.Environ(), "UV_PYTHON_INSTALL_DIR=/opt/kitepanel/runtimes/python", "LC_ALL=C")
	switch action {
	case "install", "update":
		if !fileExists(pgaVenv+"/bin/python") || e.DryRun {
			e.Log("$ uv venv --python " + pgaPython + " " + pgaVenv)
			if err := e.cmdEnv(ctx, env, uv, "venv", "--python", pgaPython, pgaVenv); err != nil {
				return err
			}
		}
		e.Log("$ uv pip install --upgrade pgadmin4 gunicorn")
		if err := e.cmdEnv(ctx, env, uv, "pip", "install", "--python", pgaVenv+"/bin/python", "--upgrade", "pgadmin4", "gunicorn"); err != nil {
			return err
		}
		if _, err := user.Lookup("pgadmin"); err != nil {
			if err := e.cmd(ctx, "useradd", "--system", "--user-group", "--home-dir", pgaData, "--no-create-home", "--shell", "/usr/sbin/nologin", "pgadmin"); err != nil {
				return err
			}
		}
		if err := e.mkdirOwned(pgaData, 0o700, "pgadmin"); err != nil {
			return err
		}
		if err := e.mkdirOwned(pgaLog, 0o750, "pgadmin"); err != nil {
			return err
		}
		if err := e.writeFile(pgaPkg+"/config_local.py", []byte(pgaConfigLocal), 0o644); err != nil {
			return err
		}
		if err := e.writeFile(pgaUnit, []byte(pgaUnitFile), 0o644); err != nil {
			return err
		}
		if err := e.cmd(ctx, "systemctl", "daemon-reload"); err != nil {
			return err
		}
		// Started by the web access setup, once the first login exists.
		if err := e.cmd(ctx, "systemctl", "enable", "kp-pgadmin"); err != nil {
			return err
		}
		if action == "update" && fileExists(pgaData+"/pgadmin4.db") {
			return e.cmd(ctx, "systemctl", "restart", "kp-pgadmin")
		}
		return nil
	case "remove":
		_ = e.cmd(ctx, "systemctl", "disable", "--now", "kp-pgadmin")
		e.Log("remove " + pgaUnit + " and " + pgaVenv)
		if e.DryRun {
			return nil
		}
		_ = os.Remove(pgaUnit)
		_ = e.cmd(ctx, "systemctl", "daemon-reload")
		return os.RemoveAll(pgaVenv)
	}
	return fmt.Errorf("unknown pgadmin action %q", action)
}

// DBToolsSync (re)publishes the installed database tools.
func (e *Executor) DBToolsSync(ctx context.Context, t spec.DBTools) error {
	if err := t.Validate(); err != nil {
		return err
	}
	if !e.DryRun {
		if _, err := exec.LookPath("nginx"); err != nil {
			return errors.New("nginx is not installed: install it from the App Store")
		}
		if t.PhpMyAdmin && !fileExists(pmaDir+"/index.php") {
			return errors.New("phpMyAdmin is not installed")
		}
		if (t.PhpMyAdmin || t.Webmail) && !fileExists("/usr/sbin/php-fpm"+t.PHP) {
			return fmt.Errorf("PHP %s is not installed", t.PHP)
		}
		if t.PgAdmin && !fileExists(pgaVenv+"/bin/gunicorn") {
			return errors.New("pgAdmin is not installed")
		}
	}
	if err := e.ensureToolsCert(); err != nil {
		return err
	}
	e.dropPools(ctx, "kp-tools.conf", t.PhpMyAdmin, t.PHP)
	e.dropPools(ctx, "kp-mail.conf", t.Webmail, t.PHP)
	if err := e.mkdirOwned(toolsData, 0o755, "root"); err != nil {
		return err
	}
	if t.PhpMyAdmin {
		if err := e.syncPMA(ctx, t); err != nil {
			return err
		}
	}
	if t.Webmail {
		if err := e.syncRoundcube(ctx, t.PHP); err != nil {
			return err
		}
	}
	if t.PgAdmin {
		if err := e.setupPgAdmin(ctx, t); err != nil {
			return err
		}
	}
	if err := e.withRollback(ctx, toolsVhost, []byte(RenderToolsVhost(t)), 0o644, []string{"nginx", "-t"}, []string{"systemctl", "reload", "nginx"}); err != nil {
		return err
	}
	if out, err := output(ctx, "ufw", "status"); err == nil && strings.Contains(out, "Status: active") {
		_ = e.cmd(ctx, "ufw", "allow", fmt.Sprintf("%d/tcp", t.Port), "comment", "KitePanel database tools")
	}
	e.Log(fmt.Sprintf("database tools published on port %d", t.Port))
	return nil
}

// dropPools removes a tool's pool from the PHP versions that no longer run it.
func (e *Executor) dropPools(ctx context.Context, name string, used bool, php string) {
	old, _ := filepath.Glob(poolDir("*") + name)
	for _, f := range old {
		v := strings.Split(f, "/")[3]
		if used && v == php {
			continue
		}
		e.Log("remove " + f)
		if !e.DryRun {
			os.Remove(f)
			_ = e.cmd(ctx, "systemctl", "reload-or-restart", "php"+v+"-fpm")
		}
	}
}

// dropOrphanPools removes restored tool pools whose user does not exist on this server: one
// such pool stops PHP for every website. Publishing the tools writes them again.
func (e *Executor) dropOrphanPools() {
	for name, u := range map[string]string{"kp-tools.conf": toolsUser, "kp-mail.conf": webmailUser} {
		if _, err := user.Lookup(u); err == nil {
			continue
		}
		files, _ := filepath.Glob(poolGlob + name)
		for _, f := range files {
			e.Log("remove " + f + " (its user does not exist here yet)")
			if !e.DryRun {
				os.Remove(f)
			}
		}
	}
}

// appUser makes sure the system user of a tool and its private folders exist.
func (e *Executor) appUser(ctx context.Context, name, home string, dirs ...string) error {
	if _, err := user.Lookup(name); err != nil {
		if err := e.cmd(ctx, "useradd", "--system", "--user-group", "--home-dir", home, "--no-create-home", "--shell", "/usr/sbin/nologin", name); err != nil {
			return err
		}
	}
	for _, d := range append([]string{""}, dirs...) {
		if err := e.mkdirOwned(filepath.Join(home, d), 0o700, name); err != nil {
			return err
		}
	}
	return nil
}

func (e *Executor) syncPMA(ctx context.Context, t spec.DBTools) error {
	if err := e.appUser(ctx, toolsUser, pmaData, "tmp", "sessions"); err != nil {
		return err
	}
	cfg := pmaDir + "/config.inc.php"
	if !fileExists(cfg) {
		body, err := renderPMAConfig()
		if err != nil {
			return err
		}
		e.Log("write " + cfg + " (new blowfish secret)")
		if !e.DryRun {
			if err := os.WriteFile(cfg, []byte(body), 0o640); err != nil {
				return err
			}
			g, err := user.LookupGroup(toolsUser)
			if err != nil {
				return err
			}
			gid, _ := strconv.Atoi(g.Gid)
			if err := os.Chown(cfg, 0, gid); err != nil {
				return err
			}
		}
	}
	if err := e.syncPMASignon(); err != nil {
		return fmt.Errorf("phpMyAdmin single sign-on: %w", err)
	}
	return e.applyFPM(ctx, t.PHP, pmaPool(t.PHP), []byte(RenderToolsPool(nginxUser())), "reload-or-restart")
}

// setupPgAdmin creates the first login (only when given) and starts pgAdmin. The password
// travels in the environment, never on a command line.
func (e *Executor) setupPgAdmin(ctx context.Context, t spec.DBTools) error {
	if t.PgEmail != "" && !fileExists(pgaData+"/pgadmin4.db") {
		_ = e.cmd(ctx, "systemctl", "stop", "kp-pgadmin")
		e.Log("$ setup.py setup-db (first login " + t.PgEmail + ")")
		env := []string{"PATH=/usr/bin:/bin", "LC_ALL=C.UTF-8", "HOME=" + pgaData, "PGADMIN_SETUP_EMAIL=" + t.PgEmail, "PGADMIN_SETUP_PASSWORD=" + t.PgPassword}
		if err := e.cmdEnv(ctx, env, "runuser", "-u", "pgadmin", "--", pgaVenv+"/bin/python", pgaPkg+"/setup.py", "setup-db"); err != nil {
			return errors.New("pgAdmin setup failed")
		}
	} else if !e.DryRun && !fileExists(pgaData+"/pgadmin4.db") {
		return errors.New("pgAdmin needs a first login: enter an email and password")
	}
	return e.cmd(ctx, "systemctl", "restart", "kp-pgadmin")
}

// ensureToolsCert creates a self-signed certificate for the tools port once.
func (e *Executor) ensureToolsCert() error {
	crt, key := toolsTLSDir+"/tls.crt", toolsTLSDir+"/tls.key"
	if fileExists(crt) && fileExists(key) {
		return nil
	}
	e.Log("generate self-signed certificate in " + toolsTLSDir)
	if e.DryRun {
		return nil
	}
	return writeSelfSigned(crt, key)
}

func writeSelfSigned(crt, key string) error {
	pk, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	serial, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	host, _ := os.Hostname()
	tpl := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "KitePanel database tools"}, DNSNames: []string{host},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().AddDate(10, 0, 0),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &pk.PublicKey, pk)
	if err != nil {
		return err
	}
	kb, err := x509.MarshalECPrivateKey(pk)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(key), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(key, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb}), 0o600); err != nil {
		return err
	}
	return os.WriteFile(crt, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644)
}
