package api

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/kitepanel/kitepanel/internal/auth"
	"github.com/kitepanel/kitepanel/internal/hub"
	"github.com/kitepanel/kitepanel/internal/store"
)

// What the AI agent is doing, for the indicator in the panel. Kept in memory: changes are in the
// audit log anyway.

const mcpCallsKept = 50

type mcpCall struct {
	ID         int64  `json:"id"`
	KeyID      string `json:"key_id"`
	Connection string `json:"connection"`
	Title      string `json:"title"`      // of the tool
	Detail     string `json:"detail"`     // what it works on, e.g. a domain
	StartedAt  int64  `json:"started_at"` // milliseconds
	EndedAt    int64  `json:"ended_at"`   // 0 while it runs
	OK         bool   `json:"ok"`
	Stopped    bool   `json:"stopped"` // the connection was cut off
	userID     string
}

type mcpCalls struct {
	mu   sync.Mutex
	last int64
	list []mcpCall // oldest first
}

// mcpBegin notes a tool call and tells the browsers; the returned function ends it.
func (s *Server) mcpBegin(ctx context.Context, t *mcpTool, args map[string]any) func(ok bool) {
	k := mcpKeyFrom(ctx)
	c := mcpCall{KeyID: k.ID, Connection: k.Name, Title: t.title, Detail: s.mcpDetail(ctx, t, args), StartedAt: time.Now().UnixMilli(), userID: k.UserID}
	a := &s.mcpCalls
	a.mu.Lock()
	a.last++
	c.ID = a.last
	a.list = append(a.list, c)
	if n := len(a.list) - mcpCallsKept; n > 0 {
		a.list = slices.Delete(a.list, 0, n)
	}
	a.mu.Unlock()
	s.hub.Broadcast(hub.Event{Type: "mcp.call", Data: c, UserID: c.userID})
	return func(ok bool) {
		c.EndedAt, c.OK = time.Now().UnixMilli(), ok
		a.mu.Lock()
		if i := slices.IndexFunc(a.list, func(x mcpCall) bool { return x.ID == c.ID }); i >= 0 {
			c.Stopped = a.list[i].Stopped
			a.list[i] = c
		}
		a.mu.Unlock()
		s.hub.Broadcast(hub.Event{Type: "mcp.call", Data: c, UserID: c.userID})
	}
}

// mcpStopped takes a cut off connection out of the indicator, in every open browser.
func (s *Server) mcpStopped(k *store.APIKey) {
	a := &s.mcpCalls
	a.mu.Lock()
	for i := range a.list {
		if a.list[i].KeyID == k.ID {
			a.list[i].Stopped = true
		}
	}
	a.mu.Unlock()
	s.hub.Broadcast(hub.Event{Type: "mcp.stopped", UserID: k.UserID})
}

// mcpActivity lists the latest calls a user may see, newest first.
func (s *Server) mcpActivity(u *store.User) []mcpCall {
	a := &s.mcpCalls
	a.mu.Lock()
	defer a.mu.Unlock()
	out := []mcpCall{}
	for _, c := range slices.Backward(a.list) {
		if c.userID == u.ID || auth.AllSites(u.Role) {
			out = append(out, c)
		}
	}
	return out
}

// mcpDetail names what a call works on. Only these arguments are shown: others can hold passwords
// or file contents.
func (s *Server) mcpDetail(ctx context.Context, t *mcpTool, args map[string]any) string {
	str := func(k string) string { v, _ := args[k].(string); return v }
	var parts []string
	id := str("site_id")
	switch {
	case str("site") != "":
		id = str("site")
	case strings.HasPrefix(t.name, "website_"):
		id = str("id")
	case t.name == "backup_create" && str("kind") == "site":
		id = str("target_id")
	case t.name == "job_get":
		if j, err := s.store.JobByID(ctx, str("id")); err == nil && s.mcpSeesJob(ctx, j) {
			var p struct {
				Title string `json:"title"`
			}
			_ = json.Unmarshal([]byte(j.Params), &p)
			parts = append(parts, p.Title)
		}
	}
	if id != "" && s.canAccessSite(ctx, userFrom(ctx), id) {
		if x, err := s.store.SiteByID(ctx, id); err == nil {
			parts = append(parts, x.Domain)
		}
	}
	for _, k := range []string{"domain", "name", "app", "path", "ip"} {
		if v := str(k); v != "" {
			parts = append(parts, v)
		}
	}
	clean := strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, strings.Join(parts, " "))
	return truncate(clean, 120)
}

func (s *Server) mcpSeesJob(ctx context.Context, j *store.Job) bool {
	u := userFrom(ctx)
	return auth.AllSites(u.Role) || j.SiteID != nil && s.canAccessSite(ctx, u, *j.SiteID)
}
