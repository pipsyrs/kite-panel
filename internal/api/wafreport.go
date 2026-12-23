package api

import (
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/kitepanel/kitepanel/internal/pdf"
	"github.com/kitepanel/kitepanel/internal/store"
)

// WAF reports: what the firewall saw and blocked in one month or year (UTC), from the
// permanent history, as JSON (the page), CSV or PDF (audits).

type wafReport struct {
	Period    string               `json:"period"` // month | year
	Label     string               `json:"label"`  // 2026-11 | 2026
	From      int64                `json:"from"`
	To        int64                `json:"to"` // exclusive
	Requests  int                  `json:"requests"`
	Blocked   int                  `json:"blocked"`
	Series    []store.WAFBucket    `json:"series"` // per day (month) or per month (year)
	Sites     []store.WAFSiteTotal `json:"sites"`
	Rules     []store.WAFCount     `json:"rules"`
	IPs       []store.WAFCount     `json:"ips"`
	Countries []store.WAFCount     `json:"countries"`
	Host      string               `json:"host"`
	Made      int64                `json:"generated_at"`
}

// reportPeriod reads ?period=month&value=2026-11 or ?period=year&value=2026.
func reportPeriod(period, value string) (from, to time.Time, label string, err error) {
	switch period {
	case "month":
		t, e := time.Parse("2006-01", value)
		if e != nil {
			return from, to, "", fmt.Errorf("choose a month like 2026-11")
		}
		return t, t.AddDate(0, 1, 0), t.Format("2006-01"), nil
	case "year":
		y, e := strconv.Atoi(value)
		if e != nil || y < 2000 || y > 9999 {
			return from, to, "", fmt.Errorf("choose a year like 2026")
		}
		t := time.Date(y, 1, 1, 0, 0, 0, 0, time.UTC)
		return t, t.AddDate(1, 0, 0), strconv.Itoa(y), nil
	}
	return from, to, "", fmt.Errorf("choose a month or a year")
}

func (s *Server) buildWAFReport(ctx context.Context, period, value string) (*wafReport, int, error) {
	from, to, label, err := reportPeriod(period, value)
	if err != nil {
		return nil, 422, err
	}
	if from.After(time.Now()) {
		return nil, 422, fmt.Errorf("this period has not started yet")
	}
	domains, err := s.wafDomains(ctx)
	if err != nil {
		return nil, 500, err
	}
	rep := &wafReport{Period: period, Label: label, From: from.Unix(), To: to.Unix(), Host: s.hostLabel(ctx), Made: time.Now().Unix()}
	days, err := s.store.WAFDays(ctx, domains, rep.From, rep.To)
	if err != nil {
		return nil, 500, err
	}
	got := map[int64]store.WAFBucket{}
	for _, b := range days {
		rep.Requests += b.Requests
		rep.Blocked += b.Blocked
		if period == "year" { // one bar per month
			m := time.Unix(b.T, 0).UTC()
			b.T = time.Date(m.Year(), m.Month(), 1, 0, 0, 0, 0, time.UTC).Unix()
			cur := got[b.T]
			b.Requests += cur.Requests
			b.Blocked += cur.Blocked
		}
		got[b.T] = b
	}
	for t := from; t.Before(to); {
		b := got[t.Unix()]
		b.T = t.Unix()
		rep.Series = append(rep.Series, b)
		if period == "year" {
			t = t.AddDate(0, 1, 0)
		} else {
			t = t.AddDate(0, 0, 1)
		}
	}
	if rep.Sites, err = s.store.WAFSitesIn(ctx, domains, rep.From, rep.To); err != nil {
		return nil, 500, err
	}
	for _, q := range []struct {
		dst   *[]store.WAFCount
		kind  string
		limit int
	}{{&rep.Rules, "rule", 25}, {&rep.IPs, "ip", 50}, {&rep.Countries, "country", 50}} {
		if *q.dst, err = s.store.WAFTopIn(ctx, domains, q.kind, rep.From, rep.To, q.limit); err != nil {
			return nil, 500, err
		}
	}
	return rep, 0, nil
}

func (s *Server) wafReport(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	rep, code, err := s.buildWAFReport(r.Context(), q.Get("period"), q.Get("value"))
	if err != nil {
		if code == 500 {
			internalErr(w, r, err)
		} else {
			writeErr(w, code, err.Error())
		}
		return
	}
	name := "waf-report-" + rep.Label
	switch q.Get("format") {
	case "csv":
		var buf bytes.Buffer
		writeWAFCSV(&buf, rep)
		s.audit(r, "waf.report", rep.Label+" csv")
		sendFile(w, name+".csv", "text/csv; charset=utf-8", buf.Bytes())
	case "pdf":
		var buf bytes.Buffer
		if _, err := wafReportPDF(rep, s.panelName()).WriteTo(&buf); err != nil {
			internalErr(w, r, err)
			return
		}
		s.audit(r, "waf.report", rep.Label+" pdf")
		sendFile(w, name+".pdf", "application/pdf", buf.Bytes())
	default:
		writeJSON(w, 200, rep)
	}
}

func sendFile(w http.ResponseWriter, name, ctype string, body []byte) {
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	_, _ = w.Write(body)
}

// csvSafe keeps a spreadsheet from running a value as a formula (paths and user agents come
// from visitors).
func csvSafe(v string) string {
	if v != "" && (v[0] == '=' || v[0] == '+' || v[0] == '-' || v[0] == '@' || v[0] == '\t' || v[0] == '\r') {
		return "'" + v
	}
	return v
}

// writeCSV sends rows as a download, with every value made safe for spreadsheets.
func writeCSV(w http.ResponseWriter, name string, rows [][]string) {
	var buf bytes.Buffer
	cw := csv.NewWriter(&buf)
	for _, row := range rows {
		for i := range row {
			row[i] = csvSafe(row[i])
		}
		_ = cw.Write(row)
	}
	cw.Flush()
	sendFile(w, name, "text/csv; charset=utf-8", buf.Bytes())
}

// writeWAFCSV writes one table: section, period, website, key, country, requests, blocked.
func writeWAFCSV(buf *bytes.Buffer, rep *wafReport) {
	buf.WriteString("\ufeff") // spreadsheets read UTF-8 with a byte order mark
	c := csv.NewWriter(buf)
	row := func(section, period, site, key, country string, requests, blocked int) {
		req := ""
		if requests >= 0 {
			req = strconv.Itoa(requests)
		}
		_ = c.Write([]string{section, period, csvSafe(site), csvSafe(key), csvSafe(country), req, strconv.Itoa(blocked)})
	}
	_ = c.Write([]string{"section", "period", "website", "key", "country", "requests", "blocked"})
	row("total", rep.Label, "", "", "", rep.Requests, rep.Blocked)
	unit, layout := "day", "2006-01-02"
	if rep.Period == "year" {
		unit, layout = "month", "2006-01"
	}
	for _, b := range rep.Series {
		row(unit, time.Unix(b.T, 0).UTC().Format(layout), "", "", "", b.Requests, b.Blocked)
	}
	for _, x := range rep.Sites {
		row("website", rep.Label, x.Site, "", "", x.Requests, x.Blocked)
	}
	for _, x := range rep.Rules {
		row("rule", rep.Label, "", x.Key, "", -1, x.Count)
	}
	for _, x := range rep.Countries {
		row("country", rep.Label, "", x.Key, x.Key, -1, x.Count)
	}
	for _, x := range rep.IPs {
		row("ip", rep.Label, "", x.Key, x.Country, -1, x.Count)
	}
	c.Flush()
}

// periodTitle is "November 2026" or "2026".
func periodTitle(rep *wafReport) string {
	if rep.Period == "year" {
		return rep.Label
	}
	return time.Unix(rep.From, 0).UTC().Format("January 2006")
}

// wafReportPDF lays the report out on A4 pages.
func wafReportPDF(rep *wafReport, panel string) *pdf.Doc {
	if panel == "" {
		panel = "KitePanel"
	}
	title := "WAF report " + periodTitle(rep)
	d := pdf.New(title)
	const left, right = 48.0, pdf.PageWidth - 48
	y := 64.0
	accent := pdf.Color{R: 0.16, G: 0.36, B: 0.85}
	footer := func() {
		d.Line(left, pdf.PageHeight-40, right, pdf.PageHeight-40, 0.5, pdf.Light)
		d.Text(left, pdf.PageHeight-26, 8, false, pdf.Gray, panel+" - "+rep.Host)
		d.TextRight(right, pdf.PageHeight-26, 8, false, pdf.Gray, fmt.Sprintf("Page %d", d.Pages()))
	}
	need := func(h float64) {
		if y+h > pdf.PageHeight-56 {
			footer()
			d.AddPage()
			y = 56
		}
	}
	d.Text(left, y, 20, true, pdf.Black, title)
	y += 18
	d.Text(left, y, 9, false, pdf.Gray, fmt.Sprintf("%s to %s (UTC) - server %s - made %s UTC",
		time.Unix(rep.From, 0).UTC().Format("2006-01-02"), time.Unix(rep.To-1, 0).UTC().Format("2006-01-02"), rep.Host,
		time.Unix(rep.Made, 0).UTC().Format("2006-01-02 15:04")))
	y += 28

	// Totals
	rate := "-"
	if rep.Requests > 0 {
		rate = fmt.Sprintf("%.2f%%", float64(rep.Blocked)*100/float64(rep.Requests))
	}
	tiles := [][2]string{{"Requests", num(rep.Requests)}, {"Blocked", num(rep.Blocked)}, {"Blocked share", rate}, {"Websites", strconv.Itoa(len(rep.Sites))}}
	tw := (right - left - 3*12) / 4
	for i, t := range tiles {
		x := left + float64(i)*(tw+12)
		d.Rect(x, y, tw, 52, pdf.Color{R: 0.96, G: 0.97, B: 0.98})
		d.Text(x+10, y+18, 8, false, pdf.Gray, t[0])
		d.Text(x+10, y+40, 16, true, pdf.Black, t[1])
	}
	y += 76
	if rep.Requests == 0 && rep.Blocked == 0 {
		d.Text(left, y, 10, false, pdf.Gray, "No requests were recorded in this period.")
		y += 20
	}

	// Blocked per day / month
	unit := "day"
	if rep.Period == "year" {
		unit = "month"
	}
	d.Text(left, y, 12, true, pdf.Black, "Blocked requests per "+unit)
	y += 12
	chartH := 120.0
	peak := 1
	for _, b := range rep.Series {
		peak = max(peak, b.Blocked)
	}
	n := float64(max(len(rep.Series), 1))
	slot := (right - left) / n
	d.Line(left, y+chartH, right, y+chartH, 0.5, pdf.Light)
	for i, b := range rep.Series {
		h := chartH * float64(b.Blocked) / float64(peak)
		if b.Blocked > 0 && h < 1 {
			h = 1
		}
		d.Rect(left+float64(i)*slot+slot*0.15, y+chartH-h, slot*0.7, h, accent)
		lbl := time.Unix(b.T, 0).UTC().Format("2")
		if rep.Period == "year" {
			lbl = time.Unix(b.T, 0).UTC().Format("Jan")
		}
		if rep.Period == "year" || i%2 == 0 {
			d.Text(left+float64(i)*slot+slot/2-pdf.Width(lbl, 7, false)/2, y+chartH+10, 7, false, pdf.Gray, lbl)
		}
	}
	d.TextRight(right, y-2, 7, false, pdf.Gray, "max "+num(peak))
	y += chartH + 32

	// Tables
	table := func(heading string, cols []string, widths []float64, rows [][]string) {
		need(48)
		d.Text(left, y, 12, true, pdf.Black, heading)
		y += 16
		header := func() {
			x := left
			for i, c := range cols {
				if i == 0 {
					d.Text(x, y, 8, true, pdf.Gray, c)
				} else {
					d.TextRight(x+widths[i], y, 8, true, pdf.Gray, c)
				}
				x += widths[i]
			}
			y += 5
			d.Line(left, y, right, y, 0.5, pdf.Light)
			y += 12
		}
		header()
		if len(rows) == 0 {
			d.Text(left, y, 9, false, pdf.Gray, "None in this period.")
			y += 22
			return
		}
		for _, r := range rows {
			if y+14 > pdf.PageHeight-56 {
				need(1000)
				header()
			}
			x := left
			for i, v := range r {
				if i == 0 {
					d.Text(x, y, 9, false, pdf.Black, pdf.Fit(v, 9, false, widths[0]-8))
				} else {
					d.TextRight(x+widths[i], y, 9, false, pdf.Black, v)
				}
				x += widths[i]
			}
			y += 14
		}
		y += 14
	}
	full := right - left
	var rows [][]string
	for _, x := range rep.Sites {
		share := "-"
		if x.Requests > 0 {
			share = fmt.Sprintf("%.2f%%", float64(x.Blocked)*100/float64(x.Requests))
		}
		rows = append(rows, []string{x.Site, num(x.Requests), num(x.Blocked), share})
	}
	table("Websites", []string{"Website", "Requests", "Blocked", "Blocked share"}, []float64{full - 270, 90, 90, 90}, rows)
	rows = nil
	for _, x := range rep.Rules {
		rows = append(rows, []string{x.Key, num(x.Count), pct(x.Count, rep.Blocked)})
	}
	table("Blocks by rule", []string{"Rule", "Blocked", "Share"}, []float64{full - 180, 90, 90}, rows)
	rows = nil
	for _, x := range rep.Countries {
		rows = append(rows, []string{x.Key, num(x.Count), pct(x.Count, rep.Blocked)})
	}
	table("Blocks by country", []string{"Country", "Blocked", "Share"}, []float64{full - 180, 90, 90}, rows)
	rows = nil
	for _, x := range rep.IPs {
		c := x.Country
		if c == "" {
			c = "-"
		}
		rows = append(rows, []string{x.Key, c, num(x.Count)})
	}
	table("Most blocked IP addresses", []string{"IP address", "Country", "Blocked"}, []float64{full - 180, 90, 90}, rows)
	need(30)
	d.Text(left, y, 8, false, pdf.Gray, "Counts come from the WAF history the panel keeps. IP addresses are summarised per day, at most 1,000 per website.")
	footer()
	return d
}

func num(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func pct(n, total int) string {
	if total == 0 {
		return "-"
	}
	return fmt.Sprintf("%.1f%%", float64(n)*100/float64(total))
}
