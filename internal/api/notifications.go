package api

import (
	"net/http"
	"time"

	"github.com/kitepanel/kitepanel/internal/auth"
)

const (
	notificationDays = 7
	maxNotifications = 30
)

// listNotifications returns what happened lately that this user may see: alerts and ended tasks.
func (s *Server) listNotifications(w http.ResponseWriter, r *http.Request) {
	ctx, u := r.Context(), userFrom(r.Context())
	allow, err := s.allowedSites(ctx, u)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	items, err := s.store.Notifications(ctx, allow, auth.Can(u.Role, auth.PermAuditView), time.Now().AddDate(0, 0, -notificationDays).Unix(), maxNotifications)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	seen, err := s.store.NotificationsSeen(ctx, u.ID)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"items": items, "seen_at": seen})
}

// seeNotifications marks the notifications up to the newest one the user was shown as read.
func (s *Server) seeNotifications(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Until int64 `json:"until"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if in.Until <= 0 {
		writeErr(w, 422, "invalid time")
		return
	}
	if err := s.store.SeeNotifications(r.Context(), userFrom(r.Context()).ID, in.Until); err != nil {
		internalErr(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}
