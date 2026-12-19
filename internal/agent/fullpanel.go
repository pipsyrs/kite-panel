package agent

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
)

// serverCLI is the "kitepanel" server command the agent installs (cmd/kite-agent/cli.go).
const serverCLI = "/usr/local/bin/kitepanel"

var panelMemberRe = regexp.MustCompile(`^panel/(panel_[0-9]{8}-[0-9]{6}\.tar\.gz)$`)

// savePanelData copies the panel backup out of a full backup into a root-only folder.
func (e *Executor) savePanelData(member string, r io.Reader) (string, error) {
	mm := panelMemberRe.FindStringSubmatch(member)
	if mm == nil {
		return "", errors.New("unexpected panel data in the backup")
	}
	if e.DryRun {
		return mm[1], nil
	}
	dir, err := os.MkdirTemp(e.backupBase(), ".panel-restore-")
	if err != nil {
		return "", err
	}
	p := filepath.Join(dir, mm[1])
	f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err == nil {
		_, err = io.Copy(f, r)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
	}
	if err != nil {
		_ = os.RemoveAll(dir)
		return "", err
	}
	return p, nil
}

// restorePanelSoon swaps the panel's data a few seconds from now, outside this process: the
// panel must first receive this job's result, and it stops and restarts (as does the agent).
func (e *Executor) restorePanelSoon(ctx context.Context, file string) error {
	e.Log("the panel restarts with the data of the backup in a few seconds")
	if !e.DryRun && !fileExists(serverCLI) {
		return errors.New(serverCLI + " is missing: restart kite-agent, then try again")
	}
	const script = `sleep 5; KP_YES=1 "$1" restore "$2"; rc=$?; rm -rf -- "$(dirname -- "$2")"; systemctl restart kite-agent; exit $rc`
	return e.cmd(ctx, "systemd-run", "--quiet", "--collect", "--unit=kitepanel-panel-restore", "/bin/bash", "-c", script, "kitepanel-restore", serverCLI, file)
}
