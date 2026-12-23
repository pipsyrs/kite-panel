package api

import (
	"net/http"
	"regexp"
	"strconv"
	"time"

	"github.com/kitepanel/kitepanel/internal/store"
)

const (
	metricMaxSpan   = 366 * 86400
	metricMaxPoints = 720 // more than a chart has pixels for
)

var ifaceRe = regexp.MustCompile(`^[A-Za-z0-9_.:@-]{1,32}$`)

// metricRange reads ?range=24h or ?from=&to= (unix seconds) and picks the bucket size.
func metricRange(r *http.Request, now int64) (since, until, bucket int64, ok bool) {
	q := r.URL.Query()
	if q.Get("from") == "" && q.Get("to") == "" {
		ranges := map[string][2]int64{"1h": {3600, 60}, "24h": {86400, 300}, "7d": {7 * 86400, 1800}, "30d": {30 * 86400, 7200}}
		rg, known := ranges[q.Get("range")]
		if !known {
			rg = ranges["1h"]
		}
		return now - rg[0], now + 60, rg[1], true
	}
	since, err1 := strconv.ParseInt(q.Get("from"), 10, 64)
	until, err2 := strconv.ParseInt(q.Get("to"), 10, 64)
	if err1 != nil || err2 != nil || since < 0 || until <= since || until > now+2*86400 || until-since > metricMaxSpan {
		return 0, 0, 0, false
	}
	minutes := (until - since + metricMaxPoints*60 - 1) / (metricMaxPoints * 60)
	return since, until, minutes * 60, true
}

// localMetrics returns the stored history of this server; ?iface= narrows it to one network interface.
func (s *Server) localMetrics(w http.ResponseWriter, r *http.Request) {
	since, until, bucket, ok := metricRange(r, time.Now().Unix())
	iface := r.URL.Query().Get("iface")
	if !ok || (iface != "" && !ifaceRe.MatchString(iface)) {
		writeErr(w, 422, "choose a valid period of at most one year")
		return
	}
	sv, ok := s.local(r.Context())
	if !ok {
		writeJSON(w, 200, []store.MetricPoint{})
		return
	}
	var out any
	var err error
	if iface != "" {
		out, err = s.store.NetHistory(r.Context(), sv.ID, iface, since, until, bucket)
	} else {
		out, err = s.store.MetricHistory(r.Context(), sv.ID, since, until, bucket)
	}
	if err != nil {
		internalErr(w, r, err)
		return
	}
	writeJSON(w, 200, out)
}

// metricsInfo says how much history is kept and which interfaces the server has.
func (s *Server) metricsInfo(w http.ResponseWriter, r *http.Request) {
	size, first, err := s.store.MetricsUsage(r.Context())
	if err != nil {
		internalErr(w, r, err)
		return
	}
	ifaces := []string{}
	if sv, ok := s.local(r.Context()); ok {
		for _, n := range s.hub.Latest()[sv.ID].Nets {
			ifaces = append(ifaces, n.Name)
		}
	}
	days, _ := strconv.Atoi(s.settings.Get("metrics_retention_days"))
	writeJSON(w, 200, map[string]any{"enabled": s.settings.Get("metrics_enabled") != "off", "days": days, "size": size, "first": first, "ifaces": ifaces})
}

func (s *Server) clearMetrics(w http.ResponseWriter, r *http.Request) {
	if err := s.store.PurgeMetrics(r.Context(), time.Now().Unix()+86400); err != nil {
		internalErr(w, r, err)
		return
	}
	s.audit(r, "metrics.cleared", "")
	writeJSON(w, 200, map[string]any{"ok": true})
}
