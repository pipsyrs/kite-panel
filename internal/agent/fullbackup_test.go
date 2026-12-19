package agent

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kitepanel/kitepanel/internal/spec"
)

func TestConfigAllowed(t *testing.T) {
	ok := []tar.Header{
		{Name: "etc/nginx/conf.d/kp-a.com.conf", Typeflag: tar.TypeReg},
		{Name: "etc/php/8.4/fpm/pool.d/kp-a.com.conf", Typeflag: tar.TypeReg},
		{Name: "etc/letsencrypt/live/a.com/cert.pem", Typeflag: tar.TypeSymlink, Linkname: "../../archive/a.com/cert1.pem"},
		{Name: "etc/nginx/kitepanel/waf/a.conf", Typeflag: tar.TypeReg},
		{Name: "etc/cron.d/kitepanel", Typeflag: tar.TypeReg},
		{Name: "etc/letsencrypt", Typeflag: tar.TypeDir},
	}
	bad := []tar.Header{
		{Name: "etc/shadow", Typeflag: tar.TypeReg},
		{Name: "etc/nginx/nginx.conf", Typeflag: tar.TypeReg},
		{Name: "etc/cron.d/evil", Typeflag: tar.TypeReg},
		{Name: "/etc/cron.d/kitepanel", Typeflag: tar.TypeReg},
		{Name: "etc/letsencrypt/../shadow", Typeflag: tar.TypeReg},
		{Name: "etc/letsencrypt/x", Typeflag: tar.TypeSymlink, Linkname: "../../etc/shadow"},
		{Name: "etc/letsencrypt/x", Typeflag: tar.TypeSymlink, Linkname: "/etc/shadow"},
		{Name: "etc/nginx/conf.d/kp-a.conf", Typeflag: tar.TypeSymlink, Linkname: "kp-b.conf"},
		{Name: "etc/cron.d/kitepanel", Typeflag: tar.TypeLink, Linkname: "etc/shadow"},
		{Name: "etc/ufw/user.rules", Typeflag: tar.TypeChar},
	}
	for _, h := range ok {
		if !configAllowed(&h) {
			t.Errorf("refused %s", h.Name)
		}
	}
	for _, h := range bad {
		if configAllowed(&h) {
			t.Errorf("accepted %s -> %s", h.Name, h.Linkname)
		}
	}
}

func TestRestoreConfigsRefusesForeignFiles(t *testing.T) {
	old := fsSandbox
	defer func() { fsSandbox = old }()
	fsSandbox = t.TempDir()
	os.MkdirAll(filepath.Join(fsSandbox, spec.BackupRoot), 0o700)
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	tw.WriteHeader(&tar.Header{Name: "etc/nginx/conf.d/kp-a.com.conf", Mode: 0o644, Size: 1, Typeflag: tar.TypeReg})
	tw.Write([]byte("x"))
	tw.WriteHeader(&tar.Header{Name: "etc/sudoers.d/evil", Mode: 0o440, Size: 1, Typeflag: tar.TypeReg})
	tw.Write([]byte("x"))
	tw.Close()
	gz.Close()
	e := NewExecutor(OSInfo{ID: "ubuntu"}, true, func(string) {})
	if err := e.restoreConfigs(context.Background(), &buf, nil, func(string) {}); err == nil || !strings.Contains(err.Error(), "sudoers") {
		t.Fatalf("foreign file accepted: %v", err)
	}
}

func TestFullBackupRoundTripDryRun(t *testing.T) {
	old := fsSandbox
	defer func() { fsSandbox = old }()
	fsSandbox = t.TempDir()
	panelDir := t.TempDir()
	panelFile := filepath.Join(panelDir, "panel_20261208-101010.tar.gz")
	os.WriteFile(panelFile, []byte("panel"), 0o600)
	e := NewExecutor(OSInfo{ID: "ubuntu"}, true, func(string) {})
	j := spec.FullBackupJob{
		Sites:     []spec.FullSite{{Domain: "a.com", User: "kp1"}, {Domain: "b.com", User: "kp0123456789ab"}},
		Databases: []spec.FullDB{{Engine: "mysql", Name: "shop", User: "shop"}, {Engine: "postgresql", Name: "app", User: "app_user"}},
		PanelFile: panelFile, Keep: 2,
	}
	raw, err := e.FullBackup(context.Background(), j)
	if err != nil {
		t.Fatal(err)
	}
	var res struct {
		File string `json:"file"`
	}
	json.Unmarshal(raw, &res)
	if !spec.ValidBackupFile(res.File) {
		t.Fatalf("file name %q", res.File)
	}
	path := filepath.Join(fsSandbox, spec.BackupRoot, "full", "server", res.File)
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	gz, err := gzip.NewReader(f) // one compressed file
	if err != nil || !strings.HasSuffix(res.File, ".tar.gz") {
		t.Fatalf("%s is not gzip: %v", res.File, err)
	}
	tr := tar.NewReader(gz)
	var names []string
	for {
		h, err := tr.Next()
		if err != nil {
			break
		}
		names = append(names, strings.TrimPrefix(h.Name, "./"))
	}
	f.Close()
	if names[0] != "manifest.json" {
		t.Fatalf("manifest not first: %v", names)
	}
	for _, want := range []string{"sites/a.com.tar.gz", "sites/b.com.tar.gz", "databases/mysql-shop.sql.gz", "databases/postgresql-app.dump", "panel/panel_20261208-101010.tar.gz"} {
		if !slices.Contains(names, want) {
			t.Errorf("missing %s in %v", want, names)
		}
	}
	if list := backupList(true); !slices.ContainsFunc(list, func(b BackupFile) bool { return b.Kind == "full" && b.File == res.File }) {
		t.Errorf("full backup not listed: %+v", list)
	}

	raw, err = e.FullRestore(context.Background(), spec.FullBackupJob{File: res.File, Parts: []string{"sites", "databases"}})
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Restored []string `json:"restored"`
		Warnings []string `json:"warnings"`
	}
	json.Unmarshal(raw, &out)
	if len(out.Restored) != 4 || len(out.Warnings) != 0 {
		t.Fatalf("restore %+v", out)
	}
	if _, err := e.FullRestore(context.Background(), spec.FullBackupJob{File: "server_20990101-000000.tar", Parts: []string{"sites"}}); err == nil {
		t.Fatal("missing file accepted")
	}
	if _, err := e.FullRestore(context.Background(), spec.FullBackupJob{File: res.File, Parts: []string{"everything"}}); err == nil {
		t.Fatal("unknown part accepted")
	}
}
