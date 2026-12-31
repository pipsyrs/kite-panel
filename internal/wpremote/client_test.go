package wpremote

import (
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kitepanel/kitepanel/internal/spec"
	"github.com/kitepanel/kitepanel/internal/wpkit"
)

// fakeSite answers like the connector.
type fakeSite struct {
	*httptest.Server
	mu    sync.Mutex
	key   ed25519.PublicKey
	seen  map[string]bool
	did   []string
	reply func(do string, args map[string]string) string // overrides the answer
}

const fakeID = "00112233445566778899aabbccddeeff"

func newFake(t *testing.T) (*fakeSite, *Client, Site) {
	t.Helper()
	AllowPrivate = true
	t.Cleanup(func() { AllowPrivate = false })
	f := &fakeSite{seen: map[string]bool{}}
	f.Server = httptest.NewTLSServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.Close)
	pool := x509.NewCertPool()
	pool.AddCert(f.Certificate())
	c := New(pool)
	c.wait = 10 * time.Millisecond
	s, err := c.Pair(context.Background(), makeCode(f.URL, strings.Repeat("a", 64)), "Panel")
	if err != nil {
		t.Fatal(err)
	}
	return f, c, s
}

func makeCode(site, secret string) string {
	b, _ := json.Marshal(map[string]string{"u": site, "c": secret})
	return codeStart + base64.RawURLEncoding.EncodeToString(b)
}

func (f *fakeSite) serve(w http.ResponseWriter, r *http.Request) {
	m, _ := base64.StdEncoding.DecodeString(r.FormValue("m"))
	sig, _ := base64.StdEncoding.DecodeString(r.FormValue("s"))
	var d struct {
		Do, ID, Nonce, Code, Key string
		TS                       int64
		Args                     map[string]string
	}
	_ = json.Unmarshal(m, &d)
	f.mu.Lock()
	defer f.mu.Unlock()
	say := func(s string) { fmt.Fprintf(w, "<b>noise of a plugin</b>%s%s\n", mark, s) }
	if d.Do == "pair" {
		f.key, _ = base64.StdEncoding.DecodeString(d.Key)
		say(`{"data":{"id":"` + fakeID + `"},"error":""}`)
		return
	}
	switch {
	case !ed25519.Verify(f.key, append([]byte(signText), m...), sig) || d.ID != fakeID:
		say(`{"refused":"signature"}`)
		return
	case f.seen[d.Nonce]:
		say(`{"refused":"repeated"}`)
		return
	}
	f.seen[d.Nonce] = true
	f.did = append(f.did, d.Do)
	if f.reply != nil {
		if s := f.reply(d.Do, d.Args); s == "502" {
			w.WriteHeader(502)
			return
		} else if s != "" {
			say(s)
			return
		}
	}
	say(`{"data":true,"error":""}`)
}

func TestSigned(t *testing.T) {
	f, c, s := newFake(t)
	if err := c.call(context.Background(), s, "ping", nil, nil); err != nil {
		t.Fatal(err)
	}
	other := s
	_, other.Key, _ = ed25519.GenerateKey(nil)
	if err := c.call(context.Background(), other, "ping", nil, nil); err == nil || !strings.Contains(err.Error(), "another panel") {
		t.Fatal("a wrong key was accepted", err)
	}
	if len(f.did) != 1 {
		t.Fatal(f.did)
	}
}

func TestInfoAndLogin(t *testing.T) {
	f, c, s := newFake(t)
	f.reply = func(do string, _ map[string]string) string {
		if do == "login" {
			return `{"data":{"url":"https://evil.test/x"}}`
		}
		return `{"data":{"version":"7.2","php":"8.4.1","connector":"0.9","dir":"/x","db":"secret","plugins":[{"name":"` + wpkit.ConnectorFile + `","version":"0.9"},{"name":"../x.php"}]}}`
	}
	i, err := c.Info(context.Background(), s, true)
	if err != nil {
		t.Fatal(err)
	}
	if i.Version != "7.2" || i.PHP != "8.4.1" || i.DB != "" || len(i.Plugins) != 1 || i.Plugins[0].New != wpkit.ConnectorVersion {
		t.Fatalf("%+v", i)
	}
	if u, err := c.Login(context.Background(), s, 0); err == nil {
		t.Fatal("a sign-in address on another domain was accepted: " + u)
	}
}

// A proxy that gives up does not make a finished update look failed, nor run it twice.
func TestLostAnswer(t *testing.T) {
	f, c, s := newFake(t)
	asked := 0
	f.reply = func(do string, _ map[string]string) string {
		switch do {
		case "op":
			return "502"
		case "result":
			if asked++; asked < 3 {
				return `{"data":{"state":"run"}}`
			}
			return `{"data":{"state":"done","error":"","log":"Updated.","data":null}}`
		}
		return ""
	}
	var log []string
	op := spec.WPOp{Do: "update", Kind: "plugin", Name: "a/a.php"}
	if err := c.Change(context.Background(), s, op, nil, func(l string) { log = append(log, l) }); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.did, " "); got != "op result result result ping" || log[len(log)-1] != "Updated." {
		t.Fatal(got, log)
	}
	f.reply = func(do string, _ map[string]string) string {
		return map[string]string{"op": "502", "result": `{"data":{"state":"none"}}`}[do]
	}
	if err := c.Change(context.Background(), s, op, nil, func(string) {}); err == nil {
		t.Fatal("a change that never arrived counts as done")
	}
	f.reply = func(do string, _ map[string]string) string {
		return map[string]string{"op": "502", "result": `{"data":{"state":"dead"}}`}[do]
	}
	if err := c.Change(context.Background(), s, op, nil, func(string) {}); err == nil || !strings.Contains(err.Error(), "stopped before") {
		t.Fatal("a task that died is waited for", err)
	}
}

// A plugin that breaks WordPress is turned off again.
func TestUndo(t *testing.T) {
	f, c, s := newFake(t)
	broken, undone := false, ""
	f.reply = func(do string, a map[string]string) string {
		switch do {
		case "op":
			broken = true
		case "undo":
			broken, undone = false, a["plugin"]
		case "ping":
			if broken {
				return "502"
			}
		}
		return ""
	}
	err := c.Change(context.Background(), s, spec.WPOp{Do: "activate", Kind: "plugin", Name: "bad/bad.php"}, nil, func(string) {})
	if err == nil || undone != "bad/bad.php" || !strings.Contains(err.Error(), "turned off again") {
		t.Fatal(err, undone)
	}
	if err := c.Change(context.Background(), s, spec.WPOp{Do: "delete", Kind: "plugin", Name: wpkit.ConnectorFile}, nil, func(string) {}); err == nil {
		t.Fatal("the connection deleted itself")
	}
}

func TestAddresses(t *testing.T) {
	for in, want := range map[string]string{
		"https://A.test/": "https://a.test", "https://a.test/blog//": "https://a.test/blog", "http://a.test": "", "https://u:p@a.test": "",
		"https://": "", "https://a.test/?x=1": "", "ftp://a.test": "", "": "",
	} {
		if got, _ := siteURL(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
	for in, want := range map[string]string{
		"https://a.test": "https://a.test/wp-login.php", "https://a.test/blog/wp-admin/": "https://a.test/blog/wp-login.php",
		"https://a.test/enter": "https://a.test/enter", "https://a.test/wp-login.php?redirect_to=x": "https://a.test/wp-login.php",
	} {
		if u, err := loginURL(in); err != nil || u.String() != want {
			t.Errorf("%q: %v %v", in, u, err)
		}
	}
	for _, code := range []string{"", "kp1_", "kp1_e30", makeCode("https://a.test", "short"), makeCode("http://a.test", strings.Repeat("a", 64))} {
		if _, _, err := parseCode(code); err == nil {
			t.Errorf("accepted %q", code)
		}
	}
	if _, _, err := parseCode(" " + strings.Replace(makeCode("https://a.test", strings.Repeat("a", 64)), "kp1_ey", "kp1_ey\n ", 1)); err != nil {
		t.Error("a code broken over two lines:", err)
	}
}

func TestPublicOnly(t *testing.T) {
	for _, a := range []string{"127.0.0.1", "10.0.0.1", "172.17.0.1", "192.168.1.1", "169.254.169.254", "100.64.0.1", "0.0.0.0", "::1", "fd00::1", "fe80::1", "::ffff:127.0.0.1", "64:ff9b::7f00:1", "2002:7f00:1::", "224.0.0.1"} {
		if public(netip.MustParseAddr(a)) {
			t.Error(a)
		}
	}
	for _, a := range []string{"1.1.1.1", "2606:4700::1111"} {
		if !public(netip.MustParseAddr(a)) {
			t.Error(a)
		}
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("reached an internal address") }))
	defer srv.Close()
	c := New(nil)
	c.http.Transport.(*http.Transport).TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	_, err := c.Pair(context.Background(), makeCode(srv.URL, hex.EncodeToString(make([]byte, 32))), "")
	if err == nil || !strings.Contains(err.Error(), "own network") {
		t.Fatal(err)
	}
	if _, err := c.Install(context.Background(), srv.URL, "u", "p"); err == nil || !strings.Contains(err.Error(), "own network") {
		t.Fatal(err)
	}
}
