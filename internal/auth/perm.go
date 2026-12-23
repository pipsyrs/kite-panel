package auth

// Roles, from most to least privileged.
const (
	RoleOwner     = "owner"
	RoleAdmin     = "admin"
	RoleDeveloper = "developer"
	RoleViewer    = "viewer"
)

type Perm string

const (
	PermUsersManage    Perm = "users.manage"
	PermSettingsManage Perm = "settings.manage"
	PermSitesCreate    Perm = "sites.create" // add/delete websites, system cron jobs
	PermSitesManage    Perm = "sites.manage" // change assigned websites and their databases/cron
	PermAppsManage     Perm = "apps.manage"  // install/configure server software
	PermTerminal       Perm = "terminal"     // root shell
	PermAuditView      Perm = "audit.view"
	PermPanelUpdate    Perm = "panel.update"
	PermLogsServer     Perm = "logs.server"    // SSH, system and software logs
	PermAPIKeys        Perm = "apikeys.manage" // create read-only log API keys (developers: own websites only)
	PermFiles          Perm = "files"          // file manager (admins: whole server; developers: assigned websites)
	PermDocker         Perm = "docker.manage"
	PermSecurity       Perm = "security.manage" // firewall, SSH, Fail2ban
	PermWAF            Perm = "waf.manage"
	PermBackups        Perm = "backups.manage" // back up and restore websites, databases and the panel
	PermMail           Perm = "mail.manage"    // mail server: domains, mailboxes, forwarders
	PermRepair         Perm = "system.repair"  // check and repair the panel and crashed services
	PermRestart        Perm = "system.restart" // restart the panel or the whole server
	PermClean          Perm = "system.clean"   // free disk space (caches, old logs, old backups)
)

var adminPerms = map[Perm]bool{PermUsersManage: true, PermSettingsManage: true, PermSitesCreate: true, PermSitesManage: true,
	PermAppsManage: true, PermTerminal: true, PermAuditView: true, PermPanelUpdate: true, PermLogsServer: true, PermAPIKeys: true,
	PermFiles: true, PermDocker: true, PermSecurity: true, PermWAF: true, PermBackups: true, PermMail: true, PermRepair: true, PermClean: true, PermRestart: true}

var rolePerms = map[string]map[Perm]bool{
	RoleOwner:     adminPerms,
	RoleAdmin:     adminPerms,
	RoleDeveloper: {PermSitesManage: true, PermAPIKeys: true, PermFiles: true},
	RoleViewer:    {},
}

func ValidRole(r string) bool { _, ok := rolePerms[r]; return ok }

func Can(role string, p Perm) bool { return rolePerms[role][p] }

// AllSites reports whether the role sees every website (no per-site assignment).
func AllSites(role string) bool { return role == RoleOwner || role == RoleAdmin }

func Permissions(role string) []Perm {
	out := []Perm{}
	for p := range rolePerms[role] {
		out = append(out, p)
	}
	return out
}
