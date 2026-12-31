package spec

import (
	"errors"
	"regexp"
)

// Import from a Plesk backup: websites and their databases. Mail, DNS, cron jobs, FTP
// accounts and certificates are listed for the admin to set up again.

const (
	ActionPleskImport = "site.plesk_import"
	PleskBackupName   = "plesk" // backup folder of uploaded Plesk backups: BackupRoot/plesk/plesk
)

var pleskFileRe = regexp.MustCompile(`^plesk_[0-9]{8}-[0-9]{6}-up\.(tar|tar\.gz)$`)

// ValidPleskFile checks the name of an uploaded Plesk backup.
func ValidPleskFile(f string) bool { return pleskFileRe.MatchString(f) }

// PleskScan is what an uploaded Plesk backup holds, read from its XML descriptions.
type PleskScan struct {
	Domains  []PleskDomain `json:"domains"`
	Warnings []string      `json:"warnings,omitempty"`
}

type PleskDomain struct {
	Name      string          `json:"name"`
	WWWRoot   string          `json:"www_root,omitempty"` // below httpdocs ("" = httpdocs itself)
	Files     []PleskContent  `json:"files,omitempty"`
	Databases []PleskDatabase `json:"databases,omitempty"`
	Manual    map[string]int  `json:"manual,omitempty"` // what is set up again by hand: mailboxes, dns_records, ...
}

// PleskContent is an archive in the backup: its path and what it holds.
type PleskContent struct {
	Path string `json:"path"`
	Type string `json:"type"` // user-data (vhost folder: httpdocs/…) | docroot (httpdocs itself)
}

type PleskDatabase struct {
	Name   string         `json:"name"`
	Engine string         `json:"engine"` // mysql | postgresql
	User   string         `json:"user,omitempty"`
	Dumps  []PleskContent `json:"dumps,omitempty"`
}

// PleskImport creates one website, with its databases, from a scanned backup.
type PleskImport struct {
	File      string    `json:"file"`
	Domain    string    `json:"domain"` // as named in the backup
	Site      Site      `json:"site"`
	SSL       bool      `json:"ssl"`
	Databases []CloneDB `json:"databases,omitempty"` // From: as named in the backup
}

func (p *PleskImport) Validate() error {
	if !ValidPleskFile(p.File) {
		return errors.New("invalid backup file")
	}
	return validImport(&p.Site, p.Domain, p.Databases)
}

// validImport checks what every import holds: the new website and where its databases come from.
func validImport(site *Site, domain string, dbs []CloneDB) error {
	site.Normalize()
	if err := site.Validate(); err != nil {
		return err
	}
	if site.Domain != domain || (site.Type != "php" && site.Type != "static") {
		return errors.New("invalid website")
	}
	if len(dbs) > MaxCloneDatabases {
		return errors.New("too many databases")
	}
	for _, d := range dbs {
		if !pleskNameRe.MatchString(d.From.Name) || (d.From.User != "" && !pleskNameRe.MatchString(d.From.User)) {
			return errors.New("invalid database name in the source")
		}
		if err := d.To.Validate(true); err != nil {
			return err
		}
		if d.From.Engine != d.To.Engine || d.Port < 1 || d.Port > 65535 {
			return errors.New("invalid database")
		}
	}
	return nil
}

// pleskNameRe is what a database or user name in an import may hold.
var pleskNameRe = regexp.MustCompile(`^[A-Za-z0-9_.$-]{1,64}$`)

// ValidPleskName checks a database or user name read from a Plesk backup.
func ValidPleskName(s string) bool { return pleskNameRe.MatchString(s) }
