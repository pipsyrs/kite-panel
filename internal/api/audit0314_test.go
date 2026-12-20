package api

import (
	"strings"
	"testing"

	"github.com/kitepanel/kitepanel/internal/auth"
	"github.com/kitepanel/kitepanel/internal/spec"
)

func TestTooManyProtectUsersAreNotHashed(t *testing.T) {
	in := extrasView{}
	in.Protect.Enabled = true
	for range spec.MaxProtectUsers + 1 {
		// Too short for a password: that error would mean the limit is checked too late.
		in.Protect.Users = append(in.Protect.Users, protectUserView{Name: "u", Password: "x"})
	}
	if _, err := buildExtras(in, nil); err == nil || !strings.Contains(err.Error(), "at most") {
		t.Fatal(err)
	}
}

// Token hints and the secret path of the database tools are not for viewers.
func TestViewerSeesNoToolSecrets(t *testing.T) {
	for role, want := range map[string]int{auth.RoleViewer: 403, auth.RoleDeveloper: 200, auth.RoleAdmin: 200} {
		p := newTestPanel(t, role)
		p.login("")
		for _, path := range []string{"/api/dns-accounts", "/api/dbtools"} {
			if w, _ := p.do("GET", path, nil); w.Code != want {
				t.Errorf("%s %s: %d, want %d", role, path, w.Code, want)
			}
		}
	}
}

func TestServiceNameRefusedForFTP(t *testing.T) {
	p := newTestPanel(t, auth.RoleAdmin)
	x := newTestSite(t, p)
	p.login("")
	if w, out := p.do("POST", "/api/ftp", map[string]any{"site_id": x.ID, "username": "redis", "sftp": true}); w.Code != 422 || out["error"] != "that name is reserved" {
		t.Fatalf("%d %v", w.Code, out)
	}
}
