package vulndb

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSearch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch {
		case r.URL.Path == "/plugins/info/1.2/" && q.Get("action") == "query_plugins" && q.Get("request[search]") == "a & b":
			io.WriteString(w, `{"info":{},"plugins":[{"slug":"x","name":"X &#8211; <b>one</b>","version":"1.0","active_installs":10,"short_description":"Text"}]}`)
		case r.URL.Path == "/themes/info/1.2/" && q.Get("request[browse]") == "popular":
			io.WriteString(w, `{"themes":[{"slug":"t","name":"T","version":false,"description":"Long"}]}`)
		default:
			t.Error(r.URL)
		}
	}))
	defer srv.Close()
	c := New()
	c.WordPress = srv.URL
	l, err := c.Search(context.Background(), "plugin", "a & b")
	if err != nil || len(l) != 1 || l[0] != (Extension{Slug: "x", Title: "X – one", Version: "1.0", Installs: 10, Text: "Text"}) {
		t.Fatal(l, err)
	}
	if l, err = c.Search(context.Background(), "theme", ""); err != nil || len(l) != 1 || l[0].Text != "Long" || l[0].Version != "" {
		t.Fatal(l, err)
	}
	if _, err := c.Search(context.Background(), "core", ""); err == nil {
		t.Fatal("unknown kind")
	}
}
