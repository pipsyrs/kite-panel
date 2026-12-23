package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/kitepanel/kitepanel/internal/auth"
	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
	"github.com/kitepanel/kitepanel/internal/store"
)

// fakeAgent connects an agent that has apps installed and hands its jobs to the test.
func fakeAgent(t *testing.T, p *testPanel, apps ...store.InstalledApp) chan protocol.Job {
	t.Helper()
	return answeringAgent(t, p, nil, apps...)
}

// answeringAgent is a fakeAgent that also answers requests.
func answeringAgent(t *testing.T, p *testPanel, answer func(protocol.Request) protocol.Response, apps ...store.InstalledApp) chan protocol.Job {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	sv := &store.Server{Name: "local"}
	if err := p.st.CreateServer(ctx, sv); err != nil {
		t.Fatal(err)
	}
	if err := p.st.SetServerApps(ctx, sv.ID, apps); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err == nil {
			p.s.hub.ServeAgent(ctx, c, sv.ID, "127.0.0.1")
		}
	}))
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); c.CloseNow(); srv.Close() })
	jobs := make(chan protocol.Job, 16)
	go func() {
		for {
			_, b, err := c.Read(ctx)
			if err != nil {
				return
			}
			var env protocol.Envelope
			var j protocol.Job
			if json.Unmarshal(b, &env) == nil && env.Type == protocol.TypeJob && json.Unmarshal(env.Data, &j) == nil {
				jobs <- j
			}
			var req protocol.Request
			if answer != nil && env.Type == protocol.TypeRequest && json.Unmarshal(env.Data, &req) == nil {
				msg, _ := protocol.Encode(protocol.TypeResponse, env.ID, answer(req))
				_ = c.Write(ctx, websocket.MessageText, msg)
			}
		}
	}()
	for range 100 {
		if p.s.hub.Online(sv.ID) {
			return jobs
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the agent did not connect")
	return nil
}

// A website picks an installed web server, gets a local port of its own and keeps its own config.
func TestSiteWebServer(t *testing.T) {
	p := newTestPanel(t, auth.RoleAdmin)
	jobs := fakeAgent(t, p, store.InstalledApp{ID: "nginx", Version: "mainline"}, store.InstalledApp{ID: "apache", Version: "2.4"})
	p.login("")
	ctx := context.Background()
	site := func() spec.Site {
		t.Helper()
		select {
		case j := <-jobs:
			var s spec.Site
			if err := json.Unmarshal(j.Payload, &s); err != nil || j.Action != spec.ActionSiteApply {
				t.Fatalf("job %s: %v", j.Action, err)
			}
			s.Normalize()
			if err := s.Validate(); err != nil {
				t.Fatalf("the agent would refuse it: %v", err)
			}
			return s
		case <-time.After(5 * time.Second):
			t.Fatal("no job")
		}
		return spec.Site{}
	}
	create := func(domain, server string) (int, map[string]any) {
		w, out := p.do("POST", "/api/sites", map[string]any{"domain": domain, "type": "static", "web_server": server})
		return w.Code, out
	}
	if code, out := create("a.example.com", "apache"); code != 201 {
		t.Fatalf("create: %d %v", code, out)
	}
	a := site()
	if a.WebServer != "apache" || a.WebPort < spec.WebPortMin || a.WebPort > spec.WebPortMax {
		t.Fatalf("agent got %q on %d", a.WebServer, a.WebPort)
	}
	if code, out := create("b.example.com", "caddy"); code != 409 || !strings.Contains(out["error"].(string), "Caddy is not installed") {
		t.Fatalf("not installed: %d %v", code, out)
	}
	if code, _ := create("b.example.com", "iis"); code != 422 {
		t.Fatalf("unknown web server: %d", code)
	}
	if code, _ := create("b.example.com", ""); code != 201 || site().WebServer != spec.WebNginx {
		t.Fatal("nginx must be the default")
	}

	base := "/api/sites/" + a.ID
	if d, _ := p.st.PortTaken(ctx, a.WebPort, ""); d != a.Domain {
		t.Fatalf("its port is free for others: %q", d)
	}
	// Its own config goes to the agent, and other settings leave it alone.
	if w, out := p.do("PUT", base+"/web", map[string]any{"config": "# mine\r\nListen 1\r\n"}); w.Code != 200 {
		t.Fatalf("save config: %d %v", w.Code, out)
	}
	if s := site(); s.WebConf != "# mine\nListen 1\n" {
		t.Fatalf("config %q", s.WebConf)
	}
	if w, _ := p.do("PUT", base+"/web", map[string]any{"config": " "}); w.Code != 422 {
		t.Fatalf("empty config: %d", w.Code)
	}
	put := func(body map[string]any) (int, map[string]any) {
		body["enabled"], body["upload_mb"] = true, 64
		w, out := p.do("PUT", base, body)
		return w.Code, out
	}
	if code, out := put(map[string]any{"type": "static", "note": "x"}); code != 200 {
		t.Fatalf("update: %d %v", code, out)
	}
	if s := site(); s.WebServer != "apache" || s.WebPort != a.WebPort || s.WebConf == "" {
		t.Fatalf("a client that does not send web_server changed it: %+v", s)
	}
	if w, out := p.do("POST", base+"/app", map[string]any{"op": "restart"}); w.Code != 202 {
		t.Fatalf("restart: %d %v", w.Code, out)
	}
	if j := <-jobs; j.Action != spec.ActionSiteApp {
		t.Fatalf("job %s", j.Action)
	}

	// Software in use stays; its service is not started next to nginx.
	if w, out := p.do("POST", "/api/apps/action", map[string]any{"action": "remove", "app": "apache", "version": "2.4"}); w.Code != 409 || !strings.Contains(out["error"].(string), a.Domain) {
		t.Fatalf("remove in use: %d %v", w.Code, out)
	}
	if w, _ := p.do("POST", "/api/apps/service", map[string]any{"app": "apache", "version": "2.4", "op": "start"}); w.Code != 422 {
		t.Fatalf("start service: %d", w.Code)
	}

	// An admin's nginx config decides who answers: no silent change behind it.
	_ = p.st.SetSiteNginx(ctx, a.ID, "server {}")
	for _, body := range []map[string]any{{"type": "static", "web_server": "nginx"}, {"type": "proxy", "proxy_url": "http://127.0.0.1:3000"}} {
		if code, out := put(body); code != 409 {
			t.Fatalf("custom nginx config: %d %v", code, out)
		}
	}
	_ = p.st.SetSiteNginx(ctx, a.ID, "")
	if code, _ := put(map[string]any{"type": "static", "web_server": "nginx"}); code != 200 {
		t.Fatal("back to nginx")
	}
	if s := site(); s.WebServer != spec.WebNginx || s.WebPort != 0 || s.WebConf != "" {
		t.Fatalf("leftovers: %+v", s)
	}
	if w, _ := p.do("GET", base+"/web", nil); w.Code != 404 {
		t.Fatalf("config of a website without its own web server: %d", w.Code)
	}
}

// Viewers do not see the config: it holds the token of the website's port.
func TestWebConfigNeedsManage(t *testing.T) {
	for role, want := range map[string]int{auth.RoleViewer: 403, auth.RoleDeveloper: 404} { // 404: served by nginx itself
		p := newTestPanel(t, role)
		x := newTestSite(t, p)
		p.login("")
		if w, _ := p.do("GET", "/api/sites/"+x.ID+"/web", nil); w.Code != want {
			t.Errorf("%s: %d, want %d", role, w.Code, want)
		}
	}
}
