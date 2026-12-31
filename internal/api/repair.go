package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
	"github.com/kitepanel/kitepanel/internal/store"
	"github.com/kitepanel/kitepanel/internal/updater"
)

// Repair: one button that checks the panel itself and asks the agent to check the host.

const repairKey = "repair.last"

type repairState struct {
	StartedAt  int64             `json:"started_at"`
	FinishedAt int64             `json:"finished_at,omitempty"`
	JobID      string            `json:"job_id,omitempty"`
	Running    bool              `json:"running"`
	Panel      []spec.RepairItem `json:"panel"`
	Server     []spec.RepairItem `json:"server"`
	Error      string            `json:"error,omitempty"`
	Restart    bool              `json:"restart,omitempty"` // the panel restarts when the job ends
}

type repairTracker struct {
	run   sync.Mutex // held while a request checks the panel and queues the job
	op    sync.Mutex // held while a job is queued and saved, and while its result is stored
	mu    sync.Mutex
	state *repairState
}

func (s *Server) repairGet(ctx context.Context) *repairState {
	s.repair.mu.Lock()
	defer s.repair.mu.Unlock()
	if s.repair.state == nil {
		if all, err := s.store.Settings(ctx); err == nil && all[repairKey] != "" {
			st := &repairState{}
			if json.Unmarshal([]byte(all[repairKey]), st) == nil {
				st.Running = false // a run cannot survive a panel restart
				s.repair.state = st
			}
		}
	}
	if s.repair.state == nil {
		return nil
	}
	cp := *s.repair.state
	return &cp
}

func (s *Server) repairSave(ctx context.Context, st *repairState) {
	s.repair.mu.Lock()
	s.repair.state = st
	b, _ := json.Marshal(st)
	s.repair.mu.Unlock()
	if err := s.store.SetSettings(ctx, map[string]string{repairKey: string(b)}); err != nil {
		slog.Error("save repair report", "err", err)
	}
}

func (s *Server) getRepair(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"report": s.repairGet(r.Context())})
}

func (s *Server) runRepair(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Binary bool `json:"binary"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if !s.repair.run.TryLock() { // a second click while the first one is still starting
		writeErr(w, 409, "a repair is already running")
		return
	}
	defer s.repair.run.Unlock()
	if cur := s.repairGet(r.Context()); cur != nil && cur.Running && time.Since(time.Unix(cur.StartedAt, 0)) < 30*time.Minute {
		writeErr(w, 409, "a repair is already running")
		return
	}
	ctx := r.Context()
	st := &repairState{StartedAt: time.Now().Unix(), Panel: []spec.RepairItem{}, Server: []spec.RepairItem{}}
	st.Panel = append(st.Panel, s.repairDatabase(ctx))
	st.Panel = append(st.Panel, s.repairDataDir()...)
	replaced := false
	if in.Binary {
		var it spec.RepairItem
		it, replaced = s.repairBinary(ctx)
		st.Panel = append(st.Panel, it)
	}

	s.repair.op.Lock() // the job may end before its report is saved
	job, err := s.queueRepairJob(ctx, actorID(r))
	switch {
	case err != nil:
		st.Server = append(st.Server, spec.RepairItem{Area: "agent", Name: "Server agent", Status: spec.RepairFail, Detail: errText(err)})
		st.FinishedAt = time.Now().Unix()
	default:
		st.JobID, st.Running, st.Restart = job.ID, true, replaced
		if sv, ok := s.local(ctx); ok && sv.AgentVersion != "" && strings.TrimPrefix(sv.AgentVersion, "v") != strings.TrimPrefix(s.version, "v") {
			st.Panel = append(st.Panel, spec.RepairItem{Area: "agent", Name: "Server agent version", Status: spec.RepairWarn,
				Detail: fmt.Sprintf("agent %s, panel %s: re-run the installer to update the agent", sv.AgentVersion, s.version)})
		}
	}
	s.repairSave(ctx, st)
	s.repair.op.Unlock()
	s.audit(r, "system.repair", fmt.Sprintf("binary=%v", in.Binary))
	writeJSON(w, 202, map[string]any{"report": st})
	if replaced && job == nil {
		s.restartSoon()
	}
}

func errText(err error) string {
	var c errConflict
	if errors.As(err, &c) {
		return err.Error()
	}
	return "could not start the server check"
}

func (s *Server) queueRepairJob(ctx context.Context, userID *string) (*store.Job, error) {
	sites, err := s.store.ListSites(ctx, nil)
	if err != nil {
		return nil, err
	}
	j := spec.RepairJob{Sites: []spec.Site{}}
	for _, x := range sites {
		if x.Status == "active" || x.Status == "error" {
			s.openEnv(x)
			j.Sites = append(j.Sites, siteSpec(x))
		}
	}
	if err := j.Validate(); err != nil {
		return nil, err
	}
	return s.queueJob(ctx, userID, nil, spec.ActionRepair, "Repair server", "", j)
}

// repairDone stores the agent's report; websites that check out are marked active again.
func (s *Server) repairDone(ctx context.Context, j *store.Job, res protocol.JobResult) {
	s.repair.op.Lock()
	defer s.repair.op.Unlock()
	st := s.repairGet(ctx)
	if st == nil || st.JobID != j.ID {
		return
	}
	st.Running, st.FinishedAt = false, time.Now().Unix()
	if res.OK && !res.DataLost {
		var items []spec.RepairItem
		_ = json.Unmarshal(res.Data, &items)
		st.Server = items
		sites, _ := s.store.ListSites(ctx, nil)
		byDomain := map[string]*store.Site{}
		for _, x := range sites {
			byDomain[x.Domain] = x
		}
		for _, it := range items {
			if x := byDomain[it.Name]; x != nil && it.Area == "websites" && x.Status == "error" && (it.Status == spec.RepairOK || it.Status == spec.RepairFixed) {
				_ = s.store.SettleSite(ctx, x.ID, "active")
			}
		}
	} else {
		st.Error = res.Error
	}
	s.repairSave(ctx, st)
	if st.Restart {
		s.restartSoon()
	}
}

// Panel checks

func (s *Server) repairDatabase(ctx context.Context) spec.RepairItem {
	it := spec.RepairItem{Area: "panel", Name: "Panel database"}
	var res string
	if err := s.store.DB.QueryRowContext(ctx, `PRAGMA quick_check`).Scan(&res); err != nil || res != "ok" {
		it.Status = spec.RepairFail
		it.Detail = "the database is damaged: restore a panel backup with `kitepanel restore <file>`"
		if latest := s.listPanelBackups(); len(latest) > 0 {
			it.Detail += " (newest: " + latest[0].File + ")"
		}
		if res != "" {
			it.Log = []string{res}
		}
		return it
	}
	rows, err := s.store.DB.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err == nil {
		bad := rows.Next()
		rows.Close()
		if bad {
			return spec.RepairItem{Area: "panel", Name: "Panel database", Status: spec.RepairWarn, Detail: "some records point to deleted rows"}
		}
	}
	_, _ = s.store.DB.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`)
	_, _ = s.store.DB.ExecContext(ctx, `PRAGMA optimize`)
	it.Status, it.Detail = spec.RepairOK, "integrity check passed, write-ahead log flushed"
	return it
}

// secretFiles must be readable by the panel only.
var secretFiles = []string{"kitepanel.db", "kitepanel.db-wal", "kitepanel.db-shm", "secret.key", "tls.key", "agent.json", "initial-credentials"}

func (s *Server) repairDataDir() []spec.RepairItem {
	dir := s.cfg.DataDir
	var fixed, failed []string
	fix := func(path string, want os.FileMode) {
		fi, err := os.Lstat(path)
		if err != nil || fi.Mode()&os.ModeSymlink != 0 {
			return
		}
		if fi.Mode().Perm()&^want == 0 {
			return
		}
		if err := os.Chmod(path, want); err != nil {
			failed = append(failed, filepath.Base(path))
			return
		}
		name := strings.TrimPrefix(path, dir+"/")
		if path == dir {
			name = "data folder"
		}
		fixed = append(fixed, fmt.Sprintf("%s → %o", name, want))
	}
	fix(dir, 0o700)
	for _, f := range secretFiles {
		fix(filepath.Join(dir, f), 0o600)
	}
	bdir := s.panelBackupDir()
	fix(bdir, 0o700)
	if entries, err := os.ReadDir(bdir); err == nil {
		for _, e := range entries {
			if !e.IsDir() {
				fix(filepath.Join(bdir, e.Name()), 0o600)
			}
		}
	}
	it := spec.RepairItem{Area: "panel", Name: "Data folder permissions", Status: spec.RepairOK, Detail: "only the panel can read its data"}
	switch {
	case len(failed) > 0:
		it.Status, it.Detail = spec.RepairFail, "cannot tighten: "+strings.Join(failed, ", ")
	case len(fixed) > 0:
		it.Status, it.Detail, it.Log = spec.RepairFixed, fmt.Sprintf("tightened %d item(s)", len(fixed)), fixed
	}
	return []spec.RepairItem{it}
}

func (s *Server) repairBinary(ctx context.Context) (spec.RepairItem, bool) {
	it := spec.RepairItem{Area: "panel", Name: "Panel program"}
	if strings.Contains(s.version, "dev") {
		it.Status, it.Detail = spec.RepairSkip, "development build: nothing to compare against"
		return it, false
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	replaced, err := s.updater.Reinstall(ctx)
	switch {
	case errors.Is(err, updater.ErrUnsigned):
		it.Status, it.Detail = spec.RepairSkip, "this build cannot verify releases"
	case err != nil:
		slog.Warn("repair: reinstall", "err", err)
		it.Status, it.Detail = spec.RepairWarn, "could not download version "+s.version+" to compare"
	case replaced:
		it.Status, it.Detail = spec.RepairFixed, "the program file differed from the signed release and was replaced; the panel restarts when the check ends"
	default:
		it.Status, it.Detail = spec.RepairOK, "matches the signed release "+s.version
	}
	return it, replaced
}
