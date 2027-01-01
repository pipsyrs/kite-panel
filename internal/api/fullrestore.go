package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/kitepanel/kitepanel/internal/spec"
	"github.com/kitepanel/kitepanel/internal/store"
)

// siteBundle is a website's panel data in a full backup: its row, cron jobs, FTP accounts
// and WAF settings.
type siteBundle struct {
	Site      map[string]any   `json:"site"`
	Crons     []map[string]any `json:"crons,omitempty"`
	FTP       []map[string]any `json:"ftp,omitempty"`
	WAF       *wafSiteSettings `json:"waf,omitempty"`
	Schedules []map[string]any `json:"schedules,omitempty"` // backup schedules
	Access    []string         `json:"access,omitempty"`    // users given access to it
	Seal      string           `json:"seal,omitempty"`      // proves that this panel wrote the row's rootFields
}

// rootFields are the settings of a website that reach beyond its own user: nginx reads its config
// as root, and the docker group is as good as root.
var rootFields = []string{"nginx_conf", "nginx_snippet", "docker_access"}

// rootPart is what the seal covers: the website and its rootFields.
func rootPart(row map[string]any) string {
	part := []string{fmt.Sprint(row["id"]), fmt.Sprint(row["domain"])}
	for _, k := range rootFields {
		part = append(part, fmt.Sprint(row[k]))
	}
	b, _ := json.Marshal(part)
	return string(b)
}

// dropForeignRoot removes the rootFields of a website backup that this panel did not make: the file
// may come from anyone. It reports whether there were any.
func (s *Server) dropForeignRoot(b *siteBundle) bool {
	if plain, err := s.sealer.Open(b.Seal); err == nil && plain == rootPart(b.Site) {
		return false
	}
	found := false
	for _, k := range rootFields {
		switch fmt.Sprint(b.Site[k]) {
		case "", "0", "false", "<nil>":
		default:
			found = true
		}
		delete(b.Site, k)
	}
	return found
}

// moveTo makes the rows belong to another website.
func (b *siteBundle) moveTo(id string) {
	for _, rows := range [][]map[string]any{b.Crons, b.FTP} {
		for _, r := range rows {
			r["site_id"] = id
		}
	}
	for _, r := range b.Schedules {
		r["target_id"] = id
	}
}

// dbBundle is a database's panel data. 0.19.1 stored the row alone.
type dbBundle struct {
	Database  map[string]any   `json:"database"`
	Schedules []map[string]any `json:"schedules,omitempty"`
}

// schedulesFor returns the backup schedules of one website or database.
func schedulesFor(rows map[string]map[string]any, kind, id string) []map[string]any {
	var out []map[string]any
	for _, r := range rows {
		if r["kind"] == kind && r["target_id"] == id {
			out = append(out, r)
		}
	}
	return out
}

// bySite groups exported rows by their site_id.
func bySite(rows map[string]map[string]any) map[string][]map[string]any {
	out := map[string][]map[string]any{}
	for _, r := range rows {
		if id, ok := r["site_id"].(string); ok {
			out[id] = append(out[id], r)
		}
	}
	return out
}

// panelRows attaches the panel's data to a full backup job, so a restore can bring back
// websites and databases that were deleted from the panel since.
func (s *Server) panelRows(ctx context.Context, j *spec.FullBackupJob, siteIDs, dbIDs []string) {
	if rows, err := s.store.ExportRows(ctx, "sites"); err == nil {
		crons, _ := s.store.ExportRows(ctx, "crons")
		ftp, _ := s.store.ExportRows(ctx, "ftp_accounts")
		cronsBy, ftpBy := bySite(crons), bySite(ftp)
		scheds, _ := s.store.ExportRows(ctx, "backup_schedules")
		access, _ := s.store.SiteAccess(ctx)
		var waf map[string]wafSiteSettings
		if w, err := s.loadWAF(ctx); err == nil {
			waf = w.Sites
		}
		for i := range j.Sites {
			id := siteIDs[i]
			b := siteBundle{Site: rows[id], Crons: cronsBy[id], FTP: ftpBy[id], Schedules: schedulesFor(scheds, "site", id), Access: access[id]}
			if ws, ok := waf[id]; ok {
				b.WAF = &ws
			}
			if b.Site != nil {
				b.Seal = s.sealer.Seal(rootPart(b.Site))
			}
			j.Sites[i].Record, _ = json.Marshal(b)
		}
	}
	if rows, err := s.store.ExportRows(ctx, "databases"); err == nil {
		scheds, _ := s.store.ExportRows(ctx, "backup_schedules")
		for i := range j.Databases {
			j.Databases[i].Record, _ = json.Marshal(dbBundle{Database: rows[dbIDs[i]], Schedules: schedulesFor(scheds, "database", dbIDs[i])})
		}
	}
}

func decodeRow(raw json.RawMessage) (map[string]any, error) {
	var row map[string]any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if err := d.Decode(&row); err != nil || row == nil {
		return nil, errors.New("no panel record")
	}
	return row, nil
}

// fullRestoreDone re-adds restored websites and databases that the panel no longer
// lists, with their old ids (the website's Linux user is derived from it).
func (s *Server) fullRestoreDone(ctx context.Context, data json.RawMessage) error {
	var out struct {
		Sites     []spec.FullSite `json:"sites"`
		Databases []spec.FullDB   `json:"databases"`
		Mail      *spec.FullMail  `json:"mail"`
		Panel     bool            `json:"panel"` // its whole database comes back in a moment
		// The backup of one website.
		Domain string `json:"domain"`
		Cert   bool   `json:"cert"` // the server has its certificate
		// Databases that got their login of the backup back.
		Logins []string `json:"logins"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return err // too large to be sent
	}
	if out.Panel {
		return nil
	}
	added, cronChanged := 0, false
	moved := map[string]string{} // websites deleted and made again since: old id -> new id
	for _, x := range out.Sites {
		var b siteBundle
		dec := json.NewDecoder(bytes.NewReader(x.Record))
		dec.UseNumber()
		row := map[string]any(nil)
		if len(x.Record) > 0 && dec.Decode(&b) == nil {
			row = b.Site
		}
		if row == nil {
			// Backups made before 0.19.1 have no record: a static website with the same user,
			// whose type can be changed afterwards.
			docRoot := spec.DefaultDocRoot
			if x.Flat {
				docRoot = "."
			}
			row = map[string]any{"id": store.NewID(), "domain": x.Domain, "sys_user": x.User, "type": "static", "aliases": "[]",
				"enabled": true, "upload_mb": int64(64), "doc_root": docRoot, "flat": x.Flat, "created_at": time.Now().Unix(),
				"note": "Restored from a full backup: check the website type."}
		}
		id, _ := row["id"].(string)
		// A website made again since has another user, which the restore used.
		cur, cerr := s.store.SiteByDomain(ctx, x.Domain)
		again := cerr == nil && cur.ID != id && cur.SysUser == x.User
		if row["domain"] != x.Domain || id == "" || !again && (row["sys_user"] != x.User || (x.Record != nil && store.SysUserFor(id) != x.User)) {
			slog.Warn("full restore: website record does not match", "domain", x.Domain)
			continue
		}
		if env, ok := row["app_env"].(string); ok && env != "" {
			if _, err := s.sealer.Open(env); err != nil {
				row["app_env"] = "" // sealed with another panel's key
			}
		}
		if again {
			b.moveTo(cur.ID)
			moved[id] = cur.ID
			if s.restoreSiteExtras(ctx, cur, b) {
				cronChanged = true
			}
			continue
		}
		if out.Domain != "" && s.dropForeignRoot(&b) {
			s.noteRootDropped(ctx, x.Domain)
		}
		var then map[string]any
		if out.Domain != "" && !out.Cert {
			// It would not start without its certificate: a new one is asked for once it runs.
			if fmt.Sprint(row["ssl"]) == "1" {
				then = map[string]any{"then": siteThen{SSL: true}}
			}
			row["ssl"], row["ssl_expires_at"] = false, nil
		}
		row["status"] = "pending"
		err := s.store.ImportRow(ctx, "sites", row)
		if err != nil && !errors.Is(err, store.ErrConflict) {
			slog.Error("full restore: re-adding website", "domain", x.Domain, "err", err)
			continue
		}
		site, gerr := s.store.SiteByID(ctx, id)
		if gerr != nil || site.Domain != x.Domain {
			continue // the domain now belongs to another website
		}
		if err == nil {
			if site.WebPort > 0 { // a website made since may have the port
				if d, err := s.store.PortTaken(ctx, site.WebPort, site.ID); err == nil && d != "" {
					if p, err := s.pickWebPort(ctx, site.ID); err == nil {
						site.WebPort = p
						_ = s.store.UpdateSite(ctx, site)
					}
				}
			}
			s.openEnv(site)
			if _, err := s.queueJobMeta(ctx, nil, &site.ID, spec.ActionSiteApply, "Set up restored website "+site.Domain, "", siteSpec(site), then); err != nil {
				_ = s.store.SetSiteStatus(ctx, site.ID, "error")
			}
			added++
		}
		// What still exists is kept as it is; only missing items come back.
		if s.restoreSiteExtras(ctx, site, b) {
			cronChanged = true
		}
	}
	for _, d := range out.Databases {
		row, err := decodeRow(d.Record)
		var scheds []map[string]any
		if _, ok := row["database"]; ok {
			var b dbBundle
			dec := json.NewDecoder(bytes.NewReader(d.Record))
			dec.UseNumber()
			if dec.Decode(&b) != nil || b.Database == nil {
				continue
			}
			row, scheds = b.Database, b.Schedules
		}
		if err != nil {
			row = map[string]any{"id": store.NewID(), "engine": d.Engine, "name": d.Name, "username": d.User, "created_at": time.Now().Unix()}
		}
		if row["name"] != d.Name || row["engine"] != d.Engine || row["username"] != d.User {
			slog.Warn("full restore: database record does not match", "name", d.Name)
			continue
		}
		if sid, ok := row["site_id"].(string); ok {
			if to := moved[sid]; to != "" {
				sid, row["site_id"] = to, to
			}
			if _, err := s.store.SiteByID(ctx, sid); err != nil {
				row["site_id"] = nil
			}
		}
		for _, k := range []string{"password_sealed", "password_pending"} {
			if v, ok := row[k].(string); ok && v != "" {
				if _, err := s.sealer.Open(v); err != nil {
					row[k] = ""
				}
			}
		}
		if slices.Contains(out.Logins, d.Engine+"-"+d.Name) {
			sealed, _ := row["password_sealed"].(string)
			if err := s.store.SetDatabaseLogin(ctx, d.Engine, d.Name, d.User, sealed); err != nil {
				slog.Error("restore: database login", "name", d.Name, "err", err)
			}
		}
		row["status"] = "active" // created and imported by the restore
		err = s.store.ImportRow(ctx, "databases", row)
		if err != nil && !errors.Is(err, store.ErrConflict) {
			slog.Error("full restore: re-adding database", "name", d.Name, "err", err)
			continue
		}
		if err == nil {
			added++
		}
		id, _ := row["id"].(string)
		if db, gerr := s.store.DatabaseByID(ctx, id); gerr == nil && db.Name == d.Name {
			s.importSchedules(ctx, "database", id, scheds)
		}
	}
	s.mailRestored(ctx, out.Mail)
	if added > 0 {
		slog.Info("full restore: re-added to the panel", "count", added)
	}
	if cronChanged {
		s.syncCron(ctx, nil)
	}
	// Restored WAF files may belong to websites whose WAF settings are gone.
	s.resyncWAFNow(ctx)
	return nil
}

func (s *Server) resyncWAFNow(ctx context.Context) {
	wafMu.Lock()
	defer wafMu.Unlock()
	if kv, err := s.store.Settings(ctx); err != nil || kv[wafSettingKey] == "" {
		return
	}
	if w, err := s.loadWAF(ctx); err == nil {
		if err := s.syncWAF(ctx, w); err != nil {
			slog.Error("waf sync after full restore", "err", err)
		}
	}
}

// restoreSiteExtras re-adds a website's missing cron jobs, FTP accounts and WAF settings.
// It reports whether cron jobs were added.
func (s *Server) restoreSiteExtras(ctx context.Context, site *store.Site, b siteBundle) bool {
	crons := false
	for _, r := range b.Crons {
		if r["site_id"] != site.ID {
			continue
		}
		if err := s.store.ImportRow(ctx, "crons", r); err == nil {
			crons = true
		} else if !errors.Is(err, store.ErrConflict) {
			slog.Error("full restore: re-adding cron job", "site", site.Domain, "err", err)
		}
	}
	for _, r := range b.FTP {
		name, _ := r["username"].(string)
		if r["site_id"] != site.ID || (spec.FTPAccount{Username: name, SiteUser: site.SysUser, Domain: site.Domain, SFTP: true}).Validate() != nil {
			continue
		}
		r["status"] = "active" // the agent restored the login itself
		if err := s.store.ImportRow(ctx, "ftp_accounts", r); err != nil && !errors.Is(err, store.ErrConflict) {
			slog.Error("full restore: re-adding FTP account", "site", site.Domain, "err", err)
		}
	}
	if b.WAF != nil {
		wafMu.Lock()
		if w, err := s.loadWAF(ctx); err == nil {
			if _, ok := w.Sites[site.ID]; !ok {
				if w.Sites == nil {
					w.Sites = map[string]wafSiteSettings{}
				}
				w.Sites[site.ID] = *b.WAF
				raw, _ := json.Marshal(w)
				_ = s.store.SetSettings(ctx, map[string]string{wafSettingKey: string(raw)})
			}
		}
		wafMu.Unlock()
	}
	s.importSchedules(ctx, "site", site.ID, b.Schedules)
	for _, u := range b.Access {
		_ = s.store.GrantSiteAccess(ctx, u, site.ID)
	}
	return crons
}

// importSchedules re-adds missing backup schedules of one website or database.
func (s *Server) importSchedules(ctx context.Context, kind, id string, rows []map[string]any) {
	for _, r := range rows {
		if r["kind"] != kind || r["target_id"] != id {
			continue
		}
		if err := s.store.ImportRow(ctx, "backup_schedules", r); err != nil && !errors.Is(err, store.ErrConflict) {
			slog.Error("full restore: re-adding backup schedule", "kind", kind, "err", err)
		}
	}
}
