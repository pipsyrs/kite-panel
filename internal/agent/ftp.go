package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"sort"
	"strconv"
	"strings"

	"github.com/kitepanel/kitepanel/internal/spec"
)

// FTP / SFTP accounts. Each account is a second login for the website's Linux user (same
// UID/GID), so files it uploads belong to the website. SFTP accounts are Linux users with no
// shell, chrooted by OpenSSH to /www/wwwroot (root-owned) and started in /<domain>; other
// websites' folders are 0750 and owned by other users. FTP accounts are Pure-FTPd virtual
// users chrooted to the website folder.

const (
	sftpDropIn   = "/etc/ssh/sshd_config.d/zz-kitepanel-sftp.conf"
	ftpGecos     = "KitePanel SFTP"
	pureConfDir  = "/etc/pure-ftpd/conf"
	pureAuthDir  = "/etc/pure-ftpd/auth"
	purePasswd   = "/etc/pure-ftpd/pureftpd.passwd"
	purePDB      = "/etc/pure-ftpd/pureftpd.pdb"
	pureTLSCert  = "/etc/ssl/private/pure-ftpd.pem"
	pureDefaultP = "39000 39999"
)

// RenderSFTPDropIn builds one Match block per SFTP account. "Match all" at the end returns
// to the global context, so nothing after this file is scoped to these users.
func RenderSFTPDropIn(accounts []spec.FTPAccount) string {
	list := []spec.FTPAccount{}
	for _, a := range accounts {
		if a.SFTP {
			list = append(list, a)
		}
	}
	if len(list) == 0 {
		return ""
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Username < list[j].Username })
	var b strings.Builder
	b.WriteString(managedHeader)
	for _, a := range list {
		fmt.Fprintf(&b, "\nMatch User %s\n", a.Username)
		fmt.Fprintf(&b, "    ChrootDirectory %s\n", spec.FTPRoot)
		fmt.Fprintf(&b, "    ForceCommand internal-sftp -d /%s -u 0022\n", a.Domain)
		b.WriteString("    PasswordAuthentication yes\n    AllowTcpForwarding no\n    AllowAgentForwarding no\n    AllowStreamLocalForwarding no\n    X11Forwarding no\n    PermitTunnel no\n    PermitTTY no\n")
	}
	b.WriteString("\nMatch all\n")
	return b.String()
}

// runInput runs a command with secret stdin; only the command line is logged.
func (e *Executor) runInput(ctx context.Context, stdin, name string, args ...string) error {
	e.Log("$ " + name + " " + strings.Join(args, " ") + "  (secret via stdin)")
	if e.DryRun {
		return nil
	}
	c := exec.CommandContext(ctx, name, args...)
	c.Env = append(os.Environ(), "LC_ALL=C")
	c.Stdin = strings.NewReader(stdin)
	var out bytes.Buffer
	c.Stdout, c.Stderr = &out, &out
	err := c.Run()
	if s := strings.TrimSpace(out.String()); s != "" {
		e.Log(s)
	}
	return err
}

// FTPAccountJob creates, re-passwords or deletes one account, then rebuilds the SSH config.
func (e *Executor) FTPAccountJob(ctx context.Context, j spec.FTPJob) (err error) {
	if err := j.Validate(); err != nil {
		return err
	}
	a := j.Account
	site := a.SiteUser
	var uid, gid string
	if !e.DryRun {
		u, err := user.Lookup(site)
		if err != nil {
			return errors.New("the website's Linux user does not exist: save the website first")
		}
		uid, gid = u.Uid, u.Gid
		if !fileExists(spec.SiteBase(a.Domain)) {
			return errors.New("the website folder does not exist")
		}
	}
	if a.FTP && j.Op != "delete" && !e.DryRun && !haveCmd("pure-pw") {
		return errors.New("FTP needs Pure-FTPd: install it from the App Store (Tools) first")
	}

	// A failed create leaves no login behind: the panel forgets the account then.
	var undo []func(context.Context)
	defer func() {
		if err == nil || len(undo) == 0 {
			return
		}
		cctx, cancel := cleanupContext(ctx)
		defer cancel()
		for _, f := range undo {
			f(cctx)
		}
	}()
	switch j.Op {
	case "create":
		if a.SFTP {
			if !e.DryRun {
				if _, err := user.Lookup(a.Username); err == nil {
					return errors.New("a Linux user with this name already exists")
				}
			}
			undo = append(undo, func(ctx context.Context) { _ = e.deleteSFTPUser(ctx, a.Username) })
			if err := e.createSFTPUser(ctx, a, uid, gid); err != nil {
				return err
			}
			if err := e.runInput(ctx, a.Username+":"+j.Password+"\n", "chpasswd"); err != nil {
				return errors.New("could not set the SFTP password")
			}
		}
		if a.FTP {
			if !e.DryRun && pureUserExists(ctx, a.Username) {
				return errors.New("an FTP user with this name already exists")
			}
			undo = append(undo, func(ctx context.Context) {
				if pureUserExists(ctx, a.Username) {
					_ = e.cmd(ctx, "pure-pw", "userdel", a.Username, "-f", purePasswd, "-m", "-F", purePDB)
				}
			})
			if err := e.runInput(ctx, j.Password+"\n"+j.Password+"\n", "pure-pw", "useradd", a.Username, "-f", purePasswd,
				"-u", uid, "-g", gid, "-d", spec.SiteBase(a.Domain), "-m", "-F", purePDB); err != nil {
				return errors.New("could not create the FTP user")
			}
		}
	case "password":
		if a.SFTP {
			if err := e.checkOwnedUser(a.Username); err != nil {
				return err
			}
			if err := e.runInput(ctx, a.Username+":"+j.Password+"\n", "chpasswd"); err != nil {
				return errors.New("could not set the SFTP password")
			}
		}
		if a.FTP {
			if err := e.runInput(ctx, j.Password+"\n"+j.Password+"\n", "pure-pw", "passwd", a.Username, "-f", purePasswd, "-m", "-F", purePDB); err != nil {
				return errors.New("could not set the FTP password")
			}
		}
	case "delete":
		if a.SFTP {
			// End this login's sessions only: the website's own processes have the same UID.
			_ = e.cmd(ctx, "pkill", "-KILL", "-f", sftpSessionPattern(a.Username))
			if err := e.deleteSFTPUser(ctx, a.Username); err != nil {
				return err
			}
		}
		if a.FTP && (e.DryRun || (haveCmd("pure-pw") && pureUserExists(ctx, a.Username))) {
			if err := e.cmd(ctx, "pure-pw", "userdel", a.Username, "-f", purePasswd, "-m", "-F", purePDB); err != nil {
				return errors.New("could not delete the FTP user")
			}
		}
	}
	return e.syncSFTPConfig(ctx, j.All)
}

func (e *Executor) createSFTPUser(ctx context.Context, a spec.FTPAccount, uid, gid string) error {
	// -o: share the website user's UID so uploads belong to the website.
	return e.cmd(ctx, "useradd", "-o", "-u", uid, "-g", gid, "-M", "-d", spec.SiteBase(a.Domain),
		"-s", "/usr/sbin/nologin", "-c", ftpGecos+" "+a.Domain, a.Username)
}

// checkOwnedUser refuses to touch Linux users that KitePanel did not create.
func (e *Executor) checkOwnedUser(name string) error {
	if e.DryRun {
		return nil
	}
	u, err := user.Lookup(name)
	if err != nil {
		return errors.New("the SFTP user does not exist")
	}
	if !strings.HasPrefix(u.Name, ftpGecos) {
		return errors.New("refusing to change a Linux user not created by KitePanel")
	}
	return nil
}

func (e *Executor) deleteSFTPUser(ctx context.Context, name string) error {
	if !e.DryRun {
		if _, err := user.Lookup(name); err != nil {
			return nil
		}
	}
	if err := e.checkOwnedUser(name); err != nil {
		return err
	}
	// -f: the website's processes share the UID and would count as this user being logged in.
	// Without -r the home folder (the website's) is never touched.
	return e.cmd(ctx, "userdel", "-f", name)
}

// sftpSessionPattern matches the process titles of one login's SSH sessions, such as
// "sshd: name@notty", "sshd-session: name@internal-sftp" and "sshd: name [priv]".
func sftpSessionPattern(name string) string {
	return "^sshd(-session)?: " + name + "(@| \\[priv\\])"
}

func pureUserExists(ctx context.Context, name string) bool {
	return exec.CommandContext(ctx, "pure-pw", "show", name, "-f", purePasswd).Run() == nil
}

// syncSFTPConfig rewrites the SFTP Match blocks; sshd -t guards against a broken config.
func (e *Executor) syncSFTPConfig(ctx context.Context, all []spec.FTPAccount) error {
	conf := RenderSFTPDropIn(all)
	if conf == "" {
		if err := e.removeFile(sftpDropIn); err != nil {
			return err
		}
	} else if err := e.withRollback(ctx, sftpDropIn, []byte(conf), 0o644, []string{"sshd", "-t"}, nil); err != nil {
		return err
	}
	// Also when started by its socket, a running sshd keeps the config it started with.
	return e.cmd(ctx, "systemctl", "try-reload-or-restart", "ssh")
}

// --- Pure-FTPd ---

// pureFTPdConf is written as one file per option (Debian's pure-ftpd wrapper format).
func pureFTPdConf(passive string) map[string]string {
	return map[string]string{
		"ChrootEveryone":        "yes",
		"NoAnonymous":           "yes",
		"PAMAuthentication":     "no",
		"UnixAuthentication":    "no",
		"PureDB":                purePDB,
		"MinUID":                "100", // website users are system users
		"PassivePortRange":      passive,
		"TLS":                   "1",
		"DontResolve":           "yes",
		"MaxClientsPerIP":       "10",
		"Umask":                 "133 022",
		"ProhibitDotFilesRead":  "no",
		"ProhibitDotFilesWrite": "no",
	}
}

// FTPServerSetup configures Pure-FTPd: virtual users only, chroot, TLS, passive ports.
func (e *Executor) FTPServerSetup(ctx context.Context, f spec.FTPServer) error {
	if err := f.Validate(); err != nil {
		return err
	}
	return e.pureFTPdSetup(ctx, strconv.Itoa(f.PassiveFrom)+" "+strconv.Itoa(f.PassiveTo))
}

func (e *Executor) pureFTPdSetup(ctx context.Context, passive string) error {
	if !e.DryRun && !haveCmd("pure-pw") {
		return errors.New("Pure-FTPd is not installed")
	}
	for k, v := range pureFTPdConf(passive) {
		if err := e.writeFile(pureConfDir+"/"+k, []byte(v+"\n"), 0o644); err != nil {
			return err
		}
	}
	e.Log("link " + pureAuthDir + "/50pure -> ../conf/PureDB")
	if !e.DryRun {
		_ = os.MkdirAll(pureAuthDir, 0o755)
		_ = os.Remove(pureAuthDir + "/50pure")
		if err := os.Symlink("../conf/PureDB", pureAuthDir+"/50pure"); err != nil {
			return err
		}
		if !fileExists(purePasswd) {
			if err := os.WriteFile(purePasswd, nil, 0o600); err != nil {
				return err
			}
		}
		if !fileExists(pureTLSCert) {
			if err := writePureCert(); err != nil {
				return err
			}
		}
	}
	if err := e.cmd(ctx, "pure-pw", "mkdb", purePDB, "-f", purePasswd); err != nil {
		return err
	}
	if !e.DryRun {
		if ufw := ufwStatus(ctx); ufw.Active {
			_ = e.cmd(ctx, "ufw", "allow", "21/tcp", "comment", "FTP")
			_ = e.cmd(ctx, "ufw", "allow", strings.Replace(passive, " ", ":", 1)+"/tcp", "comment", "FTP passive")
		}
	}
	return e.cmd(ctx, "systemctl", "restart", "pure-ftpd")
}

// writePureCert creates a self-signed certificate; Pure-FTPd wants key and certificate in one file.
func writePureCert() error {
	dir, err := os.MkdirTemp("", "kp-ftp")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	if err := writeSelfSigned(dir+"/c.pem", dir+"/k.pem"); err != nil {
		return err
	}
	k, err := os.ReadFile(dir + "/k.pem")
	if err != nil {
		return err
	}
	c, err := os.ReadFile(dir + "/c.pem")
	if err != nil {
		return err
	}
	return os.WriteFile(pureTLSCert, append(k, c...), 0o600)
}
