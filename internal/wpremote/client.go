// Package wpremote manages WordPress websites on other servers through the connector plugin.
package wpremote

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"strings"
	"syscall"
	"time"

	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
	"github.com/kitepanel/kitepanel/internal/wpkit"
)

const (
	maxAnswer = 8 << 20
	signText  = "kitepanel-connector-v1\n" // the connector signs nothing else with this key
	mark      = "\nKP-RESULT:"
	codeStart = "kp1_"
)

// Site is a connected website.
type Site struct {
	URL string             // address of WordPress, without a slash at the end
	ID  string             // given by the connector
	Key ed25519.PrivateKey // only the panel has it
}

// Info is what a website says about itself.
type Info struct {
	protocol.WPInfo
	PHP       string `json:"php"`
	Connector string `json:"connector"`
}

type Client struct {
	http *http.Client
	wait time.Duration // between two questions about a task whose answer was lost
}

// AllowPrivate lets tests reach local servers.
var AllowPrivate = false

var internalNets = func() (l []netip.Prefix) {
	for _, s := range []string{"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "198.18.0.0/15", "240.0.0.0/4", "64:ff9b::/96", "64:ff9b:1::/48", "2002::/16", "2001::/32"} {
		l = append(l, netip.MustParsePrefix(s))
	}
	return l
}()

var errInternal = errors.New("this address is inside the server's own network; websites on this server are under This server")

func public(a netip.Addr) bool {
	a = a.Unmap()
	if !a.IsGlobalUnicast() || a.IsPrivate() {
		return false
	}
	for _, p := range internalNets {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

// New makes a client that reaches public addresses only, checked on the address really dialled,
// and follows no redirect. roots is for tests; nil uses the system's certificates.
func New(roots *x509.CertPool) *Client {
	d := &net.Dialer{Timeout: 15 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		a, err := netip.ParseAddrPort(address)
		if err != nil || !AllowPrivate && !public(a.Addr()) {
			return errInternal
		}
		return nil
	}}
	return &Client{wait: 5 * time.Second, http: &http.Client{
		Transport: &http.Transport{DialContext: d.DialContext, Proxy: nil, TLSHandshakeTimeout: 15 * time.Second, IdleConnTimeout: 30 * time.Second,
			TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// siteURL checks and cleans the address of a WordPress.
func siteURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || len(raw) > 300 || strings.ContainsAny(u.Host, " \t\r\n") {
		return "", errors.New("the address of the website is not valid")
	}
	if u.Scheme != "https" {
		return "", errors.New("the website needs HTTPS: its address must start with https://")
	}
	p := strings.TrimRight(path.Clean("/"+u.Path), "/")
	return (&url.URL{Scheme: "https", Host: strings.ToLower(u.Host), Path: p}).String(), nil
}

// parseCode reads the address and the secret out of a connection code.
func parseCode(code string) (site, secret string, err error) {
	bad := errors.New("this is not a connection code: copy all of it from Settings → KitePanel in WordPress")
	b, ok := strings.CutPrefix(strings.Join(strings.Fields(code), ""), codeStart)
	if !ok || len(b) > 2000 {
		return "", "", bad
	}
	raw, err := base64.RawURLEncoding.DecodeString(b)
	if err != nil {
		return "", "", bad
	}
	var c struct{ U, C string }
	if json.Unmarshal(raw, &c) != nil || len(c.C) != 64 {
		return "", "", bad
	}
	site, err = siteURL(c.U)
	return site, c.C, err
}

// Error is a failure the website itself reports.
type Error struct{ Msg string }

func (e *Error) Error() string { return e.Msg }

// lostError is a request whose outcome is not known: a proxy or the network gave up first.
type lostError struct{ err error }

func (e *lostError) Error() string { return e.err.Error() }
func (e *lostError) Unwrap() error { return e.err }

var refusals = map[string]string{
	"disconnected": "the website is not connected to this panel any more: connect it again",
	"signature":    "the website is connected to another panel, or was connected again: connect it here again",
	"repeated":     "the website refused a repeated request: try again",
	"code":         "the connection code is wrong, was used already or is older than 30 minutes: create a new one",
	"multisite":    "a WordPress network (multisite) cannot be connected",
	"request":      "the website did not understand the panel: update the KitePanel Connector plugin",
}

type answer struct {
	Refused string          `json:"refused"`
	Time    int64           `json:"time"`
	Data    json.RawMessage `json:"data"`
	Error   string          `json:"error"`
	Log     string          `json:"log"`
}

// reason says in plain words why a website could not be reached.
func reason(err error) error {
	var cert *tls.CertificateVerificationError
	var dns *net.DNSError
	switch {
	case errors.Is(err, errInternal):
		return errInternal
	case errors.As(err, &cert):
		return errors.New("the SSL certificate of the website is not valid")
	case errors.As(err, &dns):
		return errors.New("the domain of the website was not found")
	case errors.Is(err, context.DeadlineExceeded):
		return errors.New("the website did not answer in time")
	}
	return errors.New("the website cannot be reached")
}

// neverSent reports whether no connection was made, so the website cannot have done anything.
func neverSent(err error) bool {
	var cert *tls.CertificateVerificationError
	var op *net.OpError
	return errors.As(err, &cert) || errors.As(err, &op) && op.Op == "dial"
}

func (c *Client) post(ctx context.Context, site string, msg, sig []byte) (*answer, error) {
	form := url.Values{"action": {"kitepanel"}, "m": {base64.StdEncoding.EncodeToString(msg)}, "s": {base64.StdEncoding.EncodeToString(sig)}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, site+"/wp-admin/admin-ajax.php", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", "KitePanel-Connector/1")
	res, err := c.http.Do(req)
	if err != nil {
		if neverSent(err) {
			return nil, reason(err)
		}
		return nil, &lostError{reason(err)}
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, maxAnswer))
	if err != nil {
		return nil, &lostError{reason(err)}
	}
	if i := bytes.LastIndex(b, []byte(mark)); i >= 0 {
		line, _, _ := bytes.Cut(b[i+len(mark):], []byte("\n"))
		var a answer
		if json.Unmarshal(line, &a) == nil {
			return &a, nil
		}
	}
	switch s := res.StatusCode; {
	case s >= 300 && s < 400:
		return nil, errors.New("the website sends visitors to another address: use that address in WordPress and connect it again")
	case s == 401 || s == 403 || s == 406 || s == 429:
		return nil, errors.New("a firewall, a password or a security plugin of the website blocks the panel")
	case s == 400 || s == 404 || s == 200:
		return nil, errors.New("the KitePanel Connector plugin does not answer: check that it is installed and active")
	default:
		return nil, &lostError{fmt.Errorf("the website answered with error %d", s)}
	}
}

func (a *answer) into(out any) error {
	switch {
	case a.Refused == "clock":
		return fmt.Errorf("the clocks differ by %s: correct the time of the panel's server or of the website", time.Since(time.Unix(a.Time, 0)).Abs().Round(time.Minute))
	case a.Refused != "":
		if m := refusals[a.Refused]; m != "" {
			return errors.New(m)
		}
		return errors.New("the website refused the request")
	case a.Error != "":
		return &Error{clean(a.Error)}
	case out != nil && json.Unmarshal(a.Data, out) != nil:
		return errors.New("the website gave an answer the panel cannot read")
	}
	return nil
}

func clean(s string) string {
	s, _, _ = strings.Cut(s, "Stack trace:") // of a PHP error
	s = strings.Join(strings.Fields(strings.ToValidUTF8(s, "")), " ")
	if len(s) > 500 {
		s = strings.ToValidUTF8(s[:500], "") + "…"
	}
	return s
}

func nonce() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (c *Client) ask(ctx context.Context, s Site, do, id string, args any) (*answer, error) {
	msg, err := json.Marshal(map[string]any{"do": do, "id": s.ID, "ts": time.Now().Unix(), "nonce": id, "args": args})
	if err != nil {
		return nil, err
	}
	return c.post(ctx, s.URL, msg, ed25519.Sign(s.Key, append([]byte(signText), msg...)))
}

// call is a request that is over quickly.
func (c *Client) call(ctx context.Context, s Site, do string, args, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	a, err := c.ask(ctx, s, do, nonce(), args)
	if err != nil {
		return err
	}
	return a.into(out)
}

// Pair connects a website with the code its connector shows.
func (c *Client) Pair(ctx context.Context, code, panel string) (Site, error) {
	site, secret, err := parseCode(code)
	if err != nil {
		return Site{}, err
	}
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return Site{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	msg, _ := json.Marshal(map[string]string{"do": "pair", "code": secret, "key": base64.StdEncoding.EncodeToString(pub), "panel": panel})
	a, err := c.post(ctx, site, msg, nil)
	if err != nil {
		return Site{}, err
	}
	var r struct{ ID string }
	if err := a.into(&r); err != nil {
		return Site{}, err
	}
	if b, err := hex.DecodeString(r.ID); err != nil || len(b) != 16 {
		return Site{}, errors.New("the website gave an answer the panel cannot read")
	}
	return Site{URL: site, ID: r.ID, Key: key}, nil
}

// Info asks a website about itself; with refresh it looks for updates first.
func (c *Client) Info(ctx context.Context, s Site, refresh bool) (*Info, error) {
	args := map[string]string{}
	if refresh {
		args["KP_REFRESH"] = "1"
	}
	var i Info
	if err := c.call(ctx, s, "info", args, &i); err != nil {
		return nil, err
	}
	wpkit.Clean(&i.WPInfo)
	i.Version, i.PHP, i.Connector = wpkit.Version(i.Version), wpkit.Version(i.PHP), wpkit.Version(i.Connector)
	i.Broken, i.Dir, i.DB, i.Tables = "", "", "", nil
	for n := range i.Plugins {
		if p := &i.Plugins[n]; p.Name == wpkit.ConnectorFile { // it comes from the panel, not from wordpress.org
			p.New, p.NeedsPHP = "", ""
			if i.Connector != wpkit.ConnectorVersion {
				p.New = wpkit.ConnectorVersion
			}
		}
	}
	return &i, nil
}

// Login makes a one-time address that signs in to wp-admin.
func (c *Client) Login(ctx context.Context, s Site, user int64) (string, error) {
	var r struct{ URL string }
	if err := c.call(ctx, s, "login", map[string]int64{"user": user}, &r); err != nil {
		return "", err
	}
	want, _ := url.Parse(s.URL)
	if u, err := url.Parse(r.URL); err != nil || u.Scheme != "https" || u.User != nil || !strings.EqualFold(u.Host, want.Host) {
		return "", errors.New("the website gave a sign-in address on another domain")
	}
	return r.URL, nil
}

// Disconnect makes the website forget the panel.
func (c *Client) Disconnect(ctx context.Context, s Site) error {
	return c.call(ctx, s, "disconnect", nil, nil)
}

// Change makes one change. before is what the website said last: a change that stops WordPress
// from loading is taken back with it.
func (c *Client) Change(ctx context.Context, s Site, op spec.WPOp, before *Info, log func(string)) error {
	if op.Kind == "plugin" && op.Name == wpkit.ConnectorFile {
		if op.Do != "update" {
			return errors.New("this is the connection to the panel: disconnect the website instead")
		}
		return c.call(ctx, s, "self", map[string]string{"php": base64.StdEncoding.EncodeToString([]byte(wpkit.ConnectorPHP()))}, nil)
	}
	args := map[string]string{"KP_DO": op.Do, "KP_KIND": op.Kind, "KP_NAME": op.Name}
	if op.Activate {
		args["KP_ACTIVATE"] = "1"
	}
	err := c.task(ctx, s, "op", args, log)
	if err == nil && op.Kind == "core" { // the new version finishes its own update
		err = c.task(ctx, s, "database", nil, log)
	}
	if ctx.Err() != nil || op.Kind == "core" || op.Do == "deactivate" || op.Do == "delete" {
		return err
	}
	perr := c.call(ctx, s, "ping", nil, nil)
	if perr == nil || ctx.Err() != nil {
		return err
	}
	undo := map[string]string{}
	if op.Kind == "plugin" {
		undo["plugin"] = pluginFile(op.Name, before)
	} else {
		undo["stylesheet"], undo["template"] = themesOf(before)
	}
	if (undo["plugin"] != "" || undo["stylesheet"] != "") && c.call(ctx, s, "undo", undo, nil) == nil && c.call(ctx, s, "ping", nil, nil) == nil {
		return errors.New("WordPress did not load any more, so it was turned off again")
	}
	return fmt.Errorf("WordPress does not load any more: %w", perr)
}

// pluginFile is the file of a plugin that was just installed under its name on wordpress.org.
func pluginFile(name string, before *Info) string {
	if spec.ValidWPPlugin(name) {
		return name
	}
	if before != nil {
		for _, p := range before.Plugins {
			if strings.HasPrefix(p.Name, name+"/") {
				return p.Name
			}
		}
	}
	return name + "/" + name + ".php" // the usual name; another one is found by the check afterwards
}

func themesOf(i *Info) (stylesheet, template string) {
	if i == nil {
		return "", ""
	}
	for _, t := range i.Themes {
		if t.Active {
			stylesheet = t.Name
		}
		if t.Parent {
			template = t.Name
		}
	}
	if template == "" {
		template = stylesheet
	}
	return stylesheet, template
}

// task runs something that can take minutes. Proxies often give up earlier, while WordPress
// goes on: then the panel asks for the result until it is there.
func (c *Client) task(ctx context.Context, s Site, do string, args any, log func(string)) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	id := nonce()
	a, err := c.ask(ctx, s, do, id, args)
	var lost *lostError
	if errors.As(err, &lost) {
		log("The connection ended before the answer; waiting for the website to finish.")
		a, err = c.result(ctx, s, id, err)
	}
	if err != nil {
		return err
	}
	for l := range strings.Lines(a.Log) {
		if l = clean(l); l != "" {
			log(l)
		}
	}
	return a.into(nil)
}

func (c *Client) result(ctx context.Context, s Site, id string, lost error) (*answer, error) {
	for unknown, dead := 0, 0; ; {
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("%w; whether the change was made is not known, so check the website", lost)
		case <-time.After(c.wait):
		}
		var r struct {
			answer
			State string `json:"state"`
		}
		switch err := c.call(ctx, s, "result", map[string]string{"op": id}, &r); {
		case err != nil: // in maintenance mode during its own update
		case r.State == "done":
			return &r.answer, nil
		case r.State == "dead": // more than once: a lost database connection looks the same for a while
			if dead++; dead >= 12 {
				return nil, errors.New("the website stopped before it was done, for example because its PHP was restarted: check it and try again")
			}
		case r.State == "none":
			if unknown++; unknown >= 3 {
				return nil, lost // it never arrived
			}
		}
	}
}

// CodeSite is the address a connection code belongs to.
func CodeSite(code string) (string, error) {
	site, _, err := parseCode(code)
	return site, err
}
