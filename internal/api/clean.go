package api

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
	"github.com/kitepanel/kitepanel/internal/store"
)

// Clean up: a scan measures what can be freed, a clean removes the chosen items.

const cleanKey = "clean.last"

type cleanState struct {
	JobID       string           `json:"job_id"`
	Scan        bool             `json:"scan"`
	Running     bool             `json:"running"`
	StartedAt   int64            `json:"started_at"`
	FinishedAt  int64            `json:"finished_at,omitempty"`
	KeepBackups int              `json:"keep_backups"`
	LogMB       int              `json:"log_mb"`
	Items       []spec.CleanItem `json:"items"`
	Error       string           `json:"error,omitempty"`
}

type cleanTracker struct {
	op    sync.Mutex // held while a job is queued and saved, and while its result is stored
	mu    sync.Mutex
	state *cleanState
}

func (s *Server) cleanGet(ctx context.Context) *cleanState {
	s.clean.mu.Lock()
	defer s.clean.mu.Unlock()
	if s.clean.state == nil {
		if all, err := s.store.Settings(ctx); err == nil && all[cleanKey] != "" {
			st := &cleanState{}
			if json.Unmarshal([]byte(all[cleanKey]), st) == nil {
				st.Running = false // a run cannot survive a panel restart
				s.clean.state = st
			}
		}
	}
	if s.clean.state == nil {
		return nil
	}
	cp := *s.clean.state
	return &cp
}

func (s *Server) cleanSave(ctx context.Context, st *cleanState) {
	s.clean.mu.Lock()
	s.clean.state = st
	b, _ := json.Marshal(st)
	s.clean.mu.Unlock()
	if err := s.store.SetSettings(ctx, map[string]string{cleanKey: string(b)}); err != nil {
		slog.Error("save clean-up report", "err", err)
	}
}

func (s *Server) getClean(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"report": s.cleanGet(r.Context())})
}

func (s *Server) runClean(w http.ResponseWriter, r *http.Request) {
	var in spec.CleanJob
	if !readJSON(w, r, &in) {
		return
	}
	if err := in.Validate(); err != nil {
		writeErr(w, 422, err.Error())
		return
	}
	ctx := r.Context()
	s.clean.op.Lock() // the job may end before its report is saved
	defer s.clean.op.Unlock()
	if cur := s.cleanGet(ctx); cur != nil && cur.Running && time.Since(time.Unix(cur.StartedAt, 0)) < 30*time.Minute {
		writeErr(w, 409, "a clean-up is already running")
		return
	}
	title := "Scan for disk space to free"
	if !in.Scan {
		title = "Clean up the server"
	}
	job, err := s.queueJob(ctx, actorID(r), nil, spec.ActionClean, title, "", in)
	if err != nil {
		jobErr(w, r, err)
		return
	}
	st := &cleanState{JobID: job.ID, Scan: in.Scan, Running: true, StartedAt: time.Now().Unix(), KeepBackups: in.KeepBackups, LogMB: in.LogMB, Items: []spec.CleanItem{}}
	s.cleanSave(ctx, st)
	if !in.Scan {
		s.audit(r, "system.clean", fmt.Sprintf("%s keep_backups=%d log_mb=%d", strings.Join(in.Items, ","), in.KeepBackups, in.LogMB))
	}
	writeJSON(w, 202, map[string]any{"report": st})
}

func (s *Server) cleanDone(ctx context.Context, j *store.Job, res protocol.JobResult) {
	s.clean.op.Lock()
	defer s.clean.op.Unlock()
	st := s.cleanGet(ctx)
	if st == nil || st.JobID != j.ID {
		return
	}
	st.Running, st.FinishedAt = false, time.Now().Unix()
	if res.OK && !res.DataLost {
		var items []spec.CleanItem
		_ = json.Unmarshal(res.Data, &items)
		st.Items = items
	} else {
		st.Error = res.Error
	}
	s.cleanSave(ctx, st)
}
