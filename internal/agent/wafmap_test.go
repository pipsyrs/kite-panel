package agent

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
)

func resetFeed() { wafFeed = &wafLiveFeed{} }

func TestWAFLiveFeedFromWatcher(t *testing.T) {
	resetFeed()
	defer resetFeed()
	dir := t.TempDir()
	os.MkdirAll(dir+"/a.test", 0o755)
	old := wafLogRoot
	wafLogRoot = dir
	defer func() { wafLogRoot = old }()
	w := &wafBanner{offsets: map[string]int64{}, hits: map[string][]int64{}, bans: map[string]WAFBan{}}
	w.configure(spec.WAFConfig{Sites: []spec.WAFSite{{ID: tid(1), Domain: "a.test", Enabled: true}},
		AutoBan: spec.WAFAutoBan{Enabled: true, Threshold: 3, Minutes: 10}})
	path := dir + "/a.test/waf.log"
	w.offsets[path] = 0
	now := time.Now()
	line := func(ip, u, r string) string {
		return fmt.Sprintf(`{"t":%d.5,"ip":"%s","host":"a.test","m":"GET","u":"%s","s":403,"r":"%s","ua":"x"}`+"\n", now.Unix(), ip, u, r)
	}
	var b strings.Builder
	b.WriteString(line("203.0.113.9", "/.env", "scanner"))
	for i := range 5 { // the server itself (health checks, local tools) must never be banned
		b.WriteString(line("127.0.0.1", "/?id="+fmt.Sprint(i), "sqli"))
	}
	os.WriteFile(path, []byte(b.String()), 0o644)
	if w.tick(now) {
		t.Fatalf("loopback was banned: %+v", w.list())
	}
	batch, ok := wafFeed.drain(now)
	if !ok || len(batch.Events) != 6 {
		t.Fatalf("batch %+v", batch)
	}
	if e := batch.Events[0]; e.IP != "203.0.113.9" || e.Site != "a.test" || e.Rule != "scanner" {
		t.Errorf("first %+v", e)
	}
	if _, ok := wafFeed.drain(now); ok {
		t.Error("drain did not empty the feed")
	}
}

func TestWAFLiveFeedCapAndAge(t *testing.T) {
	f := &wafLiveFeed{}
	now := time.Now()
	f.push(protocol.WAFLiveEvent{T: now.Unix() - 60, IP: "old"})
	for range protocol.MaxWAFLive + 5 {
		if f.room() {
			f.push(protocol.WAFLiveEvent{T: now.Unix(), IP: "x"})
		}
	}
	b, ok := f.drain(now)
	if !ok || len(b.Events) != protocol.MaxWAFLive-1 || b.Dropped != 6 {
		t.Fatalf("events %d dropped %d", len(b.Events), b.Dropped)
	}
	for _, e := range b.Events {
		if e.IP == "old" {
			t.Fatal("stale event sent")
		}
	}
}

func TestGeoReservedIsUnknown(t *testing.T) {
	old := geoDB
	defer func() { geoDB = old }()
	geoDB = &geoIndex{loaded: true}
	_, _ = parseGeo([]byte("5.0.0.0,5.255.255.255,DE\n127.0.0.0,127.255.255.255,ZZ\n2001:db8::,2001:db8:0:ffff:ffff:ffff:ffff:ffff,FR\n"), geoDB.add)
	for ip, want := range map[string]string{"5.9.10.11": "DE", "5.0.0.0": "DE", "5.255.255.255": "DE", "::ffff:5.1.1.1": "DE", "4.255.255.255": "", "6.0.0.0": "",
		"2001:db8::1": "FR", "2001:db8:0:ffff:ffff:ffff:ffff:ffff": "FR", "2001:db8:1::": "", "::1": ""} {
		if cc := geoDB.country(ip); cc != want {
			t.Errorf("%s → %q, want %q", ip, cc, want)
		}
	}
	if cc := geoDB.country("127.0.0.1"); cc != "" {
		t.Errorf("reserved range → %q, want none", cc)
	}
}
