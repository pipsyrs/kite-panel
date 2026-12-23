package agent

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/netip"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// --- GeoIP (DB-IP Lite, CC BY 4.0) ---

func geoPath() string {
	if fsSandbox != "" {
		return strings.TrimSuffix(fsSandbox, "/") + geoCSV
	}
	return geoCSV
}

func (e *Executor) geoUpdate(ctx context.Context) error {
	if e.DryRun {
		e.Log("[dry-run] writing a small sample country database")
		_ = os.MkdirAll(filepath.Dir(geoPath()), 0o755)
		if err := os.WriteFile(geoPath(), []byte(sampleGeo), 0o644); err != nil {
			return err
		}
		geoDB.reset()
		return nil
	}
	var data []byte
	var err error
	now := time.Now().UTC()
	for _, t := range []time.Time{now, now.AddDate(0, -1, 0)} {
		url := "https://download.db-ip.com/free/dbip-country-lite-" + t.Format("2006-01") + ".csv.gz"
		e.Log("download " + url)
		if data, err = e.fetch(ctx, url, 64<<20); err == nil {
			break
		}
	}
	if err != nil {
		return fmt.Errorf("download failed: %w", err)
	}
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return errors.New("download is not gzip")
	}
	raw, err := io.ReadAll(io.LimitReader(zr, 256<<20))
	if err != nil {
		return err
	}
	n, err := parseGeo(raw, nil)
	if err != nil || n < 100000 {
		return errors.New("the country database looks incomplete; kept the old one")
	}
	if err := e.writeFile(geoCSV, raw, 0o644); err != nil {
		return err
	}
	geoDB.reset()
	e.Log(fmt.Sprintf("country database updated: %d ranges", n))
	return nil
}

type geoRange struct {
	start, end netip.Addr
	cc         string
}

// parseGeo reads "start,end,CC" lines; fn (if set) receives each range.
func parseGeo(raw []byte, fn func(geoRange)) (int, error) {
	r := csv.NewReader(bytes.NewReader(raw))
	r.FieldsPerRecord = 3
	r.ReuseRecord = true
	n := 0
	for {
		rec, err := r.Read()
		if errors.Is(err, io.EOF) {
			return n, nil
		}
		if err != nil {
			return n, err
		}
		a, err1 := netip.ParseAddr(rec[0])
		b, err2 := netip.ParseAddr(rec[1])
		if err1 != nil || err2 != nil || a.Is4() != b.Is4() || len(rec[2]) != 2 {
			continue
		}
		n++
		if fn != nil {
			fn(geoRange{a, b, rec[2]})
		}
	}
}

var geoDB = &geoIndex{}

type geoIndex struct {
	sync.Mutex
	loaded bool
	ranges []geoRange // sorted by start
}

func (g *geoIndex) reset() {
	g.Lock()
	g.loaded, g.ranges = false, nil
	g.Unlock()
}

func (g *geoIndex) load() bool {
	g.Lock()
	defer g.Unlock()
	if g.loaded {
		return len(g.ranges) > 0
	}
	g.loaded = true
	raw, err := os.ReadFile(geoPath())
	if err != nil {
		return false
	}
	// ~700k ranges: size the slice once and share the country strings, then hand the
	// parsing garbage back to the OS (the live attack map keeps this index loaded).
	g.ranges = make([]geoRange, 0, bytes.Count(raw, []byte{'\n'})+1)
	codes := map[string]string{}
	_, _ = parseGeo(raw, func(r geoRange) {
		cc, ok := codes[r.cc]
		if !ok {
			cc = strings.Clone(r.cc)
			codes[cc] = cc
		}
		r.cc = cc
		g.ranges = append(g.ranges, r)
	})
	sort.Slice(g.ranges, func(i, j int) bool { return g.ranges[i].start.Less(g.ranges[j].start) })
	debug.FreeOSMemory()
	return len(g.ranges) > 0
}

func (g *geoIndex) country(ip string) string {
	a, err := netip.ParseAddr(ip)
	if err != nil || !g.load() {
		return ""
	}
	a = a.Unmap()
	i := sort.Search(len(g.ranges), func(i int) bool { return a.Less(g.ranges[i].start) }) - 1
	if i >= 0 && !g.ranges[i].end.Less(a) && g.ranges[i].cc != "ZZ" { // ZZ: reserved and private ranges
		return g.ranges[i].cc
	}
	return ""
}

// Addresses without a country: never "another country" for a rule that allows only some.
var geoPrivate = []string{"127.0.0.0/8", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "100.64.0.0/10", "169.254.0.0/16", "::1/128", "fc00::/7", "fe80::/10"}

// geoBlockConf maps the wanted countries' addresses to their code, every other public address to "--"
// and unknown ones to "". Without a database everything is unknown, so no rule applies.
func geoBlockConf(countries []string) (string, error) {
	const none = "default \"\";\n"
	if len(countries) == 0 {
		return none, nil
	}
	if !geoDB.load() {
		return none, errors.New("no country database yet: update it from the WAF page")
	}
	geoDB.Lock()
	defer geoDB.Unlock()
	var b strings.Builder
	b.WriteString("default \"--\";\n")
	for _, p := range geoPrivate {
		b.WriteString(p + " \"\";\n")
	}
	for _, r := range geoDB.ranges {
		if slices.Contains(countries, r.cc) {
			for _, p := range rangePrefixes(r.start, r.end) {
				fmt.Fprintf(&b, "%s %s;\n", p, r.cc)
			}
		}
	}
	return b.String(), nil
}

// rangePrefixes splits an inclusive address range into CIDR prefixes.
func rangePrefixes(a, b netip.Addr) []netip.Prefix {
	bits := a.BitLen()
	start := new(big.Int).SetBytes(a.AsSlice())
	end := new(big.Int).SetBytes(b.AsSlice())
	one := big.NewInt(1)
	var out []netip.Prefix
	for start.Cmp(end) <= 0 && len(out) < 256 {
		size := 0
		if start.Sign() == 0 {
			size = bits
		} else {
			size = int(start.TrailingZeroBits())
		}
		span := new(big.Int).Sub(end, start)
		span.Add(span, one)
		for size > 0 && new(big.Int).Lsh(one, uint(size)).Cmp(span) > 0 {
			size--
		}
		buf := make([]byte, bits/8)
		start.FillBytes(buf)
		addr, _ := netip.AddrFromSlice(buf)
		out = append(out, netip.PrefixFrom(addr, bits-size))
		start.Add(start, new(big.Int).Lsh(one, uint(size)))
	}
	return out
}
