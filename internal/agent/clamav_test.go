package agent

import (
	"os"
	"testing"
)

func TestClamLacks(t *testing.T) {
	m := parseMemory("MemTotal:        2015628 kB\nMemFree:          100000 kB\nMemAvailable:    1153434 kB\nSwapFree:        1048576 kB\nHugePages_Total:       0\n")
	if m != (memInfo{2015628 << 10, 1153434 << 10, 1 << 30}) {
		t.Fatal(m)
	}
	for want, c := range map[string]struct {
		free, swap, disk int64
	}{
		"":       {m.free, m.swap, clamDisk},
		"swap":   {m.free, 0, clamDisk},
		"memory": {600 << 20, 4 << 30, clamDisk},
		"disk":   {2 << 30, 0, 100 << 20},
	} {
		if got := clamLacks(memInfo{m.total, c.free, c.swap}, c.disk); got != want {
			t.Errorf("%+v: %q, want %q", c, got, want)
		}
	}
	// Less than ClamAV uses, but a large swap takes the rest.
	if got := clamLacks(memInfo{m.total, 966 << 20, 2800 << 20}, clamDisk); got != "" {
		t.Error(got)
	}
	if got := clamLacks(memInfo{m.total, 966 << 20, 500 << 20}, clamDisk); got != "swap" {
		t.Error(got)
	}
}

func TestClamReady(t *testing.T) {
	old := clamDBDir
	clamDBDir = t.TempDir()
	t.Cleanup(func() { clamDBDir = old })
	put := func(n string) { _ = os.WriteFile(clamDBDir+"/"+n, nil, 0o600) }
	put("main.cvd")
	if clamReady() {
		t.Fatal("the daily part is missing")
	}
	put("daily.cld")
	if !clamReady() {
		t.Fatal("not ready")
	}
}
