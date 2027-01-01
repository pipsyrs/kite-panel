package api

import (
	"context"
	"encoding/json"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/kitepanel/kitepanel/internal/auth"
	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
	"github.com/kitepanel/kitepanel/internal/store"
)

func wpPanel(t *testing.T, role string) (*testPanel, chan protocol.Job, []*store.Site, *atomic.Int32) {
	t.Helper()
	p := newTestPanel(t, role)
	asked := &atomic.Int32{}
	jobs := answeringAgent(t, p, func(r protocol.Request) protocol.Response {
		var v any
		switch r.Kind {
		case protocol.ReqWPFind:
			v = map[string]protocol.WPFound{"a.test": {Dir: ".", Version: "7.1"}, "b.test": {Dir: ".", Version: "7.2"}}
		case protocol.ReqWPInfo:
			asked.Add(1)
			v = protocol.WPInfo{Dir: ".", Version: "7.1", New: "7.2", DB: "shop", URL: "http://a.test", Plugins: []protocol.WPItem{{Name: "a/a.php", Version: "1", New: "2"}, {Name: "b.php", Version: "1", New: "2", NeedsPHP: "9.0"}},
				Themes: []protocol.WPItem{{Name: "t", Version: "1", Active: true}}}
		case protocol.ReqWPLogin:
			v = map[string]string{"url": "http://a.test/x"}
		case protocol.ReqWPPassword:
			v = protocol.WPAdmin{ID: 1, Login: "admin"}
		default:
			return protocol.Response{Error: "unexpected " + r.Kind}
		}
		b, _ := json.Marshal(v)
		return protocol.Response{Data: b}
	}, store.InstalledApp{ID: "nginx", Version: "mainline"})
	var sites []*store.Site
	for _, d := range []string{"a.test", "b.test", "plain.test"} {
		x := &store.Site{Domain: d, Type: "php", PHPVersion: spec.PHPVersions[0], UploadMB: 64, Enabled: true, Flat: true, DocRoot: "."}
		if err := p.st.CreateSite(context.Background(), x); err != nil {
			t.Fatal(err)
		}
		if err := p.st.SetSiteStatus(context.Background(), x.ID, "active"); err != nil {
			t.Fatal(err)
		}
		sites = append(sites, x)
	}
	p.login("")
	return p, jobs, sites, asked
}

func TestWPChange(t *testing.T) {
	p, jobs, sites, asked := wpPanel(t, auth.RoleAdmin)
	if rec, m := p.do("GET", "/api/wordpress", nil); rec.Code != 200 || len(m["sites"].([]any)) != 2 {
		t.Fatal(rec.Code, m)
	}
	path := "/api/wordpress/" + sites[0].ID
	change := func(body map[string]any) spec.WPChange {
		t.Helper()
		rec, m := p.do("POST", path+"/change", body)
		if rec.Code != 202 {
			t.Fatal(rec.Code, m)
		}
		j := nextJob(t, jobs, spec.ActionWPChange)
		var c spec.WPChange
		if err := json.Unmarshal(j.Payload, &c); err != nil {
			t.Fatal(err)
		}
		// Ends it, so the next one may start.
		if err := p.st.FinishJob(context.Background(), m["id"].(string), true, ""); err != nil {
			t.Fatal(err)
		}
		return c
	}
	c := change(map[string]any{"update_all": true})
	if len(c.Ops) != 2 || c.Ops[0].Name != "a/a.php" || c.Ops[1].Kind != "core" || c.Backup == nil || c.Backup.Domain != "a.test" {
		t.Fatalf("update everything: %+v", c)
	}
	if c = change(map[string]any{"ops": []spec.WPOp{{Do: "activate", Kind: "plugin", Name: "b.php"}}}); c.Backup != nil {
		t.Fatal("turning a plugin on needs no backup")
	}
	if c = change(map[string]any{"ops": []spec.WPOp{{Do: "delete", Kind: "plugin", Name: "b.php"}}}); c.Backup == nil {
		t.Fatal("deleted without a backup")
	}
	if rec, m := p.do("POST", path+"/change", map[string]any{"ops": []spec.WPOp{{Do: "delete", Kind: "plugin", Name: "../b.php"}}}); rec.Code != 422 {
		t.Fatal(rec.Code, m)
	}
	items := []spec.WPSetItem{{Kind: "plugin", Slug: "x", Activate: true}}
	rec, set := p.do("POST", "/api/wordpress/sets", map[string]any{"name": " Shop ", "items": items})
	if rec.Code != 201 || set["name"] != "Shop" {
		t.Fatal(rec.Code, set)
	}
	if rec, _ := p.do("POST", "/api/wordpress/sets", map[string]any{"name": "a\nb", "items": items}); rec.Code != 422 {
		t.Fatal(rec.Code)
	}
	if c = change(map[string]any{"set_id": set["id"]}); len(c.Ops) != 1 || c.Ops[0] != (spec.WPOp{Do: "install", Kind: "plugin", Name: "x", Activate: true}) {
		t.Fatalf("set: %+v", c)
	}
	if n := asked.Load(); n > 4 {
		t.Errorf("the websites were asked %d times", n)
	}
	rec, m := p.do("POST", "/api/wordpress/copy", map[string]any{"from": sites[1].ID, "to": sites[0].ID, "tables": []string{"posts"}})
	if rec.Code != 202 {
		t.Fatal(rec.Code, m)
	}
	var cp spec.WPCopy
	if err := json.Unmarshal(nextJob(t, jobs, spec.ActionWPCopy).Payload, &cp); err != nil || cp.Backup == nil || cp.Backup.Domain != "a.test" || cp.From.Domain != "b.test" {
		t.Fatalf("%+v %v", cp, err)
	}
}

// A website made for WordPress is listed also while it holds none: the website list leaves it out.
func TestWPListMissing(t *testing.T) {
	p, _, sites, _ := wpPanel(t, auth.RoleAdmin)
	x := sites[2] // plain.test
	x.Preset = "wordpress"
	if err := p.st.UpdateSite(context.Background(), x); err != nil {
		t.Fatal(err)
	}
	rec, m := p.do("GET", "/api/wordpress", nil)
	l, _ := m["sites"].([]any)
	if rec.Code != 200 || len(l) != 3 {
		t.Fatal(rec.Code, m)
	}
	for _, r := range l {
		row := r.(map[string]any)
		if missing, _ := row["missing"].(bool); missing != (row["domain"] == "plain.test") {
			t.Errorf("%v", row)
		}
	}
}

func TestWPAccess(t *testing.T) {
	p, _, sites, _ := wpPanel(t, auth.RoleDeveloper)
	if err := p.st.SetUserSites(context.Background(), p.u.ID, []string{sites[0].ID}); err != nil {
		t.Fatal(err)
	}
	if rec, m := p.do("GET", "/api/wordpress", nil); rec.Code != 200 || len(m["sites"].([]any)) != 1 {
		t.Fatal(rec.Code, m)
	}
	own, other := "/api/wordpress/"+sites[0].ID, "/api/wordpress/"+sites[1].ID
	if rec, _ := p.do("GET", own, nil); rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	for _, c := range [][3]any{
		{"GET", other, nil}, {"POST", other + "/check", map[string]any{}}, {"POST", other + "/change", map[string]any{"update_all": true}}, {"POST", other + "/login", map[string]any{}},
		{"POST", other + "/password", map[string]any{}},
		{"POST", "/api/wordpress/copy", map[string]any{"from": sites[1].ID, "to": sites[0].ID, "tables": []string{"users"}}},
		{"POST", "/api/wordpress/copy", map[string]any{"from": sites[0].ID, "to": sites[1].ID, "tables": []string{"users"}}},
	} {
		if rec, _ := p.do(c[0].(string), c[1].(string), c[2]); rec.Code != 404 {
			t.Errorf("%s %s: %d", c[0], c[1], rec.Code)
		}
	}
	if rec, _ := p.do("POST", "/api/wordpress/sets", map[string]any{"name": "x", "items": []spec.WPSetItem{{Kind: "plugin", Slug: "x"}}}); rec.Code != 403 {
		t.Errorf("a developer saved a set: %d", rec.Code)
	}
	// Signing in to a website and new passwords ask for the panel's password again.
	p.expireSudo()
	for _, what := range []string{"/login", "/password"} {
		if rec, _ := p.do("POST", own+what, map[string]any{}); rec.Code != 403 && rec.Code != 401 {
			t.Errorf("%s without the password: %d", what, rec.Code)
		}
	}
	v, _, sites, _ := wpPanel(t, auth.RoleViewer)
	for _, path := range []string{"", "/stats", "/sets", "/" + sites[0].ID} {
		if rec, _ := v.do("GET", "/api/wordpress"+path, nil); rec.Code != 403 {
			t.Errorf("a viewer opened %s: %d", path, rec.Code)
		}
	}
}

func TestWPUpdateOps(t *testing.T) {
	ops := wpUpdateOps(&protocol.WPInfo{New: "8", Plugins: []protocol.WPItem{{Name: "a.php", New: "2"}, {Name: "b.php"}}, Themes: []protocol.WPItem{{Name: "t", New: "3", NeedsPHP: "9"}}})
	if !slices.Equal(ops, []spec.WPOp{{Do: "update", Kind: "plugin", Name: "a.php"}, {Do: "update", Kind: "core"}}) {
		t.Fatal(ops)
	}
}
