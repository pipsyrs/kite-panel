package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/kitepanel/kitepanel/internal/config"
	"github.com/kitepanel/kitepanel/internal/secure"
	"github.com/kitepanel/kitepanel/internal/spec"
	"github.com/kitepanel/kitepanel/internal/store"
)

// restorePanel replaces the panel database and key with a panel backup. The panel must be
// stopped; the current files are kept as *.before-restore-<time>.
func restorePanel(args []string) error {
	if len(args) < 1 || args[0] == "" || args[0][0] == '-' {
		return errors.New("usage: kitepanel restore <panel_YYYYmmdd-HHMMSS.tar.gz | server_YYYYmmdd-HHMMSS.tar.gz> [-data DIR]")
	}
	file := args[0]
	cfg, err := config.Load(args[1:])
	if err != nil {
		return err
	}
	if l, err := net.Listen("tcp", cfg.Addr); err != nil {
		return errors.New("the panel is running: stop it first (systemctl stop kitepanel)")
	} else {
		l.Close()
	}
	stage, err := os.MkdirTemp(cfg.DataDir, ".restore-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if err := extractPanelBackup(file, stage); err != nil {
		return err
	}
	// Opening checks the snapshot and migrates an older backup to this version.
	st, err := store.Open(stage)
	if err != nil {
		return fmt.Errorf("the backup database is not usable: %w", err)
	}
	agentPath := envOr("KITE_AGENT_CONFIG", "/etc/kite-agent/agent.json")
	agentID, agentErr := keepAgent(st, agentPath)
	// Sessions that were ended after the backup must not come back.
	_, err = st.DB.Exec(`DELETE FROM sessions`)
	st.Close()
	if err != nil {
		return err
	}

	suffix := ".before-restore-" + time.Now().Format("20060102-150405")
	var owner *syscall.Stat_t
	if fi, err := os.Stat(cfg.DataDir); err == nil {
		owner, _ = fi.Sys().(*syscall.Stat_t)
	}
	for _, n := range []string{"kitepanel.db", "secret.key"} {
		dst := filepath.Join(cfg.DataDir, n)
		if _, err := os.Stat(dst); err == nil {
			if err := os.Rename(dst, dst+suffix); err != nil {
				return err
			}
		}
		if n == "kitepanel.db" {
			for _, x := range []string{"-wal", "-shm"} {
				_ = os.Rename(dst+x, dst+x+suffix)
			}
		}
		if err := os.Rename(filepath.Join(stage, n), dst); err != nil {
			return err
		}
		if owner != nil && os.Geteuid() == 0 {
			_ = os.Chown(dst, int(owner.Uid), int(owner.Gid))
		}
	}
	fmt.Println("Restored. Previous files were kept with the suffix " + suffix + ".")
	fmt.Println("Everyone has to sign in again. Users, passwords and API keys are those of the backup: remove any that should no longer have access.")
	switch {
	case agentErr != nil:
		fmt.Println("warning: " + agentErr.Error())
		fmt.Println("Start the panel again: systemctl start kitepanel")
	case agentID != "":
		if err := pointAgent(agentPath, agentID, suffix); err != nil {
			fmt.Println("warning: could not update " + agentPath + ": " + err.Error())
		} else {
			fmt.Println("This server's agent was kept connected (the backup came from another server).")
		}
		fmt.Println("Start the panel and restart the agent: systemctl start kitepanel && systemctl restart kite-agent")
	default:
		fmt.Println("Start the panel again: systemctl start kitepanel")
	}
	return nil
}

// keepAgent lets the restored panel accept this host's agent. A backup made on another
// server carries that server's agent identity, so the local agent would be refused: the
// restored server record takes this agent's secret, and the id to put in its config is
// returned ("" when nothing has to change).
func keepAgent(st *store.Store, agentPath string) (string, error) {
	cfg, err := readAgentConfig(agentPath)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil // no agent on this host
	}
	if err != nil {
		return "", fmt.Errorf("could not read %s (%v): run the restore as root to keep this server's agent connected", agentPath, err)
	}
	secret, _ := cfg["secret"].(string)
	if secret == "" {
		return "", errors.New(agentPath + " has no secret: enroll the agent again")
	}
	ctx := context.Background()
	sv, err := st.LocalServer(ctx)
	if err != nil {
		return "", nil // the backup has no server yet: the agent enrolls as usual
	}
	if fmt.Sprint(cfg["server_id"]) == sv.ID && sv.SecretHash != "" && secure.Equal(sv.SecretHash, secure.Hash(secret)) {
		return "", nil // same server
	}
	if err := st.SetServerSecret(ctx, sv.ID, secure.Hash(secret)); err != nil {
		return "", err
	}
	return sv.ID, nil
}

func readAgentConfig(p string) (map[string]any, error) {
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	cfg := map[string]any{}
	if err := json.Unmarshal(b, &cfg); err != nil {
		return nil, errors.New("invalid JSON")
	}
	return cfg, nil
}

// pointAgent sets the server id in the agent's config; the old file is kept with suffix.
func pointAgent(p, id, suffix string) error {
	cfg, err := readAgentConfig(p)
	if err != nil {
		return err
	}
	cfg["server_id"] = id
	b, _ := json.MarshalIndent(cfg, "", "  ")
	if err := copyFile(p, p+suffix); err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

func copyFile(src, dst string) error {
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, b, 0o600)
}

func extractPanelBackup(file, dir string) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	base := filepath.Base(file)
	if strings.HasSuffix(base, ".tar") || strings.HasPrefix(base, spec.FullBackupName+"_") {
		// A full server backup carries the panel backup at panel/panel_*.tar.gz.
		var r io.Reader = f
		if strings.HasSuffix(base, ".gz") {
			if r, err = gzip.NewReader(f); err != nil {
				return errors.New("not a full backup (gzip)")
			}
		}
		outer := tar.NewReader(r)
		for {
			h, err := outer.Next()
			if err != nil {
				return errors.New("no panel data in this full backup")
			}
			n := strings.TrimPrefix(h.Name, "./")
			if h.Typeflag == tar.TypeReg && strings.HasPrefix(n, "panel/panel_") && strings.HasSuffix(n, ".tar.gz") && !strings.Contains(n[6:], "/") {
				return extractPanelArchive(outer, dir)
			}
		}
	}
	return extractPanelArchive(f, dir)
}

func extractPanelArchive(f io.Reader, dir string) error {
	gz, err := gzip.NewReader(f)
	if err != nil {
		return errors.New("not a panel backup (gzip)")
	}
	tr := tar.NewReader(gz)
	limits := map[string]int64{"kitepanel.db": 8 << 30, "secret.key": 4096}
	seen := map[string]bool{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return errors.New("not a panel backup (tar)")
		}
		max, ok := limits[h.Name]
		if !ok || h.Typeflag != tar.TypeReg || h.Size > max || seen[h.Name] {
			return fmt.Errorf("unexpected entry %q in the backup", h.Name)
		}
		seen[h.Name] = true
		out, err := os.OpenFile(filepath.Join(dir, h.Name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		_, err = io.Copy(out, io.LimitReader(tr, max))
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
	}
	if !seen["kitepanel.db"] || !seen["secret.key"] {
		return errors.New("the backup is incomplete")
	}
	return nil
}

func envOr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}
