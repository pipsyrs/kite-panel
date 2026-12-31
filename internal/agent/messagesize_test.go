package agent

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
)

func checkSize(t *testing.T, v any) {
	t.Helper()
	raw, _ := json.Marshal(v)
	b, err := protocol.Encode(protocol.TypeResponse, "r1", protocol.Response{Data: raw})
	if err != nil || len(b) > protocol.MaxMessage {
		t.Fatalf("the answer has %d bytes (%v), above the limit", len(b), err)
	}
}

// longWAFLog is what a visitor sending long blocked requests leaves behind.
func longWAFLog(lines int) string {
	var b strings.Builder
	for i := range lines {
		fmt.Fprintf(&b, `{"t":%d.5,"ip":"203.0.113.7","host":"a.test","m":"GET","u":"/%d%s","s":403,"r":"xss","ua":"%s"}`+"\n",
			1_700_000_000+i, i, strings.Repeat("<", 4000), strings.Repeat("<", 2000))
	}
	return b.String()
}

// Every line must reach the panel, in answers that the controller can read.
func TestWAFIngestStaysBelowMessageLimit(t *testing.T) {
	wafIngestRoot = t.TempDir()
	defer func() { wafIngestRoot = spec.SiteLogRoot }()
	dir := filepath.Join(wafIngestRoot, "a.test")
	_ = os.MkdirAll(dir, 0o755)
	const lines = 3000
	for _, name := range []string{"waf.log", "waf.log.1"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(longWAFLog(lines)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	q := protocol.WAFIngestReq{Domain: "a.test", Kind: "waf"}
	got := 0
	for range 100 {
		out, err := ingest(q)
		if err != nil {
			t.Fatal(err)
		}
		checkSize(t, out)
		got += len(out.Events)
		q.Inode, q.Offset = out.Inode, out.Offset
		if !out.More {
			break
		}
	}
	if got != lines {
		t.Fatalf("followed %d of %d lines", got, lines)
	}
	q, got = protocol.WAFIngestReq{Domain: "a.test", Kind: "waf", File: 1}, 0
	for range 100 {
		out, err := ingest(q)
		if err != nil {
			t.Fatal(err)
		}
		checkSize(t, out)
		got += len(out.Events)
		q.Skip = out.Lines
		if !out.More {
			break
		}
	}
	if got != lines {
		t.Fatalf("imported %d of %d lines", got, lines)
	}
}

func TestLogPageStaysBelowMessageLimit(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x.log")
	const lines = 2000
	if err := os.WriteFile(p, []byte(strings.Repeat(strings.Repeat("<", 4000)+"\n", lines)), 0o644); err != nil {
		t.Fatal(err)
	}
	q, got := LogQuery{Limit: maxLogLimit}, 0
	for range 100 {
		out, err := readSource(t.Context(), LogSource{ID: "x", Path: p}, q)
		if err != nil {
			t.Fatal(err)
		}
		checkSize(t, out)
		page := out.(LogPage)
		got += len(page.Entries)
		if q.Before = page.Before; q.Before == 0 {
			break
		}
	}
	if got != lines {
		t.Fatalf("paged through %d of %d lines", got, lines)
	}
}

func TestEncodeMessageLimit(t *testing.T) {
	big, _ := json.Marshal(strings.Repeat("a", protocol.MaxMessage))
	decode := func(b []byte, err error, v any) {
		t.Helper()
		var env protocol.Envelope
		if err != nil || len(b) > protocol.MaxMessage || json.Unmarshal(b, &env) != nil || env.ID != "1" || json.Unmarshal(env.Data, v) != nil {
			t.Fatalf("%d bytes, %v", len(b), err)
		}
	}
	var r protocol.Response
	b, err := encodeMessage(protocol.TypeResponse, "1", protocol.Response{Data: big})
	if decode(b, err, &r); r.Error == "" || r.Data != nil {
		t.Fatal("a too large answer must become an error")
	}
	var j protocol.JobResult
	b, err = encodeMessage(protocol.TypeJobResult, "1", protocol.JobResult{OK: true, Data: big})
	if decode(b, err, &j); !j.OK || j.Data != nil || !j.DataLost {
		t.Fatal("a too large job result must keep its outcome and say that its data is gone")
	}
	if _, err := encodeMessage(protocol.TypeJobLog, "1", protocol.JobLog{Line: string(big)}); err == nil {
		t.Fatal("a too large log line was sent")
	}
}

func TestLastLines(t *testing.T) {
	if got := string(lastLines([]byte("one\ntwo\nthree\n"), 9)); got != "three\n" {
		t.Fatalf("%q", got)
	}
	if got := string(lastLines([]byte("one\n"), 9)); got != "one\n" {
		t.Fatalf("%q", got)
	}
}

// A line that nginx is still writing is read once it is complete, and nothing is read twice.
func TestWAFTickPartialLine(t *testing.T) {
	old := wafLogRoot
	wafLogRoot = t.TempDir()
	defer func() { wafLogRoot = old }()
	dir := filepath.Join(wafLogRoot, "a.test")
	_ = os.MkdirAll(dir, 0o755)
	p := filepath.Join(dir, "waf.log")
	_ = os.WriteFile(p, nil, 0o644)
	w := &wafBanner{offsets: map[string]int64{}, hits: map[string][]int64{}, bans: map[string]WAFBan{}}
	w.cfg = spec.WAFConfig{AutoBan: spec.WAFAutoBan{Enabled: true, Threshold: 100, Minutes: 10}, Sites: []spec.WAFSite{{Domain: "a.test", Enabled: true}}}
	now := time.Now()
	w.tick(now) // starts at the end of the file
	f, _ := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0o644)
	defer f.Close()
	line := fmt.Sprintf(`{"t":%d.5,"ip":"203.0.113.9","host":"a.test","m":"GET","u":"/.env","s":403,"r":"scanner","ua":"x"}`, now.Unix())
	_, _ = f.WriteString(line + "\n" + line[:20])
	w.tick(now)
	w.tick(now)
	if n := len(w.hits["203.0.113.9"]); n != 1 {
		t.Fatalf("%d hits after one full line, want 1", n)
	}
	_, _ = f.WriteString(line[20:] + "\n")
	w.tick(now)
	if n := len(w.hits["203.0.113.9"]); n != 2 {
		t.Fatalf("%d hits after the second line, want 2", n)
	}
}
