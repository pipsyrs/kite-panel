package spec

import "testing"

// A login named like a service account would run that service with a website's UID.
func TestServiceNamesAreNotNewFTPUsers(t *testing.T) {
	acc := func(name string) FTPAccount {
		return FTPAccount{Username: name, SiteUser: "kpabc", Domain: "example.com", SFTP: true}
	}
	if err := acc("shop_ftp").ValidateNew(); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"redis", "dovecot", "postfix", "nginx", "docker", "www"} {
		a := acc(n)
		job := FTPJob{Op: "create", Account: a, Password: "Abcdef123456!", All: []FTPAccount{a}}
		if a.ValidateNew() == nil || job.Validate() == nil {
			t.Errorf("%s accepted for a new account", n)
		}
		// An account from before the rule can still be removed.
		job.Op = "delete"
		if err := job.Validate(); err != nil {
			t.Errorf("%s cannot be deleted: %v", n, err)
		}
	}
}
