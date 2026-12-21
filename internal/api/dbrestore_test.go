package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/kitepanel/kitepanel/internal/auth"
	"github.com/kitepanel/kitepanel/internal/spec"
	"github.com/kitepanel/kitepanel/internal/store"
)

// A database restore carries the database's own login; without a saved password it is refused.
func TestDatabaseRestoreRunsAsItsLogin(t *testing.T) {
	p := newTestPanel(t, auth.RoleAdmin)
	jobs := fakeAgent(t, p, store.InstalledApp{ID: "mariadb", Version: "11.8", Port: 3307})
	p.login("")
	ctx := context.Background()
	d := &store.Database{Engine: "mysql", Name: "shop", Username: "shop"}
	if err := p.st.CreateDatabase(ctx, d); err != nil {
		t.Fatal(err)
	}
	_ = p.st.SetDatabaseStatus(ctx, d.ID, "active")
	body := map[string]any{"kind": "database", "target_id": d.ID, "file": "mysql-shop_20261210-101010-up.sql.gz"}
	w, _ := p.do("POST", "/api/backups/restore", body)
	if w.Code != 409 || !strings.Contains(w.Body.String(), "reset it") {
		t.Fatalf("without a password: %d %s", w.Code, w.Body)
	}
	_ = p.st.SetDatabasePasswordPending(ctx, d.ID, p.s.sealer.Seal("Abcdefgh1234!x"))
	_ = p.st.SettleDatabasePassword(ctx, d.ID, true)
	if w, _ = p.do("POST", "/api/backups/restore", body); w.Code != 202 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	j := nextJob(t, jobs, spec.ActionRestore)
	var b spec.BackupJob
	if err := json.Unmarshal(j.Payload, &b); err != nil {
		t.Fatal(err)
	}
	if b.DBPassword != "Abcdefgh1234!x" || b.DBPort != 3307 || b.Validate(true) != nil {
		t.Fatalf("payload %+v", b)
	}
	// The password stays out of what the panel keeps about the job.
	all, _ := p.st.ListJobs(ctx, nil, "", spec.ActionRestore, false, 10)
	if len(all) != 1 || strings.Contains(all[0].Params, "Abcdefgh") {
		t.Fatalf("jobs %+v", all)
	}
}
