package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
)

// phpMyAdmin single sign-on: the panel hands the agent a one-time token with a database's own
// login; kp-sso.php trades the token for a phpMyAdmin "signon" session and deletes it. The login
// is never in the address, and a token works once, for one minute.

const (
	toolsData     = "/var/lib/kitepanel-tools" // root-owned; the folders in it belong to kptools
	ssoRel        = "phpmyadmin/sso"
	pmaSSODir     = toolsData + "/" + ssoRel
	pmaSSOScript  = pmaDir + "/kp-sso.php"
	pmaSignonConf = pmaDir + "/kp-signon.inc.php"
	pmaSignonLine = "require __DIR__ . '/kp-signon.inc.php'; // KitePanel single sign-on"
	ssoTTL        = time.Minute
)

var ssoTokenRe = regexp.MustCompile(`^[a-f0-9]{64}$`)

// pmaSignonPHP adds a second server that logs in through kp-sso.php; server 1 keeps the login form.
const pmaSignonPHP = `<?php
// Managed by KitePanel: single sign-on from the panel (server 2).
$cfg['Servers'][2]['verbose'] = 'Opened from KitePanel';
$cfg['Servers'][2]['auth_type'] = 'signon';
$cfg['Servers'][2]['host'] = 'localhost';
$cfg['Servers'][2]['AllowRoot'] = false;
$cfg['Servers'][2]['SignonSession'] = 'KPSignonSession';
$cfg['Servers'][2]['SignonCookieParams'] = ['lifetime' => 0, 'path' => '/', 'domain' => '', 'secure' => true, 'httponly' => true, 'samesite' => 'Lax'];
$cfg['Servers'][2]['SignonURL'] = 'kp-sso.php';
$cfg['Servers'][2]['LogoutURL'] = 'kp-sso.php?logout=1';
$cfg['ServerDefault'] = 1;
`

// pmaSSOPHP trades a token for a signon session. It runs in phpMyAdmin's own PHP pool (kptools).
const pmaSSOPHP = `<?php
// Managed by KitePanel: single sign-on from the panel.
header('Cache-Control: no-store');
header('Referrer-Policy: no-referrer');
$token = isset($_GET['t']) ? (string) $_GET['t'] : '';
if (!preg_match('/^[a-f0-9]{64}$/', $token)) {
    http_response_code(isset($_GET['logout']) ? 200 : 403);
    header('Content-Type: text/plain; charset=utf-8');
    echo isset($_GET['logout']) ? "Signed out of phpMyAdmin.\n" : "This link has expired. Open phpMyAdmin again from the panel's Databases page.\n";
    exit;
}
$file = '` + pmaSSODir + `/' . hash('sha256', $token) . '.json';
$raw = @file_get_contents($file);
@unlink($file); // once only, also when it has expired
$login = is_string($raw) ? json_decode($raw, true) : null;
if (!is_array($login) || !isset($login['user'], $login['password'], $login['db'], $login['expires']) || $login['expires'] < time()) {
    http_response_code(403);
    header('Content-Type: text/plain; charset=utf-8');
    echo "This link has expired. Open phpMyAdmin again from the panel's Databases page.\n";
    exit;
}
session_set_cookie_params(['lifetime' => 0, 'path' => '/', 'domain' => '', 'secure' => true, 'httponly' => true, 'samesite' => 'Lax']);
session_name('KPSignonSession');
session_start();
session_regenerate_id(true);
$_SESSION['PMA_single_signon_user'] = $login['user'];
$_SESSION['PMA_single_signon_password'] = $login['password'];
$_SESSION['PMA_single_signon_host'] = 'localhost';
session_write_close();
header('Location: index.php?route=/database/structure&server=2&db=' . rawurlencode($login['db']));
`

// syncPMASignon writes the signon server and script, and includes the server from config.inc.php.
func (e *Executor) syncPMASignon() error {
	if err := e.mkdirOwned(pmaSSODir, 0o700, toolsUser); err != nil {
		return err
	}
	if err := e.writeFile(pmaSignonConf, []byte(pmaSignonPHP), 0o644); err != nil {
		return err
	}
	if err := e.writeFile(pmaSSOScript, []byte(pmaSSOPHP), 0o644); err != nil {
		return err
	}
	cfg := pmaDir + "/config.inc.php"
	if e.DryRun {
		return nil
	}
	b, err := os.ReadFile(cfg)
	if err != nil {
		return err
	}
	if strings.Contains(string(b), pmaSignonLine) {
		return nil
	}
	e.Log("include the single sign-on server from " + cfg)
	st, err := os.Stat(cfg)
	if err != nil {
		return err
	}
	return writeKeepOwner(cfg, append([]byte(strings.TrimRight(string(b), "\n")+"\n"), []byte(pmaSignonLine+"\n")...), st)
}

// writeKeepOwner replaces a file with the mode and owner it had.
func writeKeepOwner(p string, data []byte, st os.FileInfo) error {
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, data, st.Mode().Perm()); err != nil {
		return err
	}
	if sys, ok := st.Sys().(*syscall.Stat_t); ok {
		if err := os.Lchown(tmp, int(sys.Uid), int(sys.Gid)); err != nil {
			os.Remove(tmp)
			return err
		}
	}
	return os.Rename(tmp, p)
}

type ssoReq struct {
	Token    string `json:"token"`
	User     string `json:"user"`
	Password string `json:"password"`
	DB       string `json:"db"`
}

// pmaSSO stores a one-time login for kp-sso.php.
func (r *RPC) pmaSSO(_ context.Context, req protocol.Request) (any, error) {
	var q ssoReq
	if err := params(req, &q); err != nil {
		return nil, err
	}
	d := spec.Database{Engine: "mysql", Name: q.DB, User: q.User, Password: q.Password}
	if !ssoTokenRe.MatchString(q.Token) || d.Validate(true) != nil {
		return nil, userErr("invalid sign-on request")
	}
	if r.DryRun {
		return map[string]bool{"ok": true}, nil
	}
	if !fileExists(pmaSSOScript) || !fileExists(pmaSignonConf) {
		return nil, userErr("phpMyAdmin single sign-on is not set up yet: publish the database tools again (Databases → phpMyAdmin)")
	}
	uid, gid, err := lookupIDs(toolsUser)
	if err != nil {
		return nil, err
	}
	// The folders belong to phpMyAdmin's user: everything is opened below the root-owned tools
	// folder, so a link planted there cannot send this write elsewhere.
	root, err := os.OpenRoot(toolsData)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	pruneSSO(root, time.Now())
	body, _ := json.Marshal(map[string]any{"user": q.User, "password": q.Password, "db": q.DB, "expires": time.Now().Add(ssoTTL).Unix()})
	sum := sha256.Sum256([]byte(q.Token))
	rel := ssoRel + "/" + hex.EncodeToString(sum[:]) + ".json"
	f, err := root.OpenFile(rel, os.O_CREATE|os.O_EXCL|os.O_WRONLY|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, err
	}
	err = f.Chown(uid, gid)
	if err == nil {
		_, err = f.Write(body)
	}
	if err := errors.Join(err, f.Close()); err != nil {
		_ = root.Remove(rel)
		return nil, fmt.Errorf("sso token: %w", err)
	}
	return map[string]bool{"ok": true}, nil
}

// pruneSSO deletes tokens nobody used.
func pruneSSO(root *os.Root, now time.Time) {
	d, err := root.Open(ssoRel)
	if err != nil {
		return
	}
	ents, _ := d.ReadDir(-1)
	d.Close()
	for _, en := range ents {
		if fi, err := en.Info(); err == nil && now.Sub(fi.ModTime()) > 2*ssoTTL {
			_ = root.Remove(ssoRel + "/" + en.Name())
		}
	}
}
