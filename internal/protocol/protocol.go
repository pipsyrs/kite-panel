// Package protocol defines the JSON messages exchanged between controller and agent over WebSocket.
package protocol

import (
	"encoding/json"
	"time"
)

// Message types.
const (
	TypeHello     = "hello"       // agent → controller, on connect
	TypeMetrics   = "metrics"     // agent → controller, every interval
	TypeApps      = "apps"        // agent → controller, installed environments
	TypeJob       = "job"         // controller → agent
	TypeJobLog    = "job_log"     // agent → controller
	TypeJobResult = "job_result"  // agent → controller
	TypeJobCtl    = "job_control" // controller → agent: pause, resume or stop a job
	TypeJobState  = "job_state"   // agent → controller: queued, running or paused
	TypeRequest   = "request"     // controller → agent, short read-only query
	TypeResponse  = "response"    // agent → controller
	TypeTermOpen  = "term_open"   // controller → agent
	TypeTermInput = "term_input"  // controller → agent
	TypeTermSize  = "term_size"   // controller → agent
	TypeTermClose = "term_close"  // controller → agent
	TypeTermOut   = "term_out"    // agent → controller
	TypeTermExit  = "term_exit"   // agent → controller
	TypeWAFLive   = "waf_live"    // agent → controller: requests the WAF just logged
)

type Envelope struct {
	Type string          `json:"type"`
	ID   string          `json:"id,omitempty"` // job id or request id
	Data json.RawMessage `json:"data,omitempty"`
}

// MaxMessage is the largest message either side reads. A bigger one closes the connection,
// which ends every running job, so nothing above it may be sent.
const MaxMessage = 8 << 20

func Encode(typ string, id string, data any) ([]byte, error) {
	raw, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	return json.Marshal(Envelope{Type: typ, ID: id, Data: raw})
}

type Hello struct {
	Hostname     string `json:"hostname"`
	OS           string `json:"os"` // distro id: ubuntu, debian
	OSVersion    string `json:"os_version"`
	Codename     string `json:"codename"`
	Arch         string `json:"arch"`
	AgentVersion string `json:"agent_version"`
	CPUs         int    `json:"cpus"`
	MemTotal     int64  `json:"mem_total"`
	DryRun       bool   `json:"dry_run"`
	// Jobs the agent is still running (or waiting to run). With ReportsJobs the controller
	// fails its other open jobs: they were cut off by a restart.
	Jobs        []string `json:"jobs,omitempty"`
	ReportsJobs bool     `json:"reports_jobs,omitempty"`
	// KeyPinned: the agent accepts any controller certificate of the same key.
	KeyPinned bool `json:"key_pinned,omitempty"`
}

type Metrics struct {
	TS        int64      `json:"ts"`
	CPU       float64    `json:"cpu"` // percent 0-100
	Load      [3]float64 `json:"load"`
	MemTotal  int64      `json:"mem_total"`
	MemUsed   int64      `json:"mem_used"`
	SwapTotal int64      `json:"swap_total"`
	SwapUsed  int64      `json:"swap_used"`
	DiskTotal int64      `json:"disk_total"`
	DiskUsed  int64      `json:"disk_used"`
	NetRx     float64    `json:"net_rx"` // bytes/s
	NetTx     float64    `json:"net_tx"`
	DiskRead  float64    `json:"disk_read"` // bytes/s
	DiskWrite float64    `json:"disk_write"`
	DiskOps   float64    `json:"disk_ops"`     // reads and writes per second
	DiskWait  float64    `json:"disk_wait"`    // average ms per read or write
	NetRxSum  uint64     `json:"net_rx_total"` // bytes since the server started
	NetTxSum  uint64     `json:"net_tx_total"`
	Nets      []NetRate  `json:"nets,omitempty"` // per network interface; nil from agents before 0.35
	Uptime    int64      `json:"uptime"`
	Procs     int        `json:"procs"`
}

// NetRate is the traffic of one network interface in bytes/s.
type NetRate struct {
	Name string  `json:"name"`
	Rx   float64 `json:"rx"`
	Tx   float64 `json:"tx"`
}

type InstalledApp struct {
	ID      string `json:"id"`
	Version string `json:"version"`
	Status  string `json:"status,omitempty"` // systemd state of the app's service: active, inactive, failed
	Port    int    `json:"port,omitempty"`   // TCP port the app is configured to listen on
}

// Job is an action for the agent. App actions use App/Version/Options; others carry Payload.
type Job struct {
	Action  string          `json:"action"`
	App     string          `json:"app,omitempty"`
	Version string          `json:"version,omitempty"`
	Options []string        `json:"options,omitempty"`
	Purge   bool            `json:"purge,omitempty"` // app.remove: delete settings and data too
	Payload json.RawMessage `json:"payload,omitempty"`
}

type JobLog struct {
	Line string `json:"line"`
}

type JobResult struct {
	OK      bool            `json:"ok"`
	Error   string          `json:"error,omitempty"`
	Data    json.RawMessage `json:"data,omitempty"`
	Stopped bool            `json:"stopped,omitempty"` // ended by a stop request
	Lost    bool            `json:"-"`                 // the panel gave up on it: what it did on the server is unknown
	// DataLost: the job ended as OK says, but its data was too large to send or keep.
	DataLost bool `json:"data_lost,omitempty"`
}

// Job control actions.
const (
	JobPause  = "pause"
	JobResume = "resume"
	JobStop   = "stop"
)

type JobControl struct {
	Action string `json:"action"`
}

type JobState struct {
	State string `json:"state"` // queued | running | paused
}

// Request kinds (short, read-mostly calls answered by the agent's RPC handlers).
const (
	ReqSiteLog       = "site.log"        // tail a website log
	ReqSiteVhost     = "site.vhost"      // the nginx config written for a website
	ReqSiteAppStatus = "site.app_status" // systemd state of an app website

	ReqLogSite            = "log.site"
	ReqLogSSH             = "log.ssh"
	ReqLogSystemSources   = "log.system_sources"
	ReqLogSystem          = "log.system"
	ReqLogSoftwareSources = "log.software_sources"
	ReqLogSoftware        = "log.software"

	ReqFSList   = "fs.list"
	ReqFSSizes  = "fs.sizes"
	ReqFSRead   = "fs.read"
	ReqFSChunk  = "fs.chunk"
	ReqFSWrite  = "fs.write"
	ReqFSUpload = "fs.upload"
	ReqFSMkdir  = "fs.mkdir"
	ReqFSRename = "fs.rename"
	ReqFSCopy   = "fs.copy"
	ReqFSDelete = "fs.delete"
	ReqFSChmod  = "fs.chmod"
	ReqFSChown  = "fs.chown"

	ReqDockerInfo          = "docker.info"
	ReqDockerContainers    = "docker.containers"
	ReqDockerAction        = "docker.action"
	ReqDockerInspect       = "docker.inspect"
	ReqDockerLogs          = "docker.logs"
	ReqDockerImages        = "docker.images"
	ReqDockerImageRemove   = "docker.image_remove"
	ReqDockerVolumes       = "docker.volumes"
	ReqDockerVolumeRemove  = "docker.volume_remove"
	ReqDockerNetworks      = "docker.networks"
	ReqDockerNetworkRemove = "docker.network_remove"
	ReqDockerProjects      = "docker.projects"
	ReqDockerProjectGet    = "docker.project_get"

	ReqSecurityOverview = "security.overview"
	ReqSecurityBan      = "security.ban"
	ReqSecurityUnban    = "security.unban"
	ReqSecurityRisks    = "security.risks" // the server's own checks
	ReqSecuritySite     = "security.site"  // software versions and risky files of one website

	ReqMalwareStart      = "malware.start"
	ReqMalwarePoll       = "malware.poll" // progress, and what was found since the last call
	ReqMalwareStop       = "malware.stop"
	ReqMalwareQuarantine = "malware.quarantine"
	ReqMalwareRestore    = "malware.restore"
	ReqMalwareDelete     = "malware.delete" // delete a file in the quarantine

	ReqAppFile         = "app.file"         // read a catalog-listed config file
	ReqAppAvailability = "app.availability" // versions of an app this host cannot install
	ReqMailStatus      = "mail.status"      // services, certificate, DKIM records and mailbox sizes
	ReqSiteStats       = "site.stats"       // request statistics from a website's access log
	ReqSiteTraffic     = "site.traffic"     // 24h request counts for many websites at once
	ReqBackupList      = "backup.list"
	ReqBackupDelete    = "backup.delete"
	ReqOffsiteTest     = "offsite.test"
	ReqAppOptions      = "app.options"
	ReqDeployKey       = "site.deploy_key"
	ReqOffsiteList     = "offsite.list"
	ReqBackupUpload    = "backup.upload" // one chunk of an uploaded backup
	ReqDBLogins        = "backup.logins" // logins websites' own configs have for one database

	ReqWAFIngest = "waf.ingest" // new lines of a website's WAF or access log, for the panel's history
	ReqWAFBans   = "waf.bans"   // current automatic bans
	ReqWAFUnban  = "waf.unban"
	ReqWAFTest   = "waf.test" // harmless attack requests from the server to one of its websites
	ReqWAFGeo    = "waf.geo"
	ReqWAFLocate = "waf.locate" // country of the server, for the attack map

	ReqProcesses   = "proc.list" // top processes by CPU or memory
	ReqProcessKill = "proc.kill" // send TERM or KILL to one process
	ReqReboot      = "system.reboot"

	ReqSiteDisk = "site.disk"   // last disk usage count per website and database (counted in the background)
	ReqPMASSO   = "dbtools.sso" // one-time phpMyAdmin login for a database user
	ReqPlesk    = "plesk"       // uploaded Plesk backups: list, scan, delete
	ReqCpanel   = "cpanel"      // a cPanel server over SSH: host key, accounts, what one holds

	ReqWPFind     = "wp.find"     // which websites hold a WordPress, read from their files
	ReqWPInfo     = "wp.info"     // version, plugins, themes and updates of one WordPress
	ReqWPLogin    = "wp.login"    // one-time sign-on page for an administrator
	ReqWPPassword = "wp.password" // new password for an administrator
	ReqSiteDaily  = "site.daily"  // traffic of a website per day, for the last week
)

// RequestTime is how long the agent may take to answer a request.
func RequestTime(kind string) time.Duration {
	switch kind {
	case ReqWPInfo, ReqWPLogin, ReqWPPassword, ReqSiteDaily: // these start PHP, ask wordpress.org or read a week of logs
		return time.Minute
	case ReqCpanel: // many websites on a busy server
		return 2 * time.Minute
	}
	return 14 * time.Second
}

type Request struct {
	Kind   string          `json:"kind"`
	Domain string          `json:"domain,omitempty"`
	Log    string          `json:"log,omitempty"` // access | error | app
	Lines  int             `json:"lines,omitempty"`
	Params json.RawMessage `json:"params,omitempty"` // kind-specific input
}

// Answers of an agent that is older than the panel and does not know what it was asked.
const (
	UnknownRequest = "unknown request"
	UnknownAction  = "unknown action"
)

type Response struct {
	Error string          `json:"error,omitempty"`
	Data  json.RawMessage `json:"data,omitempty"`
}

// Terminal messages; Session is a random id chosen by the controller.
type TermOpen struct {
	Session string `json:"session"`
	Cols    int    `json:"cols"`
	Rows    int    `json:"rows"`
	Dir     string `json:"dir,omitempty"`  // start folder (absolute); default: the user's home
	RunAs   string `json:"user,omitempty"` // a website user (kpN) instead of root
	// Runtime (php, nodejs, python, go) → version put first in the shell's PATH.
	Runtimes map[string]string `json:"runtimes,omitempty"`
}

type TermData struct {
	Session string `json:"session"`
	Data    []byte `json:"data,omitempty"` // base64 in JSON
	Cols    int    `json:"cols,omitempty"`
	Rows    int    `json:"rows,omitempty"`
}

// WAFLiveEvent is one request the WAF logged, streamed to the live attack map.
type WAFLiveEvent struct {
	T       int64  `json:"t"`
	IP      string `json:"ip"`
	Country string `json:"country,omitempty"`
	Site    string `json:"site"`
	Rule    string `json:"rule"`
	Method  string `json:"method"`
	Path    string `json:"path"`
	Status  int    `json:"status"`
}

// WAFLive is one batch, sent every 2 seconds while there is something new.
type WAFLive struct {
	Events  []WAFLiveEvent `json:"events"`
	Dropped int            `json:"dropped,omitempty"` // logged too, but over the batch limit
}

// MaxWAFLive caps the events in one batch.
const MaxWAFLive = 40

// WAFIngestReq asks for the lines after a position in a website's waf.log or access.log.
// File 0 follows the live file by inode and offset (across one rotation); File n ≥ 1 reads
// the rotated copy .1 or .n.gz once, Skip lines in, for the first import.
type WAFIngestReq struct {
	Domain string `json:"domain"`
	Kind   string `json:"kind"` // waf | access | perf
	Inode  uint64 `json:"inode"`
	Offset int64  `json:"offset"`
	File   int    `json:"file"`
	Skip   int    `json:"skip"`
}

// WAFIngest is one chunk; the panel sends Inode/Offset (or Skip = Lines) back for the next.
type WAFIngest struct {
	Exists bool             `json:"exists"`
	Inode  uint64           `json:"inode"`
	Offset int64            `json:"offset"`
	Lines  int              `json:"lines"`
	More   bool             `json:"more"`
	Gap    bool             `json:"gap"` // the old position was rotated away: reading restarted at the live file
	Events []WAFIngestEvent `json:"events,omitempty"`
	Counts map[int64]int    `json:"counts,omitempty"` // access: requests per 5-minute bucket
	// access and perf: what those requests were (agents before 0.36 leave it out).
	Traffic map[int64]WAFTraffic `json:"traffic,omitempty"`
}

// WAFTraffic sums up the requests of one bucket. Millis and Samples come from the sampled response times.
type WAFTraffic struct {
	Bytes   int64 `json:"b,omitempty"`
	S2      int   `json:"s2,omitempty"`
	S3      int   `json:"s3,omitempty"`
	S4      int   `json:"s4,omitempty"`
	S5      int   `json:"s5,omitempty"`
	Millis  int64 `json:"ms,omitempty"`
	Samples int   `json:"n,omitempty"`
}

// WAFIngestEvent is one blocked request; Hits counts identical ones in the same minute.
type WAFIngestEvent struct {
	T       int64  `json:"t"`
	IP      string `json:"ip"`
	Country string `json:"country,omitempty"`
	Rule    string `json:"rule"`
	RuleID  string `json:"rule_id,omitempty"` // custom and region rules
	Method  string `json:"method,omitempty"`
	Path    string `json:"path,omitempty"`
	Status  int    `json:"status,omitempty"`
	UA      string `json:"ua,omitempty"`
	Hits    int    `json:"hits"`
}

// WAFIngestBucket is the series resolution of fresh data, in seconds.
const WAFIngestBucket = 300

// MalwarePoll is the state of the malware scan the panel asked about.
type MalwarePoll struct {
	Known     bool            `json:"known"` // false: the agent was restarted since
	Running   bool            `json:"running"`
	Stopped   bool            `json:"stopped"`
	Error     string          `json:"error,omitempty"`
	Progress  json.RawMessage `json:"progress,omitempty"`
	Findings  json.RawMessage `json:"findings,omitempty"`
	More      bool            `json:"more"` // ask again right away
	ClamAV    bool            `json:"clamav"`
	MemTotal  int64           `json:"mem_total"`
	MemFree   int64           `json:"mem_free"` // what programs can still use
	SwapFree  int64           `json:"swap_free"`
	ClamLacks string          `json:"clam_lacks,omitempty"` // memory, swap or disk: ClamAV does not fit
}

// SiteSoftware is what a website is built with and what is wrong with its files.
type SiteSoftware struct {
	Missing bool        `json:"missing,omitempty"`
	Partial bool        `json:"partial,omitempty"` // too many folders to read them all
	Items   []SoftItem  `json:"items"`
	Issues  []SoftIssue `json:"issues"`
}

type SoftItem struct {
	Kind    string `json:"kind"` // wordpress | plugin | theme | composer
	Name    string `json:"name"`
	Title   string `json:"title,omitempty"`
	Version string `json:"version"`
	Path    string `json:"path"`
}

type SoftIssue struct {
	Kind  string `json:"kind"` // debug | writable | exposed | phpinfo | adminer
	Level string `json:"level"`
	Path  string `json:"path"`
}

// DBLogin is the login a website's own configuration has for a database (ReqDBLogins).
type DBLogin struct {
	Domain   string `json:"domain"`
	User     string `json:"user"`
	Password string `json:"password"`
}

// WPFound is a WordPress found in a website's files (ReqWPFind).
type WPFound struct {
	Dir     string `json:"dir"` // below the website's folder; "." is the folder itself
	Version string `json:"version"`
}

// WPInfo is what a WordPress says about itself (ReqWPInfo). It comes from the website, so it is
// only as true as the website is.
type WPInfo struct {
	Dir       string    `json:"dir"`
	Version   string    `json:"version"`
	New       string    `json:"new,omitempty"` // version it can be updated to
	URL       string    `json:"url"`
	Title     string    `json:"title"`
	Prefix    string    `json:"prefix"`
	DB        string    `json:"db"`
	Multisite bool      `json:"multisite,omitempty"`
	Broken    string    `json:"broken,omitempty"` // why it only loads without its plugins and theme
	Plugins   []WPItem  `json:"plugins"`
	Themes    []WPItem  `json:"themes"`
	Admins    []WPAdmin `json:"admins"`
	Tables    []WPTable `json:"tables"`
}

type WPItem struct {
	Name     string `json:"name"` // plugin file or theme folder
	Title    string `json:"title"`
	Version  string `json:"version"`
	New      string `json:"new,omitempty"`
	NeedsPHP string `json:"needs_php,omitempty"` // the update needs this newer PHP
	Active   bool   `json:"active,omitempty"`
	Parent   bool   `json:"parent,omitempty"` // the active theme is built on this one
}

type WPAdmin struct {
	ID    int64  `json:"id"`
	Login string `json:"login"`
}

type WPTable struct {
	Name  string `json:"name"` // without the prefix
	Rows  int64  `json:"rows"` // estimated
	Bytes int64  `json:"bytes"`
}

// WPResult is what a wp.change or wp.copy job did, also when it failed.
type WPResult struct {
	Info   *WPInfo `json:"info,omitempty"`
	Backup string  `json:"backup,omitempty"` // file made first
}

// SiteDay is a website's traffic on one day (server time).
type SiteDay struct {
	Date     string `json:"date"` // 2026-12-31
	Requests int    `json:"requests"`
	Bytes    int64  `json:"bytes"`
	IPs      int    `json:"ips"`
	Visitors int    `json:"visitors"` // different address and browser, without known bots
	Views    int    `json:"views"`    // pages, without files, API calls and known bots
}
