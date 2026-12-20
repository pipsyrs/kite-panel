package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kitepanel/kitepanel/internal/spec"
)

func TestFirewallDefaultKeepsAccess(t *testing.T) {
	for incoming, want := range map[string]bool{"deny": true, "reject": true, "allow": false} {
		var log []string
		e := &Executor{DryRun: true, Log: func(s string) { log = append(log, s) }}
		if err := e.SecurityRun(context.Background(), spec.SecurityJob{Op: "ufw_default", Incoming: incoming, KeepPorts: []int{22, 7800}}); err != nil {
			t.Fatal(incoming, err)
		}
		all := strings.Join(log, "\n")
		def := strings.Index(all, "ufw default "+incoming)
		if def < 0 {
			t.Fatalf("%s: default not set:\n%s", incoming, all)
		}
		for _, p := range []string{"22/tcp", "7800/tcp"} {
			i := strings.Index(all, "ufw allow "+p)
			if got := i >= 0 && i < def; got != want {
				t.Errorf("%s: %s allowed first = %v, want %v:\n%s", incoming, p, got, want, all)
			}
		}
	}
}

func TestTailFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.log")
	for body, want := range map[string]string{"": "", "a\nb\nc\n": "b\nc", "one": "one"} {
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if got, err := tailFile(p, 2, 1024); err != nil || got != want {
			t.Errorf("%q: %q %v", body, got, err)
		}
	}
	// sysfs files hold less than Stat reports, like a log that is rotated before the read.
	const short = "/sys/kernel/mm/transparent_hugepage/enabled"
	if !fileExists(short) {
		t.Skip("no sysfs")
	}
	if got, err := tailFile(short, 2, 1<<20); err != nil || got == "" || strings.Contains(got, "\x00") {
		t.Errorf("%q %v", got, err)
	}
}
