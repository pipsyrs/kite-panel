package agent

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
)

// The panel keeps WAF history in its database: the agent only hands over new log lines.

type wafCount struct {
	Key     string `json:"key"`
	Count   int    `json:"count"`
	Country string `json:"country,omitempty"`
}

func top(m map[string]int, n int, geo bool) []wafCount {
	out := make([]wafCount, 0, len(m))
	for k, v := range m {
		c := wafCount{Key: k, Count: v}
		if geo {
			c.Country = geoDB.country(k)
		}
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Count > out[j].Count || out[i].Count == out[j].Count && out[i].Key < out[j].Key
	})
	if len(out) > n {
		out = out[:n]
	}
	return out
}

// accessTime pulls the timestamp out of a combined log line without a full parse.
func accessTime(line []byte) int64 {
	i := bytes.IndexByte(line, '[')
	if i < 0 || len(line) < i+27 {
		return 0
	}
	t, err := time.Parse("02/Jan/2006:15:04:05 -0700", string(line[i+1:i+27]))
	if err != nil {
		return 0
	}
	return t.Unix()
}

// accessResult reads the status and body size that follow the request in a combined log line.
// nginx writes a quote inside the request as \x22, so the next quote always closes it.
func accessResult(line []byte) (status int, size int64) {
	i := bytes.IndexByte(line, '"')
	if i < 0 {
		return 0, 0
	}
	j := bytes.IndexByte(line[i+1:], '"')
	if j < 0 {
		return 0, 0
	}
	f := bytes.Fields(line[i+j+2:])
	if len(f) < 2 {
		return 0, 0
	}
	status, _ = strconv.Atoi(string(f[0]))
	size, _ = strconv.ParseInt(string(f[1]), 10, 64)
	return status, max(size, 0)
}

// perfLine reads "$msec $request_time".
func perfLine(line []byte) (t, ms int64, ok bool) {
	a, b, _ := strings.Cut(string(line), " ")
	at, err1 := strconv.ParseFloat(a, 64)
	took, err2 := strconv.ParseFloat(b, 64)
	return int64(at), int64(took * 1000), err1 == nil && err2 == nil && at > 0 && took >= 0
}

// Lines per chunk (vars: tests shrink them). Visitors choose how long a line is, so a chunk
// of events also stops at maxPageBytes.
var ingestWAFLines, ingestAccessLines = 5_000, 200_000

const (
	ingestMaxFile = 400 // rotated copies looked at (366 days of retention)
	ingestPathLen = 4096
	ingestUALen   = 1024
	ingestLineCap = 64 << 10 // longer lines are skipped, not split
)

var wafIngestRoot = spec.SiteLogRoot // tests point this elsewhere

func (r *RPC) wafIngest(_ context.Context, req protocol.Request) (any, error) {
	var q protocol.WAFIngestReq
	if err := params(req, &q); err != nil {
		return nil, err
	}
	if !spec.ValidDomain(q.Domain) || (q.Kind != "waf" && q.Kind != "access" && q.Kind != "perf") || q.File < 0 || q.File > ingestMaxFile || q.Skip < 0 || q.Offset < 0 {
		return nil, userErr("invalid request")
	}
	if r.DryRun {
		return fakeIngest(q, time.Now()), nil
	}
	return ingest(q)
}

func (r *RPC) wafBansList(_ context.Context, _ protocol.Request) (any, error) {
	bans := wafBans.list()
	if r.DryRun && len(bans) == 0 {
		bans = []WAFBan{{IP: "203.0.113.7", Since: time.Now().Truncate(time.Hour).Unix(), Rule: "scanner", Until: time.Now().Add(37 * time.Minute).Unix(), Hits: 212, Site: "example.com"}}
	}
	return map[string]any{"bans": bans, "geo": geoDB.load() || r.DryRun}, nil
}

// chunk gathers one answer: collapsed events or 5-minute request counts.
type chunk struct {
	out   *protocol.WAFIngest
	kind  string
	geo   bool
	index map[string]int
	size  int // encoded bytes of the events
}

func newChunk(kind string) *chunk {
	c := &chunk{out: &protocol.WAFIngest{}, kind: kind, geo: geoDB.load(), index: map[string]int{}}
	if kind != "waf" {
		c.out.Counts, c.out.Traffic = map[int64]int{}, map[int64]protocol.WAFTraffic{}
	}
	return c
}

// add takes one line; it returns false once the chunk is full.
func (c *chunk) add(line []byte) bool {
	c.take(line)
	return c.size < maxPageBytes
}

func (c *chunk) take(line []byte) {
	if c.kind == "access" {
		if t := accessTime(line); t > 0 {
			t -= t % protocol.WAFIngestBucket
			c.out.Counts[t]++
			tr := c.out.Traffic[t]
			status, size := accessResult(line)
			tr.Bytes += size
			switch status / 100 {
			case 2:
				tr.S2++
			case 3:
				tr.S3++
			case 4:
				tr.S4++
			case 5:
				tr.S5++
			}
			c.out.Traffic[t] = tr
		}
		return
	}
	if c.kind == "perf" {
		if t, ms, ok := perfLine(line); ok {
			t -= t % protocol.WAFIngestBucket
			tr := c.out.Traffic[t]
			tr.Millis += ms
			tr.Samples++
			c.out.Traffic[t] = tr
		}
		return
	}
	e := parseWAFLine(line)
	if e.Time == 0 || e.IP == "" {
		return
	}
	path, ua := truncStr(e.Path, ingestPathLen), truncStr(e.UA, ingestUALen)
	key := fmt.Sprint(e.Time/60, "\x00", e.IP, "\x00", e.Result, "\x00", e.Method, "\x00", path)
	if i, ok := c.index[key]; ok {
		c.out.Events[i].Hits++
		return
	}
	ev := protocol.WAFIngestEvent{T: e.Time, IP: e.IP, Rule: e.Result, RuleID: e.Rule, Method: e.Method, Path: path, Status: e.Status, UA: ua, Hits: 1}
	if c.geo {
		ev.Country = geoDB.country(e.IP)
	}
	c.index[key] = len(c.out.Events)
	c.out.Events = append(c.out.Events, ev)
	c.size += jsonSize(ev)
}

func truncStr(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

func ingest(q protocol.WAFIngestReq) (*protocol.WAFIngest, error) {
	base := wafIngestRoot + "/" + q.Domain + "/" + q.Kind + ".log"
	limit := ingestWAFLines
	if q.Kind != "waf" {
		limit = ingestAccessLines
	}
	c := newChunk(q.Kind)
	if q.File > 0 {
		return c.out, c.history(base, q, limit)
	}
	return c.out, c.follow(base, q, limit)
}

// follow reads the live file from the panel's position; after a rotation it first finishes
// the old file (now .1, same inode), then starts the new one.
func (c *chunk) follow(base string, q protocol.WAFIngestReq, limit int) error {
	cur, err := os.Stat(base)
	if err != nil {
		return nil // no log yet: Exists stays false
	}
	c.out.Exists = true
	ino, off := inodeOf(cur), q.Offset
	if q.Inode != 0 && q.Inode != ino {
		if old, err := os.Stat(base + ".1"); err == nil && inodeOf(old) == q.Inode {
			end, n, eof, err := readNewLines(base+".1", q.Offset, limit, c.add)
			if err != nil {
				return err
			}
			if !eof {
				c.out.Inode, c.out.Offset, c.out.More = q.Inode, end, true
				return nil
			}
			limit -= n
		} else {
			c.out.Gap = true
		}
		off = 0
	} else if q.Inode == 0 {
		off = 0
	}
	if off > cur.Size() { // truncated in place
		off, c.out.Gap = 0, true
	}
	end, _, eof, err := readNewLines(base, off, max(limit, 1), c.add)
	if err != nil {
		return err
	}
	c.out.Inode, c.out.Offset, c.out.More = ino, end, !eof
	return nil
}

// history reads one rotated copy for the first import; Inode lets the panel notice a rotation mid-import.
func (c *chunk) history(base string, q protocol.WAFIngestReq, limit int) error {
	name := base + ".1"
	if q.File > 1 {
		name = fmt.Sprintf("%s.%d.gz", base, q.File)
	}
	f, err := os.Open(name)
	if err != nil {
		return nil
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		return nil
	}
	c.out.Exists, c.out.Inode = true, inodeOf(fi)
	if q.Inode != 0 && q.Inode != c.out.Inode {
		return nil // rotated since the last page: the panel looks one number further
	}
	var rd io.Reader = f
	if q.File > 1 {
		zr, err := gzip.NewReader(f)
		if err != nil {
			return nil
		}
		rd = io.LimitReader(zr, 8<<30)
	}
	br := bufio.NewReaderSize(rd, ingestLineCap)
	n := 0
	for {
		line, ok, err := nextLine(br)
		if err != nil {
			break
		}
		if n++; n <= q.Skip {
			continue
		}
		more := !ok || c.add(line)
		if !more || n-q.Skip >= limit {
			c.out.Lines, c.out.More = n, true
			return nil
		}
	}
	c.out.Lines = n
	return nil
}

// readNewLines feeds complete lines from off on until fn returns false; a line still being written is left for next time.
func readNewLines(name string, off int64, limit int, fn func([]byte) bool) (end int64, n int, eof bool, err error) {
	f, err := os.Open(name)
	if err != nil {
		return off, 0, true, nil
	}
	defer f.Close()
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		return off, 0, true, err
	}
	br := bufio.NewReaderSize(f, ingestLineCap)
	end = off
	for n < limit {
		line, ok, size, err := nextLineSized(br)
		if err != nil {
			return end, n, true, nil // EOF or a partial last line
		}
		end += int64(size)
		n++
		if ok && !fn(line) {
			break
		}
	}
	_, err = br.Peek(1)
	return end, n, err != nil, nil
}

func nextLine(br *bufio.Reader) ([]byte, bool, error) {
	l, ok, _, err := nextLineSized(br)
	return l, ok, err
}

// nextLineSized returns one newline-terminated line; ok is false for an over-long one (skipped).
func nextLineSized(br *bufio.Reader) (line []byte, ok bool, size int, err error) {
	line, err = br.ReadSlice('\n')
	size = len(line)
	if errors.Is(err, bufio.ErrBufferFull) {
		for errors.Is(err, bufio.ErrBufferFull) {
			var more []byte
			more, err = br.ReadSlice('\n')
			size += len(more)
		}
		if err != nil {
			return nil, false, size, err
		}
		return nil, false, size, nil
	}
	if err != nil {
		return nil, false, size, err // no newline yet
	}
	return bytes.TrimRight(line, "\r\n"), true, size, nil
}

func inodeOf(fi os.FileInfo) uint64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return st.Ino
	}
	return 0
}

// fakeIngest gives the dry-run UI a month of clearly synthetic history, once per website and log.
func fakeIngest(q protocol.WAFIngestReq, now time.Time) *protocol.WAFIngest {
	if q.File > 0 {
		return &protocol.WAFIngest{} // no rotated copies to import
	}
	out := &protocol.WAFIngest{Exists: true, Inode: 1}
	if q.Inode != 0 {
		out.Offset = q.Offset
		return out
	}
	rng := rand.New(rand.NewPCG(uint64(len(q.Domain)), 7))
	start := now.Unix() - 30*86400
	start -= start % protocol.WAFIngestBucket
	if q.Kind != "waf" {
		out.Counts, out.Traffic = map[int64]int{}, map[int64]protocol.WAFTraffic{}
		for t := start; t <= now.Unix(); t += protocol.WAFIngestBucket {
			n := 20 + rng.IntN(40)
			if q.Kind == "perf" {
				out.Traffic[t] = protocol.WAFTraffic{Millis: int64(n * (60 + rng.IntN(80)) / 10), Samples: n / 10}
				continue
			}
			out.Counts[t] = n
			out.Traffic[t] = protocol.WAFTraffic{Bytes: int64(n) * 18_000, S2: n * 8 / 10, S3: n / 10, S4: n - n*8/10 - n/10}
		}
		return out
	}
	rules := []string{"sqli", "xss", "scanner", "scanner", "bad-ua", "cc", "cc", "traversal", "region", "blacklist", "custom"}
	ccs := []string{"CN", "US", "RU", "DE", "NL", "BR", "IN", "VN", "ID", "FR"}
	paths := map[string]string{"sqli": "/products?id=1%20UNION%20SELECT%20password%20FROM%20users", "xss": "/search?q=%3Cscript%3Ealert(1)%3C/script%3E",
		"scanner": "/.env", "bad-ua": "/", "cc": "/api/login", "traversal": "/download?file=../../etc/passwd", "region": "/", "blacklist": "/wp-login.php", "custom": "/xmlrpc.php"}
	for i := 0; i < 2000; i++ {
		rule := rules[rng.IntN(len(rules))]
		p := int(rng.ExpFloat64() * 8)
		status := 403
		if rule == "cc" {
			status = 429
		}
		out.Events = append(out.Events, protocol.WAFIngestEvent{T: start + rng.Int64N(now.Unix()-start), IP: fmt.Sprintf("203.0.113.%d", 1+p%250), Country: ccs[p%len(ccs)],
			Rule: rule, Method: "GET", Path: paths[rule], Status: status, UA: "Mozilla/5.0 (dry-run)", Hits: 1 + rng.IntN(3)})
	}
	return out
}
