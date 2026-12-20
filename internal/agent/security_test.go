package agent

import (
	"slices"
	"strings"
	"testing"

	"github.com/kitepanel/kitepanel/internal/spec"
)

func TestParseUFW(t *testing.T) {
	numbered := `Status: active

     To                         Action      From
     --                         ------      ----
[ 1] 22/tcp                     ALLOW IN    Anywhere
[ 2] 80,443/tcp                 ALLOW IN    Anywhere                   # web
[ 3] 3306                       DENY IN     10.0.0.0/8
[ 4] 22/tcp (v6)                ALLOW IN    Anywhere (v6)
`
	verbose := "Status: active\nLogging: on (low)\nDefault: deny (incoming), allow (outgoing), disabled (routed)\n"
	st := parseUFW(numbered, verbose)
	if !st.Active || st.Incoming != "deny" || st.Outgoing != "allow" || len(st.Rules) != 4 {
		t.Fatalf("%+v", st)
	}
	if r := st.Rules[1]; r.To != "80,443/tcp" || r.Comment != "web" || r.Action != "ALLOW IN" {
		t.Errorf("%+v", r)
	}
	if r := st.Rules[2]; r.From != "10.0.0.0/8" || r.Action != "DENY IN" {
		t.Errorf("%+v", r)
	}
	if !st.Rules[3].V6 || !keepsAccess(st.Rules[0], []int{22}) || keepsAccess(st.Rules[2], []int{22}) {
		t.Error("v6 / keepsAccess")
	}
}

func TestParseSSHDAndJail(t *testing.T) {
	s := parseSSHD("port 2222\npermitrootlogin without-password\npasswordauthentication no\nmaxauthtries 3\npubkeyauthentication yes\n")
	if s.Port != 2222 || s.PermitRootLogin != "prohibit-password" || s.PasswordAuth || s.MaxAuthTries != 3 {
		t.Errorf("%+v", s)
	}
	j := parseJail("sshd", "Status for the jail: sshd\n|- Filter\n|  |- Currently failed:\t2\n|  |- Total failed:\t40\n`- Actions\n   |- Currently banned:\t2\n   |- Total banned:\t9\n   `- Banned IP list:\t203.0.113.7 2001:db8::1 junk\n")
	if j.CurrentFailed != 2 || j.TotalBanned != 9 || len(j.Banned) != 2 {
		t.Errorf("%+v", j)
	}
	conf := RenderSSHDropIn(spec.SSHConfig{Port: 2222, PermitRootLogin: "no", PasswordAuth: false, MaxAuthTries: 3})
	for _, w := range []string{"Port 2222", "PermitRootLogin no", "PasswordAuthentication no", "MaxAuthTries 3"} {
		if !strings.Contains(conf, w) {
			t.Errorf("missing %q", w)
		}
	}
}

func TestParseSS(t *testing.T) {
	out := `tcp LISTEN 0 511 0.0.0.0:80 0.0.0.0:* users:(("nginx",pid=1,fd=6))
tcp LISTEN 0 511 [::]:80 [::]:* users:(("nginx",pid=1,fd=7))
tcp LISTEN 0 80 127.0.0.1:3306 0.0.0.0:* users:(("mariadbd",pid=2,fd=20))
udp UNCONN 0 0 127.0.0.53%lo:53 0.0.0.0:* users:(("systemd-resolve",pid=3,fd=13))
tcp LISTEN 0 4096 *:7800 *:* users:(("kitepanel",pid=4,fd=3))`
	l := parseSS(out)
	if len(l) != 4 || l[0].Port != 53 || l[0].Public || !l[1].Public || l[1].Process != "nginx" || l[2].Public || !l[3].Public {
		t.Errorf("%+v", l)
	}
}

func TestFirewallRuleValidate(t *testing.T) {
	ok := []spec.FirewallRule{{Action: "allow", Port: "80", Proto: "tcp"}, {Action: "limit", Port: "22", Proto: "any", From: "10.0.0.0/8"}, {Action: "deny", Port: "8000:8100", Proto: "udp", Comment: "games (test)"}}
	for _, r := range ok {
		if err := r.Validate(); err != nil {
			t.Errorf("%+v: %v", r, err)
		}
	}
	bad := []spec.FirewallRule{{Action: "reset", Port: "80", Proto: "tcp"}, {Action: "allow", Port: "0", Proto: "tcp"}, {Action: "allow", Port: "9000:8000", Proto: "tcp"},
		{Action: "allow", Port: "80:90", Proto: "any"}, {Action: "allow", Port: "80", Proto: "tcp", From: "1.2.3.4; reboot"}, {Action: "allow", Port: "80", Proto: "tcp", Comment: "a'b"},
		{Action: "allow", Port: "80 --force", Proto: "tcp"}}
	for _, r := range bad {
		if r.Validate() == nil {
			t.Errorf("accepted %+v", r)
		}
	}
}

func TestJailFollowsSSHPort(t *testing.T) {
	if c := RenderJail(spec.JailConfig{Enabled: true, MaxRetry: 3, FindTime: 600, BanTime: 3600}, 2222); !strings.Contains(c, "\nport = 2222\n") {
		t.Fatal(c)
	}
}

func TestCannotBan(t *testing.T) {
	have := func(cmds ...string) func(string) bool { return func(c string) bool { return slices.Contains(cmds, c) } }
	for _, c := range []struct {
		actions string
		have    func(string) bool
		want    bool
	}{
		{"The jail sshd has the following actions:\nnftables\n", have("iptables"), true},
		{"The jail sshd has the following actions:\nnftables\n", have("nft"), false},
		{"The jail sshd has the following actions:\niptables-multiport\n", have("nft"), true},
		{"The jail sshd has the following actions:\nmy-own-action\n", have(), false},
	} {
		if got := cannotBan(c.actions, c.have); got != c.want {
			t.Errorf("%q: %t", c.actions, got)
		}
	}
}
