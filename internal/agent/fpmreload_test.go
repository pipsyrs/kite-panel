package agent

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWaitRewritten(t *testing.T) {
	f := filepath.Join(t.TempDir(), "fpm.pid")
	os.WriteFile(f, []byte("1"), 0o644)
	os.Chtimes(f, time.Now(), time.Now().Add(-time.Minute))
	before, err := os.Stat(f)
	if err != nil {
		t.Fatal(err)
	}
	if waitRewritten(context.Background(), f, before, 150*time.Millisecond) {
		t.Error("an unchanged file counted as written again")
	}
	go func() { // as PHP-FPM does: remove, create, fill
		os.Remove(f)
		time.Sleep(60 * time.Millisecond)
		os.WriteFile(f, []byte("1"), 0o644)
	}()
	if !waitRewritten(context.Background(), f, before, 10*time.Second) {
		t.Error("the new file was not noticed")
	}
}

func TestFPMGraceSetting(t *testing.T) {
	for conf, want := range map[string]bool{
		"[global]\n;process_control_timeout = 0\n":       false,
		"[global]\n  process_control_timeout = 20s\n":    true,
		"[global]\npid = x\n; process_control_timeout=1": false,
	} {
		if fpmGraceRe.MatchString(conf) != want {
			t.Errorf("%q: want %v", conf, want)
		}
	}
}
