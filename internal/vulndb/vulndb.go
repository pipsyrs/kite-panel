// Package vulndb looks up known vulnerabilities of website software in public databases:
// wordpress.org for WordPress itself, wpvulnerability.net for plugins and themes, osv.dev for
// Composer packages. Only names and versions of software are sent, never anything about the server.
package vulndb

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kitepanel/kitepanel/internal/protocol"
)

type Vuln struct {
	Item     protocol.SoftItem
	ID       string // CVE or advisory
	Level    string // high | medium | low
	Text     string
	URL      string
	Fixed    string // first version without it, if known
	Outdated bool   // only old, no known vulnerability
}

const (
	cacheFor   = 12 * time.Hour
	maxAnswer  = 8 << 20
	maxDetails = 200 // advisories read per website
	osvBatch   = 500
)

type Client struct {
	WordPress, WPVuln, OSV string // addresses; tests use their own

	http  *http.Client
	mu    sync.Mutex
	cache map[string]cached
}

type cached struct {
	at   time.Time
	body []byte
}

func New() *Client {
	return &Client{WordPress: "https://api.wordpress.org", WPVuln: "https://www.wpvulnerability.net", OSV: "https://api.osv.dev",
		http: &http.Client{Timeout: 20 * time.Second}, cache: map[string]cached{}}
}

// Lookup returns the known vulnerabilities of items. With an error the list may be incomplete.
func (c *Client) Lookup(ctx context.Context, items []protocol.SoftItem) ([]Vuln, error) {
	var out []Vuln
	var errs []error
	var composer []protocol.SoftItem
	for _, i := range items {
		var v []Vuln
		var err error
		switch i.Kind {
		case "wordpress":
			v, err = c.core(ctx, i)
		case "plugin", "theme":
			v, err = c.extension(ctx, i)
		case "composer":
			composer = append(composer, i)
		}
		out = append(out, v...)
		if err != nil {
			errs = append(errs, err)
			if len(errs) >= 5 { // the database is down: do not wait for every plugin
				break
			}
		}
	}
	for len(composer) > 0 {
		n := min(len(composer), osvBatch)
		v, err := c.packages(ctx, composer[:n])
		out, composer = append(out, v...), composer[n:]
		if err != nil {
			errs = append(errs, err)
			break
		}
	}
	return out, errors.Join(errs...)
}

func (c *Client) get(ctx context.Context, method, url string, body []byte) ([]byte, error) {
	key := url + "\n" + string(body)
	c.mu.Lock()
	hit, ok := c.cache[key]
	c.mu.Unlock()
	if ok && time.Since(hit.at) < cacheFor {
		return hit.body, nil
	}
	req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; vulnerability-check)")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxAnswer))
	if err != nil {
		return nil, err
	}
	if res.StatusCode == http.StatusNotFound {
		raw = []byte("{}")
	} else if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s answered %d", req.URL.Host, res.StatusCode)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.cache) > 2000 {
		c.cache = map[string]cached{}
	}
	c.cache[key] = cached{time.Now(), raw}
	return raw, nil
}

func (c *Client) core(ctx context.Context, i protocol.SoftItem) ([]Vuln, error) {
	raw, err := c.get(ctx, http.MethodGet, c.WordPress+"/core/stable-check/1.0/", nil)
	if err != nil {
		return nil, err
	}
	var list map[string]string
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, err
	}
	latest := ""
	for v, state := range list {
		if state == "latest" {
			latest = v
		}
	}
	v := Vuln{Item: i, ID: list[i.Version], Fixed: latest, URL: "https://wordpress.org/documentation/article/wordpress-versions/"}
	switch list[i.Version] {
	case "insecure":
		v.Level = "high"
	case "outdated":
		v.Level, v.Outdated = "low", true
	default:
		return nil, nil
	}
	return []Vuln{v}, nil
}

var slugRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,100}$`)

func (c *Client) extension(ctx context.Context, i protocol.SoftItem) ([]Vuln, error) {
	if !slugRe.MatchString(i.Name) || i.Version == "" {
		return nil, nil
	}
	raw, err := c.get(ctx, http.MethodGet, c.WPVuln+"/"+i.Kind+"/"+strings.ToLower(i.Name)+"/", nil)
	if err != nil {
		return nil, err
	}
	var res struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, err
	}
	var data struct {
		Vulnerability []struct {
			UUID     string `json:"uuid"`
			Name     string `json:"name"`
			Operator struct {
				MinVersion  string `json:"min_version"`
				MinOperator string `json:"min_operator"`
				MaxVersion  string `json:"max_version"`
				MaxOperator string `json:"max_operator"`
				Unfixed     string `json:"unfixed"`
			} `json:"operator"`
			Source []struct {
				ID   string `json:"id"`
				Name string `json:"name"`
				Link string `json:"link"`
			} `json:"source"`
			Impact json.RawMessage `json:"impact"`
		} `json:"vulnerability"`
	}
	_ = json.Unmarshal(res.Data, &data) // null or an empty list: nothing known
	var out []Vuln
	for _, v := range data.Vulnerability {
		o := v.Operator
		if o.MaxVersion == "" && o.MinVersion == "" && o.Unfixed != "1" || !holds(i.Version, o.MinVersion, o.MinOperator) || !holds(i.Version, o.MaxVersion, o.MaxOperator) {
			continue
		}
		x := Vuln{Item: i, ID: v.UUID, Level: "medium", Text: clip(v.Name)}
		if len(x.ID) > 12 {
			x.ID = x.ID[:12]
		}
		if o.MaxOperator == "lt" {
			x.Fixed = o.MaxVersion
		}
		for n, src := range v.Source {
			if n == 0 || strings.HasPrefix(src.ID, "CVE-") {
				if strings.HasPrefix(src.ID, "CVE-") {
					x.ID = src.ID
				} else {
					x.Text = clip(src.Name)
				}
				if strings.HasPrefix(src.Link, "https://") {
					x.URL = src.Link
				}
			}
		}
		var impact struct {
			CVSS struct {
				Severity string `json:"severity"`
			} `json:"cvss"`
		}
		_ = json.Unmarshal(v.Impact, &impact)
		switch impact.CVSS.Severity {
		case "h", "c":
			x.Level = "high"
		case "l", "n":
			x.Level = "low"
		}
		out = append(out, x)
	}
	return out, nil
}

// holds reports whether version satisfies "operator limit"; no limit is always satisfied.
func holds(version, limit, op string) bool {
	if limit == "" {
		return true
	}
	n := Compare(version, limit)
	switch op {
	case "lt":
		return n < 0
	case "le":
		return n <= 0
	case "gt":
		return n > 0
	case "ge":
		return n >= 0
	case "eq":
		return n == 0
	}
	return false
}

func (c *Client) packages(ctx context.Context, items []protocol.SoftItem) ([]Vuln, error) {
	type pkg struct {
		Name      string `json:"name"`
		Ecosystem string `json:"ecosystem"`
	}
	type query struct {
		Package pkg    `json:"package"`
		Version string `json:"version"`
	}
	q := make([]query, len(items))
	for n, i := range items {
		q[n] = query{pkg{strings.ToLower(i.Name), "Packagist"}, i.Version}
	}
	body, _ := json.Marshal(map[string]any{"queries": q})
	raw, err := c.get(ctx, http.MethodPost, c.OSV+"/v1/querybatch", body)
	if err != nil {
		return nil, err
	}
	var res struct {
		Results []struct {
			Vulns []struct {
				ID string `json:"id"`
			} `json:"vulns"`
		} `json:"results"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, err
	}
	var out []Vuln
	seen, details := map[string]bool{}, 0
	for n, r := range res.Results {
		if n >= len(items) {
			break
		}
		for _, v := range r.Vulns {
			if !slugRe.MatchString(v.ID) {
				continue
			}
			x := Vuln{Item: items[n], ID: v.ID, Level: "medium", URL: "https://osv.dev/vulnerability/" + v.ID}
			if details++; details <= maxDetails {
				withdrawn, err := c.advisory(ctx, &x)
				if err != nil {
					return out, err
				}
				if withdrawn {
					continue
				}
			}
			// The same CVE can be in several databases.
			if key := items[n].Name + x.ID; !seen[key] {
				seen[key] = true
				out = append(out, x)
			}
		}
	}
	return out, nil
}

// advisory fills in the severity, text and first fixed version.
func (c *Client) advisory(ctx context.Context, x *Vuln) (withdrawn bool, err error) {
	raw, err := c.get(ctx, http.MethodGet, c.OSV+"/v1/vulns/"+x.ID, nil)
	if err != nil {
		return false, err
	}
	var a struct {
		Summary   string   `json:"summary"`
		Details   string   `json:"details"`
		Aliases   []string `json:"aliases"`
		Withdrawn string   `json:"withdrawn"`
		Database  struct {
			Severity string `json:"severity"`
		} `json:"database_specific"`
		Affected []struct {
			Package struct {
				Name string `json:"name"`
			} `json:"package"`
			Ranges []struct {
				Events []map[string]string `json:"events"`
			} `json:"ranges"`
		} `json:"affected"`
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return false, err
	}
	x.Text = clip(a.Summary)
	if x.Text == "" {
		x.Text = clip(a.Details)
	}
	for _, id := range a.Aliases {
		if strings.HasPrefix(id, "CVE-") {
			x.ID = id
		}
	}
	switch strings.ToUpper(a.Database.Severity) {
	case "HIGH", "CRITICAL":
		x.Level = "high"
	case "LOW":
		x.Level = "low"
	}
	for _, p := range a.Affected {
		if !strings.EqualFold(p.Package.Name, x.Item.Name) {
			continue
		}
		for _, r := range p.Ranges {
			for _, e := range r.Events {
				if f := e["fixed"]; f != "" && Compare(f, x.Item.Version) > 0 && (x.Fixed == "" || Compare(f, x.Fixed) < 0) {
					x.Fixed = f
				}
			}
		}
	}
	return a.Withdrawn != "", nil
}

func clip(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	if r := []rune(s); len(r) > 200 {
		return string(r[:200]) + "…"
	}
	return s
}

var partRe = regexp.MustCompile(`[0-9]+|[A-Za-z]+`)

// Compare orders versions like PHP's version_compare: 1.0-beta < 1.0-rc < 1.0 < 1.0.1.
func Compare(a, b string) int {
	x, y := partRe.FindAllString(strings.TrimPrefix(a, "v"), -1), partRe.FindAllString(strings.TrimPrefix(b, "v"), -1)
	for i := range max(len(x), len(y)) {
		p, q := rank(x, i), rank(y, i)
		if p != q {
			if p < q {
				return -1
			}
			return 1
		}
	}
	return 0
}

// rank is the weight of one part: words come before the end of the version, numbers after it.
func rank(parts []string, i int) int {
	if i >= len(parts) {
		return 0
	}
	if n, err := strconv.Atoi(parts[i]); err == nil {
		return n
	}
	switch p := strings.ToLower(parts[i]); {
	case strings.HasPrefix(p, "dev"):
		return -5
	case strings.HasPrefix(p, "a"):
		return -4
	case strings.HasPrefix(p, "b"):
		return -3
	case strings.HasPrefix(p, "rc"):
		return -2
	case p == "p" || p == "pl" || p == "patch":
		return 1
	}
	return -5
}
