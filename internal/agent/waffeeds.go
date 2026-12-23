package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"slices"
	"strings"
	"time"
)

// Public blocklists: only downloaded, when the owner turns one on. Nothing about this server or
// its visitors is sent anywhere.

type feedSource struct {
	name  string
	urls  []string
	parse func([]byte) []netip.Prefix
}

var feedSources = []feedSource{
	{"spamhaus", []string{"https://www.spamhaus.org/drop/drop_v4.json", "https://www.spamhaus.org/drop/drop_v6.json"}, parseDrop},
	{"blocklist-de", []string{"https://lists.blocklist.de/lists/all.txt"}, parseIPLines},
}

const feedMaxAge = 24 * time.Hour

func feedsConf() string { return wafDir + "/feeds.conf" }

// feedPrefix keeps public ranges of a sane size: a broken list must not block half the internet.
func feedPrefix(s string) (netip.Prefix, bool) {
	p, err := netip.ParsePrefix(s)
	if err != nil {
		a, err := netip.ParseAddr(s)
		if err != nil || a.Zone() != "" {
			return p, false
		}
		p = netip.PrefixFrom(a, a.BitLen())
	}
	p = p.Masked()
	a := p.Addr()
	ok := a.IsGlobalUnicast() && !a.IsPrivate() && (a.Is4() && p.Bits() >= 8 || a.Is6() && !a.Is4In6() && p.Bits() >= 19)
	return p, ok
}

// parseDrop reads Spamhaus DROP: one {"cidr": …} object per line.
func parseDrop(raw []byte) []netip.Prefix {
	var out []netip.Prefix
	for l := range strings.Lines(string(raw)) {
		var x struct {
			CIDR string `json:"cidr"`
		}
		if json.Unmarshal([]byte(l), &x) == nil && x.CIDR != "" {
			if p, ok := feedPrefix(x.CIDR); ok {
				out = append(out, p)
			}
		}
	}
	return out
}

func parseIPLines(raw []byte) []netip.Prefix {
	var out []netip.Prefix
	for l := range strings.Lines(string(raw)) {
		if p, ok := feedPrefix(strings.TrimSpace(l)); ok {
			out = append(out, p)
		}
	}
	return out
}

func renderFeeds(sections map[string][]netip.Prefix) string {
	var b strings.Builder
	seen := map[netip.Prefix]bool{}
	for _, src := range feedSources {
		if len(sections[src.name]) == 0 {
			continue
		}
		b.WriteString("# " + src.name + "\n")
		for _, p := range sections[src.name] {
			if !seen[p] {
				seen[p] = true
				b.WriteString(p.String() + " 1;\n")
			}
		}
	}
	return b.String()
}

// buildFeeds returns the file for the wanted lists. A list that cannot be downloaded keeps its
// saved ranges; reload = false only fetches lists that are not saved yet.
func buildFeeds(ctx context.Context, want []string, old string, reload bool, get func(context.Context, string, int64) ([]byte, error)) (string, error) {
	saved, sections := goodBotSections(old), map[string][]netip.Prefix{}
	var failed error
	for _, src := range feedSources {
		if !slices.Contains(want, src.name) {
			continue
		}
		sections[src.name] = saved[src.name]
		if !reload && len(saved[src.name]) > 0 {
			continue
		}
		var got []netip.Prefix
		var err error
		for _, u := range src.urls {
			var raw []byte
			if raw, err = get(ctx, u, 16<<20); err != nil {
				break
			}
			got = append(got, src.parse(raw)...)
		}
		if err == nil && len(got) == 0 {
			err = errors.New("empty list")
		}
		if err != nil {
			failed = errors.Join(failed, fmt.Errorf("%s: %w", src.name, err))
			continue
		}
		sections[src.name] = got
	}
	return renderFeeds(sections), failed
}

func (e *Executor) feedsFile(ctx context.Context, want []string) string {
	if len(want) == 0 {
		return ""
	}
	if e.DryRun {
		return "# " + want[0] + "\n198.51.100.0/24 1;\n"
	}
	old, _ := os.ReadFile(feedsConf())
	body, err := buildFeeds(ctx, want, string(old), false, fetchURL)
	if err != nil {
		e.Log("blocklist not downloaded (" + err.Error() + "); trying again tomorrow")
	}
	e.Log(fmt.Sprintf("public blocklists: %d ranges", len(readGoodBotsString(body))))
	return body
}

// refreshFeeds renews the lists once a day.
func (w *wafBanner) refreshFeeds(ctx context.Context) {
	w.Lock()
	want := slices.Clone(w.cfg.Feeds)
	active := len(w.cfg.Sites) > 0
	w.Unlock()
	fi, err := os.Stat(feedsConf())
	if len(want) == 0 || !active || err != nil || time.Since(fi.ModTime()) < feedMaxAge {
		return
	}
	old, _ := os.ReadFile(feedsConf())
	body, _ := buildFeeds(ctx, want, string(old), true, fetchURL)
	if body == string(old) {
		now := time.Now()
		_ = os.Chtimes(feedsConf(), now, now)
		return
	}
	w.swap(ctx, feedsConf(), old, []byte(body))
}

// swap installs a geo include and reloads nginx, keeping the old file if nginx rejects it.
func (w *wafBanner) swap(ctx context.Context, path string, old, body []byte) bool {
	if os.WriteFile(path, body, 0o644) != nil {
		return false
	}
	if _, err := output(ctx, "nginx", "-t"); err != nil {
		_ = os.WriteFile(path, old, 0o644)
		return false
	}
	_, _ = output(ctx, "systemctl", "reload", "nginx")
	return true
}
