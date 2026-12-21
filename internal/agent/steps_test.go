package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kitepanel/kitepanel/internal/spec"
)

var stepLine = regexp.MustCompile(`^==> \[(\d+)/(\d+)\] (.+)$`)

func stepTitles(log []string) (titles []string, last []string) {
	for _, l := range log {
		if m := stepLine.FindStringSubmatch(l); m != nil {
			titles, last = append(titles, m[3]), m
		}
	}
	return titles, last
}

func TestFullBackupSteps(t *testing.T) {
	old := fsSandbox
	defer func() { fsSandbox = old }()
	fsSandbox = t.TempDir()
	panel := filepath.Join(t.TempDir(), "panel_20261208-101010.tar.gz")
	if err := os.WriteFile(panel, []byte("panel"), 0o600); err != nil {
		t.Fatal(err)
	}
	var log []string
	e := NewExecutor(OSInfo{ID: "ubuntu"}, true, func(l string) { log = append(log, l) })
	_, err := e.FullBackup(context.Background(), spec.FullBackupJob{PanelFile: panel,
		Sites:     []spec.FullSite{{Domain: "a.com", User: "kp1"}},
		Databases: []spec.FullDB{{Engine: "mysql", Name: "shop", User: "shop"}}})
	if err != nil {
		t.Fatal(err)
	}
	got, last := stepTitles(log)
	want := []string{"Server configs", "Panel data", "Database shop", "Website a.com", "Writing the archive", "Checking the archive"}
	if !slices.Equal(got, want) || last[1] != last[2] {
		t.Fatalf("steps %q, last %q", got, last)
	}
}

func TestStepDone(t *testing.T) {
	var log []string
	e := NewExecutor(OSInfo{}, true, func(l string) { log = append(log, l) })
	e.stepDone(1, 2) // no step yet
	e.startSteps(1)
	e.beginStep("Website a.com")
	e.stepDone(50, 100) // too soon after the last line
	for _, done := range []int64{50, 20, 500} {
		e.steps.at = time.Time{}
		e.stepDone(done, 100)
	}
	want := []string{"==> [1/1] Website a.com", "==> [1/1] Website a.com · 50%", "==> [1/1] Website a.com · 99%"}
	if !slices.Equal(log, want) {
		t.Fatalf("%q", log)
	}
}

// The real tar reports how far it is, its checkpoints stay out of the log, and the archive is complete.
func TestTarDirProgress(t *testing.T) {
	if !haveCmd("tar") {
		t.Skip("no tar")
	}
	base := t.TempDir()
	if err := os.MkdirAll(filepath.Join(base, "tmp"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, size := range map[string]int{"big": 12 << 20, "tmp/skip": 9 << 20} {
		if err := os.WriteFile(filepath.Join(base, name), make([]byte, size), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if n := tarSize(context.Background(), base, []string{"./tmp"}); n < 12<<20 || n > 13<<20 {
		t.Fatalf("size %d", n)
	}
	var log []string
	e := NewExecutor(OSInfo{}, false, func(l string) { log = append(log, l) })
	e.startSteps(1)
	e.beginStep("Website a.com")
	e.steps.at = time.Time{}
	part := filepath.Join(t.TempDir(), "x.tar.gz")
	if err := e.tarDir(context.Background(), base, part, "./tmp"); err != nil {
		t.Fatal(err, log)
	}
	all := strings.Join(log, "\n")
	if !strings.Contains(all, "Website a.com · ") || strings.Contains(all, tarMark) {
		t.Fatalf("log:\n%s", all)
	}
	if fi, err := os.Stat(part); err != nil || fi.Size() == 0 {
		t.Fatal("no archive")
	}
}

func TestTarOutputKeepsMessages(t *testing.T) {
	var done int64
	o := tarOutput{onBytes: func(n int64) { done = n }}
	for _, s := range []string{"tar: kp-rec", "ords 1000\ntar: ./x: file changed", " as we read it\n", "tail"} {
		_, _ = o.Write([]byte(s))
	}
	if done != 1000*tarRecord || o.String() != "tar: ./x: file changed as we read it\ntail" {
		t.Fatalf("%d %q", done, o.String())
	}
}

func TestRestoreSteps(t *testing.T) {
	old := fsSandbox
	defer func() { fsSandbox = old }()
	fsSandbox = t.TempDir()
	var log []string
	run := func() *Executor {
		log = nil
		return NewExecutor(OSInfo{ID: "ubuntu"}, true, func(l string) { log = append(log, l) })
	}
	ctx := context.Background()
	raw, err := run().FullBackup(ctx, spec.FullBackupJob{Sites: []spec.FullSite{{Domain: "a.com", User: "kp1"}},
		Databases: []spec.FullDB{{Engine: "mysql", Name: "shop", User: "shop"}}})
	if err != nil {
		t.Fatal(err)
	}
	var made struct{ File string }
	_ = json.Unmarshal(raw, &made)
	if _, err := run().FullRestore(ctx, spec.FullBackupJob{File: made.File, Parts: []string{"sites", "databases", "panel"}}); err != nil {
		t.Fatal(err)
	}
	got, last := stepTitles(log)
	want := []string{"Checking the archive", "Installing missing software", "Database shop", "Website a.com", "Applying the restored settings"}
	if !slices.Equal(got, want) || last[1] != last[2] {
		t.Fatalf("full: steps %q, last %q", got, last)
	}

	// The safety copy of a restore is a step of the restore, not a job of its own.
	b := spec.BackupJob{Kind: "database", Engine: "mysql", DBName: "shop", DBUser: "shop"}
	if raw, err = run().Backup(ctx, b); err != nil {
		t.Fatal(err)
	}
	_ = json.Unmarshal(raw, &made)
	b.File, b.DBPassword, b.DBPort = made.File, "Abcdefgh1234!x", 3306
	if err := run().Restore(ctx, b); err != nil {
		t.Fatal(err)
	}
	got, last = stepTitles(log)
	if !slices.Equal(got, []string{"Saving the current contents first", "Database shop"}) || last[1] != last[2] {
		t.Fatalf("single: steps %q, last %q", got, last)
	}
}
