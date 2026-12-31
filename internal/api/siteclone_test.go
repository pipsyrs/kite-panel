package api

import (
	"testing"

	"github.com/kitepanel/kitepanel/internal/spec"
)

func TestCloneDBName(t *testing.T) {
	taken := map[string]bool{"shop_copy": true}
	if got := cloneDBName("shop", taken); got != "shop_copy2" {
		t.Fatalf("got %q", got)
	}
	long := "abcdefghijklmnopqrstuvwxyz_12345" // 32
	if got := cloneDBName(long, map[string]bool{}); len(got) > 32 || got != "abcdefghijklmnopqrstuvwxyz_copy" {
		t.Fatalf("got %q (%d)", got, len(got))
	}
}

func TestPleskIdent(t *testing.T) {
	for in, want := range map[string]string{"wp_shop": "wp_shop", "My-DB.1": "my_db_1", "1abc": "db_1abc", "$$$": "", "a": "a_db",
		"abcdefghijklmnopqrstuvwxyz0123456789": "abcdefghijklmnopqrstuvwxyz012345"} {
		if got := spec.DBIdent(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
	taken := map[string]bool{"wp_shop": true, "wp_shop_2": true}
	if got := uniqueIdent("wp_shop", taken); got != "wp_shop_3" {
		t.Fatalf("got %q", got)
	}
	if got := uniqueIdent("$$", map[string]bool{}); got != "imported" {
		t.Fatalf("got %q", got)
	}
}
