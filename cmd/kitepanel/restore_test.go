package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kitepanel/kitepanel/internal/secure"
	"github.com/kitepanel/kitepanel/internal/store"
)

func writeTar(t *testing.T, path string, entries map[string]string, order []string) {
	f, _ := os.Create(path)
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for _, n := range order {
		tw.WriteHeader(&tar.Header{Name: n, Mode: 0o600, Size: int64(len(entries[n])), Typeflag: tar.TypeReg})
		tw.Write([]byte(entries[n]))
	}
	tw.Close()
	gz.Close()
	f.Close()
}

func TestExtractPanelBackup(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "good.tar.gz")
	writeTar(t, good, map[string]string{"kitepanel.db": "x", "secret.key": "k"}, []string{"kitepanel.db", "secret.key"})
	out := t.TempDir()
	if err := extractPanelBackup(good, out); err != nil {
		t.Fatal(err)
	}
	bad := map[string][]string{
		"traversal": {"kitepanel.db", "secret.key", "../evil"},
		"missing":   {"kitepanel.db"},
		"duplicate": {"kitepanel.db", "kitepanel.db", "secret.key"},
	}
	for name, order := range bad {
		p := filepath.Join(dir, name+".tar.gz")
		writeTar(t, p, map[string]string{"kitepanel.db": "x", "secret.key": "k", "../evil": "e"}, order)
		if err := extractPanelBackup(p, t.TempDir()); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dir), "evil")); err == nil {
		t.Error("wrote outside the folder")
	}
}

func TestExtractPanelFromFullBackup(t *testing.T) {
	dir := t.TempDir()
	inner := filepath.Join(dir, "panel_20261208-101010.tar.gz")
	writeTar(t, inner, map[string]string{"kitepanel.db": "x", "secret.key": "k"}, []string{"kitepanel.db", "secret.key"})
	data, _ := os.ReadFile(inner)
	full := filepath.Join(dir, "server_20261208-101010.tar")
	f, _ := os.Create(full)
	tw := tar.NewWriter(f)
	for _, e := range []struct{ n, b string }{{"./manifest.json", "{}"}, {"./panel/panel_20261208-101010.tar.gz", string(data)}} {
		tw.WriteHeader(&tar.Header{Name: e.n, Mode: 0o600, Size: int64(len(e.b)), Typeflag: tar.TypeReg})
		tw.Write([]byte(e.b))
	}
	tw.Close()
	f.Close()
	out := t.TempDir()
	if err := extractPanelBackup(full, out); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(out, "secret.key")); string(b) != "k" {
		t.Fatal("key not restored")
	}
	// Since 0.31 the whole backup is compressed.
	packed := filepath.Join(dir, "server_20261219-101010.tar.gz")
	writeTar(t, packed, map[string]string{"manifest.json": "{}", "panel/panel_20261208-101010.tar.gz": string(data)}, []string{"manifest.json", "panel/panel_20261208-101010.tar.gz"})
	if err := extractPanelBackup(packed, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(dir, "server_20261208-101011.tar")
	f, _ = os.Create(empty)
	tar.NewWriter(f).Close()
	f.Close()
	if err := extractPanelBackup(empty, t.TempDir()); err == nil {
		t.Fatal("full backup without panel data accepted")
	}
}

func TestKeepAgentOnNewServer(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	old := &store.Server{Name: "old"}
	if err := st.CreateServer(ctx, old); err != nil {
		t.Fatal(err)
	}
	st.SetServerSecret(ctx, old.ID, secure.Hash("old-secret"))

	// No agent on this host: nothing changes.
	if id, err := keepAgent(st, filepath.Join(dir, "none.json")); id != "" || err != nil {
		t.Fatalf("no agent: %q %v", id, err)
	}

	// The new server's agent enrolled with its own id and secret.
	cfgPath := filepath.Join(dir, "agent.json")
	os.WriteFile(cfgPath, []byte(`{"url":"https://127.0.0.1:7800","server_id":"new-id","secret":"new-secret","fingerprint":"sha256:ab"}`), 0o600)
	id, err := keepAgent(st, cfgPath)
	if err != nil || id != old.ID {
		t.Fatalf("got %q %v, want %s", id, err, old.ID)
	}
	sv, _ := st.ServerByID(ctx, old.ID)
	if !secure.Equal(sv.SecretHash, secure.Hash("new-secret")) {
		t.Fatal("restored server must accept this host's agent secret")
	}
	if err := pointAgent(cfgPath, id, ".before"); err != nil {
		t.Fatal(err)
	}
	cfg, _ := readAgentConfig(cfgPath)
	if cfg["server_id"] != old.ID || cfg["secret"] != "new-secret" || cfg["fingerprint"] != "sha256:ab" {
		t.Fatalf("agent config: %v", cfg)
	}
	if b, _ := os.ReadFile(cfgPath + ".before"); !strings.Contains(string(b), "new-id") {
		t.Fatal("previous agent config not kept")
	}

	// Restoring on the same server again changes nothing.
	if id, err := keepAgent(st, cfgPath); id != "" || err != nil {
		t.Fatalf("same server: %q %v", id, err)
	}
}

// A session that was signed out after the backup must not work again after a restore.
func TestRestoreEndsSessions(t *testing.T) {
	ctx := context.Background()
	src := t.TempDir()
	st, err := store.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	u := &store.User{Username: "alice", PasswordHash: "x", Role: "owner"}
	if err := st.CreateUser(ctx, u); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`INSERT INTO sessions(token_hash, user_id, csrf, created_at, expires_at) VALUES('h', ?, 'c', 1, 9999999999)`, u.ID); err != nil {
		t.Fatal(err)
	}
	snap := filepath.Join(t.TempDir(), "snap.db")
	if _, err := st.DB.Exec(`VACUUM INTO ?`, snap); err != nil {
		t.Fatal(err)
	}
	st.Close()
	db, _ := os.ReadFile(snap)
	file := filepath.Join(t.TempDir(), "panel_20261208-101010.tar.gz")
	writeTar(t, file, map[string]string{"kitepanel.db": string(db), "secret.key": "k"}, []string{"kitepanel.db", "secret.key"})

	t.Setenv("KITE_AGENT_CONFIG", filepath.Join(t.TempDir(), "none.json"))
	data := t.TempDir()
	if err := restorePanel([]string{file, "-data", data, "-addr", "127.0.0.1:0"}); err != nil {
		t.Fatal(err)
	}
	if st, err = store.Open(data); err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var sessions, users int
	st.DB.QueryRow(`SELECT COUNT(*) FROM sessions`).Scan(&sessions)
	st.DB.QueryRow(`SELECT COUNT(*) FROM users WHERE username='alice'`).Scan(&users)
	if sessions != 0 || users != 1 {
		t.Fatalf("%d sessions, %d users after the restore", sessions, users)
	}
}
