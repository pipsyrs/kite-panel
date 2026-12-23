package agent

import (
	"context"
	"log/slog"
	"time"

	"github.com/kitepanel/kitepanel/internal/protocol"
)

// rebootDelay leaves time for the answer to reach the panel and the browser.
const rebootDelay = 2 * time.Second

// reboot restarts the whole server, unless a task would be cut off half-way.
func (r *RPC) reboot(_ context.Context, _ protocol.Request) (any, error) {
	if r.Busy != nil && r.Busy() {
		return nil, userErr("a task is still running: wait until it is done")
	}
	if r.DryRun {
		return map[string]any{"ok": true, "dry_run": true}, nil
	}
	if !haveCmd("systemctl") {
		return nil, userErr("systemctl is not available on this server")
	}
	slog.Warn("server restart requested from the panel")
	go func() {
		time.Sleep(rebootDelay)
		if out, err := output(context.Background(), "systemctl", "reboot"); err != nil {
			slog.Error("server restart", "err", err, "output", out)
		}
	}()
	return map[string]any{"ok": true}, nil
}
