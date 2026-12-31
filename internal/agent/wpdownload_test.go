package agent

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

type wpAnswer struct {
	code  int
	body  string
	retry string
}

// wpServer answers for wordpress.org; a URL's last answer is repeated.
func wpServer(t *testing.T, answers map[string][]wpAnswer) (*Executor, *[]string, *[]string) {
	t.Helper()
	old := fetchWaits
	fetchWaits = []time.Duration{time.Millisecond, time.Millisecond}
	t.Cleanup(func() { fetchWaits = old })
	t.Setenv("TMPDIR", t.TempDir())
	var asked, log []string
	e := NewExecutor(OSInfo{}, false, func(l string) { log = append(log, l) })
	e.http = &http.Client{Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
		u := r.URL.String()
		asked = append(asked, u)
		a := wpAnswer{code: 404}
		if l := answers[u]; len(l) > 0 {
			a = l[0]
			if len(l) > 1 {
				answers[u] = l[1:]
			}
		}
		h := http.Header{}
		if a.retry != "" {
			h.Set("Retry-After", a.retry)
		}
		return &http.Response{StatusCode: a.code, Header: h, Body: io.NopCloser(strings.NewReader(a.body)), Request: r}, nil
	})}
	return e, &asked, &log
}

const (
	wpAPI  = "https://api.wordpress.org/core/version-check/1.7/"
	wpMain = "https://downloads.wordpress.org/release/wordpress-7.2.tar.gz"
	wpBack = "https://wordpress.org/wordpress-7.2.tar.gz"
)

func TestFetchWordPress(t *testing.T) {
	const data = "archive"
	h := sha1.Sum([]byte(data))
	sum := wpAnswer{code: 200, body: hex.EncodeToString(h[:]) + "\n"}
	api, file, busy := wpAnswer{code: 200, body: `{"offers":[{"version":"7.2"}]}`}, wpAnswer{code: 200, body: data}, wpAnswer{code: 429}
	for name, tc := range map[string]struct {
		answers map[string][]wpAnswer
		asked   int
		err     string // "" = downloaded
	}{
		"first host":      {map[string][]wpAnswer{wpAPI: {api}, wpMain + ".sha1": {sum}, wpMain: {file}}, 3, ""},
		"busy for a bit":  {map[string][]wpAnswer{wpAPI: {api}, wpMain + ".sha1": {busy, sum}, wpMain: {{code: 503}, file}}, 5, ""},
		"second host":     {map[string][]wpAnswer{wpAPI: {api}, wpMain + ".sha1": {busy}, wpBack + ".sha1": {sum}, wpBack: {file}}, 6, ""},
		"bad first copy":  {map[string][]wpAnswer{wpAPI: {api}, wpMain + ".sha1": {sum}, wpMain: {{code: 200, body: "evil"}}, wpBack + ".sha1": {sum}, wpBack: {file}}, 5, ""},
		"both bad":        {map[string][]wpAnswer{wpAPI: {api}, wpMain + ".sha1": {sum}, wpMain: {{code: 200, body: "evil"}}, wpBack + ".sha1": {sum}, wpBack: {{code: 200, body: "evil"}}}, 5, "checksum mismatch"},
		"both limited":    {map[string][]wpAnswer{wpAPI: {api}, wpMain + ".sha1": {busy}, wpBack + ".sha1": {busy}}, 7, "try again in a few hours"},
		"long wait asked": {map[string][]wpAnswer{wpAPI: {{code: 429, retry: "3600"}}}, 1, "try again in a few hours"},
		"not found":       {map[string][]wpAnswer{wpAPI: {api}}, 3, "HTTP 404"},
	} {
		t.Run(name, func(t *testing.T) {
			e, asked, _ := wpServer(t, tc.answers)
			f, err := e.fetchWordPress(context.Background())
			if len(*asked) != tc.asked {
				t.Errorf("%d requests, want %d: %v", len(*asked), tc.asked, *asked)
			}
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("error %v, want %q", err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer os.Remove(f.Name())
			defer f.Close()
			if b, _ := io.ReadAll(f); string(b) != data {
				t.Errorf("got %q", b)
			}
		})
	}
}

// A cancelled task does not wait for the next try.
func TestFetchStops(t *testing.T) {
	e, asked, _ := wpServer(t, map[string][]wpAnswer{wpAPI: {{code: 429}}})
	fetchWaits = []time.Duration{time.Minute}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := e.fetch(ctx, wpAPI, 100); err != context.DeadlineExceeded || len(*asked) != 1 {
		t.Errorf("%v after %d requests", err, len(*asked))
	}
}

func TestRetryAfter(t *testing.T) {
	for in, want := range map[string]time.Duration{"": 0, "x": 0, "-5": 0, "7": 7 * time.Second, "99999999999": 24 * time.Hour, "Mon, 02 Jan 2006 15:04:05 GMT": 0} {
		if got := retryAfter(in); got != want {
			t.Errorf("%q: %s, want %s", in, got, want)
		}
	}
}

// A refused download is reported before the website, certificate or database exist.
func TestInstallRefusedDownload(t *testing.T) {
	e, _, log := wpServer(t, map[string][]wpAnswer{wpAPI: {{code: 429}}})
	i := installFor("wordpress")
	i.Site.Domain = "refused-download.test"
	raw, err := e.SiteInstall(context.Background(), i)
	if err == nil || !strings.Contains(string(raw), `"untouched":true`) || strings.Contains(string(raw), `"site":true`) {
		t.Errorf("result %s, %v", raw, err)
	}
	if all := strings.Join(*log, "\n"); strings.Contains(all, "] Website") || strings.Contains(all, "] Database") {
		t.Errorf("something was created:\n%s", all)
	}
}
