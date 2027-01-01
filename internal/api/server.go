// Package api is the controller's HTTP layer: REST endpoints, WebSockets and the embedded SPA.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kitepanel/kitepanel/internal/auth"
	"github.com/kitepanel/kitepanel/internal/config"
	"github.com/kitepanel/kitepanel/internal/hub"
	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/secure"
	"github.com/kitepanel/kitepanel/internal/spec"
	"github.com/kitepanel/kitepanel/internal/store"
	"github.com/kitepanel/kitepanel/internal/updater"
	"github.com/kitepanel/kitepanel/internal/wpremote"
)

type Server struct {
	cfg         *config.Config
	store       *store.Store
	hub         *hub.Hub
	sealer      *secure.Sealer
	updater     *updater.Updater
	version     string
	fingerprint string // controller TLS cert fingerprint ("" when not pinned)
	spkiPin     string // curl --pinnedpubkey value
	selfTLS     *selfTLS
	started     time.Time
	loginIP     *auth.Limiter
	loginUser   *auth.Limiter
	captchaIP   *auth.Limiter // "locked" = captcha required
	captchaUser *auth.Limiter
	captchaGen  *auth.Limiter
	captchas    *auth.Captchas
	recaptchaC  recaptchaCache
	logoC       logoCache
	enrollIP    *auth.Limiter
	apiIP       *auth.Limiter // failed API key attempts
	reauthUser  *auth.Limiter // wrong current password / 2FA code while signed in
	hookIP      *auth.Limiter // wrong Git webhook addresses
	pwGate      chan struct{} // password checks running at once
	mon         *monitor
	monOnce     sync.Once
	settings    *settingsCache
	ownersMu    sync.Mutex // held while the number of owners may change
	totpMu      sync.Mutex
	totpLast    map[string]int64
	repair      repairTracker
	clean       cleanTracker
	updates     updateCache
	onceMu      sync.Mutex      // held while a by-hand task is checked for a running twin and queued
	cronDirty   atomic.Bool     // a cron change could not reach the agent yet
	pwMu        sync.Mutex      // held while a database password reset is queued
	pwLost      map[string]bool // databases whose reset was cut off: repeated when the agent is back
	wafHist     wafHistory
	sec         secState
	wp          checkQueue // websites of this server
	wpRemote    checkQueue // connected WordPress websites
	remotes     *wpremote.Client
	cpanel      cpanelSessions
	mcpCalls    mcpCalls
	updating    atomic.Bool // a panel update is being installed
	web         fs.FS
	// Shutdown is called after a successful self-update so systemd restarts the new binary.
	Shutdown func()
}

type Options struct {
	Config      *config.Config
	Store       *store.Store
	Hub         *hub.Hub
	Sealer      *secure.Sealer
	Version     string
	Fingerprint string
	SPKIPin     string
	Web         fs.FS
	// Self-signed certificate files and how to load a reissued one ("" when not self-signed).
	CertFile, KeyFile string
	ReloadTLS         func() error
}

func New(o Options) *Server {
	s := &Server{
		cfg: o.Config, store: o.Store, hub: o.Hub, sealer: o.Sealer, version: o.Version,
		fingerprint: o.Fingerprint, spkiPin: o.SPKIPin, web: o.Web, started: time.Now(), remotes: wpremote.New(nil),
		updater:   updater.New(o.Config.UpdateRepo, o.Version),
		loginIP:   auth.NewLimiter(10, 15*time.Minute, 15*time.Minute),
		loginUser: auth.NewLimiter(8, 15*time.Minute, 15*time.Minute),
		// After 3 failures the login form also asks for a 5-digit image code.
		captchaIP:   auth.NewLimiter(3, 15*time.Minute, 30*time.Minute),
		captchaUser: auth.NewLimiter(3, 15*time.Minute, 30*time.Minute),
		captchaGen:  auth.NewLimiter(60, 15*time.Minute, 15*time.Minute),
		captchas:    auth.NewCaptchas(),
		enrollIP:    auth.NewLimiter(10, 15*time.Minute, 15*time.Minute),
		apiIP:       auth.NewLimiter(20, 15*time.Minute, 15*time.Minute),
		reauthUser:  auth.NewLimiter(5, 15*time.Minute, 15*time.Minute),
		hookIP:      auth.NewLimiter(10, 15*time.Minute, 15*time.Minute),
		pwGate:      make(chan struct{}, maxPasswordChecks),
		totpLast:    map[string]int64{},
		pwLost:      map[string]bool{},
		mon:         newMonitor(),
	}
	if o.Store != nil && o.Hub != nil {
		// A signal only: the audit page fetches what the viewer may see.
		o.Store.OnAudit = func() { o.Hub.Broadcast(hub.Event{Type: "audit.new", AdminOnly: true}) }
	}
	if o.CertFile != "" && o.ReloadTLS != nil {
		s.selfTLS = &selfTLS{certFile: o.CertFile, keyFile: o.KeyFile, reload: o.ReloadTLS}
	}
	s.settings = newSettingsCache(o.Store)
	o.Hub.OnJobDone = s.onJobDone
	o.Hub.OnWAFLive = s.noteWAF
	o.Hub.KeepMetrics = func() bool { return s.settings.Get("metrics_enabled") != "off" }
	o.Hub.OnConnect = func(ctx context.Context, _ string) {
		if crons, err := s.store.ListCrons(ctx, nil); err == nil && (len(crons) > 0 || s.cronDirty.Load()) {
			s.syncCron(ctx, nil)
		}
		s.resyncDBTools(ctx)
		s.resyncWAF(ctx)
		s.resyncMail(ctx)
		s.fixDBGrants(ctx)
		s.retryDBPasswords(ctx)
		s.autoGeoIP(ctx)
		s.addCertNames(ctx)
		s.moveSiteData(ctx)
		s.syncLogRetention(ctx, nil)
	}
	return s
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// Public
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, map[string]string{"status": "ok"}) })
	mux.HandleFunc("GET /api/settings/public", s.publicSettings)
	mux.HandleFunc("GET /api/settings/logo", s.getLogo)
	mux.HandleFunc("POST /api/auth/login", s.login)
	mux.HandleFunc("GET /api/auth/captcha", s.newCaptcha)
	mux.HandleFunc("POST /api/auth/2fa/verify", s.verify2FA)
	mux.HandleFunc("POST /api/auth/logout", s.logout)
	// Git webhooks authenticate by their secret address.
	mux.HandleFunc("POST /api/hooks/git/{id}/{token}", s.gitHook)

	// Agent channel (authenticated by enrollment token / agent secret, not by session)
	mux.HandleFunc("POST /api/agent/enroll", s.agentEnroll)
	mux.HandleFunc("GET /api/agent/ws", s.agentWS)

	// Authenticated
	a := func(pattern string, h http.HandlerFunc) { mux.Handle(pattern, s.requireAuth(h)) }
	p := func(pattern string, perm auth.Perm, h http.HandlerFunc) {
		mux.Handle(pattern, s.requireAuth(s.requirePerm(perm, h)))
	}

	a("GET /api/auth/me", s.me)
	a("GET /api/changelog", s.changelog)
	a("PUT /api/auth/me", s.updateMe)
	a("POST /api/auth/password", s.changePassword)
	a("POST /api/auth/2fa/setup", s.setup2FA)
	a("POST /api/auth/2fa/enable", s.enable2FA)
	a("POST /api/auth/2fa/disable", s.disable2FA)
	a("GET /api/ws", s.browserWS)
	a("GET /api/auth/reauth", s.reauthStatus)
	a("POST /api/auth/reauth", s.reauth)
	a("PUT /api/auth/reauth-mode", s.requireSudo(s.setReauthMode))
	a("GET /api/auth/sessions", s.listSessions)
	a("DELETE /api/auth/sessions/{id}", s.revokeSession)
	a("POST /api/auth/sessions/revoke-others", s.revokeOtherSessions)
	a("POST /api/auth/2fa/recovery-codes", s.newRecoveryCodes)

	a("GET /api/server", s.getLocal)
	a("GET /api/server/metrics", s.localMetrics)
	a("GET /api/server/metrics/info", s.metricsInfo)
	p("DELETE /api/server/metrics", auth.PermSettingsManage, s.requireSudo(s.clearMetrics))
	a("GET /api/dashboard", s.getDashboard)
	a("PUT /api/dashboard/modules", s.putDashboardModules)
	a("PUT /api/dashboard/memo", s.putDashboardMemo)

	a("GET /api/sites", s.listSites)
	p("POST /api/sites", auth.PermSitesCreate, s.createSite)
	p("POST /api/sites/{id}/clone", auth.PermSitesCreate, s.cloneSite)
	a("GET /api/sites/{id}", s.getSite)
	p("PUT /api/sites/{id}", auth.PermSitesManage, s.updateSite)
	p("POST /api/sites/{id}/ssl", auth.PermSitesManage, s.issueSSL)
	a("GET /api/sites/{id}/error-pages", s.getErrorPages)
	p("PUT /api/sites/{id}/error-pages", auth.PermSitesManage, s.putErrorPages)
	a("GET /api/sites/{id}/extras", s.getExtras)
	a("GET /api/sites/{id}/git", s.getGit)
	p("PUT /api/sites/{id}/git", auth.PermSitesManage, s.putGit)
	p("GET /api/sites/{id}/git/key", auth.PermSitesManage, s.gitKey)
	p("POST /api/sites/{id}/git/deploy", auth.PermSitesManage, s.gitDeploy)
	p("POST /api/sites/{id}/git/webhook", auth.PermSitesManage, s.newGitHook)
	p("DELETE /api/sites/{id}/git/webhook", auth.PermSitesManage, s.deleteGitHook)
	p("PUT /api/sites/{id}/extras", auth.PermSitesManage, s.putExtras)
	// nginx runs as root and opens the files a config names: only roles with a root shell edit it.
	p("GET /api/sites/{id}/nginx", auth.PermTerminal, s.getNginx)
	p("PUT /api/sites/{id}/nginx", auth.PermTerminal, s.putNginx)
	p("GET /api/sites/{id}/nginx-snippet", auth.PermTerminal, s.getSnippet)
	p("PUT /api/sites/{id}/nginx-snippet", auth.PermTerminal, s.putSnippet)
	p("GET /api/sites/{id}/web", auth.PermSitesManage, s.getWeb) // runs as the website's user, not as root
	p("PUT /api/sites/{id}/web", auth.PermSitesManage, s.putWeb)
	a("GET /api/sites/{id}/log", s.siteLog)
	a("GET /api/sites/{id}/stats", s.siteStats)
	a("GET /api/sites/traffic", s.sitesTraffic)
	a("GET /api/sites/disk", s.sitesDisk)
	p("PUT /api/sites/{id}/quota", auth.PermSitesCreate, s.putQuota)
	a("GET /api/ftp", s.listFTP)
	p("POST /api/ftp", auth.PermSitesManage, s.createFTP)
	p("POST /api/ftp/{id}/password", auth.PermSitesManage, s.ftpPassword)
	p("DELETE /api/ftp/{id}", auth.PermSitesManage, s.deleteFTP)
	p("PUT /api/ftp/server", auth.PermAppsManage, s.ftpServer)
	p("GET /api/mail", auth.PermMail, s.getMail)
	p("GET /api/mail/status", auth.PermMail, s.getMailStatus)
	p("GET /api/mail/webmail", auth.PermMail, s.getWebmail)
	p("PUT /api/mail/settings", auth.PermMail, s.putMailSettings)
	p("POST /api/mail/certificate", auth.PermMail, s.mailCertificate)
	p("POST /api/mail/domains", auth.PermMail, s.createMailDomain)
	p("DELETE /api/mail/domains/{id}", auth.PermMail, s.deleteMailDomain)
	p("GET /api/mail/domains/{id}/dns", auth.PermMail, s.mailDNS)
	p("POST /api/mail/mailboxes", auth.PermMail, s.createMailbox)
	p("PUT /api/mail/mailboxes/{id}", auth.PermMail, s.updateMailbox)
	p("POST /api/mail/mailboxes/{id}/password", auth.PermMail, s.mailboxPassword)
	p("DELETE /api/mail/mailboxes/{id}", auth.PermMail, s.deleteMailbox)
	p("POST /api/mail/aliases", auth.PermMail, s.createMailAlias)
	p("PUT /api/mail/aliases/{id}", auth.PermMail, s.updateMailAlias)
	p("DELETE /api/mail/aliases/{id}", auth.PermMail, s.deleteMailAlias)
	p("GET /api/repair", auth.PermRepair, s.getRepair)
	p("POST /api/repair", auth.PermRepair, s.runRepair)
	p("GET /api/clean", auth.PermClean, s.getClean)
	p("POST /api/clean", auth.PermClean, s.runClean)
	p("GET /api/backups", auth.PermBackups, s.listBackups)
	p("POST /api/backups", auth.PermBackups, s.runBackup)
	p("POST /api/backups/{id}/cancel", auth.PermBackups, s.cancelBackup)
	p("POST /api/backups/restore", auth.PermBackups, s.requireSudo(s.restoreBackup))
	p("GET /api/backups/login", auth.PermBackups, s.backupLogin)
	p("POST /api/backups/upload", auth.PermBackups, s.uploadBackup)
	p("GET /api/plesk", auth.PermBackups, s.listPlesk)
	p("GET /api/plesk/{file}", auth.PermBackups, s.scanPlesk)
	p("DELETE /api/plesk/{file}", auth.PermBackups, s.deletePlesk)
	p("POST /api/plesk/{file}/import", auth.PermSitesCreate, s.importPlesk)
	p("POST /api/cpanel", auth.PermSitesCreate, s.connectCpanel)
	p("DELETE /api/cpanel/{session}", auth.PermSitesCreate, s.closeCpanel)
	p("GET /api/cpanel/{session}/{account}", auth.PermSitesCreate, s.scanCpanel)
	p("POST /api/cpanel/{session}/{account}/import", auth.PermSitesCreate, s.importCpanel)
	p("POST /api/backups/delete", auth.PermBackups, s.deleteBackup)
	p("GET /api/backups/panel/{file}", auth.PermBackups, s.requireSudo(s.downloadPanelBackup))
	p("PUT /api/backups/schedules", auth.PermBackups, s.saveSchedule)
	p("DELETE /api/backups/schedules/{id}", auth.PermBackups, s.deleteSchedule)
	p("GET /api/backups/offsite", auth.PermBackups, s.getOffsite)
	p("PUT /api/backups/offsite", auth.PermBackups, s.requireSudo(s.putOffsite))
	p("DELETE /api/backups/offsite", auth.PermBackups, s.requireSudo(s.deleteOffsite))
	p("POST /api/backups/offsite/test", auth.PermBackups, s.testOffsite)
	p("GET /api/backups/offsite/files", auth.PermBackups, s.listOffsite)
	p("POST /api/backups/offsite/fetch", auth.PermBackups, s.fetchOffsite)
	p("GET /api/dns-accounts", auth.PermSitesManage, s.listDNS)
	p("POST /api/dns-accounts", auth.PermAppsManage, s.createDNS)
	p("DELETE /api/dns-accounts/{id}", auth.PermAppsManage, s.deleteDNS)
	a("GET /api/sites/{id}/app", s.appStatus)
	p("POST /api/sites/{id}/app", auth.PermSitesManage, s.appControl)
	p("POST /api/sites/{id}/build", auth.PermSitesManage, s.buildApp)
	p("DELETE /api/sites/{id}", auth.PermSitesCreate, s.deleteSite)

	p("GET /api/wordpress", auth.PermSitesManage, s.listWP)
	p("GET /api/wordpress/stats", auth.PermSitesManage, s.wpStats)
	p("GET /api/wordpress/directory", auth.PermSitesManage, s.wpDirectory)
	p("GET /api/wordpress/sets", auth.PermSitesManage, s.listWPSets)
	p("POST /api/wordpress/sets", auth.PermSitesCreate, s.saveWPSet) // shared by everyone
	p("PUT /api/wordpress/sets/{id}", auth.PermSitesCreate, s.saveWPSet)
	p("DELETE /api/wordpress/sets/{id}", auth.PermSitesCreate, s.deleteWPSet)
	p("POST /api/wordpress/check", auth.PermSitesManage, s.checkAllWP)
	p("POST /api/wordpress/copy", auth.PermSitesManage, s.copyWP)
	p("GET /api/wordpress/{id}", auth.PermSitesManage, s.getWP)
	p("POST /api/wordpress/{id}/check", auth.PermSitesManage, s.checkWP)
	p("POST /api/wordpress/{id}/change", auth.PermSitesManage, s.changeWP)
	p("POST /api/wordpress/{id}/login", auth.PermSitesManage, s.requireSudo(s.loginWP))
	p("POST /api/wordpress/{id}/password", auth.PermSitesManage, s.requireSudo(s.passwordWP))
	p("GET /api/wp-remotes", auth.PermSitesCreate, s.listRemotes)
	p("POST /api/wp-remotes", auth.PermSitesCreate, s.addRemote)
	p("GET /api/wp-remotes/plugin", auth.PermSitesCreate, s.connectorFile)
	p("POST /api/wp-remotes/check", auth.PermSitesCreate, s.checkRemotes)
	p("GET /api/wp-remotes/{id}", auth.PermSitesCreate, s.getRemote)
	p("DELETE /api/wp-remotes/{id}", auth.PermSitesCreate, s.dropRemote)
	p("POST /api/wp-remotes/{id}/check", auth.PermSitesCreate, s.checkRemote)
	p("POST /api/wp-remotes/{id}/change", auth.PermSitesCreate, s.changeRemote)
	p("POST /api/wp-remotes/{id}/login", auth.PermSitesCreate, s.requireSudo(s.loginRemote))

	a("GET /api/databases", s.listDatabases)
	p("GET /api/dbtools", auth.PermSitesManage, s.getDBTools) // holds the secret path
	p("POST /api/dbtools", auth.PermAppsManage, s.setupDBTools)
	p("POST /api/databases", auth.PermSitesManage, s.createDatabase)
	p("GET /api/databases/{id}/password", auth.PermSitesManage, s.requireSudo(s.showDatabasePassword))
	p("POST /api/databases/{id}/phpmyadmin", auth.PermSitesManage, s.requireSudo(s.pmaSignOn))
	p("POST /api/databases/{id}/password", auth.PermSitesManage, s.databasePassword)
	p("DELETE /api/databases/{id}", auth.PermSitesManage, s.deleteDatabase)

	a("GET /api/crons", s.listCrons)
	p("POST /api/crons", auth.PermSitesManage, s.saveCron)
	p("PUT /api/crons/{id}", auth.PermSitesManage, s.saveCron)
	p("DELETE /api/crons/{id}", auth.PermSitesManage, s.deleteCron)
	p("POST /api/crons/{id}/run", auth.PermSitesManage, s.runCron)

	p("GET /api/terminal", auth.PermTerminal, s.requireSudo(s.terminalWS))

	a("GET /api/apps", s.listApps)
	p("POST /api/apps/refresh", auth.PermAppsManage, s.refreshVersions)
	p("POST /api/apps/action", auth.PermAppsManage, s.runAppAction)
	p("POST /api/apps/service", auth.PermAppsManage, s.appService)
	p("GET /api/apps/{app}/{version}/options", auth.PermAppsManage, s.getAppOptions)
	p("PUT /api/apps/{app}/{version}/options", auth.PermAppsManage, s.putAppOptions)
	p("GET /api/apps/{app}/availability", auth.PermAppsManage, s.appAvailability)
	p("GET /api/apps/{app}/{version}/config", auth.PermAppsManage, s.getAppConfig)
	p("PUT /api/apps/{app}/{version}/config", auth.PermAppsManage, s.putAppConfig)
	p("GET /api/apps/{app}/{version}/files", auth.PermAppsManage, s.appFiles)
	p("GET /api/apps/{app}/{version}/file", auth.PermAppsManage, s.getAppFile)
	p("PUT /api/apps/{app}/{version}/file", auth.PermAppsManage, s.putAppFile)
	a("GET /api/jobs", s.listJobs)
	a("GET /api/jobs/{id}", s.getJob)
	p("GET /api/downloads", auth.PermAppsManage, s.listDownloads)
	p("POST /api/jobs/{id}/control", auth.PermAppsManage, s.controlJob)

	p("GET /api/users", auth.PermUsersManage, s.listUsers)
	p("POST /api/users", auth.PermUsersManage, s.requireSudo(s.createUser))
	p("PUT /api/users/{id}", auth.PermUsersManage, s.requireSudo(s.updateUser))
	p("DELETE /api/users/{id}", auth.PermUsersManage, s.requireSudo(s.deleteUser))
	p("POST /api/users/{id}/password", auth.PermUsersManage, s.requireSudo(s.resetUserPassword))

	p("GET /api/settings", auth.PermSettingsManage, s.getSettings)
	p("PUT /api/settings", auth.PermSettingsManage, s.requireSudo(s.putSettings))
	p("POST /api/settings/logo", auth.PermSettingsManage, s.requireSudo(s.putLogo))
	p("DELETE /api/settings/logo", auth.PermSettingsManage, s.requireSudo(s.deleteLogo))
	p("GET /api/settings/recaptcha", auth.PermSettingsManage, requireOwner(s.getRecaptcha))
	p("PUT /api/settings/recaptcha", auth.PermSettingsManage, requireOwner(s.requireSudo(s.putRecaptcha)))
	p("DELETE /api/settings/recaptcha", auth.PermSettingsManage, requireOwner(s.requireSudo(s.deleteRecaptcha)))
	p("GET /api/audit", auth.PermAuditView, s.listAudit)
	a("GET /api/system/info", s.systemInfo)
	p("GET /api/system/update", auth.PermPanelUpdate, s.checkUpdate)
	p("POST /api/system/update", auth.PermPanelUpdate, s.applyUpdate)
	p("POST /api/system/rollback", auth.PermPanelUpdate, s.rollback)
	p("POST /api/system/restart", auth.PermRestart, s.requireSudo(s.restart))
	p("POST /api/system/agent-update", auth.PermPanelUpdate, s.agentUpdate)

	// Logs: the same handlers serve the panel (session) and the public API (read-only API keys).
	for path, h := range s.logRoutes() {
		a("GET /api"+path, h)
		mux.Handle("GET /api/v1"+path, s.requireAPIKey(h))
	}
	mux.Handle("GET /api/v1/me", s.requireAPIKey(http.HandlerFunc(s.apiMe)))
	p("GET /api/apikeys", auth.PermAPIKeys, s.listAPIKeys)
	p("GET /api/apikeys/pin", auth.PermAPIKeys, s.apiKeyPin)
	p("POST /api/apikeys", auth.PermAPIKeys, s.requireSudo(s.createAPIKey))
	p("DELETE /api/apikeys/{id}", auth.PermAPIKeys, s.deleteAPIKey)

	// Claude (MCP): connections are API keys with an mcp.* scope; tools call the routes above.
	mux.Handle(mcpPath, s.mcpHandler(mux))
	p("GET /api/mcp", auth.PermAPIKeys, s.getMCP)
	p("GET /api/mcp/certificate", auth.PermAPIKeys, s.mcpCertificate)
	p("POST /api/mcp/connections", auth.PermAPIKeys, s.requireSudo(s.createMCP))
	p("POST /api/mcp/domain", auth.PermTerminal, s.requireSudo(s.setupMCPDomain)) // writes nginx directives
	p("DELETE /api/mcp/domain", auth.PermTerminal, s.requireSudo(s.removeMCPDomain))

	p("GET /api/files/scopes", auth.PermFiles, s.fileSites)
	p("GET /api/files", auth.PermFiles, s.filesGet(protocol.ReqFSList))
	p("GET /api/files/sizes", auth.PermFiles, s.filesGet(protocol.ReqFSSizes))
	p("GET /api/files/read", auth.PermFiles, s.filesGet(protocol.ReqFSRead))
	p("GET /api/files/download", auth.PermFiles, s.filesDownload)
	p("POST /api/files/upload", auth.PermFiles, s.filesUpload)
	p("PUT /api/files/write", auth.PermFiles, s.filesPost(protocol.ReqFSWrite, "file.write"))
	p("POST /api/files/mkdir", auth.PermFiles, s.filesPost(protocol.ReqFSMkdir, "file.mkdir"))
	p("POST /api/files/rename", auth.PermFiles, s.filesPost(protocol.ReqFSRename, "file.rename"))
	p("POST /api/files/copy", auth.PermFiles, s.filesPost(protocol.ReqFSCopy, "file.copy"))
	p("POST /api/files/delete", auth.PermFiles, s.filesPost(protocol.ReqFSDelete, "file.delete"))
	p("POST /api/files/chmod", auth.PermFiles, s.filesPost(protocol.ReqFSChmod, "file.chmod"))
	p("POST /api/files/chown", auth.PermFiles, s.filesPost(protocol.ReqFSChown, "file.chown"))
	p("POST /api/files/compress", auth.PermFiles, s.filesArchive(spec.ActionCompress))
	p("POST /api/files/extract", auth.PermFiles, s.filesArchive(spec.ActionExtract))

	d := auth.PermDocker
	p("GET /api/docker/info", d, s.dockerGet(protocol.ReqDockerInfo))
	p("GET /api/docker/containers", d, s.dockerGet(protocol.ReqDockerContainers))
	p("GET /api/docker/containers/{id}", d, s.dockerGet(protocol.ReqDockerInspect))
	p("GET /api/docker/containers/{id}/logs", d, s.dockerGet(protocol.ReqDockerLogs))
	p("POST /api/docker/containers/{id}/remove", d, s.dockerContainerRemove)
	p("GET /api/docker/images", d, s.dockerGet(protocol.ReqDockerImages))
	p("DELETE /api/docker/images/{id}", d, s.dockerRemove(protocol.ReqDockerImageRemove, "image"))
	p("POST /api/docker/prune", d, s.dockerPrune)
	p("GET /api/docker/volumes", d, s.dockerGet(protocol.ReqDockerVolumes))
	p("DELETE /api/docker/volumes/{id}", d, s.dockerRemove(protocol.ReqDockerVolumeRemove, "volume"))
	p("GET /api/docker/networks", d, s.dockerGet(protocol.ReqDockerNetworks))
	p("DELETE /api/docker/networks/{id}", d, s.dockerRemove(protocol.ReqDockerNetworkRemove, "network"))
	p("GET /api/docker/projects", d, s.dockerGet(protocol.ReqDockerProjects))
	p("GET /api/docker/projects/{name}", d, s.dockerGet(protocol.ReqDockerProjectGet))
	p("POST /api/docker/projects/{name}/delete", d, s.dockerProjectDelete)

	sec := auth.PermSecurity
	p("GET /api/security", sec, s.securityOverview)
	p("GET /api/security/risks", sec, s.getRisks)
	p("POST /api/security/risks/fix", sec, s.fixRisks)
	p("POST /api/security/risks/ignore", sec, s.ignoreRisk)
	p("GET /api/security/settings", sec, s.getSecuritySettings)
	p("PUT /api/security/settings", sec, s.putSecuritySettings)
	p("GET /api/security/malware", sec, s.malwareStatus)
	p("POST /api/security/malware/scan", sec, s.malwareScanStart)
	p("POST /api/security/malware/stop", sec, s.malwareScanStop)
	p("POST /api/security/malware/clamav", sec, s.clamavInstall)
	p("GET /api/security/malware/findings", sec, s.malwareFindings)
	p("POST /api/security/malware/findings/{op}", sec, s.malwareAct)
	p("GET /api/security/malware/quarantine", sec, s.quarantineList)
	p("POST /api/security/malware/quarantine/{op}", sec, s.requireSudo(s.quarantineAct))
	p("GET /api/security/sites", sec, s.siteRisks)
	p("POST /api/security/sites/scan", sec, s.siteRisksScan)
	p("POST /api/security/firewall/{op}", sec, s.firewallToggle)
	p("POST /api/security/firewall/rules", sec, s.firewallAdd)
	p("POST /api/security/firewall/rules/delete", sec, s.firewallDelete)
	p("PUT /api/security/firewall/default", sec, s.firewallDefault)
	p("PUT /api/security/ssh", sec, s.sshSave)
	p("PUT /api/security/fail2ban/sshd", sec, s.jailSave)
	p("POST /api/security/fail2ban/{jail}/{op}", sec, s.jailBan)

	// Monitoring: alerts, notification channels, uptime checks and processes.
	a("GET /api/notifications", s.listNotifications)
	a("POST /api/notifications/seen", s.seeNotifications)
	a("GET /api/alerts", s.listAlerts)
	p("POST /api/alerts/{id}/resolve", auth.PermAuditView, s.resolveAlert)
	p("GET /api/alerts/rules", auth.PermSettingsManage, s.getAlertRules)
	p("PUT /api/alerts/rules", auth.PermSettingsManage, s.putAlertRules)
	p("GET /api/notify/channels", auth.PermSettingsManage, s.listChannels)
	p("POST /api/notify/channels", auth.PermSettingsManage, s.requireSudo(s.saveChannel))
	p("PUT /api/notify/channels/{id}", auth.PermSettingsManage, s.requireSudo(s.saveChannel))
	p("DELETE /api/notify/channels/{id}", auth.PermSettingsManage, s.deleteChannel)
	p("POST /api/notify/channels/{id}/test", auth.PermSettingsManage, s.testChannel)
	a("GET /api/uptime", s.listUptime)
	p("POST /api/uptime", auth.PermSitesManage, s.saveUptime)
	p("PUT /api/uptime/{id}", auth.PermSitesManage, s.saveUptime)
	p("DELETE /api/uptime/{id}", auth.PermSitesManage, s.deleteUptime)
	p("POST /api/uptime/{id}/run", auth.PermSitesManage, s.runUptimeNow)
	a("GET /api/uptime/{id}/history", s.uptimeHistory)
	p("GET /api/system/processes", auth.PermLogsServer, s.listProcesses)
	p("POST /api/system/processes/{pid}/kill", auth.PermTerminal, s.requireSudo(s.killProcess))

	wf := auth.PermWAF
	p("GET /api/waf", wf, s.getWAF)
	p("GET /api/waf/stats", wf, s.wafStats)
	p("GET /api/waf/events", wf, s.wafEvents)
	p("GET /api/waf/report", wf, s.wafReport)
	p("PUT /api/waf/global", wf, s.putWAFGlobal)
	p("PUT /api/waf/sites/{id}", wf, s.putWAFSite)
	p("POST /api/waf/block", wf, s.wafBlockIP)
	p("POST /api/waf/unban", wf, s.wafUnban)
	p("POST /api/waf/geoip", wf, s.wafGeoUpdate)
	p("PUT /api/waf/defaults", wf, s.putWAFDefaults)
	p("POST /api/waf/test", wf, s.wafTest)
	p("GET /api/waf/bans", wf, s.wafBanLog)
	p("GET /api/waf/ranking", wf, s.wafRanking)
	p("DELETE /api/waf/events", wf, s.requireSudo(s.clearWAFEvents))
	p("GET /api/waf/export", wf, s.exportWAF)
	p("POST /api/waf/import", wf, s.requireSudo(s.importWAF))
	p("POST /api/waf/reset", wf, s.requireSudo(s.resetWAF))
	p("GET /api/waf/live", wf, s.wafLive)

	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) { writeErr(w, 404, "not found") })
	mux.Handle("/", s.spa())

	return s.recoverer(s.securityHeaders(s.entryGuard(s.ipGuard(mux))))
}

// --- middleware ---

func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				if v == http.ErrAbortHandler {
					panic(v)
				}
				slog.Error("panic", "path", r.URL.Path, "err", v)
				writeErr(w, 500, "internal error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", s.csp(r))
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		if r.TLS != nil {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		next.ServeHTTP(w, r)
	})
}

const entryCookie = "kp_entry"

// entryGuard hides the panel behind a secret path (like aaPanel's security entrance).
func (s *Server) entryGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		entry := s.settings.Get("entry_path")
		// Agents and API keys authenticate on their own; the API answers 404 to bad keys while hidden.
		if entry == "" || strings.HasPrefix(r.URL.Path, "/api/agent/") || strings.HasPrefix(r.URL.Path, "/api/hooks/") || strings.HasPrefix(r.URL.Path, "/api/v1/") || r.URL.Path == "/api/health" || r.URL.Path == mcpPath {
			next.ServeHTTP(w, r)
			return
		}
		want := secure.Hash("entry:" + entry)
		if r.URL.Path == "/"+entry {
			http.SetCookie(w, &http.Cookie{Name: entryCookie, Value: want, Path: "/", HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteStrictMode})
			http.Redirect(w, r, "/login", http.StatusFound)
			return
		}
		if c, err := r.Cookie(entryCookie); err != nil || !secure.Equal(c.Value, want) {
			http.NotFound(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// ipGuard enforces the optional panel IP allow-list (agents are exempt: they authenticate by secret).
func (s *Server) ipGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		list := s.settings.Get("ip_whitelist")
		// API keys and Claude connections carry their own IP allow-list.
		if list == "" || r.URL.Path == mcpPath || strings.HasPrefix(r.URL.Path, "/api/agent/") || strings.HasPrefix(r.URL.Path, "/api/v1/") || strings.HasPrefix(r.URL.Path, "/api/hooks/") {
			next.ServeHTTP(w, r)
			return
		}
		if !ipAllowed(s.clientIP(r), list) {
			http.NotFound(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func ipAllowed(ip, list string) bool {
	addr := net.ParseIP(ip)
	if addr == nil {
		return false
	}
	for _, item := range strings.Split(list, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if _, n, err := net.ParseCIDR(item); err == nil && n.Contains(addr) {
			return true
		}
		if x := net.ParseIP(item); x != nil && x.Equal(addr) {
			return true
		}
	}
	return false
}

func (s *Server) clientIP(r *http.Request) string {
	if s.cfg.TrustProxy {
		// The trusted proxy appends the address it saw: the rightmost entry. Earlier ones are client-supplied.
		// A proxy may add its own header line instead of extending the client's, so read them all.
		if xff := strings.Join(r.Header.Values("X-Forwarded-For"), ","); xff != "" {
			parts := strings.Split(xff, ",")
			if ip := net.ParseIP(strings.TrimSpace(parts[len(parts)-1])); ip != nil {
				return ip.String()
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// --- SPA ---

func (s *Server) spa() http.Handler {
	files := http.FileServer(http.FS(s.web))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeErr(w, 405, "method not allowed")
			return
		}
		p := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if p == "" {
			p = "index.html"
		}
		if st, err := fs.Stat(s.web, p); err != nil || st.IsDir() {
			p = "index.html" // client-side route
		}
		if strings.HasPrefix(p, "assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		if serveCompressed(w, r, s.web, p) {
			return
		}
		r2 := r.Clone(r.Context())
		r2.URL.Path = "/" + p
		if p == "index.html" {
			r2.URL.Path = "/"
		}
		files.ServeHTTP(w, r2)
	})
}

// serveCompressed sends the .br or .gz copy made at build time when the browser accepts it.
func serveCompressed(w http.ResponseWriter, r *http.Request, fsys fs.FS, p string) bool {
	w.Header().Add("Vary", "Accept-Encoding")
	for _, enc := range []struct{ name, ext string }{{"br", ".br"}, {"gzip", ".gz"}} {
		if !acceptsEncoding(r.Header.Get("Accept-Encoding"), enc.name) {
			continue
		}
		f, err := fsys.Open(p + enc.ext)
		if err != nil {
			continue
		}
		defer f.Close()
		rs, ok := f.(io.ReadSeeker)
		st, err := f.Stat()
		if !ok || err != nil {
			continue
		}
		ct := mime.TypeByExtension(path.Ext(p))
		if ct == "" {
			ct = "application/octet-stream"
		}
		w.Header().Set("Content-Type", ct)
		w.Header().Set("Content-Encoding", enc.name)
		// Ranges would apply to the compressed bytes; send the whole file instead.
		r2 := r.Clone(r.Context())
		r2.Header.Del("Range")
		http.ServeContent(w, r2, p, st.ModTime(), rs)
		return true
	}
	return false
}

// acceptsEncoding reports whether an Accept-Encoding header allows enc (q=0 refuses it).
func acceptsEncoding(header, enc string) bool {
	for part := range strings.SplitSeq(header, ",") {
		name, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		if !strings.EqualFold(strings.TrimSpace(name), enc) {
			continue
		}
		k, v, _ := strings.Cut(strings.TrimSpace(params), "=")
		if strings.TrimSpace(k) != "q" {
			return true
		}
		q, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		return err == nil && q > 0
	}
	return false
}

// --- helpers ---

type apiError struct {
	Error string `json:"error"`
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) { writeJSON(w, code, apiError{Error: msg}) }

// internalErr logs the detail and returns a generic message to the client.
func internalErr(w http.ResponseWriter, r *http.Request, err error) {
	slog.Error("request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	writeErr(w, 500, "internal error")
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	return readJSONLimit(w, r, v, 1<<20)
}

func readJSONLimit(w http.ResponseWriter, r *http.Request, v any, limit int64) bool {
	if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		writeErr(w, 415, "content type must be application/json")
		return false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeErr(w, 400, "invalid request body")
		return false
	}
	if dec.Decode(&struct{}{}) != io.EOF {
		writeErr(w, 400, "invalid request body")
		return false
	}
	return true
}

// pathID returns the {id} path value when it is a valid record id (UUID).
func pathID(r *http.Request) (string, bool) {
	id := r.PathValue("id")
	return id, store.ValidID(id)
}

func isNotFound(err error) bool { return errors.Is(err, store.ErrNotFound) }

func (s *Server) audit(r *http.Request, action, target string) {
	u := userFrom(r.Context())
	var id *string
	name := ""
	if u != nil {
		id, name = &u.ID, u.Username
	}
	if k := mcpKeyFrom(r.Context()); k != nil {
		target = strings.TrimSpace(target + " [Claude: " + k.Name + "]")
	}
	s.store.Audit(context.WithoutCancel(r.Context()), id, name, action, target, s.clientIP(r))
}
