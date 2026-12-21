package agent

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
)

func TestSFTPDropInWithSSHD(t *testing.T) {
	if RenderSFTPDropIn([]spec.FTPAccount{{Username: "bob", SiteUser: "kp1", Domain: "a.com", FTP: true}}) != "" {
		t.Fatal("FTP-only accounts must not get a Match block")
	}
	conf := RenderSFTPDropIn([]spec.FTPAccount{
		{Username: "zed", SiteUser: "kp2", Domain: "b.org", SFTP: true},
		{Username: "alice", SiteUser: "kp1", Domain: "a.com", SFTP: true, FTP: true},
	})
	if !strings.Contains(conf, "ForceCommand internal-sftp -d /a.com") || !strings.HasSuffix(conf, "Match all\n") ||
		strings.Index(conf, "alice") > strings.Index(conf, "zed") {
		t.Fatalf("unexpected config:\n%s", conf)
	}
	sshd, err := exec.LookPath("sshd")
	if err != nil {
		if sshd = "/usr/sbin/sshd"; !fileExists(sshd) {
			t.Skip("sshd not installed")
		}
	}
	dir := t.TempDir()
	_, pk, _ := ed25519.GenerateKey(rand.Reader)
	blk, err := ssh.MarshalPrivateKey(pk, "")
	if err != nil {
		t.Fatal(err)
	}
	key := filepath.Join(dir, "host")
	os.WriteFile(key, pem.EncodeToMemory(blk), 0o600)
	os.WriteFile(filepath.Join(dir, "sftp.conf"), []byte(conf), 0o644)
	// Global options after the include must stay global ("Match all" closes our blocks).
	main := "Include " + dir + "/sftp.conf\nPasswordAuthentication no\nPermitTTY yes\nSubsystem sftp internal-sftp\n"
	os.WriteFile(filepath.Join(dir, "sshd_config"), []byte(main), 0o644)
	eff := func(user string) string {
		out, err := exec.Command(sshd, "-T", "-f", dir+"/sshd_config", "-h", key, "-C", "user="+user+",host=x,addr=203.0.113.5").CombinedOutput()
		if err != nil {
			t.Skipf("sshd -T unavailable here: %s", out)
		}
		return strings.ToLower(string(out))
	}
	a := eff("alice")
	for _, want := range []string{"chrootdirectory /www/wwwroot", "forcecommand internal-sftp -d /a.com -u 0022", "passwordauthentication yes", "permittty no", "allowtcpforwarding no"} {
		if !strings.Contains(a, want) {
			t.Errorf("alice: missing %q", want)
		}
	}
	o := eff("root")
	for _, want := range []string{"passwordauthentication no", "permittty yes", "chrootdirectory none"} {
		if !strings.Contains(o, want) {
			t.Errorf("other users: missing %q (Match leaked?)", want)
		}
	}
}

func TestBackupDryRunAndPrune(t *testing.T) {
	sb := t.TempDir()
	old := fsSandbox
	fsSandbox = sb
	defer func() { fsSandbox = old }()
	e := &Executor{DryRun: true, Log: func(string) {}}
	b := spec.BackupJob{Kind: "database", Engine: "mysql", DBName: "shop", DBUser: "shop"}
	if _, err := e.Backup(context.Background(), b); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(sb, spec.BackupRoot, "database", "mysql-shop")
	for _, n := range []string{"mysql-shop_20250101-010101.sql.gz", "mysql-shop_20250102-010101.sql.gz", "other_20250101-010101.sql.gz", "notes.txt"} {
		os.WriteFile(filepath.Join(dir, n), nil, 0o600)
	}
	e.pruneBackups(dir, "mysql-shop", 2)
	left := listBackupDir(dir, "mysql-shop")
	if len(left) != 2 || strings.Contains(strings.Join(left, ","), "20250101") {
		t.Fatalf("prune kept %v", left)
	}
	if !fileExists(filepath.Join(dir, "other_20250101-010101.sql.gz")) || !fileExists(filepath.Join(dir, "notes.txt")) {
		t.Fatal("prune removed unrelated files")
	}
	list := backupList(true)
	if len(list) != 2 || list[0].Path != spec.BackupRoot+"/database/mysql-shop/"+list[0].File {
		t.Fatalf("list = %+v", list)
	}
	// Restore must refuse a file of another target and paths.
	b.DBPassword, b.DBPort = "Abcdefgh1234!x", 3306
	for _, f := range []string{"other_20250101-010101.sql.gz", "../x_20250101-010101.sql.gz", "mysql-shop_2025.sql.gz"} {
		b.File = f
		if err := e.Restore(context.Background(), b); err == nil {
			t.Errorf("restore accepted %q", f)
		}
	}
	b.File = left[0]
	if err := e.Restore(context.Background(), b); err != nil {
		t.Errorf("restore dry-run: %v", err)
	}
	r := &RPC{DryRun: true}
	if _, err := r.backupDelete(context.Background(), req(t, map[string]any{"kind": "database", "name": "../database/mysql-shop", "file": left[0]})); err == nil {
		t.Error("delete accepted a path in name")
	}
	if _, err := r.backupDelete(context.Background(), req(t, map[string]any{"kind": "database", "name": "mysql-shop", "file": left[0]})); err != nil {
		t.Error(err)
	}
}

func req(t *testing.T, p map[string]any) protocol.Request {
	t.Helper()
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	return protocol.Request{Params: raw}
}
