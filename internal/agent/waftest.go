package agent

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
)

// Simulated attacks: harmless requests with typical attack text, sent from this server to its own
// nginx. They read like real ones in the log, with the address 127.0.0.1.

var wafTests = []struct{ rule, method, target, ua string }{
	{"", "GET", "/", "KitePanel WAF test"},
	{"sqli", "GET", "/?id=1%20UNION%20SELECT%201,2", "KitePanel WAF test"},
	{"xss", "GET", "/?q=%3Cscript%3Ealert(1)%3C/script%3E", "KitePanel WAF test"},
	{"traversal", "GET", "/?file=..%2f..%2fetc/passwd", "KitePanel WAF test"},
	{"scanner", "GET", "/.env", "KitePanel WAF test"},
	{"rce", "GET", "/?x=;wget%20example.invalid", "KitePanel WAF test"},
	{"bad-ua", "GET", "/", "sqlmap/1.8"},
	{"empty-ua", "GET", "/", ""},
	{"fake-bot", "GET", "/", "Mozilla/5.0 (compatible; Googlebot/2.1)"},
	{"method", "PROPFIND", "/", "KitePanel WAF test"},
}

type wafTestResult struct {
	Rule    string `json:"rule"` // "" = an ordinary visit, which must get through
	Status  int    `json:"status"`
	Blocked bool   `json:"blocked"`
}

func (r *RPC) wafTest(ctx context.Context, req protocol.Request) (any, error) {
	var q struct {
		Domain string `json:"domain"`
	}
	if err := params(req, &q); err != nil {
		return nil, err
	}
	if !spec.ValidDomain(q.Domain) {
		return nil, userErr("invalid website")
	}
	if r.DryRun {
		out := []wafTestResult{}
		for _, t := range wafTests {
			out = append(out, wafTestResult{t.rule, map[bool]int{true: 200, false: 403}[t.rule == ""], t.rule != ""})
		}
		return map[string]any{"results": out}, nil
	}
	if _, err := os.Stat(wafSiteConf(q.Domain)); err != nil {
		return nil, userErr("the WAF is off on this website")
	}
	out, err := runWAFTests(ctx, q.Domain, "127.0.0.1:443", "127.0.0.1:80")
	if err != nil {
		return nil, userErr("nginx does not answer on this server")
	}
	return map[string]any{"results": out}, nil
}

func runWAFTests(ctx context.Context, domain, httpsAddr, httpAddr string) ([]wafTestResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	// Always this server, whatever DNS says. The certificate is not the question here.
	client := &http.Client{
		Timeout:       5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{TLSClientConfig: &tls.Config{ServerName: domain, InsecureSkipVerify: true}, // loopback only
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				to := httpAddr
				if _, port, _ := net.SplitHostPort(addr); port == "443" {
					to = httpsAddr
				}
				return (&net.Dialer{}).DialContext(ctx, network, to)
			}},
	}
	defer client.CloseIdleConnections()
	do := func(scheme, method, target, ua string) (int, error) {
		hr, err := http.NewRequestWithContext(ctx, method, scheme+"://"+domain+target, nil)
		if err != nil {
			return 0, err
		}
		hr.Header.Set("User-Agent", ua) // "" sends none
		res, err := client.Do(hr)
		if err != nil {
			return 0, err
		}
		res.Body.Close()
		return res.StatusCode, nil
	}
	scheme := "https"
	if _, err := do(scheme, "GET", "/", wafTests[0].ua); err != nil {
		scheme = "http"
		if _, err := do(scheme, "GET", "/", wafTests[0].ua); err != nil {
			return nil, errors.New("no answer")
		}
	}
	out := []wafTestResult{}
	for _, t := range wafTests {
		code, err := do(scheme, t.method, t.target, t.ua)
		if err != nil {
			return nil, err
		}
		out = append(out, wafTestResult{t.rule, code, code == 403})
		time.Sleep(120 * time.Millisecond) // stay below a sensible rate limit
	}
	return out, nil
}
