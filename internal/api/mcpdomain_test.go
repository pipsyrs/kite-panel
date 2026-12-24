package api

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kitepanel/kitepanel/internal/auth"
	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
	"github.com/kitepanel/kitepanel/internal/store"
)

func (p *testPanel) mcpPublic() map[string]any {
	p.t.Helper()
	_, out := p.do("GET", "/api/mcp", nil)
	m, _ := out["public"].(map[string]any)
	return m
}

func (p *testPanel) raw(method, path string) string {
	p.t.Helper()
	w, _ := p.do(method, path, nil)
	return w.Body.String()
}

func nextSiteJob(t *testing.T, jobs chan protocol.Job) (string, spec.Site) {
	t.Helper()
	select {
	case j := <-jobs:
		var sp spec.Site
		if err := json.Unmarshal(j.Payload, &sp); err != nil {
			t.Fatal(err)
		}
		return j.Action, sp
	case <-time.After(5 * time.Second):
		t.Fatal("no job")
		return "", spec.Site{}
	}
}

func TestMCPDomainSetup(t *testing.T) {
	p := newTestPanel(t, auth.RoleAdmin)
	p.s.cfg.Addr, p.s.cfg.TLS = ":7800", true
	jobs := fakeAgent(t, p, store.InstalledApp{ID: "nginx", Version: "mainline"}, store.InstalledApp{ID: "certbot"})
	p.login("")
	ctx := context.Background()
	if p.mcpPublic() != nil {
		t.Fatal("a website before the setup")
	}
	w, out := p.do("POST", "/api/mcp/domain", map[string]string{"domain": "203-0-113-7.sslip.io"})
	if w.Code != 202 {
		t.Fatalf("setup: %d %v", w.Code, out)
	}
	action, sp := nextSiteJob(t, jobs)
	if action != spec.ActionSiteSSL || !sp.SSL || !sp.ForceHTTPS || sp.Type != "static" || !strings.Contains(sp.NginxSnippet, "proxy_pass https://127.0.0.1:7800;") {
		t.Fatalf("job %s %+v", action, sp)
	}
	if m := p.mcpPublic(); m["state"] != "preparing" || m["url"] != "https://203-0-113-7.sslip.io/mcp" {
		t.Fatalf("while it runs: %v", m)
	}
	finish := func(ok bool, msg string) {
		list, _ := p.st.ListJobs(ctx, nil, sp.ID, "", true, 1)
		if len(list) != 1 {
			t.Fatalf("%d open jobs", len(list))
		}
		_ = p.st.FinishJob(ctx, list[0].ID, ok, msg)
		p.s.onJobDone(ctx, list[0], protocol.JobResult{OK: ok, Error: msg})
	}
	finish(false, "certificate request failed")
	if m := p.mcpPublic(); m["state"] != "failed" || m["error"] != "certificate request failed" {
		t.Fatalf("after a failure: %v", m)
	}

	// Again: the same website.
	if w, out := p.do("POST", "/api/mcp/domain", map[string]string{"domain": "203-0-113-7.sslip.io"}); w.Code != 202 {
		t.Fatalf("again: %d %v", w.Code, out)
	}
	if _, again := nextSiteJob(t, jobs); again.ID != sp.ID || strings.Count(again.NginxSnippet, "location = /mcp ") != 1 {
		t.Fatalf("again: %+v", again)
	}
	finish(true, "")
	if m := p.mcpPublic(); m["state"] != "ready" {
		t.Fatalf("after success: %v", m)
	}
	// It is managed in the Claude dialog only.
	if w := p.raw("GET", "/api/sites"); strings.Contains(w, "sslip.io") {
		t.Fatalf("in the website list: %s", w)
	}
	for method, path := range map[string]string{"GET": "/api/sites/" + sp.ID, "DELETE": "/api/sites/" + sp.ID} {
		if w, _ := p.do(method, path, nil); w.Code != 404 {
			t.Errorf("%s website: %d", method, w.Code)
		}
	}
	if w, _ := p.do("POST", "/api/mcp/domain", map[string]string{"domain": "claude.example.net"}); w.Code != 409 {
		t.Fatalf("a second address next to a working one: %d", w.Code)
	}

	// A broken one makes room for another name.
	p.s.cfg.Addr = ":7900"
	if m := p.mcpPublic(); m["state"] != "failed" || m["error"] == "" {
		t.Fatalf("the panel moved to another port: %v", m)
	}
	if w, out := p.do("POST", "/api/mcp/domain", map[string]string{"domain": "claude.example.net"}); w.Code != 202 {
		t.Fatalf("replace: %d %v", w.Code, out)
	}
	old := sp.ID
	_, sp = nextSiteJob(t, jobs)
	j := <-jobs
	var del spec.SiteDelete
	_ = json.Unmarshal(j.Payload, &del)
	if sp.Domain != "claude.example.net" || j.Action != spec.ActionSiteDelete || del.Site.ID != old || !del.DeleteFiles {
		t.Fatalf("replace: %s, then %s %+v", sp.Domain, j.Action, del)
	}
	finish(true, "")

	if w, out := p.do("DELETE", "/api/mcp/domain", nil); w.Code != 202 {
		t.Fatalf("remove: %d %v", w.Code, out)
	}
	if j := <-jobs; j.Action != spec.ActionSiteDelete {
		t.Fatalf("remove: %s", j.Action)
	}
	if m := p.mcpPublic(); m["state"] != "removing" {
		t.Fatalf("while it is removed: %v", m)
	}
	finish(false, "disk error")
	if m := p.mcpPublic(); m["state"] != "failed" || m["error"] != "disk error" {
		t.Fatalf("not removed: %v", m)
	}
	if w, _ := p.do("DELETE", "/api/mcp/domain", nil); w.Code != 202 {
		t.Fatalf("remove again: %d", w.Code)
	}
	<-jobs
	finish(true, "")
	if m := p.mcpPublic(); m != nil {
		t.Fatalf("removed: %v", m)
	}
	if w, _ := p.do("DELETE", "/api/mcp/domain", nil); w.Code != 404 {
		t.Fatalf("nothing to remove: %d", w.Code)
	}
}

// A website with its own use stays visible and stays when Claude is taken out again.
func TestMCPDomainOnOwnWebsite(t *testing.T) {
	p := newTestPanel(t, auth.RoleAdmin)
	jobs := fakeAgent(t, p, store.InstalledApp{ID: "nginx", Version: "mainline"}, store.InstalledApp{ID: "certbot"})
	p.login("")
	ctx := context.Background()
	x := &store.Site{Domain: "shop.example", Type: "static", SysUser: "kp_shop", Enabled: true, UploadMB: 64, DocRoot: ".", Flat: true}
	if err := p.st.CreateSite(ctx, x); err != nil {
		t.Fatal(err)
	}
	_ = p.st.SetSiteSnippet(ctx, x.ID, "gzip on;")
	if w, out := p.do("POST", "/api/mcp/domain", map[string]string{"domain": "shop.example"}); w.Code != 202 {
		t.Fatalf("setup: %d %v", w.Code, out)
	}
	nextSiteJob(t, jobs)
	if w := p.raw("GET", "/api/sites"); !strings.Contains(w, "shop.example") {
		t.Fatal("the user's own website is gone from the list")
	}
	if w, out := p.do("DELETE", "/api/mcp/domain", nil); w.Code != 202 {
		t.Fatalf("remove: %d %v", w.Code, out)
	}
	if action, sp := nextSiteJob(t, jobs); action != spec.ActionSiteApply || sp.NginxSnippet != "gzip on;" {
		t.Fatalf("remove: %s %q", action, sp.NginxSnippet)
	}
	if m := p.mcpPublic(); m != nil {
		t.Fatalf("removed: %v", m)
	}
}

func TestMCPDomainRefusals(t *testing.T) {
	p := newTestPanel(t, auth.RoleAdmin)
	fakeAgent(t, p, store.InstalledApp{ID: "nginx", Version: "mainline"}, store.InstalledApp{ID: "certbot"})
	p.login("")
	own := &store.Site{Domain: "own.example", Type: "static", SysUser: "kp_own", Enabled: true}
	if err := p.st.CreateSite(context.Background(), own); err != nil {
		t.Fatal(err)
	}
	if _, err := p.st.DB.Exec(`UPDATE sites SET nginx_conf='server {}' WHERE id=?`, own.ID); err != nil {
		t.Fatal(err)
	}
	p.s.selfTLS = &selfTLS{}
	for domain, code := range map[string]int{"": 422, "a b.com": 422, "x.com;}": 422, "example.com": 422, "own.example": 409} { // example.com is the panel's host here
		if w, out := p.do("POST", "/api/mcp/domain", map[string]string{"domain": domain}); w.Code != code {
			t.Errorf("%q: %d %v", domain, w.Code, out)
		}
	}
	d := newTestPanel(t, auth.RoleDeveloper)
	d.login("")
	if w, _ := d.do("POST", "/api/mcp/domain", map[string]string{"domain": "claude.example.com"}); w.Code != 403 {
		t.Fatalf("developer: %d", w.Code)
	}
}

func TestWithMCPBlock(t *testing.T) {
	const block = mcpBlockBegin + "\nnew\n" + mcpBlockEnd
	hand := "location = /mcp {\n}"
	for in, want := range map[string]string{
		"":         block,
		"gzip on;": "gzip on;\n\n" + block,
		"a;\n" + mcpBlockBegin + "\nold\n" + mcpBlockEnd + "\nb;": "a;\n" + block + "\nb;",
		hand: hand,
	} {
		if got := withMCPBlock(in, block); got != want {
			t.Errorf("%q: %q", in, got)
		}
		if in != hand && !strings.Contains(in, mcpBlockBegin) {
			if got := withoutMCPBlock(withMCPBlock(in, block)); got != in {
				t.Errorf("%q taken out: %q", in, got)
			}
		}
	}
}

// Behind nginx on this server the caller's address counts; from elsewhere the header is ignored.
func TestMCPClientAddress(t *testing.T) {
	p := newTestPanel(t, auth.RoleAdmin)
	for from, want := range map[string]string{"127.0.0.1:5000": "198.51.100.9", "203.0.113.7:5000": "203.0.113.7"} {
		r := httptest.NewRequest("POST", mcpPath, nil)
		r.RemoteAddr = from
		r.Header.Set("X-Real-IP", "198.51.100.9")
		if got := p.s.clientIP(p.s.mcpClient(r)); got != want {
			t.Errorf("from %s: %s", from, got)
		}
	}
}
