package spec

import "testing"

func TestCpanelLogin(t *testing.T) {
	ok := CpanelLogin{Host: " srv.example.com ", User: "root", Password: "x"}
	if err := ok.Validate(); err != nil || ok.Port != 22 || ok.Host != "srv.example.com" {
		t.Fatal(err, ok)
	}
	for _, l := range []CpanelLogin{{User: "root", Password: "x"}, {Host: "a b", User: "root", Password: "x"}, {Host: "-oProxy", User: "root", Password: "x"}, {Host: "a.test", User: "a;b", Password: "x"},
		{Host: "a.test", User: "root"}, {Host: "a.test", User: "root", Password: "a\nb"}, {Host: "a.test", User: "root", Password: "x", Port: 70000}, {Host: "a.test", User: "root", Password: "x", HostKey: "MD5:x"}} {
		if l.Validate() == nil {
			t.Errorf("accepted %+v", l)
		}
	}
}

func TestCpanelImport(t *testing.T) {
	good := func() CpanelImport {
		return CpanelImport{Login: CpanelLogin{Host: "a.test", User: "ana", Password: "x", HostKey: "SHA256:0000000000000000000000000000000000000000000"}, Account: "ana",
			Domain: CpanelDomain{Name: "ana.test", Dir: "/home/ana/public_html", Exclude: []string{"shop"}}, Site: Site{ID: "01a2ccc0-3830-7a16-abab-0bb84ef5cbec", Domain: "ana.test", User: "kp1", Type: "static", UploadMB: 64, Flat: true, DocRoot: "."}}
	}
	p := good()
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*CpanelImport){
		"no host key":    func(p *CpanelImport) { p.Login.HostKey = "" },
		"other account":  func(p *CpanelImport) { p.Account = "bob" },
		"root account":   func(p *CpanelImport) { p.Login.User, p.Account = "root", "root" },
		"relative":       func(p *CpanelImport) { p.Domain.Dir = "public_html" },
		"up":             func(p *CpanelImport) { p.Domain.Dir = "/home/../etc" },
		"whole disk":     func(p *CpanelImport) { p.Domain.Dir = "/" },
		"exclude up":     func(p *CpanelImport) { p.Domain.Exclude = []string{"../x"} },
		"another domain": func(p *CpanelImport) { p.Domain.Name = "b.test" },
	} {
		p := good()
		change(&p)
		if p.Validate() == nil {
			t.Error(name)
		}
	}
}
