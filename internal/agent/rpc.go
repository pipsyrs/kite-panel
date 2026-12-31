package agent

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
)

// errUser is an error whose message is safe to show to panel users.
type errUser struct{ msg string }

func (e errUser) Error() string { return e.msg }

func userErr(msg string) error { return errUser{msg} }

type rpcHandler func(ctx context.Context, req protocol.Request) (any, error)

// RPC answers the controller's short requests (reads and quick file operations).
type RPC struct {
	DryRun   bool
	Busy     func() bool // a job is running
	handlers map[string]rpcHandler
}

func NewRPC(dryRun bool) *RPC {
	r := &RPC{DryRun: dryRun, handlers: map[string]rpcHandler{}}
	if dryRun && fsSandbox == "" {
		// The dry-run agent never touches the real filesystem.
		fsSandbox = filepath.Join(os.TempDir(), "kite-agent-fs")
	}
	r.handlers[protocol.ReqSiteLog] = r.siteLog
	r.handlers[protocol.ReqSiteVhost] = r.siteVhost
	r.handlers[protocol.ReqSiteAppStatus] = r.appStatus
	r.handlers[protocol.ReqLogSite] = r.siteLogQuery
	r.handlers[protocol.ReqLogSSH] = r.sshLog
	r.handlers[protocol.ReqLogSystemSources] = r.systemSources
	r.handlers[protocol.ReqLogSystem] = r.systemLog
	r.handlers[protocol.ReqLogSoftwareSources] = r.softwareSources
	r.handlers[protocol.ReqLogSoftware] = r.softwareLog
	for kind, fn := range map[string]func(context.Context, *os.Root, fsReq) (any, error){
		protocol.ReqFSList: fsList, protocol.ReqFSSizes: fsSizes, protocol.ReqFSRead: fsRead, protocol.ReqFSChunk: fsChunk, protocol.ReqFSWrite: fsWrite,
		protocol.ReqFSUpload: fsUpload, protocol.ReqFSMkdir: fsMkdir, protocol.ReqFSRename: fsRename, protocol.ReqFSCopy: fsCopy,
		protocol.ReqFSDelete: fsDelete, protocol.ReqFSChmod: fsChmod, protocol.ReqFSChown: fsChown,
	} {
		r.handlers[kind] = r.fsCall(fn)
	}
	for kind, fn := range map[string]func(context.Context, dockerReq) (any, error){
		protocol.ReqDockerInfo: dockerInfo, protocol.ReqDockerContainers: dockerContainers, protocol.ReqDockerAction: dockerAction,
		protocol.ReqDockerInspect: dockerInspect, protocol.ReqDockerLogs: dockerLogs, protocol.ReqDockerImages: dockerImages,
		protocol.ReqDockerImageRemove: dockerImageRemove, protocol.ReqDockerVolumes: dockerVolumes, protocol.ReqDockerVolumeRemove: dockerVolumeRemove,
		protocol.ReqDockerNetworks: dockerNetworks, protocol.ReqDockerNetworkRemove: dockerNetworkRemove, protocol.ReqDockerProjects: dockerProjects,
		protocol.ReqDockerProjectGet: projectGet,
	} {
		r.handlers[kind] = r.docker(fn)
	}
	r.handlers[protocol.ReqAppFile] = appFileRead(dryRun)
	r.handlers[protocol.ReqMailStatus] = r.mailStatus
	r.handlers[protocol.ReqAppAvailability] = r.appAvailability
	r.handlers[protocol.ReqSiteStats] = r.siteStats
	r.handlers[protocol.ReqSiteTraffic] = r.siteTraffic
	r.handlers[protocol.ReqSiteDisk] = r.siteDisk
	r.handlers[protocol.ReqPMASSO] = r.pmaSSO
	r.handlers[protocol.ReqPlesk] = r.plesk
	r.handlers[protocol.ReqCpanel] = r.cpanel
	r.handlers[protocol.ReqBackupList] = r.backupList
	r.handlers[protocol.ReqBackupDelete] = r.backupDelete
	r.handlers[protocol.ReqOffsiteTest] = r.offsiteTest
	r.handlers[protocol.ReqAppOptions] = r.appOptions
	r.handlers[protocol.ReqDeployKey] = r.deployKey
	r.handlers[protocol.ReqOffsiteList] = r.offsiteList
	r.handlers[protocol.ReqBackupUpload] = r.backupUpload
	r.handlers[protocol.ReqDBLogins] = r.dbLogins
	r.handlers[protocol.ReqWPFind] = r.wpFind
	r.handlers[protocol.ReqWPInfo] = r.wpInfo
	r.handlers[protocol.ReqWPLogin] = r.wpLogin
	r.handlers[protocol.ReqWPPassword] = r.wpPassword
	r.handlers[protocol.ReqSiteDaily] = r.siteDaily
	r.handlers[protocol.ReqWAFIngest] = r.wafIngest
	r.handlers[protocol.ReqWAFBans] = r.wafBansList
	r.handlers[protocol.ReqWAFUnban] = r.wafUnban
	r.handlers[protocol.ReqWAFTest] = r.wafTest
	r.handlers[protocol.ReqWAFGeo] = r.wafGeoInfo
	r.handlers[protocol.ReqWAFLocate] = r.wafLocate
	if !dryRun {
		startWAFWatcher(context.Background())
	}
	r.handlers[protocol.ReqProcesses] = r.processes
	r.handlers[protocol.ReqProcessKill] = r.processKill
	r.handlers[protocol.ReqReboot] = r.reboot
	r.handlers[protocol.ReqSecurityOverview] = r.security(securityOverview)
	r.handlers[protocol.ReqSecurityRisks] = r.security(securityRisks)
	r.handlers[protocol.ReqSecuritySite] = r.siteSoftware
	r.handlers[protocol.ReqMalwareStart] = r.malwareStart
	r.handlers[protocol.ReqMalwarePoll] = r.malwarePoll
	r.handlers[protocol.ReqMalwareStop] = r.malwareStop
	r.handlers[protocol.ReqMalwareQuarantine] = r.malwareQuarantine
	r.handlers[protocol.ReqMalwareRestore] = r.malwareBox(quarantineBox.restore)
	r.handlers[protocol.ReqMalwareDelete] = r.malwareBox(quarantineBox.remove)
	r.handlers[protocol.ReqSecurityBan] = r.security(f2bBan("banip"))
	r.handlers[protocol.ReqSecurityUnban] = r.security(f2bBan("unbanip"))
	return r
}

func (r *RPC) Answer(ctx context.Context, req protocol.Request) protocol.Response {
	h := r.handlers[req.Kind]
	if h == nil {
		return protocol.Response{Error: protocol.UnknownRequest}
	}
	ctx, cancel := context.WithTimeout(ctx, protocol.RequestTime(req.Kind))
	defer cancel()
	out, err := h(ctx, req)
	if err != nil {
		var ue errUser
		if errors.As(err, &ue) {
			return protocol.Response{Error: ue.msg}
		}
		slog.Warn("rpc failed", "kind", req.Kind, "err", err)
		return protocol.Response{Error: "the request failed on the server"}
	}
	b, err := json.Marshal(out)
	if err != nil {
		return protocol.Response{Error: "encoding failed"}
	}
	return protocol.Response{Data: b}
}

// params decodes req.Params into v.
func params(req protocol.Request, v any) error {
	if len(req.Params) == 0 {
		return nil
	}
	if json.Unmarshal(req.Params, v) != nil {
		return userErr("invalid parameters")
	}
	return nil
}

func (r *RPC) siteLog(ctx context.Context, req protocol.Request) (any, error) {
	d := spec.NormalizeDomain(req.Domain)
	if !spec.ValidDomain(d) || (req.Log != "access" && req.Log != "error" && req.Log != "app") {
		return nil, userErr("invalid request")
	}
	lines := min(max(req.Lines, 10), 1000)
	if req.Log == "app" && fileExists(composeConfPath(d)) && !r.DryRun {
		return map[string]string{"text": composeLogs(ctx, d, lines)}, nil
	}
	text, err := tailFile(DefaultSitePaths(d).LogDir+"/"+req.Log+".log", lines, 512*1024)
	if err != nil {
		text = ""
	}
	return map[string]string{"text": text}, nil
}

// siteVhost returns the config file of a website as it is on disk: nginx's, or with log "web"
// its own web server's.
func (r *RPC) siteVhost(_ context.Context, req protocol.Request) (any, error) {
	d := spec.NormalizeDomain(req.Domain)
	if !spec.ValidDomain(d) {
		return nil, userErr("invalid request")
	}
	path := vhostPath(d)
	if req.Log == "web" {
		path = webConfPath(d)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return map[string]string{"text": ""}, nil
	}
	return map[string]string{"text": string(b)}, nil
}

// appStatus reports the systemd state of an app website.
func (r *RPC) appStatus(ctx context.Context, req protocol.Request) (any, error) {
	d := spec.NormalizeDomain(req.Domain)
	if !spec.ValidDomain(d) {
		return nil, userErr("invalid domain")
	}
	if r.DryRun {
		return map[string]any{"state": "active", "sub": "running", "dry_run": true}, nil
	}
	if fileExists(composeConfPath(d)) {
		return composeStatus(ctx, d), nil
	}
	unit := appUnitName(d)
	if fileExists(webUnitPath(d)) {
		unit = webUnitName(d)
	}
	out, _ := exec.CommandContext(ctx, "systemctl", "show", unit,
		"--property=ActiveState,SubState,MainPID,ActiveEnterTimestampMonotonic,MemoryCurrent,NRestarts").Output()
	st := map[string]any{}
	for _, l := range strings.Split(string(out), "\n") {
		k, v, ok := strings.Cut(l, "=")
		if !ok {
			continue
		}
		switch k {
		case "ActiveState":
			st["state"] = v
		case "SubState":
			st["sub"] = v
		case "MainPID":
			st["pid"], _ = strconv.Atoi(v)
		case "MemoryCurrent":
			if n, err := strconv.ParseInt(v, 10, 64); err == nil {
				st["memory"] = n
			}
		case "NRestarts":
			st["restarts"], _ = strconv.Atoi(v)
		}
	}
	return st, nil
}
