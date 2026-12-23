package api

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/kitepanel/kitepanel/internal/spec"
	"github.com/kitepanel/kitepanel/internal/store"
)

func TestWAFResyncAndForget(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s := &Server{store: st, version: "0.9.1"}
	ctx := context.Background()
	synced := func() string { kv, _ := st.Settings(ctx); return kv[wafSyncedKey] }

	// WAF never set up: nothing to send, marked done for this version.
	s.resyncWAF(ctx)
	if synced() != "0.9.1/" {
		t.Fatalf("unused WAF not marked synced: %q", synced())
	}

	// Set up but no agent online: not marked, so the next connect retries.
	_ = st.SetSettings(ctx, map[string]string{wafSyncedKey: "", wafSettingKey: `{"sites":{"a":{"enabled":true,"mode":"block"},"b":{"enabled":true,"mode":"log"}}}`})
	s.resyncWAF(ctx)
	if synced() != "" {
		t.Fatalf("marked synced without an agent: %q", synced())
	}

	// A deleted website leaves the stored settings even if the sync cannot run yet.
	s.forgetWAFSite(ctx, "a")
	w, err := s.loadWAF(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := w.Sites["a"]; ok || len(w.Sites) != 1 {
		t.Fatalf("sites after forget: %+v", w.Sites)
	}
	s.forgetWAFSite(ctx, "missing") // no-op
}

// Settings of 0.35 become rules with the same effect, and the same ones each time they are read.
func TestWAFUpgrade(t *testing.T) {
	a, b := "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	raw := `{"sites":{"` + a + `":{"enabled":true,"mode":"block","sqli":true,"region":true,"cc":{"rate":20,"burst":40},"rules":[{"field":"uri","pattern":"/xmlrpc.php"},{"field":"ua","pattern":"EvilBot*","note":"bad bot"}]},
		"` + b + `":{"enabled":true,"mode":"log"}},"blacklist":["1.2.3.4"],"whitelist":["10.0.0.0/8"],"countries":["CN","RU"],"auto_ban":{"enabled":true,"threshold":30,"minutes":60}}`
	w, err := parseWAF(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(w.Regions) != 1 || !w.Regions[0].Enabled || w.Regions[0].Mode != "block" || !slices.Equal(w.Regions[0].Sites, []string{a}) || !slices.Equal(w.Regions[0].Countries, []string{"CN", "RU"}) {
		t.Fatalf("regions %+v", w.Regions)
	}
	if len(w.Custom) != 2 || w.Custom[0].Conds[0] != (spec.WAFCond{Field: "url", Op: "contains", Value: "/xmlrpc.php"}) || w.Custom[1].Conds[0].Field != "ua" || w.Custom[1].Name != "bad bot" || !slices.Equal(w.Custom[1].Sites, []string{a}) {
		t.Fatalf("rules %+v", w.Custom)
	}
	if !slices.Equal(w.Blacklist, []string{"1.2.3.4"}) || !w.AutoBan.Enabled || !w.Sites[a].SQLi || w.Sites[a].RCE {
		t.Fatalf("kept settings %+v", w)
	}
	again, _ := parseWAF(raw)
	if !reflect.DeepEqual(w, again) {
		t.Fatal("reading twice gives different rules")
	}
	saved, _ := json.Marshal(w)
	if back, _ := parseWAF(string(saved)); !reflect.DeepEqual(w, back) {
		t.Fatal("the upgraded settings change when saved and read")
	}
	// Countries no website used must not suddenly block everywhere.
	w, _ = parseWAF(`{"sites":{"` + b + `":{"enabled":true,"mode":"block"}},"countries":["US"]}`)
	if len(w.Regions) != 1 || w.Regions[0].Enabled {
		t.Fatalf("unused countries %+v", w.Regions)
	}
}

// A rule for a deleted website must not turn into one for every website.
func TestWAFForgetRules(t *testing.T) {
	w, _ := parseWAF("")
	w.Regions = []spec.WAFRegion{{ID: "aaaa", Sites: []string{"x"}}, {ID: "bbbb", Sites: []string{"x", "y"}}, {ID: "cccc"}}
	w.Limits = []spec.WAFLimit{{ID: "dddd", Sites: []string{"x"}}}
	w.Custom = []spec.WAFCustom{{ID: "eeee", Sites: []string{"y"}}}
	if !w.forget("x") || len(w.Regions) != 2 || !slices.Equal(w.Regions[0].Sites, []string{"y"}) || len(w.Regions[1].Sites) != 0 || len(w.Limits) != 0 || len(w.Custom) != 1 {
		t.Fatalf("%+v %+v %+v", w.Regions, w.Limits, w.Custom)
	}
	if w.forget("x") {
		t.Fatal("changed twice")
	}
}

func TestWAFPatch(t *testing.T) {
	w, _ := parseWAF("")
	bl, off := []string{" 1.2.3.4 ", "1.2.3.4", "5.6.7.0-5.6.7.9"}, false
	if _, err := (wafPatch{Enabled: &off, Blacklist: &bl, Notes: map[string]string{"blacklist|1.2.3.4": "scanner", "blacklist|9.9.9.9": "gone"}}).apply(w); err != nil {
		t.Fatal(err)
	}
	if !w.Off || len(w.Blacklist) != 2 || len(w.Notes) != 1 || w.Notes["blacklist|1.2.3.4"] != "scanner" {
		t.Fatalf("%+v", w)
	}
	if !ownAddressBlocked("5.6.7.3", w) || ownAddressBlocked("5.6.7.10", w) {
		t.Fatal("own address inside a range not noticed")
	}
	white := []string{"5.6.7.3"}
	if _, err := (wafPatch{Whitelist: &white}).apply(w); err != nil || ownAddressBlocked("5.6.7.3", w) || !w.Off || len(w.Blacklist) != 2 {
		t.Fatal("a patch changed something else")
	}
}

func TestWAFMoveSites(t *testing.T) {
	w, _ := parseWAF(`{"sites":{"old1":{"enabled":true},"old2":{"enabled":true}}}`)
	w.Custom = []spec.WAFCustom{{ID: "aaaa", Sites: []string{"old1"}}, {ID: "bbbb", Sites: []string{"old2"}}, {ID: "cccc", Sites: []string{"old1", "ghost"}}}
	w.moveSites(func(id string) string { return map[string]string{"old1": "new1"}[id] })
	if len(w.Sites) != 1 || !w.Sites["new1"].Enabled || len(w.Custom) != 2 || !slices.Equal(w.Custom[1].Sites, []string{"new1"}) {
		t.Fatalf("%+v %+v", w.Sites, w.Custom)
	}
}

func TestGeoDue(t *testing.T) {
	at := func(s string) time.Time { v, _ := time.Parse("2006-01-02", s); return v }
	cases := []struct {
		updated, now string
		due          bool
	}{
		{"", "2026-12-10", true},            // never downloaded
		{"2026-12-02", "2026-12-28", false}, // this month's
		{"2026-11-20", "2026-12-02", false}, // new month, file may not be out yet
		{"2026-11-20", "2026-12-03", true},  // new month's file is out
		{"2026-10-01", "2026-12-01", true},  // over 40 days old
	}
	for _, c := range cases {
		var u int64
		if c.updated != "" {
			u = at(c.updated).Unix()
		}
		if got := geoDue(u, at(c.now)); got != c.due {
			t.Errorf("updated %s, now %s: due=%v", c.updated, c.now, got)
		}
	}
}
