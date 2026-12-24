package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kitepanel/kitepanel/internal/auth"
	"github.com/kitepanel/kitepanel/internal/store"
)

func (p *testPanel) connectClaude(access string) string {
	p.t.Helper()
	w, out := p.do("POST", "/api/mcp/connections", map[string]any{"name": "Laptop", "access": access, "allowed_ips": "", "expires_days": 90})
	if w.Code != 201 {
		p.t.Fatalf("connect: %d %v", w.Code, out)
	}
	return out["token"].(string)
}

// mcp posts one message; headers are name, value pairs.
func (p *testPanel) mcp(token, body string, headers ...string) (int, map[string]any) {
	p.t.Helper()
	r := httptest.NewRequest("POST", "/mcp", strings.NewReader(body))
	r.RemoteAddr = "198.51.100.9:4000"
	r.Header.Set("Content-Type", "application/json")
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	for i := 0; i < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	p.h.ServeHTTP(w, r)
	out := map[string]any{}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func (p *testPanel) tools(token string) []string {
	p.t.Helper()
	_, out := p.mcp(token, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	names := []string{}
	for _, x := range out["result"].(map[string]any)["tools"].([]any) {
		names = append(names, x.(map[string]any)["name"].(string))
	}
	return names
}

// tool calls a tool and returns its text and whether it failed.
func (p *testPanel) tool(token, name string, args map[string]any) (string, bool) {
	p.t.Helper()
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args}})
	_, out := p.mcp(token, string(b))
	if e, ok := out["error"].(map[string]any); ok {
		return e["message"].(string), true
	}
	res := out["result"].(map[string]any)
	return res["content"].([]any)[0].(map[string]any)["text"].(string), res["isError"].(bool)
}

func TestMCPHandshake(t *testing.T) {
	p := newTestPanel(t, auth.RoleAdmin)
	p.login("")
	tok := p.connectClaude("read")
	code, out := p.mcp(tok, `{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"claude-code","version":"2"}}}`)
	res, _ := out["result"].(map[string]any)
	if code != 200 || res["protocolVersion"] != "2025-06-18" || res["capabilities"].(map[string]any)["tools"] == nil {
		t.Fatalf("initialize: %d %v", code, out)
	}
	if code, _ := p.mcp(tok, `{"jsonrpc":"2.0","method":"notifications/initialized"}`); code != 202 {
		t.Fatalf("notification: %d", code)
	}
	if code, _ := p.mcp(tok, `[]`); code != 400 {
		t.Fatalf("batch: %d", code)
	}
	r := httptest.NewRequest("GET", "/mcp", nil)
	r.Header.Set("Authorization", "Bearer "+tok)
	w := httptest.NewRecorder()
	p.h.ServeHTTP(w, r)
	if w.Code != 405 {
		t.Fatalf("GET: %d", w.Code)
	}
}

func TestMCPSelfContainedRequests(t *testing.T) {
	p := newTestPanel(t, auth.RoleAdmin)
	p.login("")
	tok := p.connectClaude("read")
	body := func(version, method, rest string) string {
		return `{"jsonrpc":"2.0","id":"a","method":"` + method + `","params":{` + rest + `"_meta":{"io.modelcontextprotocol/protocolVersion":"` + version + `","io.modelcontextprotocol/clientCapabilities":{}}}}`
	}
	v := []string{"MCP-Protocol-Version", mcpModern}
	code, out := p.mcp(tok, body(mcpModern, "server/discover", ""), append(v, "Mcp-Method", "server/discover")...)
	res, _ := out["result"].(map[string]any)
	if code != 200 || res["resultType"] != "complete" || res["cacheScope"] != "private" || res["ttlMs"] == nil {
		t.Fatalf("discover: %d %v", code, out)
	}
	call := body(mcpModern, "tools/call", `"name":"website_list",`)
	for _, name := range []string{"website_list", "=?base64?d2Vic2l0ZV9saXN0?="} {
		if code, out := p.mcp(tok, call, append(v, "Mcp-Method", "tools/call", "Mcp-Name", name)...); code != 200 || out["result"] == nil {
			t.Fatalf("call with %s: %d %v", name, code, out)
		}
	}
	for _, tc := range []struct {
		what, body string
		headers    []string
		status     int
		code       float64
	}{
		{"other tool in the header", call, append(v, "Mcp-Method", "tools/call", "Mcp-Name", "website_get"), 400, -32020},
		{"no method header", call, v, 400, -32020},
		{"no version header", call, nil, 400, -32020},
		{"unknown version", body("2099-01-01", "tools/list", ""), []string{"MCP-Protocol-Version", "2099-01-01"}, 400, -32022},
		{"no _meta", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, v, 400, -32602},
		{"unknown method", body(mcpModern, "prompts/list", ""), append(v, "Mcp-Method", "prompts/list"), 404, -32601},
	} {
		code, out := p.mcp(tok, tc.body, tc.headers...)
		e, _ := out["error"].(map[string]any)
		if code != tc.status || e["code"] != tc.code {
			t.Errorf("%s: %d %v", tc.what, code, out)
		}
	}
}

func TestMCPAccessLevels(t *testing.T) {
	p := newTestPanel(t, auth.RoleAdmin)
	p.login("")
	for access, want := range map[string][3]bool{"read": {true, false, false}, "manage": {true, true, false}, "full": {true, true, true}} {
		tok := p.connectClaude(access)
		names := p.tools(tok)
		for i, tool := range []string{"website_list", "website_create", "website_delete"} {
			if slices.Contains(names, tool) != want[i] {
				t.Errorf("%s lists %s: %v", access, tool, !want[i])
			}
		}
		if text, failed := p.tool(tok, "website_delete", map[string]any{"id": "x"}); !failed || strings.HasPrefix(text, "unknown tool") == want[2] {
			t.Errorf("%s calls website_delete: %s", access, text)
		}
	}
	if w, _ := p.do("POST", "/api/mcp/connections", map[string]any{"name": "x", "access": "root"}); w.Code != 422 {
		t.Fatalf("made-up access level: %d", w.Code)
	}
}

// A connection never does more than its owner may do today.
func TestMCPFollowsItsOwner(t *testing.T) {
	p := newTestPanel(t, auth.RoleDeveloper)
	mine := newTestSite(t, p)
	other := &store.Site{Domain: "other.example", Type: "static", SysUser: "kp_other", Enabled: true}
	if err := p.st.CreateSite(context.Background(), other); err != nil {
		t.Fatal(err)
	}
	p.login("")
	tok := p.connectClaude("full")
	names := p.tools(tok)
	for _, tool := range []string{"website_create", "software_install", "ssh_log", "docker_containers", "backup_list"} {
		if slices.Contains(names, tool) {
			t.Errorf("a developer gets %s", tool)
		}
	}
	if text, failed := p.tool(tok, "website_list", nil); failed || !strings.Contains(text, "example.com") || strings.Contains(text, "other.example") {
		t.Fatalf("list: %s", text)
	}
	if text, failed := p.tool(tok, "website_get", map[string]any{"id": other.ID}); !failed {
		t.Fatalf("foreign website: %s", text)
	}
	if text, failed := p.tool(tok, "website_get", map[string]any{"id": mine.ID}); failed || !strings.Contains(text, "DB_PASSWORD") || strings.Contains(text, "s3cret-value") {
		t.Fatalf("own website: %s", text)
	}

	u, _ := p.st.UserByID(context.Background(), p.u.ID)
	u.Role = auth.RoleViewer
	_ = p.st.UpdateUser(context.Background(), u)
	if code, _ := p.mcp(tok, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`); code != 403 {
		t.Fatalf("owner is a viewer now: %d", code)
	}
	u.Role, u.Disabled = auth.RoleAdmin, true
	_ = p.st.UpdateUser(context.Background(), u)
	if code, _ := p.mcp(tok, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`); code != 401 {
		t.Fatalf("owner is disabled: %d", code)
	}
}

// Claude works inside websites only: not in the server's own folders, not in root's cron jobs.
func TestMCPStaysInsideWebsites(t *testing.T) {
	p := newTestPanel(t, auth.RoleOwner)
	c := &store.Cron{Name: "root job", Schedule: "0 1 * * *", Command: "true", Enabled: true}
	if err := p.st.SaveCron(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	p.login("")
	tok := p.connectClaude("full")
	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"file_read", map[string]any{"path": "/etc/shadow"}},
		{"file_read", map[string]any{"site": "", "path": "/etc/shadow"}},
		{"file_write", map[string]any{"site": nil, "path": "/etc/cron.d/x", "content": "x"}},
		{"file_list", map[string]any{"site": "x", "path": "/", "owner": "root"}},
		{"cron_create", map[string]any{"name": "x", "site_id": "", "schedule": "* * * * *", "command": "id"}},
		{"cron_update", map[string]any{"id": c.ID, "command": "id"}},
		{"cron_run", map[string]any{"id": c.ID}},
		{"cron_delete", map[string]any{"id": c.ID}},
		{"website_get", map[string]any{"id": "../users"}},
		{"website_get", map[string]any{"id": ".."}},
	} {
		if text, failed := p.tool(tok, tc.tool, tc.args); !failed {
			t.Errorf("%s %v: %s", tc.tool, tc.args, text)
		}
	}
	if got, err := p.st.CronByID(context.Background(), c.ID); err != nil || got.Command != "true" {
		t.Fatalf("%+v %v", got, err)
	}
}

// Whatever needs the password again in the browser is not for Claude, with or without a tool.
func TestMCPHasNoSudo(t *testing.T) {
	p := newTestPanel(t, auth.RoleOwner)
	p.login("")
	k := &store.APIKey{Scopes: []string{"mcp.full"}}
	ctx := context.WithValue(context.WithValue(context.Background(), ctxUser, p.u), ctxMCPKey, k)
	c := &mcpCaller{r: httptest.NewRequest("POST", "/mcp", nil).WithContext(ctx), routes: p.s.Handler()}
	for _, route := range []string{"PUT /api/settings", "POST /api/users", "POST /api/system/restart", "POST /api/backups/restore", "POST /api/apikeys", "POST /api/mcp/connections"} {
		if _, err := c.do(route, map[string]any{}); err == nil || !strings.Contains(err.Error(), "confirm your identity") {
			t.Errorf("%s: %v", route, err)
		}
	}
}

func TestMCPTokenChecks(t *testing.T) {
	p := newTestPanel(t, auth.RoleAdmin)
	p.login("")
	tok := p.connectClaude("manage")
	const list = `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	if code, _ := p.mcp("", list); code != 401 {
		t.Fatalf("no token: %d", code)
	}
	if code, _ := p.mcp(tok, list, "Origin", "https://evil.example"); code != 403 {
		t.Fatalf("foreign origin: %d", code)
	}
	// The two kinds of keys do not open each other's doors.
	r := httptest.NewRequest("GET", "/api/v1/me", nil)
	r.Header.Set("Authorization", "Bearer "+tok)
	w := httptest.NewRecorder()
	p.h.ServeHTTP(w, r)
	if w.Code != 401 {
		t.Fatalf("connection on the Logs API: %d", w.Code)
	}
	_, out := p.do("POST", "/api/apikeys", map[string]any{"name": "logs", "scopes": []string{ScopeSSH}})
	if code, _ := p.mcp(out["token"].(string), list); code != 401 {
		t.Fatalf("log key on /mcp: %d", code)
	}
	if w, _ := p.do("POST", "/api/apikeys", map[string]any{"name": "x", "scopes": []string{"mcp.full"}}); w.Code != 422 {
		t.Fatalf("log key with an mcp scope: %d", w.Code)
	}

	// A hidden panel stays hidden, but a valid connection works without the entrance and allow-list.
	if err := p.st.SetSettings(context.Background(), map[string]string{"entry_path": "secret-door", "ip_whitelist": "192.0.2.1"}); err != nil {
		t.Fatal(err)
	}
	p.s.settings = newSettingsCache(p.st)
	if code, _ := p.mcp("", list); code != 404 {
		t.Fatalf("hidden, no token: %d", code)
	}
	if code, _ := p.mcp(tok, list); code != 200 {
		t.Fatalf("hidden, valid token: %d", code)
	}

	keys, _ := p.st.ListAPIKeys(context.Background(), p.u.ID)
	for _, k := range keys {
		if k.LastUsedAt == nil && mcpLevel(k) >= 0 {
			t.Fatal("last use not recorded")
		}
	}
	_, _ = p.st.DB.Exec(`UPDATE api_keys SET expires_at = ?`, time.Now().Unix()-1)
	if code, _ := p.mcp(tok, list); code != 404 {
		t.Fatalf("expired: %d", code)
	}
}

func TestMCPAuditNamesTheConnection(t *testing.T) {
	p := newTestPanel(t, auth.RoleAdmin)
	x := newTestSite(t, p)
	p.login("")
	tok := p.connectClaude("manage")
	if text, failed := p.tool(tok, "cron_create", map[string]any{"name": "Nightly", "site_id": x.ID, "schedule": "0 2 * * *", "command": "node job.js"}); failed {
		t.Fatal(text)
	}
	list, _, _ := p.st.ListAudit(context.Background(), store.AuditFilter{Action: "cron."}, 10, 0)
	if len(list) != 1 || list[0].Username != "alice" || list[0].Target != "Nightly [Claude: Laptop]" {
		t.Fatalf("%+v", list)
	}
}

// Every tool names a route that exists and is described well enough to be called.
func TestMCPToolList(t *testing.T) {
	p := newTestPanel(t, auth.RoleOwner)
	p.login("")
	tok := p.connectClaude("full")
	if n := len(p.tools(tok)); n != len(mcpToolList) {
		t.Fatalf("an owner sees %d of %d tools", n, len(mcpToolList))
	}
	seen := map[string]bool{}
	for _, x := range mcpToolList {
		if seen[x.name] || x.desc == "" || x.title == "" || (x.route == "") == (x.run == nil) {
			t.Errorf("%s is not described correctly", x.name)
		}
		seen[x.name] = true
		if x.route == "" {
			continue
		}
		args := map[string]any{}
		for _, a := range x.args {
			switch {
			case len(a.enum) > 0:
				args[a.name] = a.enum[0]
			case a.required && a.typ == "string":
				args[a.name] = "0198c0de-0000-7000-8000-000000000000"
			}
		}
		for k, v := range x.fixed {
			args[k] = v
		}
		// Without an agent and with made-up ids nothing changes.
		ctx := context.WithValue(context.WithValue(context.Background(), ctxUser, p.u), ctxMCPKey, &store.APIKey{Scopes: []string{"mcp.full"}})
		c := &mcpCaller{r: httptest.NewRequest("POST", "/mcp", nil).WithContext(ctx), routes: p.h}
		_, err := c.do(x.route, args)
		if err != nil && (err.Error() == "not found" || err.Error() == "method not allowed" || err.Error() == "invalid request body" || strings.Contains(err.Error(), "refused")) {
			t.Errorf("%s: %s: %v", x.name, x.route, err)
		}
	}
}

func TestWebsiteUpdateKeepsTheRest(t *testing.T) {
	var sent map[string]any
	routes := http.NewServeMux()
	routes.HandleFunc("GET /api/sites/{id}", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, &store.Site{ID: "a", Domain: "example.com", Type: "node", AppPort: 3000, AppCommand: "node app.js", SSL: true, Enabled: true, UploadMB: 64, Env: map[string]string{"A": "1", "B": "2"}})
	})
	routes.HandleFunc("PUT /api/sites/{id}", func(w http.ResponseWriter, r *http.Request) {
		var in siteInput
		if !readJSON(w, r, &in) {
			return
		}
		b, _ := json.Marshal(in)
		_ = json.Unmarshal(b, &sent)
		writeJSON(w, 200, map[string]any{"site": in})
	})
	c := &mcpCaller{r: httptest.NewRequest("POST", "/mcp", nil), routes: routes}
	out, err := websiteUpdate(c, map[string]any{"id": "a", "note": "hi", "env": map[string]any{"B": "3"}})
	if err != nil {
		t.Fatal(err)
	}
	env := sent["env"].(map[string]any)
	if sent["note"] != "hi" || sent["app_command"] != "node app.js" || sent["ssl"] != true || sent["enabled"] != true || env["A"] != "1" || env["B"] != "3" {
		t.Fatalf("sent %v", sent)
	}
	if strings.Contains(out, `"3"`) || !strings.Contains(out, "(hidden)") {
		t.Fatalf("values shown: %s", out)
	}
}
