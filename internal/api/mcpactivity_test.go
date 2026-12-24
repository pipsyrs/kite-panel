package api

import (
	"context"
	"strings"
	"testing"

	"github.com/kitepanel/kitepanel/internal/auth"
	"github.com/kitepanel/kitepanel/internal/store"
)

func (p *testPanel) activity() []map[string]any {
	p.t.Helper()
	_, out := p.do("GET", "/api/mcp", nil)
	list := []map[string]any{}
	for _, x := range out["activity"].([]any) {
		list = append(list, x.(map[string]any))
	}
	return list
}

func TestMCPActivity(t *testing.T) {
	p := newTestPanel(t, auth.RoleAdmin)
	p.login("")
	tok := p.connectClaude("manage")
	x := &store.Site{Domain: "shop.example", Type: "static", SysUser: "kp_shop", Enabled: true}
	if err := p.st.CreateSite(context.Background(), x); err != nil {
		t.Fatal(err)
	}
	p.tool(tok, "website_get", map[string]any{"id": x.ID})
	p.tool(tok, "file_write", map[string]any{"site": x.ID, "path": "/a\u202e.txt", "content": "secret-content"})
	p.tool(tok, "website_get", map[string]any{"id": "nope"})
	list := p.activity()
	if len(list) != 3 {
		t.Fatalf("%d calls", len(list))
	}
	if c := list[2]; c["title"] != "Website details" || c["detail"] != "shop.example" || c["ok"] != true || c["ended_at"].(float64) == 0 {
		t.Errorf("read: %v", c)
	}
	if c := list[1]; c["detail"] != "shop.example /a.txt" || c["ok"] != false { // no agent
		t.Errorf("write: %v", c)
	}
	if list[0]["ok"] != false || list[0]["detail"] != "" {
		t.Errorf("unknown website: %v", list[0])
	}
	if strings.Contains(p.raw("GET", "/api/mcp"), "secret-content") {
		t.Error("file contents in the activity")
	}

	for range mcpCallsKept + 5 {
		p.tool(tok, "website_list", nil)
	}
	if n := len(p.activity()); n != mcpCallsKept {
		t.Errorf("%d calls kept", n)
	}

	// Stop: the connection is gone at once and its calls no longer count as work.
	id := list[0]["key_id"].(string)
	if w, _ := p.do("DELETE", "/api/apikeys/"+id, nil); w.Code != 204 {
		t.Fatalf("stop: %d", w.Code)
	}
	if code, _ := p.mcp(tok, `{"jsonrpc":"2.0","id":1,"method":"ping"}`); code == 200 {
		t.Error("still connected")
	}
	for _, c := range p.activity() {
		if c["stopped"] != true {
			t.Fatalf("not stopped: %v", c)
		}
	}
}

func TestMCPActivityOfOthers(t *testing.T) {
	s := &Server{}
	s.mcpCalls.list = []mcpCall{{ID: 1, userID: "a"}, {ID: 2, userID: "b"}}
	if got := s.mcpActivity(&store.User{ID: "a", Role: auth.RoleDeveloper}); len(got) != 1 || got[0].ID != 1 {
		t.Errorf("developer: %v", got)
	}
	if got := s.mcpActivity(&store.User{ID: "c", Role: auth.RoleAdmin}); len(got) != 2 || got[0].ID != 2 {
		t.Errorf("admin: %v", got)
	}
}
