package spec

import (
	"strings"
	"testing"
)

func TestWPOp(t *testing.T) {
	good := []WPOp{{Do: "update", Kind: "core"}, {Do: "install", Kind: "plugin", Name: "classic-editor", Activate: true}, {Do: "delete", Kind: "plugin", Name: "hello.php"},
		{Do: "activate", Kind: "plugin", Name: "akismet/akismet.php"}, {Do: "update", Kind: "theme", Name: "twentytwentyfour"}}
	for _, o := range good {
		if err := o.Validate(); err != nil {
			t.Errorf("%+v: %v", o, err)
		}
	}
	bad := []WPOp{{}, {Do: "delete", Kind: "core"}, {Do: "update", Kind: "core", Name: "x"}, {Do: "deactivate", Kind: "theme", Name: "a"}, {Do: "run", Kind: "plugin", Name: "a.php"},
		{Do: "delete", Kind: "plugin", Name: "../a.php"}, {Do: "delete", Kind: "plugin", Name: "a/b/c.php"}, {Do: "delete", Kind: "plugin", Name: "a"}, {Do: "delete", Kind: "theme", Name: ".."},
		{Do: "delete", Kind: "theme", Name: "a/b"}, {Do: "install", Kind: "plugin", Name: "https://x.test/a.zip"}, {Do: "install", Kind: "theme", Name: "-a"},
		{Do: "update", Kind: "plugin", Name: "a.php", Activate: true}, {Do: "delete", Kind: "theme", Name: "a\n"}}
	for _, o := range bad {
		if o.Validate() == nil {
			t.Errorf("accepted %+v", o)
		}
	}
	if (WPOp{Do: "install"}).Risky() || !(WPOp{Do: "update"}).Risky() || !(WPOp{Do: "delete"}).Risky() {
		t.Error("only updates and deletes need a backup")
	}
	if s := good[3].Title(); s != "Activate plugin akismet/akismet.php" {
		t.Error(s)
	}
}

func wpTestSite(d string) WPSite {
	return WPSite{Domain: d, User: "kp" + strings.TrimSuffix(d, ".test"), PHPVersion: PHPVersions[0]}
}

func TestWPCopyNeedsBackup(t *testing.T) {
	c := WPCopy{From: wpTestSite("a.test"), To: wpTestSite("b.test"), Tables: []string{"posts"}}
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "backup") {
		t.Fatalf("copy without a backup: %v", err)
	}
	c.Backup = &FullBackupJob{Domain: "a.test"}
	if err := c.Validate(); err == nil || err.Error() != "invalid backup" {
		t.Fatalf("backup of the wrong website: %v", err)
	}
	for name, change := range map[string]func(*WPCopy){
		"same website": func(c *WPCopy) { c.To = c.From },
		"nothing":      func(c *WPCopy) { c.Tables = nil },
		"twice":        func(c *WPCopy) { c.Tables = []string{"a", "a"} },
		"outside":      func(c *WPCopy) { c.Plugins = []string{".."} },
		"a statement":  func(c *WPCopy) { c.Tables = []string{"a`; DROP"} },
	} {
		x := c
		change(&x)
		if err := x.Validate(); err == nil || err.Error() == "invalid backup" {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestValidWPSet(t *testing.T) {
	p, th := WPSetItem{Kind: "plugin", Slug: "a", Activate: true}, WPSetItem{Kind: "theme", Slug: "a", Activate: true}
	if err := ValidWPSet([]WPSetItem{p, th}); err != nil {
		t.Fatal(err)
	}
	for _, l := range [][]WPSetItem{nil, {p, p}, {th, {Kind: "theme", Slug: "b", Activate: true}}, {{Kind: "core", Slug: "a"}}, {{Kind: "plugin", Slug: "../a"}}, make([]WPSetItem, MaxWPSet+1)} {
		if ValidWPSet(l) == nil {
			t.Errorf("accepted %+v", l)
		}
	}
}
