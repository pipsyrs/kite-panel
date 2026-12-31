package agent

import (
	"bufio"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"strings"
	"time"

	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
)

// SiteStats summarises a website's access log for the monitoring tab.
type SiteStats struct {
	Since    int64        `json:"since"`
	Bucket   int64        `json:"bucket"`
	Series   []siteBucket `json:"series"`
	Requests int          `json:"requests"`
	Bytes    int64        `json:"bytes"`
	Visitors int          `json:"visitors"` // unique IPs
	Status   [6]int       `json:"status"`   // index = first digit (1xx–5xx)
	Paths    []wafCount   `json:"paths"`
	IPs      []wafCount   `json:"ips"`
	Referers []wafCount   `json:"referers"`
	Codes    []wafCount   `json:"codes"`
	Methods  []wafCount   `json:"methods"`
	Approx   bool         `json:"approx,omitempty"`
}

type siteBucket struct {
	T        int64 `json:"t"`
	Requests int   `json:"requests"`
	Bytes    int64 `json:"bytes"`
	Errors   int   `json:"errors"` // 5xx
}

var siteStatsRoot = spec.SiteLogRoot // tests point this elsewhere

// maxCountLines caps the lines one statistics request reads (the result is then approximate).
const maxCountLines = 2_000_000

type siteStatsReq struct {
	Domain string `json:"domain"`
	Hours  int    `json:"hours"`
}

func newSiteStats(hours int, now time.Time) *SiteStats {
	st := &SiteStats{Bucket: int64(hours) * 3600 / 24}
	st.Since = now.Unix() - int64(hours)*3600
	st.Since -= st.Since % st.Bucket
	for t := st.Since; t <= now.Unix(); t += st.Bucket {
		st.Series = append(st.Series, siteBucket{T: t})
	}
	return st
}

type siteAgg struct {
	paths, ips, refs, codes, methods map[string]int
}

func newSiteAgg() *siteAgg {
	return &siteAgg{map[string]int{}, map[string]int{}, map[string]int{}, map[string]int{}, map[string]int{}}
}

func (st *SiteStats) add(a *siteAgg, e LogEntry) {
	i := int((e.Time - st.Since) / st.Bucket)
	if i < 0 || i >= len(st.Series) {
		return
	}
	b := &st.Series[i]
	b.Requests++
	b.Bytes += e.Bytes
	if e.Status >= 500 {
		b.Errors++
	}
	st.Requests++
	st.Bytes += e.Bytes
	if d := e.Status / 100; d >= 1 && d <= 5 {
		st.Status[d]++
	}
	p, _, _ := strings.Cut(e.Path, "?")
	a.paths[p]++
	a.ips[e.IP]++
	a.codes[fmt.Sprint(e.Status)]++
	if e.Method != "" {
		a.methods[e.Method]++
	}
	if e.Referer != "" && e.Referer != "-" {
		a.refs[e.Referer]++
	}
}

func (st *SiteStats) finish(a *siteAgg) {
	st.Visitors = len(a.ips)
	st.Paths, st.IPs, st.Referers = top(a.paths, 15, false), top(a.ips, 15, geoDB.load()), top(a.refs, 10, false)
	st.Codes, st.Methods = top(a.codes, 12, false), top(a.methods, 8, false)
}

func computeSiteStats(domain string, hours int, now time.Time) *SiteStats {
	st := newSiteStats(hours, now)
	a := newSiteAgg()
	st.Approx = walkAccess(domain, st.Since, func(e LogEntry) { st.add(a, e) })
	st.finish(a)
	return st
}

// walkAccess hands a website's requests since a time to fn, from the current and the rotated
// logs, in no fixed order. It reports whether it stopped early because there were too many.
func walkAccess(domain string, since int64, fn func(LogEntry)) (approx bool) {
	lines := 0
	// each handles one line; newestFirst files stop at the first line older than the range.
	each := func(line []byte, newestFirst bool) (cont, older bool) {
		if lines++; lines > maxCountLines {
			approx = true
			return false, false
		}
		e, ok := parseAccess(string(line))
		if !ok {
			return true, false
		}
		if e.Time < since {
			return !newestFirst, true
		}
		fn(e)
		return true, false
	}
	base := siteStatsRoot + "/" + domain + "/access.log"
	reachedOld := false
	for _, name := range []string{base, base + ".1"} {
		_, _ = scanBack(name, 0, func(l []byte, _ int64) bool {
			cont, older := each(l, true)
			reachedOld = reachedOld || older
			return cont
		})
		if reachedOld || approx {
			break
		}
	}
	// Older days are gzip-compressed by logrotate (daily, delaycompress).
	for i := 2; !reachedOld && !approx && i <= 31; i++ {
		name := fmt.Sprintf("%s.%d.gz", base, i)
		fi, err := os.Stat(name)
		if err != nil || fi.ModTime().Unix() < since {
			break
		}
		scanGzip(name, func(l []byte) bool {
			cont, _ := each(l, false)
			return cont
		})
	}
	return approx
}

// scanGzip feeds the lines of a rotated log, oldest first.
func scanGzip(name string, fn func([]byte) bool) {
	f, err := os.Open(name)
	if err != nil {
		return
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		return
	}
	sc := bufio.NewScanner(io.LimitReader(zr, 4<<30))
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() && fn(sc.Bytes()) {
	}
}

// fakeSiteStats gives the dry-run UI plausible, clearly synthetic traffic.
func fakeSiteStats(domain string, hours int, now time.Time) *SiteStats {
	st := newSiteStats(hours, now)
	a := newSiteAgg()
	seed := uint64(len(domain)) * 977
	rng := rand.New(rand.NewPCG(seed, uint64(hours)))
	paths := []string{"/", "/", "/", "/blog", "/products", "/about", "/contact", "/assets/app.js", "/assets/app.css", "/favicon.ico", "/api/cart", "/wp-login.php", "/.env"}
	refs := []string{"https://www.google.com/", "https://www.bing.com/", "https://t.co/", "https://news.ycombinator.com/", "https://duckduckgo.com/"}
	ips := make([]string, 80)
	for i := range ips {
		ips[i] = fmt.Sprintf("%d.%d.%d.%d", 23+rng.IntN(180), rng.IntN(255), rng.IntN(255), 1+rng.IntN(250))
	}
	for i := range st.Series {
		n := 15 + rng.IntN(25) + int(30*float64(i%24)/24)
		if hours == 1 {
			n = 3 + rng.IntN(8)
		}
		for k := 0; k < n*max(1, hours/24); k++ {
			p := paths[rng.IntN(len(paths))]
			status := 200
			switch {
			case p == "/wp-login.php" || p == "/.env":
				status = 404
			case rng.IntN(40) == 0:
				status = 500 + rng.IntN(4)
			case rng.IntN(12) == 0:
				status = 304
			case rng.IntN(25) == 0:
				status = 301
			}
			e := LogEntry{Time: st.Series[i].T + int64(rng.IntN(int(st.Bucket))), IP: ips[min(int(rng.ExpFloat64()*12), len(ips)-1)],
				Method: []string{"GET", "GET", "GET", "GET", "POST", "HEAD"}[rng.IntN(6)], Path: p, Status: status, Bytes: int64(300 + rng.IntN(40000))}
			if rng.IntN(3) == 0 {
				e.Referer = refs[rng.IntN(len(refs))]
			}
			if e.Time > now.Unix() {
				e.Time = now.Unix()
			}
			st.add(a, e)
		}
	}
	st.finish(a)
	return st
}

func (r *RPC) siteStats(_ context.Context, req protocol.Request) (any, error) {
	var q siteStatsReq
	if err := params(req, &q); err != nil {
		return nil, err
	}
	d := spec.NormalizeDomain(q.Domain)
	if !spec.ValidDomain(d) {
		return nil, userErr("invalid website")
	}
	if q.Hours != 1 && q.Hours != 24 && q.Hours != 168 && q.Hours != 720 {
		q.Hours = 24
	}
	if r.DryRun {
		return fakeSiteStats(d, q.Hours, time.Now()), nil
	}
	return computeSiteStats(d, q.Hours, time.Now()), nil
}
