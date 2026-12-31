package spec

import (
	"errors"
	"regexp"
	"slices"
	"strings"
)

// WordPress websites: updates, plugins and themes, and copies between two of them.
const (
	ActionWPChange = "wp.change"
	ActionWPCopy   = "wp.copy"
	ActionWPRemote = "wp.remote" // changes on another server; the panel runs it itself
)

const (
	MaxWPOps    = 300 // steps of one job
	MaxWPCopy   = 300 // names of one kind in a copy
	MaxWPSet    = 50  // items of a set
	MaxWPSites  = 1000
	WPLoginFile = "kp-login-" // start of the name of a one-time sign-on page
)

// WPSite is what the agent needs to know of a website to run its WordPress.
type WPSite struct {
	Domain     string   `json:"domain"`
	Aliases    []string `json:"aliases,omitempty"`
	User       string   `json:"user"`
	PHPVersion string   `json:"php_version"`
	DocRoot    string   `json:"doc_root"`
	SSL        bool     `json:"ssl"`
	Flat       bool     `json:"flat"`
}

func (s WPSite) Site() Site {
	return Site{Domain: s.Domain, Aliases: s.Aliases, User: s.User, Type: "php", PHPVersion: s.PHPVersion, DocRoot: s.DocRoot, SSL: s.SSL, Flat: s.Flat}
}

func (s *WPSite) Validate() error {
	if s.DocRoot == "" {
		s.DocRoot = "."
	}
	if !ValidDomain(s.Domain) || !ValidSysUser(s.User) || !slices.Contains(PHPVersions, s.PHPVersion) || ValidDocRoot(s.DocRoot) != nil {
		return errors.New("invalid website")
	}
	for _, a := range s.Aliases {
		if !ValidDomain(a) {
			return errors.New("invalid website")
		}
	}
	return nil
}

// WPOp is one change. Name is a plugin's file (akismet/akismet.php), a theme's folder or, to
// install, the name on wordpress.org.
type WPOp struct {
	Do       string `json:"do"`   // update | install | activate | deactivate | delete
	Kind     string `json:"kind"` // core | plugin | theme
	Name     string `json:"name,omitempty"`
	Activate bool   `json:"activate,omitempty"` // install: also turn it on
}

var (
	wpPluginRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,120}(/[A-Za-z0-9_][A-Za-z0-9_.-]{0,120})?\.php$`)
	wpFolderRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,120}$`)
	wpSlugRe   = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,190}$`)
	wpTableRe  = regexp.MustCompile(`^[A-Za-z0-9_$-]{1,64}$`)
)

func ValidWPPlugin(f string) bool { return wpPluginRe.MatchString(f) }
func ValidWPFolder(n string) bool { return wpFolderRe.MatchString(n) }
func ValidWPSlug(n string) bool   { return wpSlugRe.MatchString(n) }
func ValidWPTable(n string) bool  { return wpTableRe.MatchString(n) }

func (o WPOp) Validate() error {
	bad := errors.New("invalid WordPress task")
	if o.Activate && o.Do != "install" {
		return bad
	}
	switch {
	case o.Kind == "core":
		if o.Do != "update" || o.Name != "" {
			return bad
		}
	case o.Kind != "plugin" && o.Kind != "theme":
		return bad
	case o.Do == "install":
		if !ValidWPSlug(o.Name) {
			return errors.New("invalid plugin or theme name")
		}
	case o.Do == "deactivate" && o.Kind == "theme", !slices.Contains([]string{"update", "activate", "deactivate", "delete"}, o.Do):
		return bad
	case o.Kind == "plugin" && !ValidWPPlugin(o.Name), o.Kind == "theme" && !ValidWPFolder(o.Name):
		return errors.New("invalid plugin or theme name")
	}
	return nil
}

// Risky reports whether the change replaces or removes something, so a backup comes first.
func (o WPOp) Risky() bool { return o.Do == "update" || o.Do == "delete" }

func (o WPOp) Title() string {
	what := map[string]string{"core": "WordPress", "plugin": "plugin ", "theme": "theme "}[o.Kind]
	return strings.ToUpper(o.Do[:1]) + o.Do[1:] + " " + what + o.Name
}

// WPChange is the payload of wp.change.
type WPChange struct {
	Site   WPSite         `json:"site"`
	Ops    []WPOp         `json:"ops"`
	Backup *FullBackupJob `json:"backup,omitempty"` // made first; the job stops when it fails
}

func (c *WPChange) Validate() error {
	if err := c.Site.Validate(); err != nil {
		return err
	}
	if len(c.Ops) == 0 {
		return errors.New("nothing to do")
	}
	if len(c.Ops) > MaxWPOps {
		return errors.New("too many changes at once")
	}
	for _, o := range c.Ops {
		if err := o.Validate(); err != nil {
			return err
		}
	}
	return validWPBackup(c.Backup, c.Site)
}

func validWPBackup(b *FullBackupJob, s WPSite) error {
	if b == nil {
		return nil
	}
	if b.Domain != s.Domain {
		return errors.New("invalid backup")
	}
	return b.Validate(false)
}

// WPCopy copies plugins, themes and database tables from one WordPress to another. What the
// target has under the same name is replaced, so its backup is required.
type WPCopy struct {
	From    WPSite         `json:"from"`
	To      WPSite         `json:"to"`
	Plugins []string       `json:"plugins,omitempty"` // folders or single files in the plugins folder
	Themes  []string       `json:"themes,omitempty"`
	Tables  []string       `json:"tables,omitempty"` // without the table prefix
	Backup  *FullBackupJob `json:"backup"`
}

func (c *WPCopy) Validate() error {
	if err := errors.Join(c.From.Validate(), c.To.Validate()); err != nil {
		return err
	}
	if c.From.Domain == c.To.Domain || c.From.User == c.To.User {
		return errors.New("choose two different websites")
	}
	if len(c.Plugins)+len(c.Themes)+len(c.Tables) == 0 {
		return errors.New("choose what to copy")
	}
	for _, l := range []struct {
		names []string
		ok    func(string) bool
	}{{c.Plugins, ValidWPFolder}, {c.Themes, ValidWPFolder}, {c.Tables, ValidWPTable}} {
		if len(l.names) > MaxWPCopy {
			return errors.New("too many items to copy")
		}
		seen := map[string]bool{}
		for _, n := range l.names {
			if !l.ok(n) || seen[n] {
				return errors.New("invalid item to copy")
			}
			seen[n] = true
		}
	}
	if c.Backup == nil {
		return errors.New("a copy needs a backup of the target first")
	}
	return validWPBackup(c.Backup, c.To)
}

// WPSetItem is a plugin or theme from wordpress.org in a set.
type WPSetItem struct {
	Kind     string `json:"kind"` // plugin | theme
	Slug     string `json:"slug"`
	Title    string `json:"title"`
	Activate bool   `json:"activate"`
}

// ValidWPSet checks the items of a set; only one theme can be the active one.
func ValidWPSet(items []WPSetItem) error {
	if len(items) == 0 || len(items) > MaxWPSet {
		return errors.New("a set holds 1 to 50 plugins and themes")
	}
	seen, theme := map[string]bool{}, false
	for _, i := range items {
		if err := (WPOp{Do: "install", Kind: i.Kind, Name: i.Slug}).Validate(); err != nil {
			return err
		}
		if seen[i.Kind+i.Slug] {
			return errors.New("a plugin or theme is in the set twice")
		}
		seen[i.Kind+i.Slug] = true
		if i.Kind == "theme" && i.Activate {
			if theme {
				return errors.New("only one theme of a set can be active")
			}
			theme = true
		}
		if len(i.Title) > 200 {
			return errors.New("invalid plugin or theme name")
		}
	}
	return nil
}
