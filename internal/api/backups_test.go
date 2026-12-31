package api

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kitepanel/kitepanel/internal/config"
	"github.com/kitepanel/kitepanel/internal/store"
)

func TestLastDue(t *testing.T) {
	loc := time.UTC
	now := time.Date(2026, 12, 8, 10, 30, 0, 0, loc) // Tuesday
	cases := []struct {
		b    store.BackupSchedule
		want time.Time
	}{
		{store.BackupSchedule{Frequency: "daily", Hour: 3}, time.Date(2026, 12, 8, 3, 0, 0, 0, loc)},
		{store.BackupSchedule{Frequency: "daily", Hour: 22}, time.Date(2026, 12, 7, 22, 0, 0, 0, loc)},
		{store.BackupSchedule{Frequency: "weekly", Hour: 3, Weekday: 2}, time.Date(2026, 12, 8, 3, 0, 0, 0, loc)},
		{store.BackupSchedule{Frequency: "weekly", Hour: 11, Weekday: 2}, time.Date(2026, 12, 1, 11, 0, 0, 0, loc)},
		{store.BackupSchedule{Frequency: "weekly", Hour: 3, Weekday: 0}, time.Date(2026, 12, 6, 3, 0, 0, 0, loc)},
	}
	for _, c := range cases {
		if got := lastDue(&c.b, now); !got.Equal(c.want) {
			t.Errorf("%+v: got %v want %v", c.b, got, c.want)
		}
	}
}

func TestPanelBackupSchedule(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	os.WriteFile(filepath.Join(dir, "secret.key"), make([]byte, 32), 0o600)
	s := &Server{cfg: &config.Config{DataDir: dir}, store: st}
	ctx := context.Background()
	if err := st.SaveBackupSchedule(ctx, &store.BackupSchedule{Kind: "panel", Frequency: "daily", Hour: 3, Keep: 2, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	// Created now: the first run is the next slot, not one in the past.
	s.runDueBackups(ctx, time.Now().Add(time.Minute))
	if n := len(s.listPanelBackups()); n != 0 {
		t.Fatalf("ran a schedule created after its slot: %d", n)
	}
	_, _ = st.DB.Exec(`UPDATE backup_schedules SET created_at=0`)
	list, _ := st.ListBackupSchedules(ctx)
	due := lastDue(list[0], time.Now())
	s.runDueBackups(ctx, due.Add(5*time.Minute))
	s.runDueBackups(ctx, due.Add(6*time.Minute)) // same slot: no second run
	files := s.listPanelBackups()
	if len(files) != 1 {
		t.Fatalf("backups = %d", len(files))
	}
	// Archive holds exactly the snapshot and the key.
	f, _ := os.Open(filepath.Join(dir, "backups", files[0].File))
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gz)
	names := []string{}
	for h, err := tr.Next(); err == nil; h, err = tr.Next() {
		names = append(names, h.Name)
	}
	if len(names) != 2 || names[0] != "kitepanel.db" || names[1] != "secret.key" {
		t.Fatalf("archive = %v", names)
	}
	if fi, _ := os.Stat(filepath.Join(dir, "backups", files[0].File)); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode())
	}
	// Keep = 2 prunes older panel backups.
	for i := 0; i < 3; i++ {
		os.WriteFile(filepath.Join(dir, "backups", "panel_2020010"+string(rune('1'+i))+"-000000.tar.gz"), nil, 0o600)
	}
	if _, err := s.startBackup(ctx, nil, "panel", "", 2, "", nil); err != nil {
		t.Fatal(err)
	}
	if n := len(s.listPanelBackups()); n != 2 {
		t.Fatalf("after prune: %d", n)
	}
}

func TestCheckPanelArchive(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, files ...string) string {
		p := filepath.Join(dir, name)
		f, _ := os.Create(p)
		gz := gzip.NewWriter(f)
		tw := tar.NewWriter(gz)
		for _, n := range files {
			tw.WriteHeader(&tar.Header{Name: n, Mode: 0o600, Size: 1, Typeflag: tar.TypeReg})
			tw.Write([]byte("x"))
		}
		tw.Close()
		gz.Close()
		f.Close()
		return p
	}
	if err := checkPanelArchive(write("ok.tar.gz", "kitepanel.db", "secret.key")); err != nil {
		t.Fatal(err)
	}
	for _, files := range [][]string{{"kitepanel.db"}, {"kitepanel.db", "secret.key", "../evil"}, {"kitepanel.db", "kitepanel.db", "secret.key"}} {
		if checkPanelArchive(write("bad.tar.gz", files...)) == nil {
			t.Errorf("%v accepted", files)
		}
	}
	os.WriteFile(filepath.Join(dir, "plain"), []byte("not gzip"), 0o600)
	if checkPanelArchive(filepath.Join(dir, "plain")) == nil {
		t.Error("plain file accepted")
	}
}
