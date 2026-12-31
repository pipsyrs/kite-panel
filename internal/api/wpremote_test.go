package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/kitepanel/kitepanel/internal/auth"
	"github.com/kitepanel/kitepanel/internal/store"
)

func addTestRemote(t *testing.T, p *testPanel) *store.WPRemote {
	t.Helper()
	x := &store.WPRemote{URL: "https://far.test", RemoteID: "aa", Key: p.s.sealer.Seal(base64.StdEncoding.EncodeToString(make([]byte, 32)))}
	if err := p.st.SaveWPRemote(context.Background(), x); err != nil {
		t.Fatal(err)
	}
	data := `{"version":"7.1","new":"7.2","php":"8.4","connector":"1.0.0","plugins":[{"name":"a/a.php","version":"1","new":"2"}]}`
	if err := p.st.SetWPRemoteInfo(context.Background(), x.ID, data, ""); err != nil {
		t.Fatal(err)
	}
	return x
}

func TestRemoteList(t *testing.T) {
	p := newTestPanel(t, auth.RoleAdmin)
	p.login("")
	x := addTestRemote(t, p)
	rec, m := p.do("GET", "/api/wp-remotes", nil)
	if rec.Code != 200 || strings.Contains(rec.Body.String(), x.Key) {
		t.Fatal(rec.Code, rec.Body)
	}
	row := m["sites"].([]any)[0].(map[string]any)
	if row["name"] != "far.test" || row["updates"] != 2.0 || row["php_version"] != "8.4" {
		t.Fatal(row)
	}
	// Connecting the same address again keeps one row, with the new key.
	again := &store.WPRemote{URL: x.URL, RemoteID: "bb", Key: "k"}
	if err := p.st.SaveWPRemote(context.Background(), again); err != nil || again.ID != x.ID {
		t.Fatal(err, again.ID, x.ID)
	}
	if rec, _ := p.do("GET", "/api/wp-remotes/plugin", nil); rec.Code != 200 || !bytes.HasPrefix(rec.Body.Bytes(), []byte("PK")) {
		t.Fatal(rec.Code)
	}
	for _, in := range []map[string]string{{}, {"code": "x"}, {"url": "http://a.test", "username": "u", "password": "p"}, {"url": "https://127.0.0.1", "username": "u", "password": "p"},
		{"url": "https://b.test", "code": "kp1_" + base64.RawURLEncoding.EncodeToString([]byte(`{"u":"https://a.test","c":"`+strings.Repeat("a", 64)+`"}`))}} {
		if rec, m := p.do("POST", "/api/wp-remotes", in); rec.Code != 422 {
			t.Error(in, rec.Code, m)
		}
	}
	if rec, _ := p.do("POST", "/api/wp-remotes/"+x.ID+"/change", map[string]any{"ops": []map[string]string{{"do": "delete", "kind": "plugin", "name": "../x.php"}}}); rec.Code != 422 {
		t.Fatal(rec.Code)
	}
	if rec, m := p.do("DELETE", "/api/wp-remotes/"+x.ID, nil); rec.Code != 200 || m["told"] != false {
		t.Fatal(rec.Code, m)
	}
	if l, _ := p.st.ListWPRemotes(context.Background()); len(l) != 0 {
		t.Fatal("still listed")
	}
}

func TestRemoteAccess(t *testing.T) {
	for _, role := range []string{auth.RoleDeveloper, auth.RoleViewer} {
		p := newTestPanel(t, role)
		p.login("")
		x := addTestRemote(t, p)
		for _, c := range [][2]string{{"GET", ""}, {"POST", ""}, {"GET", "/plugin"}, {"GET", "/" + x.ID}, {"DELETE", "/" + x.ID}, {"POST", "/" + x.ID + "/change"}, {"POST", "/" + x.ID + "/login"}, {"POST", "/check"}} {
			if rec, _ := p.do(c[0], "/api/wp-remotes"+c[1], map[string]any{}); rec.Code != 403 {
				t.Error(role, c, rec.Code)
			}
		}
	}
}

// A website that cannot be reached ends the job as failed, with the reason in its log.
func TestRemoteChangeJob(t *testing.T) {
	p := newTestPanel(t, auth.RoleAdmin)
	p.login("")
	if err := p.st.CreateServer(context.Background(), &store.Server{Name: "local"}); err != nil {
		t.Fatal(err)
	}
	x := addTestRemote(t, p)
	if _, err := p.st.DB.Exec(`UPDATE wp_remotes SET url='https://127.0.0.1:1'`); err != nil {
		t.Fatal(err)
	}
	rec, m := p.do("POST", "/api/wp-remotes/"+x.ID+"/change", map[string]any{"update_all": true})
	if rec.Code != 202 {
		t.Fatal(rec.Code, m)
	}
	id := m["id"].(string)
	for range 200 {
		if j, err := p.st.JobByID(context.Background(), id); err == nil && !store.JobOpen(j.Status) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	j, _ := p.st.JobByID(context.Background(), id)
	if j.Status != store.JobFailed || !strings.Contains(j.Output, "own network") {
		b, _ := json.Marshal(j)
		t.Fatal(string(b))
	}
}
