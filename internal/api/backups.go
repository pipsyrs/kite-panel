package api

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kitepanel/kitepanel/internal/auth"
	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
	"github.com/kitepanel/kitepanel/internal/store"
)

// Backups of websites and databases are made by the agent into /www/backup (root only).
// Panel backups (database snapshot + encryption key) are made by the panel itself into
// <data>/backups, because only the panel's user can read its data directory.

var panelBackupRe = regexp.MustCompile(`^panel_[0-9]{8}-[0-9]{6}(-up)?\.tar\.gz$`)

func (s *Server) panelBackupDir() string { return filepath.Join(s.cfg.DataDir, "backups") }

type backupEntry struct {
	Kind     string `json:"kind"`
	Name     string `json:"name"`
	File     string `json:"file"`
	Path     string `json:"path,omitempty"`
	Size     int64  `json:"size"`
	Time     int64  `json:"time"`
	TargetID string `json:"target_id"` // "" when the website/database no longer exists
	Uploaded bool   `json:"uploaded,omitempty"`
	// Contents of a website backup that holds more than files.
	Contents *spec.BackupContents `json:"contents,omitempty"`
}

func (s *Server) listPanelBackups() []backupEntry {
	ents, _ := os.ReadDir(s.panelBackupDir())
	out := []backupEntry{}
	for _, e := range ents {
		if !e.Type().IsRegular() || !panelBackupRe.MatchString(e.Name()) {
			continue
		}
		if fi, err := e.Info(); err == nil {
			out = append(out, backupEntry{Kind: "panel", Name: "panel", File: e.Name(), Size: fi.Size(), Time: fi.ModTime().Unix(),
				Path: filepath.Join(s.panelBackupDir(), e.Name()), Uploaded: spec.UploadedBackup(e.Name())})
		}
	}
	return out
}

// backupTargets maps backup folder names to website / database ids.
func (s *Server) backupTargets(ctx context.Context) (map[string]string, map[string]string, []*store.Site, []*store.Database) {
	sites, _ := s.store.ListSites(ctx, nil)
	dbs, _ := s.store.ListDatabases(ctx, nil)
	siteIDs, dbIDs := map[string]string{}, map[string]string{}
	for _, x := range sites {
		siteIDs[x.Domain] = x.ID
	}
	for _, d := range dbs {
		dbIDs[d.Engine+"-"+d.Name] = d.ID
	}
	return siteIDs, dbIDs, sites, dbs
}

func (s *Server) listBackups(w http.ResponseWriter, r *http.Request) {
	siteIDs, dbIDs, sites, dbs := s.backupTargets(r.Context())
	out := s.listPanelBackups()
	agentOK := true
	if data, code, _ := s.agentFS(r.Context(), protocol.ReqBackupList, map[string]any{}); code == 0 {
		var list []backupEntry
		_ = json.Unmarshal(data, &list)
		for _, b := range list {
			if b.Kind == "site" {
				b.TargetID = siteIDs[b.Name]
			} else {
				b.TargetID = dbIDs[b.Name]
			}
			b.Uploaded = spec.UploadedBackup(b.File)
			out = append(out, b)
		}
	} else {
		agentOK = false
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Time > out[j].Time })
	scheds, err := s.store.ListBackupSchedules(r.Context())
	if err != nil {
		internalErr(w, r, err)
		return
	}
	type target struct {
		ID    string `json:"id"`
		Label string `json:"label"`
		// Databases.
		Login  *bool  `json:"login,omitempty"` // the panel holds the password restores need
		Engine string `json:"engine,omitempty"`
		SiteID string `json:"site_id,omitempty"`
		// Websites.
		SSL    bool `json:"ssl,omitempty"`
		Docker bool `json:"docker,omitempty"`
	}
	st, dt := []target{}, []target{}
	for _, x := range sites {
		if x.Service == "" {
			st = append(st, target{ID: x.ID, Label: x.Domain, SSL: x.SSL, Docker: x.Type == "compose"})
		}
	}
	for _, d := range dbs {
		if d.Status == "active" {
			t := target{ID: d.ID, Label: d.Name + " (" + map[string]string{"mysql": "MySQL", "postgresql": "PostgreSQL"}[d.Engine] + ")", Login: &d.HasPassword, Engine: d.Engine}
			if d.SiteID != nil {
				t.SiteID = *d.SiteID
			}
			dt = append(dt, t)
		}
	}
	writeJSON(w, 200, map[string]any{"backups": out, "schedules": scheds, "sites": st, "databases": dt, "agent": agentOK, "root": spec.BackupRoot})
}

// backupJobFor builds the agent payload for a website or database id.
func (s *Server) backupJobFor(ctx context.Context, kind string, id string) (spec.BackupJob, *string, string, error) {
	switch kind {
	case "site":
		x, err := s.store.SiteByID(ctx, id)
		if err != nil {
			return spec.BackupJob{}, nil, "", errors.New("website not found")
		}
		return spec.BackupJob{Kind: "site", SiteUser: x.SysUser, Domain: x.Domain}, &x.ID, x.Domain, nil
	case "database":
		d, err := s.store.DatabaseByID(ctx, id)
		if err != nil || d.Status != "active" {
			return spec.BackupJob{}, nil, "", errors.New("database not found")
		}
		return spec.BackupJob{Kind: "database", Engine: d.Engine, DBName: d.Name, DBUser: d.Username}, d.SiteID, "database " + d.Name, nil
	}
	return spec.BackupJob{}, nil, "", errors.New("invalid backup kind")
}

// startBackup queues one backup (or makes a panel backup directly). It returns the job, if any.
// include is what a website's backup holds besides the files.
func (s *Server) startBackup(ctx context.Context, userID *string, kind string, id string, keep int, format string, include *spec.BackupInclude) (*store.Job, error) {
	if kind == "panel" {
		_, err := s.panelBackup(ctx, s.panelBackupDir())
		if err == nil && keep > 0 {
			s.prunePanelBackups(keep)
		}
		return nil, err
	}
	if kind == "full" {
		return s.startFullBackup(ctx, userID, keep)
	}
	if kind == "site" && !include.Empty() {
		return s.startSiteBackup(ctx, userID, id, keep, include)
	}
	b, site, label, err := s.backupJobFor(ctx, kind, id)
	if err != nil {
		return nil, err
	}
	b.Keep = keep
	b.Remote = s.offsiteRemote(ctx)
	if kind == "site" && format == "zip" {
		b.Format = format
	}
	if err := b.Validate(false); err != nil {
		return nil, err
	}
	return s.queueJobOnce(ctx, userID, site, spec.ActionBackup, "Back up "+label, "", b, map[string]any{"kind": kind, "target": id})
}

func (s *Server) runBackup(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Kind     string `json:"kind"`
		TargetID string `json:"target_id"`
		Format   string `json:"format"`

		Include *spec.BackupInclude `json:"include"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if in.Format != "" && in.Format != "tar.gz" && in.Format != "zip" {
		writeErr(w, 422, "invalid backup format")
		return
	}
	job, err := s.startBackup(r.Context(), actorID(r), in.Kind, in.TargetID, 0, in.Format, in.Include)
	if err != nil {
		var c errConflict
		if errors.As(err, &c) {
			jobErr(w, r, err)
			return
		}
		writeErr(w, 422, err.Error())
		return
	}
	s.audit(r, "backup.started", in.Kind+" #"+in.TargetID)
	if job == nil {
		writeJSON(w, 201, map[string]bool{"ok": true})
		return
	}
	writeJSON(w, 202, job)
}

// cancelBackup stops a waiting or running backup. A restore cannot be cancelled: half of one
// would leave broken files or tables.
func (s *Server) cancelBackup(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, 404, "backup not found")
		return
	}
	j, err := s.store.JobByID(r.Context(), id)
	if err != nil || (j.Action != spec.ActionBackup && j.Action != spec.ActionFullBackup && j.Action != spec.ActionSiteBackup) {
		writeErr(w, 404, "backup not found")
		return
	}
	if !store.JobOpen(j.Status) {
		writeErr(w, 409, "the job cannot be cancelled now")
		return
	}
	if err := s.hub.Control(j.ServerID, j.ID, protocol.JobStop); err != nil {
		writeErr(w, 409, err.Error())
		return
	}
	s.audit(r, "backup.cancelled", j.ID)
	writeJSON(w, 202, map[string]bool{"ok": true})
}

func (s *Server) restoreBackup(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Kind     string   `json:"kind"`
		TargetID string   `json:"target_id"` // "" creates the database of a database backup again
		Name     string   `json:"name"`      // the backup's folder, when that is not the target's own
		File     string   `json:"file"`
		Parts    []string `json:"parts"` // full backups, and website backups with more than files
		Into     string   `json:"into"`  // websites: "" (whole folder) or docroot
	}
	if !readJSON(w, r, &in) {
		return
	}
	if in.Kind == "panel" {
		writeErr(w, 422, "a panel backup is restored from the server's shell: kitepanel restore <file>")
		return
	}
	if in.Kind == "full" {
		// The panel's data holds every account: an admin could restore one with their old role.
		if slices.Contains(in.Parts, "panel") && userFrom(r.Context()).Role != auth.RoleOwner {
			writeErr(w, 403, "only an owner can restore the panel's data")
			return
		}
		j := spec.FullBackupJob{File: in.File, Parts: in.Parts}
		if err := j.Validate(true); err != nil {
			writeErr(w, 422, err.Error())
			return
		}
		job, err := s.queueJobOnce(r.Context(), actorID(r), nil, spec.ActionFullRestore, "Restore full server backup "+in.File, "", j, map[string]any{"file": in.File})
		if err != nil {
			jobErr(w, r, err)
			return
		}
		s.audit(r, "backup.full_restore_requested", in.File+" "+strings.Join(in.Parts, ","))
		writeJSON(w, 202, job)
		return
	}
	if in.Kind == "site" && strings.HasSuffix(in.File, spec.SiteBackupExt) {
		s.restoreSiteBackup(w, r, in.Name, in.File, in.Parts)
		return
	}
	if in.Kind == "site" && in.TargetID == "" {
		s.restoreMissingSite(w, r, in.Name, in.File)
		return
	}
	if in.Kind == "database" && in.TargetID == "" {
		s.restoreNewDatabase(w, r, in.Name, in.File)
		return
	}
	b, site, label, err := s.backupJobFor(r.Context(), in.Kind, in.TargetID)
	if err != nil {
		writeErr(w, 422, err.Error())
		return
	}
	b.File = in.File
	if in.Name != b.Name() {
		b.From = in.Name
	}
	if in.Kind == "database" {
		// Restores run as the database's own login, so a dump reaches no other database.
		code, err := s.fillDBLogin(r.Context(), &b, in.TargetID)
		if err != nil {
			if code == 500 {
				internalErr(w, r, err)
			} else {
				writeErr(w, code, err.Error())
			}
			return
		}
	}
	if in.Kind == "site" && in.Into == "docroot" {
		x, _ := s.store.SiteByID(r.Context(), in.TargetID)
		b.Into, b.DocRoot = "docroot", spec.DefaultDocRoot
		if x != nil && x.DocRoot != "" {
			b.DocRoot = x.DocRoot
		}
	} else if in.Into != "" {
		writeErr(w, 422, "invalid restore target")
		return
	}
	if err := b.Validate(true); err != nil {
		writeErr(w, 422, err.Error())
		return
	}
	job, err := s.queueJobOnce(r.Context(), actorID(r), site, spec.ActionRestore, "Restore "+label+" from "+in.File, "", b,
		map[string]any{"kind": in.Kind, "target": in.TargetID, "file": in.File})
	if err != nil {
		jobErr(w, r, err)
		return
	}
	s.audit(r, "backup.restore_requested", label+" from "+in.File)
	writeJSON(w, 202, job)
}

func (s *Server) deleteBackup(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Kind string `json:"kind"`
		Name string `json:"name"`
		File string `json:"file"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if in.Kind == "panel" {
		if !panelBackupRe.MatchString(in.File) {
			writeErr(w, 422, "invalid backup")
			return
		}
		if err := os.Remove(filepath.Join(s.panelBackupDir(), in.File)); err != nil {
			writeErr(w, 404, "backup not found")
			return
		}
	} else if _, ok := s.fileCall(w, r, protocol.ReqBackupDelete, map[string]any{"kind": in.Kind, "name": in.Name, "file": in.File}); !ok {
		return
	}
	s.audit(r, "backup.deleted", in.Kind+" "+in.File)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// downloadPanelBackup streams a panel backup. It contains the encryption key: audited.
func (s *Server) downloadPanelBackup(w http.ResponseWriter, r *http.Request) {
	f := r.PathValue("file")
	if !panelBackupRe.MatchString(f) {
		writeErr(w, 404, "backup not found")
		return
	}
	fh, err := os.Open(filepath.Join(s.panelBackupDir(), f))
	if err != nil {
		writeErr(w, 404, "backup not found")
		return
	}
	defer fh.Close()
	fi, _ := fh.Stat()
	s.audit(r, "backup.panel_downloaded", f)
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", `attachment; filename="`+f+`"`)
	w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(w, r, f, fi.ModTime(), fh)
}

// panelBackup writes dir/panel_<ts>.tar.gz with a database snapshot and the key.
func (s *Server) panelBackup(ctx context.Context, dir string) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	name := "panel_" + time.Now().Format("20060102-150405") + ".tar.gz"
	snap := filepath.Join(dir, ".snapshot-"+strconv.FormatInt(time.Now().UnixNano(), 36)+".db")
	defer os.Remove(snap)
	if err := s.store.Snapshot(ctx, snap); err != nil {
		return "", err
	}
	part := filepath.Join(dir, name+".part")
	out, err := os.OpenFile(part, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	err = writePanelArchive(out, map[string]string{"kitepanel.db": snap, "secret.key": filepath.Join(s.cfg.DataDir, "secret.key")})
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(part, filepath.Join(dir, name))
	}
	if err != nil {
		_ = os.Remove(part)
		return "", err
	}
	return name, nil
}

// prunePanelBackups deletes all but the newest keep panel backups; uploaded ones stay.
func (s *Server) prunePanelBackups(keep int) {
	list := slices.DeleteFunc(s.listPanelBackups(), func(b backupEntry) bool { return b.Uploaded })
	sort.Slice(list, func(i, j int) bool { return list[i].File > list[j].File })
	for _, b := range list[min(keep, len(list)):] {
		_ = os.Remove(filepath.Join(s.panelBackupDir(), b.File))
	}
}

// fullStageDir holds the panel snapshot until the agent has put it into a full backup. It is
// not a backup of its own: the full backup is one file.
func (s *Server) fullStageDir() string { return filepath.Join(s.panelBackupDir(), ".full") }

func writePanelArchive(w io.Writer, files map[string]string) error {
	gz := gzip.NewWriter(w)
	tw := tar.NewWriter(gz)
	for _, n := range []string{"kitepanel.db", "secret.key"} {
		f, err := os.Open(files[n])
		if err != nil {
			return err
		}
		fi, _ := f.Stat()
		if err := tw.WriteHeader(&tar.Header{Name: n, Mode: 0o600, Size: fi.Size(), ModTime: fi.ModTime(), Typeflag: tar.TypeReg}); err != nil {
			f.Close()
			return err
		}
		_, err = io.Copy(tw, f)
		f.Close()
		if err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return gz.Close()
}

var fullBackupMu sync.Mutex

// startFullBackup snapshots the panel, then asks the agent to archive everything with it.
func (s *Server) startFullBackup(ctx context.Context, userID *string, keep int) (*store.Job, error) {
	if _, err := s.onlineHost(ctx); err != nil {
		return nil, err
	}
	fullBackupMu.Lock() // the snapshot folder is shared
	defer fullBackupMu.Unlock()
	if open, err := s.store.ListJobs(ctx, nil, "", spec.ActionFullBackup, true, 1); err == nil && len(open) > 0 {
		return nil, errJobRunning
	}
	dir, err := filepath.Abs(s.fullStageDir())
	if err != nil {
		return nil, err
	}
	_ = os.RemoveAll(dir) // left behind by a panel that stopped meanwhile
	panelName, err := s.panelBackup(ctx, dir)
	if err != nil {
		return nil, err
	}
	queued := false
	defer func() {
		if !queued {
			_ = os.RemoveAll(dir)
		}
	}()
	j := spec.FullBackupJob{Sites: []spec.FullSite{}, Databases: []spec.FullDB{}, PanelFile: filepath.Join(dir, panelName), Keep: keep,
		Mail: s.mailForBackup(ctx), Remote: s.offsiteRemote(ctx)}
	sites, err := s.store.ListSites(ctx, nil)
	if err != nil {
		return nil, err
	}
	var siteIDs, dbIDs []string
	for _, x := range sites {
		if x.Status == "active" || x.Status == "error" {
			j.Sites = append(j.Sites, spec.FullSite{Domain: x.Domain, User: x.SysUser, Flat: x.Flat})
			siteIDs = append(siteIDs, x.ID)
		}
	}
	dbs, err := s.store.ListDatabases(ctx, nil)
	if err != nil {
		return nil, err
	}
	for _, d := range dbs {
		if d.Status == "active" {
			j.Databases = append(j.Databases, spec.FullDB{Engine: d.Engine, Name: d.Name, User: d.Username})
			dbIDs = append(dbIDs, d.ID)
		}
	}
	s.panelRows(ctx, &j, siteIDs, dbIDs)
	if err := j.Validate(false); err != nil {
		return nil, err
	}
	job, err := s.queueJobOnce(ctx, userID, nil, spec.ActionFullBackup, fmt.Sprintf("Full server backup (%d websites, %d databases)", len(j.Sites), len(j.Databases)), "", j, nil)
	queued = err == nil
	return job, err
}

// Schedules

func (s *Server) saveSchedule(w http.ResponseWriter, r *http.Request) {
	var in store.BackupSchedule
	if !readJSON(w, r, &in) {
		return
	}
	switch {
	case in.Kind != "site" && in.Kind != "database" && in.Kind != "panel" && in.Kind != "full":
		writeErr(w, 422, "invalid backup kind")
		return
	case in.Frequency != "daily" && in.Frequency != "weekly":
		writeErr(w, 422, "frequency must be daily or weekly")
		return
	case in.Hour < 0 || in.Hour > 23 || in.Weekday < 0 || in.Weekday > 6:
		writeErr(w, 422, "invalid time")
		return
	case in.Keep < 1 || in.Keep > 100:
		writeErr(w, 422, "keep between 1 and 100 backups")
		return
	case !in.Include.Empty() && (in.Kind != "site" || len(in.Include.More) > maxMoreDatabases):
		writeErr(w, 422, "invalid backup contents")
		return
	case in.Format != "" && (in.Kind != "site" || (in.Format != "tar.gz" && in.Format != "zip")):
		writeErr(w, 422, "invalid backup format")
		return
	}
	if in.Format == "tar.gz" {
		in.Format = ""
	}
	if in.Kind == "panel" || in.Kind == "full" {
		in.TargetID = ""
	} else if _, _, _, err := s.backupJobFor(r.Context(), in.Kind, in.TargetID); err != nil {
		writeErr(w, 422, err.Error())
		return
	}
	if err := s.store.SaveBackupSchedule(r.Context(), &in); err != nil {
		internalErr(w, r, err)
		return
	}
	s.audit(r, "backup.schedule_saved", in.Kind+" #"+in.TargetID+" "+in.Frequency)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) deleteSchedule(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, 404, "schedule not found")
		return
	}
	if err := s.store.DeleteBackupSchedule(r.Context(), id); err != nil {
		internalErr(w, r, err)
		return
	}
	s.audit(r, "backup.schedule_deleted", id)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// lastDue is the most recent scheduled time at or before now.
func lastDue(b *store.BackupSchedule, now time.Time) time.Time {
	t := time.Date(now.Year(), now.Month(), now.Day(), b.Hour, 0, 0, 0, now.Location())
	if b.Frequency == "weekly" {
		t = t.AddDate(0, 0, -((int(now.Weekday()) - b.Weekday + 7) % 7))
	}
	for t.After(now) {
		if b.Frequency == "weekly" {
			t = t.AddDate(0, 0, -7)
		} else {
			t = t.AddDate(0, 0, -1)
		}
	}
	return t
}

// RunScheduler starts due backups every minute. A run missed by less than 6 hours (panel
// restart, agent offline) is caught up; older ones wait for the next slot.
func (s *Server) RunScheduler(ctx context.Context) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		s.runDueBackups(ctx, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *Server) runDueBackups(ctx context.Context, now time.Time) {
	list, err := s.store.ListBackupSchedules(ctx)
	if err != nil {
		return
	}
	for _, b := range list {
		due := lastDue(b, now)
		if !b.Enabled || now.Sub(due) > 6*time.Hour || (b.LastRun != nil && *b.LastRun >= due.Unix()) || b.CreatedAt > due.Unix() {
			continue
		}
		if _, err := s.startBackup(ctx, nil, b.Kind, b.TargetID, b.Keep, b.Format, b.Include); err != nil {
			var c errConflict
			if errors.As(err, &c) {
				continue // agent offline: retry next minute
			}
			slog.Warn("scheduled backup failed", "kind", b.Kind, "target", b.TargetID, "err", err)
			what := b.Kind
			if what == "panel" {
				what = "panel data"
			}
			s.noteBackupFailed(ctx, what, err.Error())
		}
		_ = s.store.SetBackupLastRun(ctx, b.ID, now.Unix())
	}
}

// backupDone settles what a finished backup or restore leaves to the panel.
func (s *Server) backupDone(ctx context.Context, j *store.Job, res protocol.JobResult) {
	if j.Action == spec.ActionFullBackup {
		_ = os.RemoveAll(s.fullStageDir())
	}
	if j.Action == spec.ActionRestore {
		var p struct {
			Created string `json:"created"`
		}
		if json.Unmarshal([]byte(j.Params), &p) == nil && p.Created != "" {
			s.dbCreated(ctx, p.Created, res.OK, res.Lost)
		}
	}
	if !res.OK {
		slog.Warn("backup job failed", "job", j.ID, "action", j.Action)
		return
	}
	if j.Action == spec.ActionRestore || j.Action == spec.ActionSiteRestore {
		s.siteFilesRestored(ctx, j, res.Data)
	}
	if j.Action == spec.ActionFullRestore || j.Action == spec.ActionSiteRestore {
		if err := s.fullRestoreDone(ctx, res.Data); err != nil {
			slog.Error("restore: no report from the agent", "job", j.ID, "too_large", res.DataLost, "err", err)
			s.noteRestoreIncomplete(ctx)
		}
	}
}

// fillDBLogin adds the database's password (kept sealed by the panel) and port to a restore.
func (s *Server) fillDBLogin(ctx context.Context, b *spec.BackupJob, id string) (int, error) {
	sealed, err := s.store.DatabasePassword(ctx, id)
	if err != nil {
		return 500, err
	}
	if sealed == "" {
		return 409, errors.New("the panel does not hold this database's password: reset it (Databases → Password), then restore")
	}
	pw, err := s.sealer.Open(sealed)
	if err != nil {
		return 500, err
	}
	sv, err := s.onlineHost(ctx)
	if err != nil {
		return 409, err
	}
	b.DBPassword, b.DBPort = pw, dbPort(sv, b.Engine)
	return 0, nil
}
