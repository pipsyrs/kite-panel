package spec

import (
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
)

// Backups live in BackupRoot/<kind>/<name>/ as root-only files.

const BackupRoot = "/www/backup"

// Backup files are <name>_<YYYYmmdd-HHMMSS>[-up].<ext>; "-up" marks an uploaded file,
// which retention never deletes.
var backupFileRe = regexp.MustCompile(`^[a-z0-9._-]{1,120}_[0-9]{8}-[0-9]{6}(-up)?\.(tar\.gz|zip|sql\.gz|sql|dump|tar)$`)

var uploadedRe = regexp.MustCompile(`_[0-9]{8}-[0-9]{6}-up\.[a-z.]+$`)

func ValidBackupFile(f string) bool { return backupFileRe.MatchString(f) }

// UploadedBackup reports whether a backup file was uploaded rather than made here.
func UploadedBackup(f string) bool { return uploadedRe.MatchString(f) }

// BackupFormats are the archive formats a website backup can be made in.
var BackupFormats = []string{"tar.gz", "zip"}

// RestoreExts lists the file types each backup can be restored from.
func RestoreExts(kind, engine string) []string {
	switch {
	case kind == "site":
		return []string{".tar.gz", ".zip"}
	case engine == "mysql":
		return []string{".sql.gz", ".sql"}
	case engine == "postgresql":
		return []string{".dump", ".sql", ".sql.gz"}
	}
	return nil
}

type BackupJob struct {
	Kind string `json:"kind"` // site | database
	// site
	SiteUser string `json:"site_user,omitempty"`
	Domain   string `json:"domain,omitempty"`
	// database
	Engine string `json:"engine,omitempty"`
	DBName string `json:"db_name,omitempty"`
	DBUser string `json:"db_user,omitempty"`
	// Restores of a database run as its own login: its password and port (restore only).
	DBPassword string `json:"db_password,omitempty"`
	DBPort     int    `json:"db_port,omitempty"`
	Keep       int    `json:"keep,omitempty"` // prune to the newest N backups; 0 keeps all
	File       string `json:"file,omitempty"` // restore only
	// From is the folder File is in when that is not the target's own (restore only).
	From string `json:"from,omitempty"`
	// Create the database, with this login, before it is restored (restore only).
	Create bool `json:"create,omitempty"`
	// Format of a website backup: tar.gz (default) or zip.
	Format string `json:"format,omitempty"`
	// Into is where a website archive is restored: "" (the whole website folder, as backed
	// up here) or "docroot" (only the document root, for files from another host).
	Into    string `json:"into,omitempty"`
	DocRoot string `json:"doc_root,omitempty"` // relative to the website folder, with Into
	// Remote: copy the new backup to off-site storage too.
	Remote *RemoteStore `json:"remote,omitempty"`
}

// Name is the folder under BackupRoot/<kind>/.
func (b BackupJob) Name() string {
	if b.Kind == "site" {
		return b.Domain
	}
	return b.Engine + "-" + b.DBName
}

// Folder is where the file of a restore is.
func (b BackupJob) Folder() string {
	if b.From != "" {
		return b.From
	}
	return b.Name()
}

var backupFolderRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,119}$`)

// ValidBackupFolder reports whether name can be a folder of website or database backups.
func ValidBackupFolder(kind, name string) bool {
	return backupFolderRe.MatchString(name) && (kind == "site" || kind == "database" && backupNameRe.MatchString(name))
}

func (b BackupJob) Validate(restore bool) error {
	switch b.Kind {
	case "site":
		if !ValidSysUser(b.SiteUser) || !ValidDomain(b.Domain) {
			return errors.New("invalid website")
		}
	case "database":
		d := Database{Engine: b.Engine, Name: b.DBName, User: b.DBUser}
		if err := d.Validate(false); err != nil {
			return err
		}
	default:
		return errors.New("invalid backup kind")
	}
	if b.Keep < 0 || b.Keep > 100 {
		return errors.New("keep between 0 and 100 backups")
	}
	if b.Remote != nil {
		if err := b.Remote.Validate(); err != nil {
			return err
		}
	}
	if b.Format != "" && (b.Kind != "site" || !slices.Contains(BackupFormats, b.Format)) {
		return errors.New("invalid backup format")
	}
	if b.Into != "" {
		if b.Kind != "site" || b.Into != "docroot" {
			return errors.New("invalid restore target")
		}
		if err := ValidDocRoot(b.DocRoot); err != nil {
			return err
		}
	}
	if b.Kind == "database" && restore && (!ValidDBPassword(b.DBPassword) || b.DBPort < 1 || b.DBPort > 65535) {
		return errors.New("the database's login is needed to restore it")
	}
	if !restore && (b.DBPassword != "" || b.DBPort != 0 || b.From != "" || b.Create) {
		return errors.New("invalid backup")
	}
	if b.From != "" && (!ValidBackupFolder(b.Kind, b.From) || b.Kind == "database" && !strings.HasPrefix(b.From, b.Engine+"-")) {
		return errors.New("invalid backup folder")
	}
	if b.Create && b.Kind != "database" {
		return errors.New("only a database can be created by a restore")
	}
	if restore {
		if !ValidBackupFile(b.File) {
			return errors.New("invalid backup file")
		}
		if !slices.ContainsFunc(RestoreExts(b.Kind, b.Engine), func(x string) bool { return strings.HasSuffix(b.File, x) }) {
			return errors.New("this file type cannot be restored here")
		}
	}
	return nil
}

// Full server backup: every website, database (with its user), the panel data and the
// server configs KitePanel manages, in one archive under BackupRoot/full/server/.

const (
	ActionFullBackup  = "backup.full"
	ActionFullRestore = "backup.full_restore"
	FullBackupName    = "server"
)

// FullParts can be restored independently.
var FullParts = []string{"sites", "databases", "mail", "configs", "panel"}

// A website backup that holds more than files is a small full backup: one .tar next to the
// website's other backups, with its databases, settings, certificate and Docker volumes.
const (
	ActionSiteBackup  = "backup.site"
	ActionSiteRestore = "backup.site_restore"
	SiteBackupExt     = ".tar"
)

// SiteParts of a website backup can be restored independently.
var SiteParts = []string{"sites", "databases"}

// BackupInclude is what goes into a website backup besides the files.
type BackupInclude struct {
	Databases bool     `json:"databases"`      // the website's own
	More      []string `json:"more,omitempty"` // ids of databases that belong to no website
	Settings  bool     `json:"settings"`       // cron jobs, logins, WAF
	SSL       bool     `json:"ssl"`
	Volumes   bool     `json:"volumes"` // Docker Compose websites
}

func (i *BackupInclude) Empty() bool {
	return i == nil || !i.Databases && len(i.More) == 0 && !i.Settings && !i.SSL && !i.Volumes
}

// BackupContents is what a website backup of this kind holds, for the list of backups.
type BackupContents struct {
	Databases []string `json:"databases"`
	Settings  bool     `json:"settings"`
	SSL       bool     `json:"ssl"`
	Volumes   bool     `json:"volumes"`
}

type FullSite struct {
	Domain string          `json:"domain"`
	User   string          `json:"user"`
	Flat   bool            `json:"flat,omitempty"`
	Record json.RawMessage `json:"record,omitempty"` // the panel's row, re-added after a restore
}

type FullDB struct {
	Engine string          `json:"engine"`
	Name   string          `json:"name"`
	User   string          `json:"user"`
	Record json.RawMessage `json:"record,omitempty"`
}

// FullMail marks that the mail server is in the backup; Records are the panel's rows.
type FullMail struct {
	Records json.RawMessage `json:"records,omitempty"`
}

const maxRecord = 1 << 20

type FullBackupJob struct {
	Sites     []FullSite `json:"sites"`
	Databases []FullDB   `json:"databases"`
	PanelFile string     `json:"panel_file,omitempty"` // panel backup made just before (absolute path)
	Mail      *FullMail  `json:"mail,omitempty"`
	Keep      int        `json:"keep,omitempty"`
	// restore
	File  string   `json:"file,omitempty"`
	Parts []string `json:"parts,omitempty"`
	// Remote: copy the new backup to off-site storage too.
	Remote *RemoteStore `json:"remote,omitempty"`

	// Domain makes this the backup of one website (ActionSiteBackup, ActionSiteRestore). A
	// restore gets the website and the databases the panel has now in Sites and Databases.
	Domain   string   `json:"domain,omitempty"`
	Settings bool     `json:"settings,omitempty"` // its home folder and logins
	Cert     bool     `json:"cert,omitempty"`
	Volumes  bool     `json:"volumes,omitempty"`
	Apps     []string `json:"apps,omitempty"` // software it needs: "nginx", "php@8.4"
}

// Kind and Name are the folder under BackupRoot, Ext how the file ends.
func (j *FullBackupJob) Kind() string {
	if j.Domain != "" {
		return "site"
	}
	return "full"
}

func (j *FullBackupJob) Name() string {
	if j.Domain != "" {
		return j.Domain
	}
	return FullBackupName
}

func (j *FullBackupJob) Ext() string {
	if j.Domain != "" {
		return SiteBackupExt
	}
	return ".tar.gz"
}

var panelFileRe = regexp.MustCompile(`^/[A-Za-z0-9._/-]+/panel_[0-9]{8}-[0-9]{6}\.tar\.gz$`)

func (j *FullBackupJob) Validate(restore bool) error {
	if len(j.Sites) > 5000 || len(j.Databases) > 5000 {
		return errors.New("too many items")
	}
	for _, s := range j.Sites {
		if !ValidDomain(s.Domain) || !ValidSysUser(s.User) || len(s.Record) > maxRecord {
			return errors.New("invalid website " + s.Domain)
		}
	}
	for _, d := range j.Databases {
		if len(d.Record) > maxRecord {
			return errors.New("invalid database " + d.Name)
		}
		db := Database{Engine: d.Engine, Name: d.Name, User: d.User}
		if err := db.Validate(false); err != nil {
			return err
		}
	}
	if j.PanelFile != "" && (!panelFileRe.MatchString(j.PanelFile) || strings.Contains(j.PanelFile, "..")) {
		return errors.New("invalid panel backup path")
	}
	if j.Keep < 0 || j.Keep > 100 {
		return errors.New("keep between 0 and 100")
	}
	if j.Remote != nil {
		if err := j.Remote.Validate(); err != nil {
			return err
		}
	}
	parts := FullParts
	if j.Domain != "" {
		parts = SiteParts
		if !ValidDomain(j.Domain) || len(j.Sites) > 1 || (len(j.Sites) == 0 && !restore) || (len(j.Sites) == 1 && j.Sites[0].Domain != j.Domain) || j.PanelFile != "" || j.Mail != nil {
			return errors.New("invalid website backup")
		}
	}
	if !restore {
		return nil
	}
	if !ValidBackupFile(j.File) || !strings.HasPrefix(j.File, j.Name()+"_") || !(strings.HasSuffix(j.File, j.Ext()) || strings.HasSuffix(j.File, ".tar")) {
		return errors.New("invalid backup file")
	}
	if len(j.Parts) == 0 {
		return errors.New("choose what to restore")
	}
	for _, p := range j.Parts {
		if !slices.Contains(parts, p) {
			return errors.New("unknown part " + p)
		}
	}
	return nil
}
