package api

import (
	"bytes"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/kitepanel/kitepanel/internal/store"
)

func sampleReport() *wafReport {
	from := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	rep := &wafReport{Period: "month", Label: "2026-11", From: from.Unix(), To: from.AddDate(0, 1, 0).Unix(), Host: "srv1", Made: from.Unix(),
		Requests: 120000, Blocked: 3456,
		Sites:     []store.WAFSiteTotal{{Site: "example.com", Requests: 100000, Blocked: 3000}, {Site: "shop.example.org", Requests: 20000, Blocked: 456}},
		Rules:     []store.WAFCount{{Key: "sqli", Count: 2000}, {Key: "xss", Count: 1456}},
		IPs:       []store.WAFCount{{Key: "203.0.113.9", Count: 900, Country: "NL"}},
		Countries: []store.WAFCount{{Key: "NL", Count: 900}}}
	for d := 0; d < 30; d++ {
		rep.Series = append(rep.Series, store.WAFBucket{T: from.AddDate(0, 0, d).Unix(), Requests: 4000, Blocked: d * 7})
	}
	return rep
}

func TestReportPeriod(t *testing.T) {
	from, to, label, err := reportPeriod("month", "2026-02")
	if err != nil || label != "2026-02" || to.Sub(from) != 28*24*time.Hour {
		t.Fatalf("month: %v %v %q %v", from, to, label, err)
	}
	if _, to, _, err := reportPeriod("year", "2026"); err != nil || to.Year() != 2027 {
		t.Fatalf("year: %v %v", to, err)
	}
	for _, bad := range [][2]string{{"month", "2026-13"}, {"year", "26"}, {"week", "1"}, {"month", "2026-11; drop"}} {
		if _, _, _, err := reportPeriod(bad[0], bad[1]); err == nil {
			t.Fatalf("accepted %v", bad)
		}
	}
}

func TestWAFReportCSVAndPDF(t *testing.T) {
	rep := sampleReport()
	rep.IPs = append(rep.IPs, store.WAFCount{Key: "=cmd|' /C calc'!A0", Count: 1})
	var buf bytes.Buffer
	writeWAFCSV(&buf, rep)
	out := buf.String()
	if !strings.Contains(out, "total,2026-11,,,,120000,3456") || !strings.Contains(out, "website,2026-11,example.com,,,100000,3000") {
		t.Fatalf("csv:\n%s", out)
	}
	if strings.Contains(out, ",=cmd") {
		t.Fatal("a formula reached the CSV unescaped")
	}
	var p bytes.Buffer
	if _, err := wafReportPDF(rep, "My Panel").WriteTo(&p); err != nil {
		t.Fatal(err)
	}
	b := p.Bytes()
	if !bytes.HasPrefix(b, []byte("%PDF-1.4")) || !bytes.HasSuffix(b, []byte("%%EOF\n")) {
		t.Fatal("not a PDF")
	}
	if dir := os.Getenv("KP_PDF_OUT"); dir != "" {
		_ = os.WriteFile(dir+"/waf-report.pdf", b, 0o644)
	}
}
