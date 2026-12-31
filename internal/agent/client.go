package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	mrand "math/rand/v2"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/kitepanel/kitepanel/internal/catalog"
	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
	"github.com/kitepanel/kitepanel/internal/tlsutil"
)

// Enroll exchanges a one-time token for this server's permanent credentials.
func Enroll(ctx context.Context, url, token, fingerprint, configPath string) error {
	url = strings.TrimRight(url, "/")
	client := &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{TLSClientConfig: tlsutil.PinnedConfig(fingerprint)}}
	body, _ := json.Marshal(map[string]string{"token": token})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url+"/api/agent/enroll", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("enrollment rejected: HTTP %d", res.StatusCode)
	}
	var out struct {
		ServerID FlexID `json:"server_id"`
		Secret   string `json:"secret"`
	}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		return err
	}
	return (&Config{URL: url, ServerID: out.ServerID, Secret: out.Secret, Fingerprint: fingerprint}).Save(configPath)
}

type Agent struct {
	cfg      *Config
	version  string
	dryRun   bool
	interval time.Duration
	osInfo   OSInfo
	jobSem   chan struct{} // one change at a time: apt holds a global lock anyway
	jobsMu   sync.Mutex
	jobs     map[string]*jobCtl // running and waiting jobs, for pause / resume / stop
	terms    *Terminals
	rpc      *RPC
}

func New(cfg *Config, version string, dryRun bool) *Agent {
	a := &Agent{cfg: cfg, version: version, dryRun: dryRun, interval: 2 * time.Second, osInfo: ReadOSInfo(), terms: NewTerminals(),
		rpc: NewRPC(dryRun), jobSem: make(chan struct{}, 1), jobs: map[string]*jobCtl{}}
	a.rpc.Busy = func() bool {
		a.jobsMu.Lock()
		defer a.jobsMu.Unlock()
		return len(a.jobs) > 0
	}
	return a
}

// maxBackoff is short because the panel runs on the same server.
const maxBackoff = 10 * time.Second

// Run connects to the controller and reconnects with backoff until ctx ends.
func (a *Agent) Run(ctx context.Context) {
	if !a.dryRun {
		if err := openStateDir(filepath.Dir(wafState)); err != nil {
			slog.Warn("agent state folder", "err", err)
		}
		fixConfigModes(appConfDir, "/etc/systemd/system", cronFile)
		go ensureNginxMaps(ctx)
		refreshErrorPages(spec.ErrorPageRoot)
	}
	backoff := time.Second
	for ctx.Err() == nil {
		start := time.Now()
		err := a.session(ctx)
		if ctx.Err() != nil {
			return
		}
		if time.Since(start) > maxBackoff {
			backoff = time.Second
		}
		slog.Warn("disconnected from controller", "err", err, "retry_in", backoff)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, maxBackoff)
	}
}

func (a *Agent) session(ctx context.Context) error {
	wsURL := "ws" + strings.TrimPrefix(a.cfg.URL, "http") + "/api/agent/ws"
	var seenPin string
	hc := &http.Client{Transport: &http.Transport{TLSClientConfig: tlsutil.PinnedKeyConfig(a.cfg.Fingerprint, a.cfg.KeyPin, func(p string) { seenPin = p })}}
	dctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	conn, _, err := websocket.Dial(dctx, wsURL, &websocket.DialOptions{
		HTTPClient: hc,
		HTTPHeader: http.Header{"Authorization": {"Bearer " + string(a.cfg.ServerID) + "." + a.cfg.Secret}},
	})
	cancel()
	if err != nil {
		return err
	}
	defer conn.CloseNow()
	if a.cfg.KeyPin == "" && seenPin != "" && a.cfg.path != "" {
		a.cfg.KeyPin = seenPin
		if err := a.cfg.Save(a.cfg.path); err != nil {
			a.cfg.KeyPin = ""
			slog.Warn("could not save the controller key pin", "err", err)
		}
	}
	conn.SetReadLimit(protocol.MaxMessage)
	slog.Info("connected to controller", "url", a.cfg.URL, "server_id", a.cfg.ServerID, "dry_run", a.dryRun)

	ctx, stop := context.WithCancel(ctx)
	defer stop()
	defer a.terms.CloseAll()
	out := make(chan []byte, 256)
	send := func(typ string, id string, data any) {
		b, err := encodeMessage(typ, id, data)
		if err != nil {
			slog.Warn("message not sent", "type", typ, "err", err)
			return
		}
		select {
		case out <- b:
		case <-ctx.Done():
		}
	}

	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case b := <-out:
				wctx, c := context.WithTimeout(ctx, 15*time.Second)
				err := conn.Write(wctx, websocket.MessageText, b)
				c()
				if err != nil {
					stop()
					return
				}
			}
		}
	}()

	host, _ := os.Hostname()
	mem := readMeminfo()
	a.jobsMu.Lock()
	running := make([]string, 0, len(a.jobs))
	for id := range a.jobs {
		running = append(running, id)
	}
	a.jobsMu.Unlock()
	send(protocol.TypeHello, "", protocol.Hello{Hostname: host, OS: a.osInfo.ID, OSVersion: a.osInfo.VersionID, Codename: a.osInfo.Codename,
		Arch: runtime.GOARCH, AgentVersion: a.version, CPUs: runtime.NumCPU(), MemTotal: mem["MemTotal"], DryRun: a.dryRun,
		Jobs: running, ReportsJobs: true, KeyPinned: a.cfg.KeyPin != ""})
	send(protocol.TypeApps, "", DetectApps(ctx))

	go func() {
		col := &Collector{}
		col.Collect() // prime rate counters
		t := time.NewTicker(a.interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				send(protocol.TypeMetrics, "", col.Collect())
			}
		}
	}()

	go func() { // blocked requests for the live attack map
		rng := mrand.New(mrand.NewPCG(uint64(time.Now().UnixNano()), 11))
		t := time.NewTicker(2 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-t.C:
				if a.dryRun {
					fakeWAFLive(rng, now)
				}
				if batch, ok := wafFeed.drain(now); ok {
					send(protocol.TypeWAFLive, "", batch)
				}
			}
		}
	}()

	go func() { // service states change outside the panel too
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				send(protocol.TypeApps, "", DetectApps(ctx))
			}
		}
	}()

	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return err
		}
		var env protocol.Envelope
		if json.Unmarshal(data, &env) != nil {
			continue
		}
		a.handle(ctx, env, send)
	}
}

// encodeMessage encodes a message and keeps it below what the controller reads: an answer
// that is too big becomes an error, and a job result loses its data but not its outcome.
func encodeMessage(typ, id string, data any) ([]byte, error) {
	b, err := protocol.Encode(typ, id, data)
	if err != nil || len(b) <= protocol.MaxMessage {
		return b, err
	}
	switch d := data.(type) {
	case protocol.Response:
		return protocol.Encode(typ, id, protocol.Response{Error: "the answer is too large: ask for fewer lines or a smaller file"})
	case protocol.JobResult:
		d.Data, d.DataLost = nil, true
		return protocol.Encode(typ, id, d)
	}
	return nil, fmt.Errorf("%d bytes is too large", len(b))
}

func (a *Agent) handle(ctx context.Context, env protocol.Envelope, send func(string, string, any)) {
	switch env.Type {
	case protocol.TypeJob:
		var job protocol.Job
		if json.Unmarshal(env.Data, &job) == nil {
			go a.runJob(ctx, env.ID, job, send)
		}
	case protocol.TypeJobCtl:
		var c protocol.JobControl
		if json.Unmarshal(env.Data, &c) == nil {
			a.controlJob(env.ID, c.Action, send)
		}
	case protocol.TypeRequest:
		var req protocol.Request
		if json.Unmarshal(env.Data, &req) == nil {
			go func() { send(protocol.TypeResponse, env.ID, a.rpc.Answer(ctx, req)) }()
		}
	case protocol.TypeTermOpen:
		var o protocol.TermOpen
		if json.Unmarshal(env.Data, &o) != nil {
			return
		}
		if a.dryRun && fsSandbox != "" {
			// Development: folders live in the files sandbox and the agent cannot switch users.
			if o.Dir != "" {
				o.Dir = filepath.Join(fsSandbox, o.Dir)
			}
			if o.RunAs != "" {
				send(protocol.TypeTermOut, "", protocol.TermData{Session: o.Session, Data: []byte("\x1b[33m[dry-run: on a server this shell runs as " + o.RunAs + "]\x1b[0m\r\n")})
				o.RunAs = ""
			}
		}
		err := a.terms.Open(o,
			func(b []byte) { send(protocol.TypeTermOut, "", protocol.TermData{Session: o.Session, Data: b}) },
			func() { send(protocol.TypeTermExit, "", protocol.TermData{Session: o.Session}) })
		if err != nil {
			send(protocol.TypeTermOut, "", protocol.TermData{Session: o.Session, Data: []byte("\r\nkite-agent: " + err.Error() + "\r\n")})
			send(protocol.TypeTermExit, "", protocol.TermData{Session: o.Session})
		}
	case protocol.TypeTermInput, protocol.TypeTermSize, protocol.TypeTermClose:
		var d protocol.TermData
		if json.Unmarshal(env.Data, &d) != nil {
			return
		}
		switch env.Type {
		case protocol.TypeTermInput:
			a.terms.Input(d.Session, d.Data)
		case protocol.TypeTermSize:
			a.terms.Resize(d.Session, d.Cols, d.Rows)
		default:
			a.terms.Close(d.Session)
		}
	}
}

func (a *Agent) runJob(ctx context.Context, id string, job protocol.Job, send func(string, string, any)) {
	log := func(line string) { send(protocol.TypeJobLog, id, protocol.JobLog{Line: line}) }
	state := func(s string) { send(protocol.TypeJobState, id, protocol.JobState{State: s}) }
	jctx, cancel := context.WithTimeout(ctx, 45*time.Minute)
	defer cancel()
	ctl := newJobCtl(cancel)
	a.jobsMu.Lock()
	a.jobs[id] = ctl
	a.jobsMu.Unlock()
	defer func() {
		a.jobsMu.Lock()
		delete(a.jobs, id)
		a.jobsMu.Unlock()
	}()

	if job.Action != spec.ActionCronRun { // a manual cron run must not block installs
		select {
		case a.jobSem <- struct{}{}:
		default:
			state("queued") // shown as Queued until the previous job finishes
			select {
			case a.jobSem <- struct{}{}:
			case <-jctx.Done():
				msg := "cancelled before it started"
				if ctl.Stopped() {
					msg = errStopped.Error()
				}
				log("ERROR: " + msg)
				send(protocol.TypeJobResult, id, protocol.JobResult{Error: msg, Stopped: ctl.Stopped()})
				return
			}
		}
		defer func() { <-a.jobSem }()
	}
	state("running")
	var data json.RawMessage
	var err error
	if job.Action == spec.ActionAgentUpdate {
		err = a.selfUpdate(jctx, job, log)
	} else {
		data, err = NewExecutor(a.osInfo, a.dryRun, log).Do(withJobCtl(jctx, ctl), job)
	}
	stopped := ctl.Stopped()
	if stopped {
		err = errStopped
	}
	// Stopped, out of time or cut off with the connection: apt may be half-way.
	if jctx.Err() != nil && strings.HasPrefix(job.Action, "app.") && !a.dryRun {
		recoverDpkg(ctx, log)
	}
	res := protocol.JobResult{OK: err == nil, Data: data, Stopped: stopped}
	if err == nil && (job.Action == spec.ActionFullBackup || job.Action == spec.ActionFullRestore || job.Action == spec.ActionSiteBackup || job.Action == spec.ActionSiteRestore) {
		res.Error = partsMissed(data)
	}
	if err != nil {
		res.Error = err.Error()
		log("ERROR: " + err.Error())
	}
	send(protocol.TypeJobResult, id, res)
	if job.Action == spec.ActionAgentUpdate && err == nil && !a.dryRun {
		restartAgent() // still holding the job slot, so no new job starts before the exit
	}
	if a.dryRun && err == nil {
		dryRunApply(job)
	}
	if strings.HasPrefix(job.Action, "app.") {
		resetAvailability()
	}
	if !strings.HasPrefix(job.Action, "app.") && job.Action != spec.ActionService && job.Action != spec.ActionRepair && job.Action != spec.ActionClean && job.Action != spec.ActionFullRestore && job.Action != spec.ActionSiteRestore {
		return
	}
	send(protocol.TypeApps, "", DetectApps(ctx))
}

// DetectApps reports which catalog environments are installed on this host.
func DetectApps(ctx context.Context) []protocol.InstalledApp {
	pkgs := dpkgInstalledSet(ctx)
	dryRunMu.Lock()
	simulated := make(map[string]bool, len(dryRunState))
	for k, v := range dryRunState {
		simulated[k] = v
	}
	dryRunMu.Unlock()

	out := []protocol.InstalledApp{}
	for _, app := range catalog.Default.Apps {
		d := app.Detect
		if d.Dpkg != "" && !strings.Contains(d.Dpkg, "{version}") {
			// One package for all branches: match the branch against the installed package version.
			ver, ok := pkgs[d.Dpkg]
			if ok {
				out = append(out, protocol.InstalledApp{ID: app.ID, Version: branchOf(app.Versions, ver)})
				continue
			}
		}
		for _, v := range app.Versions {
			env := catalog.Env{Version: v}
			found := simulated[app.ID+"@"+v]
			switch {
			case found:
			case d.Dpkg != "" && strings.Contains(d.Dpkg, "{version}"):
				_, found = pkgs[env.Expand(d.Dpkg)]
			case d.Path != "":
				_, err := os.Stat(env.Expand(d.Path))
				found = err == nil
			case d.Glob != "":
				m, _ := filepath.Glob(env.Expand(d.Glob))
				found = len(m) > 0
			}
			if found {
				out = append(out, protocol.InstalledApp{ID: app.ID, Version: v})
			}
		}
	}
	for i := range out {
		if app := catalog.Default.App(out[i].ID); app != nil {
			out[i].Port = appPort(app, out[i].Version)
		}
	}
	addServiceStatus(ctx, out, simulated)
	return out
}

// addServiceStatus fills each app's systemd state with one `systemctl is-active` call.
func addServiceStatus(ctx context.Context, apps []protocol.InstalledApp, simulated map[string]bool) {
	var names []string
	var idx []int
	for i, a := range apps {
		if simulated[a.ID+"@"+a.Version] {
			apps[i].Status = "active"
			continue
		}
		if n, err := serviceName(a.ID, a.Version); err == nil {
			names = append(names, n)
			idx = append(idx, i)
		}
	}
	if len(names) == 0 {
		return
	}
	out, _ := exec.CommandContext(ctx, "systemctl", append([]string{"is-active"}, names...)...).Output()
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	for j, i := range idx {
		// Run per website: the package's own service is off, unless an older version left it on.
		if app := catalog.Default.App(apps[i].ID); app.PerSite && (j >= len(lines) || strings.TrimSpace(lines[j]) != "active") {
			continue
		}
		if j < len(lines) {
			apps[i].Status = strings.TrimSpace(lines[j])
		}
		if apps[i].ID == spec.MailApp && apps[i].Status == "active" {
			apps[i].Status = mailRunning(ctx) // three programs: one that is down stops mail
		}
	}
}

// branchOf maps a Debian package version (e.g. "1:11.4.5+maria~ubu2404") to a catalog branch.
func branchOf(branches []string, pkgVersion string) string {
	if _, after, ok := strings.Cut(pkgVersion, ":"); ok {
		pkgVersion = after
	}
	for _, b := range branches {
		if strings.HasPrefix(pkgVersion, b+".") {
			return b
		}
	}
	return branches[0]
}

// dpkgInstalledSet maps installed package names to their versions.
func dpkgInstalledSet(ctx context.Context) map[string]string {
	set := map[string]string{}
	out, err := exec.CommandContext(ctx, "dpkg-query", "-W", "-f=${Package} ${db:Status-Abbrev} ${Version}\n").Output()
	if err != nil {
		return set
	}
	for _, line := range strings.Split(string(out), "\n") {
		fs := strings.Fields(line)
		if len(fs) == 3 && strings.HasPrefix(fs[1], "ii") {
			set[fs[0]] = fs[2]
		}
	}
	return set
}

// dryRunState simulates installs so the full UI flow can be exercised without touching the host.
var (
	dryRunMu    sync.Mutex
	dryRunState = map[string]bool{}
)

func dryRunApply(job protocol.Job) {
	dryRunMu.Lock()
	defer dryRunMu.Unlock()
	key := job.App + "@" + job.Version
	switch job.Action {
	case catalog.ActionInstall:
		dryRunState[key] = true
	case catalog.ActionRemove:
		delete(dryRunState, key)
	}
}

var ErrNotEnrolled = errors.New("agent is not enrolled: run `kite-agent enroll` first")

// controlJob pauses, resumes or stops a job and reports its new state.
func (a *Agent) controlJob(id, action string, send func(string, string, any)) {
	a.jobsMu.Lock()
	ctl := a.jobs[id]
	a.jobsMu.Unlock()
	if ctl == nil {
		return
	}
	switch action {
	case protocol.JobPause:
		if ctl.Pause() {
			send(protocol.TypeJobState, id, protocol.JobState{State: "paused"})
			send(protocol.TypeJobLog, id, protocol.JobLog{Line: "==> paused: the package manager stays locked until the job is resumed or stopped"})
		}
	case protocol.JobResume:
		if ctl.Resume() {
			send(protocol.TypeJobState, id, protocol.JobState{State: "running"})
			send(protocol.TypeJobLog, id, protocol.JobLog{Line: "==> resumed"})
		}
	case protocol.JobStop:
		send(protocol.TypeJobLog, id, protocol.JobLog{Line: "==> stopping…"})
		ctl.Stop()
	}
}

// recoverDpkg finishes package setup that an interrupted install left behind, so apt keeps working.
func recoverDpkg(ctx context.Context, log func(string)) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Minute)
	defer cancel()
	log("==> repairing the package manager after the stop")
	e := NewExecutor(OSInfo{}, false, log)
	if err := e.cmd(ctx, "dpkg", append(slices.Clone(dpkgFlags), "--configure", "-a")...); err != nil {
		log("dpkg --configure -a failed: " + err.Error())
	}
}
