package auth

import (
	"encoding/base32"
	"strings"
	"testing"
	"time"
)

func TestPasswordRoundTrip(t *testing.T) {
	h, err := HashPassword("Correct horse 1")
	if err != nil {
		t.Fatal(err)
	}
	if !VerifyPassword("Correct horse 1", h) || VerifyPassword("wrong", h) || VerifyPassword("x", "garbage") {
		t.Fatal("verify mismatch")
	}
}

func TestValidatePassword(t *testing.T) {
	for pw, ok := range map[string]bool{"short1": false, "onlyletters": false, "1234567890": false, "Letters123456": true} {
		if (ValidatePassword(pw) == nil) != ok {
			t.Errorf("%q: want ok=%v", pw, ok)
		}
	}
}

func TestTOTP(t *testing.T) {
	secret := NewTOTPSecret()
	key, _ := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret)
	code := totpAt(key, uint64(time.Now().Unix()/30))
	if !VerifyTOTP(secret, code) {
		t.Fatal("current code rejected")
	}
	if VerifyTOTP(secret, "000000") && code != "000000" {
		t.Fatal("wrong code accepted")
	}
	// RFC 6238 SHA1 test vector, T=59 -> 94287082 (last 6 digits: 287082)
	if got := totpAt([]byte("12345678901234567890"), 59/30); got != "287082" {
		t.Fatalf("rfc vector: got %s", got)
	}
}

func TestPermissions(t *testing.T) {
	if Can(RoleDeveloper, PermUsersManage) || Can(RoleDeveloper, PermAppsManage) || Can(RoleDeveloper, PermTerminal) ||
		Can(RoleDeveloper, PermSitesCreate) || !Can(RoleDeveloper, PermSitesManage) || Can(RoleViewer, PermSitesManage) ||
		!Can(RoleAdmin, PermTerminal) || !Can(RoleOwner, PermSettingsManage) {
		t.Fatal("role matrix wrong")
	}
	if AllSites(RoleDeveloper) || !AllSites(RoleAdmin) {
		t.Fatal("site scope wrong")
	}
}

// The hash checked for unknown users costs the same as a real one and accepts nothing.
func TestDummyHash(t *testing.T) {
	real, err := HashPassword("a")
	if err != nil {
		t.Fatal(err)
	}
	a, b := strings.Split(real, "$"), strings.Split(dummyHash, "$")
	if a[3] != b[3] || len(a[4]) != len(b[4]) || len(a[5]) != len(b[5]) {
		t.Errorf("%s does not cost what %s does", dummyHash, real)
	}
	for _, pw := range []string{"", "a", "kitepanel-timing-equaliser"} {
		if VerifyPassword(pw, dummyHash) {
			t.Errorf("%q accepted", pw)
		}
	}
}
