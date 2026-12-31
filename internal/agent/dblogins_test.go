package agent

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/kitepanel/kitepanel/internal/spec"
)

func TestConfigLogins(t *testing.T) {
	base := t.TempDir()
	write := func(p, s string) {
		p = filepath.Join(base, p)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("wp-config.php", `<?php define( 'DB_NAME', 'blog' ); define('DB_USER', "bloguser"); define('DB_PASSWORD', 'Blog-Pass-1234');`)
	write("app/.env", "DB_CONNECTION=pgsql\nDB_DATABASE=shop\nDB_USERNAME=shop\nDB_PASSWORD=\"Shop-Pass-1234\"\nDATABASE_URL=mysql://u1:Url-Pass-12345@localhost:3306/urldb?x=1\n")
	secret := filepath.Join(t.TempDir(), "secret")
	_ = os.WriteFile(secret, []byte("DB_DATABASE=stolen\n"), 0o600)
	_ = os.Symlink(secret, filepath.Join(base, ".env")) // leads out of the website
	want := []spec.Database{
		{Engine: "mysql", Name: "blog", User: "bloguser", Password: "Blog-Pass-1234"},
		{Engine: "postgresql", Name: "shop", User: "shop", Password: "Shop-Pass-1234"},
		{Engine: "mysql", Name: "urldb", User: "u1", Password: "Url-Pass-12345"},
	}
	got := configLogins(base, "app/public")
	if len(got) != len(want) {
		t.Fatalf("%+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%+v, want %+v", got[i], want[i])
		}
	}
}
