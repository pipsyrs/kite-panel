package api

import (
	"context"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/kitepanel/kitepanel/internal/hub"
	"github.com/kitepanel/kitepanel/internal/updater"
)

const (
	// updateCheckEvery is how often the panel asks GitHub's API, which allows 60 requests an hour.
	updateCheckEvery = 15 * time.Minute
	// updatePeekEvery is how often it looks at the address of the newest release, which is not
	// counted there: a new release shows up within this time.
	updatePeekEvery = 2 * time.Minute
)

// updateCache keeps the latest release per process, so a restarted panel checks again at once
// and never shows an update it has just installed.
type updateCache struct {
	mu        sync.Mutex
	channel   string
	rel       *updater.Release
	err       error
	checkedAt time.Time
	announced string // newest version already broadcast to the browsers
}

// latestRelease asks GitHub at most every updateCheckEvery unless forced, and tells open
// browsers as soon as a newer release appears.
func (s *Server) latestRelease(ctx context.Context, force bool) (*updater.Release, error) {
	c := &s.updates
	c.mu.Lock()
	defer c.mu.Unlock()
	channel := s.settings.Get("update_channel")
	if !force && channel == c.channel && !c.checkedAt.IsZero() && time.Since(c.checkedAt) < updateCheckEvery {
		return c.rel, c.err
	}
	// The answer is shared: a browser leaving the page must not turn it into a cached error.
	uctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	rel, err := s.updater.Latest(uctx, channel)
	c.channel, c.rel, c.err, c.checkedAt = channel, rel, err, time.Now()
	if err == nil && s.updater.Newer(rel.Version) && c.announced != rel.Version {
		c.announced = rel.Version
		s.hub.Broadcast(hub.Event{Type: "update.available", AdminOnly: true, Data: s.updateInfo(rel)})
		go s.noteUpdate(context.WithoutCancel(ctx), rel.Version)
	}
	return rel, err
}

func (s *Server) updateInfo(rel *updater.Release) map[string]any {
	return map[string]any{"current": s.version, "available": s.updater.Newer(rel.Version), "release": rel, "signed": s.updater.Signed()}
}

func (s *Server) checkUpdate(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	rel, err := s.latestRelease(ctx, r.URL.Query().Get("force") == "1")
	if err != nil {
		slog.Warn("update check", "err", err)
		writeJSON(w, 200, map[string]any{"current": s.version, "available": false, "error": "could not reach the release server"})
		return
	}
	writeJSON(w, 200, s.updateInfo(rel))
}

// watchUpdates looks for a new release shortly after start and then every updatePeekEvery.
func (s *Server) watchUpdates(ctx context.Context) {
	for wait := 20 * time.Second; ; wait = updatePeekEvery {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		cctx, cancel := context.WithTimeout(ctx, time.Minute)
		s.peekRelease(cctx)
		cancel()
	}
}

// peekRelease asks the API when its answer is old, or as soon as a newer release is out.
func (s *Server) peekRelease(ctx context.Context) {
	c := &s.updates
	c.mu.Lock()
	age, known := time.Since(c.checkedAt), s.version
	if c.checkedAt.IsZero() {
		age = updateCheckEvery
	}
	if c.rel != nil && updater.Compare(c.rel.Version, known) > 0 {
		known = c.rel.Version
	}
	c.mu.Unlock()
	if age < updateCheckEvery {
		v, err := s.updater.NewestTag(ctx)
		// A release whose files are still being uploaded is not offered yet: ask less often.
		if err != nil || updater.Compare(v, known) <= 0 || age < 2*updatePeekEvery {
			return
		}
	}
	_, _ = s.latestRelease(ctx, true)
}
