package store

import (
	"context"
	"testing"
	"time"
)

func TestWAFBansAndRanking(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx, now := context.Background(), time.Now().Unix()
	ban := WAFBan{IP: "203.0.113.7", Since: now - 60, Until: now + 600, Hits: 30, Site: "a.test", Rule: "sqli"}
	old := WAFBan{IP: "203.0.113.8", Since: now - 400*WAFDay, Until: now - 399*WAFDay, Site: "a.test"}
	for range 2 { // reported again every time the agent is asked
		if err := s.NoteWAFBans(ctx, []WAFBan{ban, old}); err != nil {
			t.Fatal(err)
		}
	}
	if l, n, err := s.ListWAFBans(ctx, "", 50, 0); err != nil || n != 1 || l[0].IP != ban.IP {
		t.Fatalf("%v %d %+v", err, n, l)
	}
	if _, n, _ := s.ListWAFBans(ctx, "%", 50, 0); n != 0 {
		t.Fatal("% is a wildcard")
	}
	if err := s.ReleaseWAFBan(ctx, ban.IP, now); err != nil {
		t.Fatal(err)
	}
	_ = s.NoteWAFBans(ctx, []WAFBan{ban}) // a late report does not undo the release
	if l, _, _ := s.ListWAFBans(ctx, "0.113.7", 50, 0); len(l) != 1 || l[0].Released != now {
		t.Fatalf("%+v", l)
	}

	for _, p := range []string{"/x?a=1", "/x?a=2", "/y"} {
		if _, err := s.DB.Exec(`INSERT INTO waf_events(site,t,ip,country,rule,method,path,status,ua,hits) VALUES('a.test',?,'203.0.113.7','ID','sqli','GET',?,403,'x',2)`, now, p); err != nil {
			t.Fatal(err)
		}
	}
	f := WAFEventFilter{Sites: []string{"a.test"}, Since: now - 100}
	if r, err := s.WAFRanking(ctx, f, "uri", 10); err != nil || len(r) != 2 || r[0].Key != "/x" || r[0].Count != 4 || r[0].Others != 1 {
		t.Fatalf("%v %+v", err, r)
	}
	if r, err := s.WAFRanking(ctx, f, "ip", 10); err != nil || len(r) != 1 || r[0].Count != 6 || r[0].Others != 2 || r[0].Country != "ID" {
		t.Fatalf("%v %+v", err, r)
	}
	f.Sites = []string{"b.test"}
	if r, _ := s.WAFRanking(ctx, f, "ip", 10); len(r) != 0 {
		t.Fatal("another website's requests are shown")
	}
	if n, err := s.ClearWAFEvents(ctx); err != nil || n != 3 {
		t.Fatalf("%v %d", err, n)
	}
}
