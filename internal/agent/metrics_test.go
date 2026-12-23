package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/kitepanel/kitepanel/internal/protocol"
)

func TestParseNet(t *testing.T) {
	got := parseNet(strings.NewReader(`Inter-|   Receive  |  Transmit
 face |bytes packets errs drop fifo frame compressed multicast|bytes packets errs drop fifo colls carrier compressed
    lo: 999 1 0 0 0 0 0 0 999 1 0 0 0 0 0 0
  eth0: 1000 1 0 0 0 0 0 0 2000 1 0 0 0 0 0 0
docker0: 5 1 0 0 0 0 0 0 5 1 0 0 0 0 0 0
vethab1: 5 1 0 0 0 0 0 0 5 1 0 0 0 0 0 0
   wg0: 30 1 0 0 0 0 0 0 40 1 0 0 0 0 0 0
`))
	if len(got) != 2 || got["eth0"] != (netCount{1000, 2000}) || got["wg0"] != (netCount{30, 40}) {
		t.Fatalf("got %+v", got)
	}
}

func TestParseDiskstats(t *testing.T) {
	// major minor name reads merged sectors ms writes merged sectors ms inflight io_ms weighted
	got := parseDiskstats(strings.NewReader(`   8  0 sda 10 0 100 5 20 0 200 15 0 9 20
   8  1 sda1 10 0 100 5 20 0 200 15 0 9 20
 259  0 nvme0n1 1 0 2 3 4 0 5 6 0 7 8
 259  1 nvme0n1p1 1 0 2 3 4 0 5 6 0 7 8
   7  0 loop0 1 0 2 3 4 0 5 6 0 7 8
`))
	want := diskCount{read: 102 * 512, write: 205 * 512, ops: 35, ms: 29}
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestRebootRefusedWhileBusy(t *testing.T) {
	r := &RPC{DryRun: true, Busy: func() bool { return true }}
	if _, err := r.reboot(context.Background(), protocol.Request{}); err == nil {
		t.Fatal("restarted while a task was running")
	}
	r.Busy = func() bool { return false }
	if _, err := r.reboot(context.Background(), protocol.Request{}); err != nil {
		t.Fatal(err)
	}
}
