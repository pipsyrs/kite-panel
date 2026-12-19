package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kitepanel/kitepanel/internal/hub"
	"github.com/kitepanel/kitepanel/internal/store"
	"github.com/kitepanel/kitepanel/internal/updater"
)

func TestLatestReleaseCacheAndBroadcast(t *testing.T) {
	var calls atomic.Int32
	latest := "0.6.8"
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		v := latest
		w.Write([]byte(`[{"tag_name":"v` + v + `","body":"notes","assets":[{"name":"kitepanel_linux_amd64.tar.gz","browser_download_url":"x"},{"name":"kitepanel_linux_amd64.tar.gz.sig","browser_download_url":"y"},{"name":"kitepanel_linux_arm64.tar.gz","browser_download_url":"x"},{"name":"kitepanel_linux_arm64.tar.gz.sig","browser_download_url":"y"}]}]`))
	}))
	defer gh.Close()

	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	up := updater.New("o/r", "0.6.7")
	up.APIBase = gh.URL
	h := hub.New(st)
	s := &Server{store: st, hub: h, updater: up, version: "0.6.7", settings: newSettingsCache(st)}
	browser := &hub.Client{All: true, Send: make(chan []byte, 8)}
	h.AddClient(browser)
	ctx := context.Background()
	announcements := func() int {
		n := 0
		for {
			select {
			case b := <-browser.Send:
				if strings.Contains(string(b), `"update.available"`) {
					n++
				}
			default:
				return n
			}
		}
	}

	if rel, err := s.latestRelease(ctx, false); err != nil || rel.Version != "0.6.8" {
		t.Fatalf("first check: %v %v", rel, err)
	}
	s.latestRelease(ctx, false) // cached: no second request
	if calls.Load() != 1 {
		t.Fatalf("GitHub asked %d times, want 1", calls.Load())
	}
	s.latestRelease(ctx, true) // forced (the Check button and the 15-minute worker)
	if calls.Load() != 2 {
		t.Fatalf("forced check did not ask GitHub")
	}
	if n := announcements(); n != 1 {
		t.Fatalf("announced %d times, want once per version", n)
	}
	latest = "0.6.9"
	s.latestRelease(ctx, true)
	if n := announcements(); n != 1 {
		t.Fatalf("a newer release must be announced again, got %d", n)
	}

	// After the update the restarted panel runs the latest version: nothing is offered.
	up2 := updater.New("o/r", "0.6.9")
	up2.APIBase = gh.URL
	s2 := &Server{store: st, hub: h, updater: up2, version: "0.6.9", settings: s.settings}
	rel, _ := s2.latestRelease(ctx, false)
	if up2.Newer(rel.Version) {
		t.Fatal("an installed version is offered again")
	}
	if n := announcements(); n != 0 {
		t.Fatalf("announced an installed version")
	}
}

// A new release is found through the cheap address check, long before the API answer is old.
func TestPeekRelease(t *testing.T) {
	var api atomic.Int32
	latest := "0.6.7"
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/releases/latest") {
			http.Redirect(w, r, "/o/r/releases/tag/v"+latest, http.StatusFound)
			return
		}
		api.Add(1)
		w.Write([]byte(`[{"tag_name":"v` + latest + `","assets":[{"name":"kitepanel_linux_amd64.tar.gz","browser_download_url":"x"},{"name":"kitepanel_linux_amd64.tar.gz.sig","browser_download_url":"y"},{"name":"kitepanel_linux_arm64.tar.gz","browser_download_url":"x"},{"name":"kitepanel_linux_arm64.tar.gz.sig","browser_download_url":"y"}]}]`))
	}))
	defer gh.Close()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	up := updater.New("o/r", "0.6.7")
	up.APIBase, up.WebBase = gh.URL, gh.URL
	s := &Server{store: st, hub: hub.New(st), updater: up, version: "0.6.7", settings: newSettingsCache(st)}
	ctx := context.Background()
	s.peekRelease(ctx) // nothing known yet
	s.updates.checkedAt = time.Now().Add(-2*updatePeekEvery - time.Second)
	s.peekRelease(ctx) // same version: no API request
	if api.Load() != 1 {
		t.Fatalf("API asked %d times, want 1", api.Load())
	}
	latest = "0.6.8"
	s.peekRelease(ctx)
	if api.Load() != 2 || s.updates.rel.Version != "0.6.8" {
		t.Fatalf("new release not found: %d requests, %+v", api.Load(), s.updates.rel)
	}
}
