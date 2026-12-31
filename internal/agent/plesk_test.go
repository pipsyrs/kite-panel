package agent

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const pleskXML = `<?xml version="1.0" encoding="UTF-8"?>
<migration-dump content-included="true" agent-name="PleskX" dump-format="panel" dump-version="18.0.60">
  <admin><domains>
    <domain name="Example.com" guid="x">
      <mailsystem><mailusers><mailuser name="info"/><mailuser name="sales"/></mailusers></mailsystem>
      <databases>
        <database name="wp_shop" type="mysql" version="10.6">
          <dbuser name="wp_user"><password type="encrypted">x</password></dbuser>
          <content><cid type="sqldump" path="domains/example.com/databases/wp_shop_1"><content-file>backup_sqldump_2501010000.tzst</content-file></cid></content>
        </database>
        <database name="bad name;" type="mysql"/>
      </databases>
      <dns-zone><dnsrec type="A"/><dnsrec type="MX"/><dnsrec type="TXT"/></dns-zone>
      <phosting www-root="httpdocs/public">
        <preferences><sysuser name="exftp"/></preferences>
        <content><cid type="user-data" path="domains/example.com"><content-file>backup_user-data_2501010000.tgz</content-file></cid></content>
      </phosting>
      <certificates><certificate name="le"/></certificates>
    </domain>
    <domain name="../evil"/>
  </domains></admin>
</migration-dump>`

func tarBytes(t *testing.T, files map[string]string, links map[string]string) []byte {
	t.Helper()
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	for n, c := range files {
		typ := byte(tar.TypeReg)
		if strings.HasSuffix(n, "/") {
			typ = tar.TypeDir
		}
		if err := tw.WriteHeader(&tar.Header{Name: n, Mode: 0o4755, Size: int64(len(c)) * map[bool]int64{true: 1}[typ == tar.TypeReg], Typeflag: typ}); err != nil {
			t.Fatal(err)
		}
		_, _ = tw.Write([]byte(c))
	}
	for n, l := range links {
		_ = tw.WriteHeader(&tar.Header{Name: n, Linkname: l, Typeflag: tar.TypeSymlink})
	}
	tw.Close()
	return b.Bytes()
}

func pleskGz(b []byte) []byte {
	var o bytes.Buffer
	w := gzip.NewWriter(&o)
	_, _ = w.Write(b)
	w.Close()
	return o.Bytes()
}

func TestPleskScanAndExtract(t *testing.T) {
	userData := pleskGz(tarBytes(t, map[string]string{"httpdocs/": "", "httpdocs/index.php": "<?php echo 1;", "httpdocs/public/app.js": "x", "logs/access_log": "secret", "../escape": "x"},
		map[string]string{"httpdocs/link": "/etc/passwd"}))
	sql := []byte("CREATE TABLE t (id int);\n")
	dump := pleskGz(sql)
	zstdOK := false
	if _, err := exec.LookPath("zstd"); err == nil {
		c := exec.Command("zstd", "-q", "-c")
		c.Stdin = bytes.NewReader(sql)
		if out, err := c.Output(); err == nil {
			dump, zstdOK = out, true
		}
	}
	outer := tarBytes(t, map[string]string{
		"backup_info_2501010000.xml":                                             pleskXML,
		"domains/example.com/backup_user-data_2501010000.tgz":                    string(userData),
		"domains/example.com/databases/wp_shop_1/backup_sqldump_2501010000.tzst": string(dump),
	}, nil)
	dir := t.TempDir()
	p := filepath.Join(dir, "plesk_20250101-000000-up.tar")
	if err := os.WriteFile(p, outer, 0o600); err != nil {
		t.Fatal(err)
	}
	if !isPleskBackup(p, 0) {
		t.Fatal("not detected")
	}
	gzp := filepath.Join(dir, "plesk_20250101-000001-up.tar.gz")
	_ = os.WriteFile(gzp, pleskGz(outer), 0o600)
	for _, f := range []string{p, gzp} {
		s, err := scanPlesk(f)
		if err != nil {
			t.Fatal(err)
		}
		if len(s.Domains) != 1 {
			t.Fatalf("domains %+v", s.Domains)
		}
		d := s.Domains[0]
		if d.Name != "example.com" || d.WWWRoot != "public" || len(d.Files) != 1 || d.Files[0].Type != "user-data" {
			t.Fatalf("domain %+v", d)
		}
		if len(d.Databases) != 1 || d.Databases[0].Name != "wp_shop" || d.Databases[0].User != "wp_user" || len(d.Databases[0].Dumps) != 1 {
			t.Fatalf("databases %+v", d.Databases)
		}
		if d.Manual["mailboxes"] != 2 || d.Manual["dns_records"] != 3 || d.Manual["ftp_accounts"] != 1 || d.Manual["certificates"] != 1 {
			t.Fatalf("manual %v", d.Manual)
		}
	}

	// The files below httpdocs/, without owners, set-id bits or entries outside it.
	e := &Executor{Log: func(string) {}}
	raw, c, err := openEntry(p, "domains/example.com/backup_user-data_2501010000.tgz")
	if err != nil {
		t.Fatal(err)
	}
	r, wait, err := e.decompress(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	n, err := filterTar(r, &out, "httpdocs")
	c.Close()
	if err != nil || wait() != nil {
		t.Fatal(err)
	}
	got := map[string]int64{}
	tr := tar.NewReader(&out)
	for {
		h, err := tr.Next()
		if err != nil {
			break
		}
		got[h.Name] = h.Mode
	}
	if n != 3 || len(got) != 3 || got["index.php"] != 0o755 || got["public/app.js"] != 0o755 {
		t.Fatalf("entries %v (%d)", got, n)
	}
	if _, ok := got["link"]; !ok {
		t.Fatal("symlink dropped")
	}

	// The dump, zstd when the command is there.
	raw, c, err = openEntry(p, "domains/example.com/databases/wp_shop_1/backup_sqldump_2501010000.tzst")
	if err != nil {
		t.Fatal(err)
	}
	r, wait, err = e.decompress(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(bufio.NewReader(r))
	c.Close()
	if err := wait(); err != nil || !bytes.Equal(b, sql) {
		t.Fatalf("dump %q %v (zstd %v)", b, err, zstdOK)
	}
}

func TestPleskWWWRoot(t *testing.T) {
	for in, want := range map[string]string{"httpdocs": "", "httpdocs/public": "public", "/httpdocs/web/": "web", "httpdocs/../../etc": "", "": ""} {
		if got := pleskWWWRoot(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}
