package spec

import (
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// WAF: a light, native-nginx web application firewall.

const ActionWAF = "waf.sync"

// WAFSite is one protected website.
type WAFSite struct {
	ID      string `json:"id"`
	Domain  string `json:"domain"`
	Enabled bool   `json:"enabled"`
	Mode    string `json:"mode"` // block | log
	SQLi    bool   `json:"sqli"`
	XSS     bool   `json:"xss"`
	Trav    bool   `json:"traversal"`
	Scanner bool   `json:"scanner"`
	RCE     bool   `json:"rce"`
	BadUA   bool   `json:"bad_ua"`
	EmptyUA bool   `json:"empty_ua"`
	FakeBot bool   `json:"fake_bot"` // says it is a search engine, but its address is not one's
	Methods bool   `json:"methods"`  // only the usual HTTP methods
	CDN     bool   `json:"cdn"`      // take the visitor's address from the CDN's header
	CC      WAFCC  `json:"cc"`
}

// WAFCC is per-IP request rate limiting (CC / flood protection).
type WAFCC struct {
	Enabled bool `json:"enabled"`
	Rate    int  `json:"rate"`   // requests per second
	Burst   int  `json:"burst"`  // extra requests allowed in a burst
	Status  int  `json:"status"` // answer over any limit of the website: 429 (also 0), 503, 502 or 444
}

// Answer is the status sent over the limit.
func (c WAFCC) Answer() int {
	if c.Status == 0 {
		return 429
	}
	return c.Status
}

// WAFRegion blocks countries, or everything but them.
type WAFRegion struct {
	ID        string   `json:"id"`
	Enabled   bool     `json:"enabled"`
	Mode      string   `json:"mode"` // block | allow (only these)
	Countries []string `json:"countries"`
	Sites     []string `json:"sites"`  // website ids; empty = every protected website
	Status    int      `json:"status"` // 403, 404, 444 or 503
}

// WAFCond is one condition of a custom rule.
type WAFCond struct {
	Field string `json:"field"` // url | query | ua | referer | cookie | method | ip | country
	Op    string `json:"op"`    // contains | not_contains | equals | not_equals | starts | ends; ip and country: equals | not_equals
	Value string `json:"value"` // ip and country: a list separated by commas or spaces
}

// WAFCustom is a custom rule: it applies when every condition matches.
type WAFCustom struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Enabled bool      `json:"enabled"`
	Action  string    `json:"action"` // block | allow
	Status  int       `json:"status"`
	Sites   []string  `json:"sites"`
	Conds   []WAFCond `json:"conds"`
}

// WAFLimit limits how often one visitor may open addresses starting with Path.
type WAFLimit struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Enabled bool     `json:"enabled"`
	Path    string   `json:"path"`
	By      string   `json:"by"` // ip | ip_ua
	Rate    int      `json:"rate"`
	Per     string   `json:"per"` // s | m
	Burst   int      `json:"burst"`
	Ban     int      `json:"ban"` // minutes the address is blocked once it goes over; 0 = only refuse
	Sites   []string `json:"sites"`
}

type WAFAutoBan struct {
	Enabled   bool `json:"enabled"`
	Threshold int  `json:"threshold"` // blocked requests within one minute
	Minutes   int  `json:"minutes"`   // ban length
}

type WAFConfig struct {
	Sites     []WAFSite   `json:"sites"`
	Blacklist []string    `json:"blacklist"` // IPs, CIDRs or from-to ranges, always blocked
	Whitelist []string    `json:"whitelist"` // never blocked or limited
	UABlack   []string    `json:"ua_black"`
	UAWhite   []string    `json:"ua_white"`  // skip the user agent checks only: anyone can send any user agent
	URLBlack  []string    `json:"url_black"` // address starts with
	URLWhite  []string    `json:"url_white"`
	Words     []string    `json:"words"` // blocked anywhere in the URL
	CDNRanges []string    `json:"cdn_ranges"`
	Feeds     []string    `json:"feeds"` // public blocklists, by name
	Regions   []WAFRegion `json:"regions"`
	Custom    []WAFCustom `json:"custom"`
	Limits    []WAFLimit  `json:"limits"`
	AutoBan   WAFAutoBan  `json:"auto_ban"`
}

// WAFFeeds are the public blocklists that can be turned on.
var WAFFeeds = []string{"spamhaus", "blocklist-de"}

var (
	wafPatternRe = regexp.MustCompile(`^[A-Za-z0-9/._\-=?&%:+~@,!*() ]{2,128}$`)
	wafPathRe    = regexp.MustCompile(`^/[A-Za-z0-9/._\-~@,+* ]{0,127}$`)
	wafIDRe      = regexp.MustCompile(`^[a-z0-9]{4,32}$`)
	countryRe    = regexp.MustCompile(`^[A-Z]{2}$`)
	wafMethodRe  = regexp.MustCompile(`^[A-Z]{3,16}$`)
)

func validWAFPattern(p string) error {
	if !wafPatternRe.MatchString(p) || strings.TrimSpace(p) != p || strings.Trim(p, "* ") == "" {
		return errors.New("a pattern has 2-128 characters: letters, digits, spaces and / . _ - = ? & % : + ~ @ , ! ( ) *")
	}
	return nil
}

// WAFFields splits a list value: commas, spaces and line breaks.
func WAFFields(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == '\t' })
}

// ParseIPRange reads "from-to" (both included).
func ParseIPRange(s string) (from, to netip.Addr, ok bool) {
	a, b, found := strings.Cut(s, "-")
	if !found {
		return from, to, false
	}
	from, err1 := netip.ParseAddr(strings.TrimSpace(a))
	to, err2 := netip.ParseAddr(strings.TrimSpace(b))
	ok = err1 == nil && err2 == nil && from.Zone() == "" && to.Zone() == "" && from.Is4() == to.Is4() && !to.Less(from)
	return from, to, ok
}

// ValidWAFIP accepts an IP, a CIDR or a from-to range.
func ValidWAFIP(s string) bool {
	if _, _, ok := ParseIPRange(s); ok {
		return true
	}
	return ValidIPOrCIDR(s)
}

func validStatus(n int, allowed ...int) error {
	if !slices.Contains(allowed, n) {
		return fmt.Errorf("unsupported answer %d", n)
	}
	return nil
}

func validSiteIDs(ids []string) error {
	for _, id := range ids {
		if !ValidID(id) {
			return errors.New("invalid website")
		}
	}
	return nil
}

func validCountries(list []string) error {
	if len(list) == 0 {
		return errors.New("choose at least one country")
	}
	for _, cc := range list {
		if !countryRe.MatchString(cc) {
			return fmt.Errorf("invalid country code %q", cc)
		}
	}
	return nil
}

func (s WAFSite) Validate() error {
	if !ValidDomain(s.Domain) || !ValidID(s.ID) {
		return errors.New("invalid website")
	}
	if s.Mode != "block" && s.Mode != "log" {
		return errors.New("mode must be block or log")
	}
	if s.CC.Enabled && (s.CC.Rate < 1 || s.CC.Rate > 10000 || s.CC.Burst < 0 || s.CC.Burst > 100000) {
		return errors.New("rate limit: 1-10000 requests/second, burst 0-100000")
	}
	return validStatus(s.CC.Answer(), 429, 503, 502, 444)
}

func (r WAFRegion) Validate() error {
	if !wafIDRe.MatchString(r.ID) {
		return errors.New("invalid rule id")
	}
	if r.Mode != "block" && r.Mode != "allow" {
		return errors.New("a region rule blocks or allows")
	}
	if err := validCountries(r.Countries); err != nil {
		return err
	}
	if err := validStatus(r.Status, 403, 404, 444, 503); err != nil {
		return err
	}
	return validSiteIDs(r.Sites)
}

func (c WAFCond) Validate() error {
	switch c.Field {
	case "ip", "country":
		if c.Op != "equals" && c.Op != "not_equals" {
			return errors.New("invalid condition")
		}
		list := WAFFields(c.Value)
		if len(list) == 0 || len(list) > 250 {
			return errors.New("a condition lists 1 to 250 values")
		}
		if c.Field == "country" {
			return validCountries(list)
		}
		for _, ip := range list {
			if !ValidWAFIP(ip) {
				return fmt.Errorf("invalid IP or CIDR: %q", ip)
			}
		}
		return nil
	case "method":
		if (c.Op != "equals" && c.Op != "not_equals") || !wafMethodRe.MatchString(c.Value) {
			return errors.New("invalid condition")
		}
		return nil
	case "url", "query", "ua", "referer", "cookie":
	default:
		return errors.New("invalid condition")
	}
	if !slices.Contains([]string{"contains", "not_contains", "equals", "not_equals", "starts", "ends"}, c.Op) {
		return errors.New("invalid condition")
	}
	return validWAFPattern(c.Value)
}

func (r WAFCustom) Validate() error {
	if !wafIDRe.MatchString(r.ID) {
		return errors.New("invalid rule id")
	}
	if n := utf8.RuneCountInString(r.Name); n < 1 || n > 100 {
		return errors.New("a rule needs a name of at most 100 characters")
	}
	if r.Action != "block" && r.Action != "allow" {
		return errors.New("a rule blocks or allows")
	}
	if err := validStatus(r.Status, 403, 404, 444, 503); err != nil {
		return err
	}
	if len(r.Conds) < 1 || len(r.Conds) > 8 {
		return errors.New("a rule has 1 to 8 conditions")
	}
	for _, c := range r.Conds {
		if err := c.Validate(); err != nil {
			return err
		}
	}
	return validSiteIDs(r.Sites)
}

func (l WAFLimit) Validate() error {
	if !wafIDRe.MatchString(l.ID) {
		return errors.New("invalid rule id")
	}
	if n := utf8.RuneCountInString(l.Name); n < 1 || n > 100 {
		return errors.New("a rule needs a name of at most 100 characters")
	}
	if !wafPathRe.MatchString(l.Path) {
		return errors.New("an address starts with / and has at most 128 characters: letters, digits, spaces and / . _ - ~ @ , + *")
	}
	if l.By != "ip" && l.By != "ip_ua" || l.Per != "s" && l.Per != "m" {
		return errors.New("invalid traffic limit")
	}
	if l.Rate < 1 || l.Rate > 10000 || l.Burst < 0 || l.Burst > 100000 {
		return errors.New("traffic limit: 1-10000 requests, burst 0-100000")
	}
	if l.Ban < 0 || l.Ban > 43200 {
		return errors.New("a block lasts at most 43200 minutes")
	}
	return validSiteIDs(l.Sites)
}

// ForSite reports whether a rule for these websites (none = all) covers id.
func ForSite(sites []string, id string) bool { return len(sites) == 0 || slices.Contains(sites, id) }

func (c WAFConfig) Validate() error {
	seen := map[string]bool{}
	for _, s := range c.Sites {
		if err := s.Validate(); err != nil {
			return fmt.Errorf("%s: %w", s.Domain, err)
		}
		if seen[s.Domain] {
			return errors.New("duplicate website")
		}
		seen[s.Domain] = true
	}
	for _, l := range [][]string{c.Blacklist, c.Whitelist, c.CDNRanges} {
		if len(l) > 10000 {
			return errors.New("IP lists hold at most 10000 entries")
		}
		for _, ip := range l {
			if !ValidWAFIP(ip) {
				return fmt.Errorf("invalid IP or CIDR: %q", ip)
			}
		}
	}
	for _, l := range [][]string{c.UABlack, c.UAWhite, c.Words, c.URLBlack, c.URLWhite} {
		if len(l) > 1000 {
			return errors.New("these lists hold at most 1000 entries")
		}
	}
	for _, l := range [][]string{c.UABlack, c.UAWhite, c.Words} {
		for _, p := range l {
			if err := validWAFPattern(p); err != nil {
				return fmt.Errorf("%q: %w", p, err)
			}
		}
	}
	for _, l := range [][]string{c.URLBlack, c.URLWhite} {
		for _, p := range l {
			if !wafPathRe.MatchString(p) {
				return fmt.Errorf("%q: an address starts with / and has at most 128 characters: letters, digits, spaces and / . _ - ~ @ , + *", p)
			}
		}
	}
	for _, f := range c.Feeds {
		if !slices.Contains(WAFFeeds, f) {
			return errors.New("unknown blocklist")
		}
	}
	if len(c.Regions) > 100 || len(c.Custom) > 200 || len(c.Limits) > 50 {
		return errors.New("at most 100 region rules, 200 custom rules and 50 traffic limits")
	}
	ids := map[string]bool{}
	check := func(id string, err error) error {
		if err == nil && ids[id] {
			return errors.New("duplicate rule id")
		}
		ids[id] = true
		return err
	}
	for _, r := range c.Regions {
		if err := check(r.ID, r.Validate()); err != nil {
			return err
		}
	}
	for _, r := range c.Custom {
		if err := check(r.ID, r.Validate()); err != nil {
			return fmt.Errorf("%s: %w", r.Name, err)
		}
	}
	for _, l := range c.Limits {
		if err := check(l.ID, l.Validate()); err != nil {
			return fmt.Errorf("%s: %w", l.Name, err)
		}
	}
	if a := c.AutoBan; a.Enabled && (a.Threshold < 5 || a.Threshold > 10000 || a.Minutes < 1 || a.Minutes > 43200) {
		return errors.New("auto-ban: threshold 5-10000 blocks per minute, 1-43200 minutes")
	}
	return nil
}

// WAFJob is the payload of waf.sync.
type WAFJob struct {
	Op     string    `json:"op"` // sync | geoip
	Config WAFConfig `json:"config"`
}

// FTP / SFTP accounts. An account is a login that acts as the website's Linux user, locked
// into the website folder: SFTP through OpenSSH (chroot), FTP through Pure-FTPd virtual users.

const FTPRoot = WebRoot // SFTP chroot; each account starts in /<domain>
