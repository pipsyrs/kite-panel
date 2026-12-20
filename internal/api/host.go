package api

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/kitepanel/kitepanel/internal/auth"
	"github.com/kitepanel/kitepanel/internal/hub"
	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/secure"
	"github.com/kitepanel/kitepanel/internal/store"
)

var (
	colorRe = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
	nameRe  = regexp.MustCompile(`^[\p{L}\p{N} ._()-]{1,64}$`)
)

type serverView struct {
	*store.Server
	Metrics *protocol.Metrics `json:"metrics,omitempty"`
	DryRun  bool              `json:"dry_run"`
}

// local returns the host this panel manages; ok=false when no agent was ever enrolled.
func (s *Server) local(ctx context.Context) (*store.Server, bool) {
	sv, err := s.store.LocalServer(ctx)
	if err != nil {
		return nil, false
	}
	sv.Online = s.hub.Online(sv.ID)
	return sv, true
}

func (s *Server) getLocal(w http.ResponseWriter, r *http.Request) {
	sv, ok := s.local(r.Context())
	if !ok {
		writeJSON(w, 200, map[string]any{"enrolled": false})
		return
	}
	v := serverView{Server: sv, DryRun: s.hub.DryRun(sv.ID)}
	if m, ok := s.hub.Latest()[sv.ID]; ok {
		v.Metrics = &m
	}
	writeJSON(w, 200, v)
}

func (s *Server) localMetrics(w http.ResponseWriter, r *http.Request) {
	sv, ok := s.local(r.Context())
	if !ok {
		writeJSON(w, 200, []store.MetricPoint{})
		return
	}
	ranges := map[string][2]int64{"1h": {3600, 60}, "24h": {86400, 300}, "7d": {7 * 86400, 1800}, "30d": {30 * 86400, 7200}}
	rg, ok := ranges[r.URL.Query().Get("range")]
	if !ok {
		rg = ranges["1h"]
	}
	pts, err := s.store.MetricHistory(r.Context(), sv.ID, time.Now().Unix()-rg[0], rg[1])
	if err != nil {
		internalErr(w, r, err)
		return
	}
	writeJSON(w, 200, pts)
}

// Agent endpoints

func (s *Server) agentEnroll(w http.ResponseWriter, r *http.Request) {
	ip := s.clientIP(r)
	if ok, _ := s.enrollIP.Allowed(ip); !ok {
		writeErr(w, 429, "too many attempts")
		return
	}
	var in struct {
		Token string `json:"token"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	id, err := s.store.ConsumeEnrollToken(r.Context(), secure.Hash(in.Token))
	if err != nil {
		s.enrollIP.Fail(ip)
		writeErr(w, 401, "invalid or expired token")
		return
	}
	secret := secure.Token(32)
	if err := s.store.SetServerSecret(r.Context(), id, secure.Hash(secret)); err != nil {
		internalErr(w, r, err)
		return
	}
	s.hub.Kick(id) // a re-enrolled server invalidates the old agent
	s.store.Audit(r.Context(), nil, "agent", "server.enrolled", "#"+id, ip)
	writeJSON(w, 200, map[string]any{"server_id": id, "secret": secret})
}

func (s *Server) agentWS(w http.ResponseWriter, r *http.Request) {
	ip := s.clientIP(r)
	if ok, _ := s.enrollIP.Allowed(ip); !ok {
		writeErr(w, 429, "too many attempts")
		return
	}
	idStr, secret, ok := strings.Cut(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), ".")
	if !ok || secret == "" {
		s.enrollIP.Fail(ip)
		writeErr(w, 401, "unauthorized")
		return
	}
	var sv *store.Server
	var err error
	if store.ValidID(idStr) {
		sv, err = s.store.ServerByID(r.Context(), idStr)
	} else if _, nerr := strconv.ParseInt(idStr, 10, 64); nerr == nil {
		// Agents enrolled before v0.6 still send their old numeric id.
		sv, err = s.store.ServerBySecretHash(r.Context(), secure.Hash(secret))
	} else {
		err = store.ErrNotFound
	}
	if err != nil || sv.SecretHash == "" || !secure.Equal(sv.SecretHash, secure.Hash(secret)) {
		s.enrollIP.Fail(ip)
		writeErr(w, 401, "unauthorized")
		return
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	s.hub.ServeAgent(r.Context(), conn, sv.ID, ip)
}

// Browser realtime channel

func (s *Server) browserWS(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r.Context())
	opts := &websocket.AcceptOptions{}
	if s.cfg.DevCORS != "" {
		opts.OriginPatterns = []string{strings.TrimPrefix(strings.TrimPrefix(s.cfg.DevCORS, "http://"), "https://")}
	}
	conn, err := websocket.Accept(w, r, opts) // rejects cross-origin requests by default
	if err != nil {
		return
	}
	defer conn.CloseNow()
	ids, err := s.allowedSites(r.Context(), u)
	if err != nil {
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	sessHash, _ := r.Context().Value(ctxSessionHash).(string)
	c := &hub.Client{UserID: u.ID, Session: sessHash, All: auth.AllSites(u.Role), Sites: map[string]bool{}, Send: make(chan []byte, 256), Close: cancel}
	for _, id := range ids {
		c.Sites[id] = true
	}
	s.hub.AddClient(c)
	defer s.hub.RemoveClient(c)
	ctx = conn.CloseRead(ctx) // browser only listens; ctx ends when the socket closes
	if sv, ok := s.local(ctx); ok {
		if recent := s.hub.Recent(sv.ID); len(recent) > 0 {
			msg, err := json.Marshal(hub.Event{Type: "metrics.history", Data: recent})
			if err != nil || writeWS(ctx, conn, msg) != nil {
				return
			}
		}
	}
	ping := time.NewTicker(30 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case msg := <-c.Send:
			if err := writeWS(ctx, conn, msg); err != nil {
				return
			}
		case <-ping.C:
			if !s.sessionLive(ctx, sessHash) {
				conn.Close(websocket.StatusPolicyViolation, "session expired")
				return
			}
			if err := conn.Ping(ctx); err != nil {
				return
			}
		}
	}
}

func writeWS(ctx context.Context, conn *websocket.Conn, msg []byte) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return conn.Write(ctx, websocket.MessageText, msg)
}
