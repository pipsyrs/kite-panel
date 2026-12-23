package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kitepanel/kitepanel/internal/secure"
)

func TestChangeKey(t *testing.T) {
	dir, u := recoveryStore(t)
	st := reopen(t, dir)
	defer st.Close()
	ctx := context.Background()
	old, err := secure.LoadSealer(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetTOTP(ctx, u.ID, old.Seal("totp"), true); err != nil {
		t.Fatal(err)
	}
	// A plain setting, one sealed as a whole and one inside JSON; big numbers stay exact.
	if err := st.SetSettings(ctx, map[string]string{"panel_name": "Mine", "offsite": old.Seal("s3"),
		"dns_accounts": `[{"id":"a","sealed":"` + old.Seal("tok") + `","created_at":1700000000123456789}]`}); err != nil {
		t.Fatal(err)
	}
	n, err := changeKey(st, dir)
	if err != nil || n != 3 {
		t.Fatal(n, err)
	}
	now, err := loadSealer(st, dir)
	if err != nil || now.ID() == old.ID() {
		t.Fatal(err)
	}
	kv, _ := st.Settings(ctx)
	x, err := st.UserByName(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if v, err := now.Open(x.TOTPSecret); err != nil || v != "totp" {
		t.Fatal(v, err)
	}
	if v, err := now.Open(kv["offsite"]); err != nil || v != "s3" {
		t.Fatal(v, err)
	}
	if _, err := old.Open(kv["offsite"]); err == nil {
		t.Fatal("the old key still opens a value")
	}
	tok := strings.Split(strings.SplitN(kv["dns_accounts"], `"sealed":"`, 2)[1], `"`)[0]
	if v, err := now.Open(tok); err != nil || v != "tok" || !strings.Contains(kv["dns_accounts"], "1700000000123456789") || kv["panel_name"] != "Mine" {
		t.Fatal(kv["dns_accounts"], v, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "secret.key.new")); !os.IsNotExist(err) {
		t.Fatal("the new key file was left behind")
	}
}

// A power cut before or after the database changed must leave a key that opens it.
func TestKeyChangeCutOff(t *testing.T) {
	dir, _ := recoveryStore(t)
	st := reopen(t, dir)
	defer st.Close()
	ctx := context.Background()
	old, _ := loadSealer(st, dir)
	if _, err := secure.NextSealer(dir); err != nil {
		t.Fatal(err)
	}
	if s, err := loadSealer(st, dir); err != nil || s.ID() != old.ID() {
		t.Fatal("before the database changed the old key stays", err)
	}
	next, _ := secure.NextSealer(dir)
	if err := st.SetSettings(ctx, map[string]string{keyIDSetting: next.ID()}); err != nil {
		t.Fatal(err)
	}
	if s, err := loadSealer(st, dir); err != nil || s.ID() != next.ID() {
		t.Fatal("after the database changed the new key is used", err)
	}
}
