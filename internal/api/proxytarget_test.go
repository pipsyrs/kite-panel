package api

import (
	"context"
	"testing"

	"github.com/kitepanel/kitepanel/internal/auth"
	"github.com/kitepanel/kitepanel/internal/store"
)

// A user of single websites cannot publish the panel or another website's app as their own.
func TestProxyTargetOfRestrictedUser(t *testing.T) {
	for role, refused := range map[string]int{auth.RoleDeveloper: 403, auth.RoleAdmin: 200} {
		p := newTestPanel(t, role)
		p.s.cfg.Addr = "127.0.0.1:7899"
		other := &store.Site{Domain: "other.com", Type: "node", RuntimeVersion: "22", AppPort: 3100, AppCommand: "node app.js",
			DocRoot: "public", SysUser: "kp_other", Enabled: true}
		if err := p.st.CreateSite(context.Background(), other); err != nil {
			t.Fatal(err)
		}
		x := newTestSite(t, p)
		fakeAgent(t, p, store.InstalledApp{ID: "nginx", Version: "stable"})
		p.login("")
		for target, want := range map[string]int{
			"http://127.0.0.1:7899": refused, // the panel
			"http://localhost:3100": refused, // another website's app
			"http://127.0.0.1:22":   refused,
			"http://127.0.0.1:4000": 200,
			"http://127.0.0.1:3000": 200, // its own app
		} {
			w, out := p.do("PUT", "/api/sites/"+x.ID, map[string]any{"type": "proxy", "proxy_url": target, "enabled": true, "upload_mb": 64})
			if w.Code != want {
				t.Errorf("%s to %s: %d %v, want %d", role, target, w.Code, out, want)
			}
		}
	}
}
