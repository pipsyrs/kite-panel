package agent

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
)

func backupSandbox(t *testing.T) string {
	old := fsSandbox
	fsSandbox = t.TempDir()
	t.Cleanup(func() { fsSandbox = old })
	return filepath.Join(fsSandbox, spec.BackupRoot)
}

// sendUpload posts data in chunks of n bytes, like the browser does.
func sendUpload(t *testing.T, r *RPC, q uploadReq, data []byte, n int) (map[string]any, error) {
	var out any
	var err error
	q.Size = int64(len(data))
	for off := 0; off < len(data) || off == 0; off += n {
		end := min(off+n, len(data))
		q.Offset, q.Done, q.Data = int64(off), end == len(data), base64.StdEncoding.EncodeToString(data[off:end])
		raw, _ := json.Marshal(q)
		out, err = r.backupUpload(context.Background(), protocol.Request{Params: raw})
		if err != nil || q.Done {
			break
		}
	}
	m, _ := out.(map[string]any)
	return m, err
}

func fullTar() []byte {
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	m := []byte(`{"format":1}`)
	tw.WriteHeader(&tar.Header{Name: "manifest.json", Mode: 0o600, Size: int64(len(m)), Typeflag: tar.TypeReg})
	tw.Write(m)
	tw.Close()
	return b.Bytes()
}

func TestBackupUpload(t *testing.T) {
	base := backupSandbox(t)
	r := &RPC{DryRun: true}

	zipData := zipOf(t, file("index.php", strings.Repeat("x", 5000)))
	res, err := sendUpload(t, r, uploadReq{Kind: "site", Name: "a.com", ID: "0123456789abcdef"}, zipData, 1000)
	if err != nil {
		t.Fatal(err)
	}
	name, _ := res["file"].(string)
	if !strings.HasPrefix(name, "a.com_") || !strings.HasSuffix(name, "-up.zip") || !spec.ValidBackupFile(name) || !spec.UploadedBackup(name) {
		t.Fatalf("stored as %q", name)
	}
	if b, _ := os.ReadFile(filepath.Join(base, "site", "a.com", name)); !bytes.Equal(b, zipData) {
		t.Fatal("content changed")
	}
	if list := listBackupDir(filepath.Join(base, "site", "a.com"), "a.com"); len(list) != 1 {
		t.Fatalf("listed %v", list)
	}

	// Type comes from the content, not the name.
	if res, err := sendUpload(t, r, uploadReq{Kind: "database", Engine: "mysql", Name: "mysql-shop", ID: "0123456789abcdee"}, []byte("CREATE TABLE t (id int);\n"), 10); err != nil || !strings.HasSuffix(res["file"].(string), "-up.sql") {
		t.Fatalf("sql: %v %v", res, err)
	}
	if res, err := sendUpload(t, r, uploadReq{Kind: "database", Engine: "postgresql", Name: "postgresql-shop", ID: "0123456789abcded"}, []byte("PGDMP\x01\x0e\x00"), 100); err != nil || !strings.HasSuffix(res["file"].(string), "-up.dump") {
		t.Fatalf("dump: %v %v", res, err)
	}
	if res, err := sendUpload(t, r, uploadReq{Kind: "full", Name: "server", ID: "0123456789abcdec"}, fullTar(), 512); err != nil || !strings.HasSuffix(res["file"].(string), "-up.tar") {
		t.Fatalf("full: %v %v", res, err)
	}

	if res, err := sendUpload(t, r, uploadReq{Kind: "full", Name: "server", ID: "0123456789abcdeb"}, []byte(gzBytes(string(fullTar()))), 512); err != nil || !strings.HasSuffix(res["file"].(string), "-up.tar.gz") {
		t.Fatalf("full: %v %v", res, err)
	}

	bad := []struct {
		name string
		q    uploadReq
		data []byte
	}{
		{"text as website", uploadReq{Kind: "site", Name: "a.com", ID: "1123456789abcdef"}, []byte("hello")},
		{"zip as full", uploadReq{Kind: "full", Name: "server", ID: "2123456789abcdef"}, zipData},
		{"binary as sql", uploadReq{Kind: "database", Engine: "mysql", Name: "mysql-shop", ID: "3123456789abcdef"}, []byte{1, 0, 2}},
		{"path in name", uploadReq{Kind: "site", Name: "../etc", ID: "4123456789abcdef"}, zipData},
		{"other engine", uploadReq{Kind: "database", Engine: "mysql", Name: "postgresql-shop", ID: "5123456789abcdef"}, []byte("x")},
		{"bad id", uploadReq{Kind: "site", Name: "a.com", ID: "../../x"}, zipData},
	}
	for _, c := range bad {
		if _, err := sendUpload(t, r, c.q, c.data, 1<<20); err == nil {
			t.Errorf("%s: accepted", c.name)
		}
	}
	if ents, _ := os.ReadDir(filepath.Join(base, ".upload")); len(ents) != 0 {
		t.Errorf("rejected uploads left behind: %v", ents)
	}

	// Chunks out of order are refused.
	raw, _ := json.Marshal(uploadReq{Kind: "site", Name: "a.com", ID: "6123456789abcdef", Offset: 10, Data: "eA=="})
	if _, err := r.backupUpload(context.Background(), protocol.Request{Params: raw}); err == nil {
		t.Fatal("chunk without a start accepted")
	}
}

func TestPruneKeepsUploads(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"a.com_20260101-000000.tar.gz", "a.com_20260102-000000.tar.gz", "a.com_20250101-000000-up.zip", "a.com_20260103-000000.zip"} {
		os.WriteFile(filepath.Join(dir, f), []byte("x"), 0o600)
	}
	e := NewExecutor(OSInfo{}, false, func(string) {})
	e.pruneBackups(dir, "a.com", 1)
	left := listBackupDir(dir, "a.com")
	if len(left) != 2 || !strings.Contains(strings.Join(left, ","), "-up.zip") || !strings.Contains(strings.Join(left, ","), "20260103") {
		t.Fatalf("left %v", left)
	}
}

func TestUniqueBackupName(t *testing.T) {
	dir := t.TempDir()
	a := uniqueBackupName(dir, "a.com", ".tar.gz")
	os.WriteFile(filepath.Join(dir, a), []byte("first"), 0o600)
	b := uniqueBackupName(dir, "a.com", ".tar.gz")
	if a == b || !spec.ValidBackupFile(b) {
		t.Fatalf("same name twice: %s %s", a, b)
	}
}
