package vulndb

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kitepanel/kitepanel/internal/protocol"
)

func TestCompare(t *testing.T) {
	for _, l := range [][2]string{{"5.3.1", "5.3.2"}, {"5.9", "5.10"}, {"1.0-beta1", "1.0"}, {"1.0-beta", "1.0-rc1"}, {"v8.0.0", "8.0.1"}, {"1.0", "1.0.1"}} {
		if Compare(l[0], l[1]) != -1 || Compare(l[1], l[0]) != 1 {
			t.Errorf("%s < %s", l[0], l[1])
		}
	}
	if Compare("5.3", "5.3.0") != 0 || Compare("v1.2", "1.2") != 0 {
		t.Error("equal")
	}
}

func TestLookup(t *testing.T) {
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		asked = append(asked, r.URL.Path)
		if strings.Contains(string(b)+r.URL.String()+r.UserAgent(), "itepanel") {
			t.Error("the request names the panel")
		}
		switch r.URL.Path {
		case "/core/stable-check/1.0/":
			io.WriteString(w, `{"6.0":"insecure","6.9":"outdated","7.0":"latest"}`)
		case "/plugin/contact-form-7/":
			io.WriteString(w, `{"data":{"vulnerability":[
				{"uuid":"a","name":"CF7 < 5.3.2","operator":{"min_version":null,"max_version":"5.3.2","max_operator":"lt","unfixed":"0"},"source":[{"id":"CVE-2020-35489","link":"https://x.test/1"}],"impact":{"cvss":{"severity":"c"}}},
				{"uuid":"b","name":"old","operator":{"max_version":"4.0","max_operator":"le"},"source":[],"impact":[]}]}}`)
		case "/plugin/clean/":
			io.WriteString(w, `{"error":0,"data":{"vulnerability":null}}`)
		case "/theme/gone/":
			http.NotFound(w, r)
		case "/v1/querybatch":
			io.WriteString(w, `{"results":[{"vulns":[{"id":"GHSA-1"},{"id":"OTHER-1"},{"id":"../x"}]},{}]}`)
		case "/v1/vulns/GHSA-1", "/v1/vulns/OTHER-1":
			io.WriteString(w, `{"summary":"Bad","aliases":["CVE-2024-1"],"database_specific":{"severity":"HIGH"},"affected":[{"package":{"name":"laravel/framework"},"ranges":[{"events":[{"introduced":"0"},{"fixed":"6.1"}]},{"events":[{"introduced":"7"},{"fixed":"8.83.28"}]}]}]}`)
		default:
			w.WriteHeader(500)
		}
	}))
	defer srv.Close()
	c := New()
	c.WordPress, c.WPVuln, c.OSV = srv.URL, srv.URL, srv.URL
	items := []protocol.SoftItem{{Kind: "wordpress", Name: "WordPress", Version: "6.0"}, {Kind: "plugin", Name: "contact-form-7", Version: "5.3.1"}, {Kind: "plugin", Name: "clean", Version: "1"},
		{Kind: "plugin", Name: "../evil", Version: "1"}, {Kind: "theme", Name: "gone", Version: "1"}, {Kind: "composer", Name: "laravel/framework", Version: "8.0.0"}, {Kind: "composer", Name: "a/b", Version: "1"}}
	got, err := c.Lookup(context.Background(), items)
	if err != nil || len(got) != 3 {
		t.Fatalf("%v %+v", err, got)
	}
	if got[0].Level != "high" || got[0].Fixed != "7.0" || got[1].ID != "CVE-2020-35489" || got[1].Level != "high" || got[1].Fixed != "5.3.2" || got[2].ID != "CVE-2024-1" || got[2].Fixed != "8.83.28" {
		t.Fatalf("%+v", got)
	}
	n := len(asked)
	if _, err := c.Lookup(context.Background(), items); err != nil || len(asked) != n {
		t.Errorf("not cached: %d requests, then %d", n, len(asked))
	}
	if v, _ := c.Lookup(context.Background(), []protocol.SoftItem{{Kind: "wordpress", Version: "6.9"}}); len(v) != 1 || !v[0].Outdated {
		t.Errorf("%+v", v)
	}
	if _, err := c.Lookup(context.Background(), []protocol.SoftItem{{Kind: "plugin", Name: "broken", Version: "1"}}); err == nil {
		t.Error("an error of the database was swallowed")
	}
}
