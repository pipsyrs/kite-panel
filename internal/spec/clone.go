package spec

import (
	"errors"
	"slices"
)

// ActionSiteClone copies a website, and optionally its databases, to a new domain: a staging
// copy, or a move to another name.
const ActionSiteClone = "site.clone"

// MaxCloneDatabases is the most databases copied with one website.
const MaxCloneDatabases = 10

type SiteClone struct {
	From      Site      `json:"from"` // the website copied (domain and user)
	Site      Site      `json:"site"` // the new website
	SSL       bool      `json:"ssl"`
	Databases []CloneDB `json:"databases,omitempty"`
}

// CloneDB is a database copied into a new one with its own user and password.
type CloneDB struct {
	From Database `json:"from"` // name and user; no password needed
	To   Database `json:"to"`
	Port int      `json:"port"`
}

// SiteCloneResult says what is in place, also when a later step failed.
type SiteCloneResult struct {
	Site      bool     `json:"site"`
	Databases []string `json:"databases,omitempty"` // names of the new databases created
	Expires   int64    `json:"ssl_expires_at,omitempty"`
}

// CanClone reports whether a website of this type can be copied: one that serves files.
func CanClone(typ string) bool { return typ == "php" || typ == "static" }

func (c *SiteClone) Validate() error {
	if !ValidDomain(c.From.Domain) || !ValidSysUser(c.From.User) {
		return errors.New("invalid source website")
	}
	if !CanClone(c.From.Type) || c.Site.Type != c.From.Type {
		return errors.New("only PHP and static websites can be copied")
	}
	c.Site.Normalize()
	if err := c.Site.Validate(); err != nil {
		return err
	}
	if c.Site.Domain == c.From.Domain || c.Site.User == c.From.User || slices.Contains(c.From.Aliases, c.Site.Domain) {
		return errors.New("the copy needs a domain of its own")
	}
	if len(c.Databases) > MaxCloneDatabases {
		return errors.New("too many databases")
	}
	seen := map[string]bool{}
	for _, d := range c.Databases {
		if err := d.From.Validate(false); err != nil {
			return err
		}
		if err := d.To.Validate(true); err != nil {
			return err
		}
		if d.From.Engine != d.To.Engine || d.From.Name == d.To.Name || d.From.User == d.To.User {
			return errors.New("each database is copied into a new one of the same engine")
		}
		if seen[d.To.Engine+":"+d.To.Name] || seen[d.To.Engine+"@"+d.To.User] {
			return errors.New("duplicate database")
		}
		seen[d.To.Engine+":"+d.To.Name], seen[d.To.Engine+"@"+d.To.User] = true, true
		if d.Port < 1 || d.Port > 65535 {
			return errors.New("invalid database port")
		}
	}
	return nil
}
