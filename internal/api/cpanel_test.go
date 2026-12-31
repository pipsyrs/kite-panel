package api

import (
	"strconv"
	"testing"
	"time"

	"github.com/kitepanel/kitepanel/internal/auth"
	"github.com/kitepanel/kitepanel/internal/spec"
)

func cpanelTestSession(user string) *cpanelSession {
	return &cpanelSession{user: user, login: spec.CpanelLogin{Host: "old.test", Port: 22, User: "root", Password: "secret"},
		accounts: []spec.CpanelAccount{{User: "ana"}}, scans: map[string]*spec.CpanelScan{}}
}

func TestCpanelSessions(t *testing.T) {
	var c cpanelSessions
	id := c.add(cpanelTestSession("u1"))
	if l, _, ok := c.get(id, "u1", "ana"); !ok || l.Password != "secret" {
		t.Fatal("own session not found")
	}
	if _, _, ok := c.get(id, "u2", "ana"); ok {
		t.Fatal("another user can use the login")
	}
	if _, _, ok := c.get(id, "u1", "budi"); ok {
		t.Fatal("an account that was not listed is accepted")
	}
	c.drop(id, "u2")
	if _, _, ok := c.get(id, "u1", "ana"); !ok {
		t.Fatal("another user can end the session")
	}
	c.by[id].until = time.Now().Add(-time.Second)
	if _, _, ok := c.get(id, "u1", "ana"); ok {
		t.Fatal("an old session still works")
	}
	for i := range cpanelMax + 5 {
		c.add(cpanelTestSession("u" + strconv.Itoa(i)))
	}
	if len(c.by) != cpanelMax {
		t.Fatal(len(c.by))
	}
}

func TestCpanelAccess(t *testing.T) {
	login := map[string]any{"host": "old.test", "port": 22, "user": "root", "password": "x"}
	p := newTestPanel(t, auth.RoleAdmin)
	if rec, _ := p.do("POST", "/api/cpanel", login); rec.Code != 401 {
		t.Fatal("without login:", rec.Code)
	}
	p.login("")
	for _, in := range []map[string]any{{}, {"host": "https://old.test", "port": 22, "user": "root", "password": "x"}, {"host": "old.test", "port": 22, "user": "-oX", "password": "x"}, {"host": "old.test", "port": 22, "user": "root"}} {
		if rec, m := p.do("POST", "/api/cpanel", in); rec.Code != 422 {
			t.Error(in, rec.Code, m)
		}
	}
	id := p.s.cpanel.add(cpanelTestSession("someone else"))
	for _, x := range [][2]string{{"GET", ""}, {"POST", "/import"}} {
		if rec, _ := p.do(x[0], "/api/cpanel/"+id+"/ana"+x[1], map[string]any{"domains": []string{"ana.test"}}); rec.Code != 404 {
			t.Error(x, rec.Code)
		}
	}

	v := newTestPanel(t, auth.RoleViewer)
	v.login("")
	if rec, _ := v.do("POST", "/api/cpanel", login); rec.Code != 403 {
		t.Fatal("viewer:", rec.Code)
	}
}
