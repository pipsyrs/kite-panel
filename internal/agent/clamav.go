package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// ClamAV is optional: it loads its whole virus database into memory for every scan.

const (
	clamMemory    = 1 << 30 // measured: 980 MB with the official database
	clamWithSwap  = 1300 << 20
	clamTight     = 700 << 20  // the rest is swapped out: slower, but it fits...
	clamTightSwap = 1700 << 20 // ...when there is this much together with swap
	clamDisk      = 1 << 30
	clamDBWait    = 10 * time.Minute
)

var clamDBDir = "/var/lib/clamav"

func hasClam() bool { return haveCmd("clamscan") || haveCmd("clamdscan") }

func clamDaemon(ctx context.Context) bool {
	if !haveCmd("clamdscan") {
		return false
	}
	_, err := output(ctx, "systemctl", "is-active", "--quiet", "clamav-daemon")
	return err == nil
}

// clamReady reports whether the virus database was downloaded: the main and the daily part.
func clamReady() bool {
	for _, n := range []string{"main", "daily"} {
		if m, _ := filepath.Glob(filepath.Join(clamDBDir, n+".c[lv]d")); len(m) == 0 {
			return false
		}
	}
	return true
}

type memInfo struct{ total, free, swap int64 } // free: what programs can still use; swap: unused swap

func memory() memInfo {
	raw, _ := os.ReadFile("/proc/meminfo")
	return parseMemory(string(raw))
}

func parseMemory(raw string) (m memInfo) {
	for l := range strings.Lines(raw) {
		f := strings.Fields(l)
		if len(f) < 2 {
			continue
		}
		n, _ := strconv.ParseInt(f[1], 10, 64)
		switch f[0] {
		case "MemTotal:":
			m.total = n << 10
		case "MemAvailable:":
			m.free = n << 10
		case "SwapFree:":
			m.swap = n << 10
		}
	}
	return m
}

// clamLacks names what this server has too little of for ClamAV: memory, swap, disk or "".
func clamLacks(m memInfo, disk int64) string {
	both := int64(clamWithSwap)
	if m.free < clamMemory {
		both = clamTightSwap
	}
	switch {
	case m.free < clamTight:
		return "memory"
	case m.free+m.swap < both:
		return "swap"
	case disk < clamDisk:
		return "disk"
	}
	return ""
}

func clamDiskFree() int64 {
	var st syscall.Statfs_t
	if syscall.Statfs("/var/lib", &st) != nil {
		return 0
	}
	return int64(st.Bavail) * st.Bsize
}

func (e *Executor) installClam(ctx context.Context) error {
	if !e.DryRun {
		if l := clamLacks(memory(), clamDiskFree()); l != "" {
			return errors.New("not enough free " + l + " for ClamAV")
		}
	}
	_ = e.cmd(ctx, "apt-get", "update") // one broken source must not stop the install
	// Not clamav-daemon: that one keeps the memory in use all the time.
	if err := e.cmd(ctx, "apt-get", "install", "-y", "--no-install-recommends", "clamav", "clamav-freshclam"); err != nil {
		return errors.New("could not install ClamAV")
	}
	if err := e.cmd(ctx, "systemctl", "enable", "--now", "clamav-freshclam"); err != nil {
		return errors.New("could not start the download of the virus database")
	}
	if e.DryRun {
		return nil
	}
	e.Log("Downloading the virus database…")
	ctx, cancel := context.WithTimeout(ctx, clamDBWait)
	defer cancel()
	for !clamReady() {
		select {
		case <-ctx.Done():
			return errors.New("ClamAV is installed, but its virus database is not downloaded yet; it goes on in the background")
		case <-time.After(2 * time.Second):
		}
	}
	e.Log("ClamAV is ready")
	return nil
}
