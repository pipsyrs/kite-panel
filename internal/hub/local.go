package hub

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/kitepanel/kitepanel/internal/store"
)

// RunLocal runs a job in the panel itself, for work that is not the agent's. A restart of the
// panel ends it: it is marked as failed when the agent connects again.
func (h *Hub) RunLocal(ctx context.Context, j *store.Job, run func(ctx context.Context, log func(string)) error) {
	ctx = context.WithoutCancel(ctx)
	h.mu.Lock()
	h.local[j.ID] = true
	h.mu.Unlock()
	h.Broadcast(JobEvent("job.created", j, j))
	go func() {
		_ = h.store.SetJobStatus(ctx, j.ID, store.JobRunning)
		log := func(line string) {
			line = trunc(line, 4096)
			_ = h.store.AppendJobOutput(ctx, j.ID, line)
			h.Broadcast(JobEvent("job.log", j, map[string]any{"job_id": j.ID, "line": line}))
		}
		err := func() (err error) {
			defer func() {
				if p := recover(); p != nil {
					slog.Error("panel job", "action", j.Action, "panic", p)
					err = fmt.Errorf("internal error")
				}
			}()
			return run(ctx, log)
		}()
		msg := ""
		if err != nil {
			msg = trunc(err.Error(), 2048)
			log("ERROR: " + msg)
		}
		_ = h.store.FinishJob(ctx, j.ID, err == nil, msg)
		h.mu.Lock()
		delete(h.local, j.ID)
		h.mu.Unlock()
		if done, err := h.store.JobByID(ctx, j.ID); err == nil {
			done.Output = ""
			h.Broadcast(JobEvent("job.done", done, done))
		}
	}()
}
