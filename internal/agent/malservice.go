package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
)

// The agent's side of a malware scan: it starts the scanner process and keeps what it reports
// until the panel has fetched it.

const scanPage = 500 // findings per answer

type malService struct {
	mu       sync.Mutex
	id       string
	running  bool
	stopped  bool
	err      string
	progress ScanProgress
	findings []ScanFinding
	cancel   context.CancelFunc
}

var malScan = &malService{}

// scanCommand starts the scanner; the running program may have been replaced by an update.
var scanCommand = func(ctx context.Context) *exec.Cmd {
	return exec.CommandContext(ctx, "/proc/self/exe", "malware-scan")
}

// LowPriority makes this process use the CPU and disk only when nothing else needs them.
func LowPriority() {
	runtime.GOMAXPROCS(1)
	debug.SetGCPercent(50)
	// Both work on threads: new ones inherit the values, the few that exist get them here.
	tasks, _ := os.ReadDir("/proc/self/task")
	for _, t := range tasks {
		var tid int
		for _, c := range t.Name() {
			tid = tid*10 + int(c-'0')
		}
		_ = unix.Setpriority(unix.PRIO_PROCESS, tid, 19)
		_, _, _ = unix.Syscall(unix.SYS_IOPRIO_SET, 1, uintptr(tid), 3<<13) // idle class
	}
}

type malStartReq struct {
	ID    string `json:"id"`
	Quick bool   `json:"quick"`
	Full  bool   `json:"full"`
	Clam  bool   `json:"clam"`
}

func (r *RPC) scanOptions(q malStartReq) scanOptions {
	opt := scanOptions{Root: "/", WebRoots: []string{spec.WebRoot, "/var/www"}, Cache: siteDiskPath("/var/lib/kite-agent/malware.cache"),
		Skip: []string{siteDiskPath(quarantineRoot)}, Full: q.Full, Clam: q.Clam && !r.DryRun && hasClam()}
	if r.DryRun {
		opt.Root = fsSandbox
		if opt.Root == "" {
			opt.Root = "/nonexistent"
		}
	}
	if q.Quick {
		opt.Paths = spec.QuickScanPaths
	}
	return opt
}

func (r *RPC) malwareStart(_ context.Context, req protocol.Request) (any, error) {
	var q malStartReq
	if err := params(req, &q); err != nil {
		return nil, err
	}
	if !quarantineIDRe.MatchString(q.ID) {
		return nil, userErr("invalid parameters")
	}
	if err := malScan.start(q.ID, r.scanOptions(q)); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (m *malService) start(id string, opt scanOptions) error {
	in, err := json.Marshal(opt)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.running {
		return userErr("a scan is already running")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cmd := scanCommand(ctx)
	cmd.Stdin = bytes.NewReader(in)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGTERM}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	var errOut bytes.Buffer
	cmd.Stderr = &errOut
	out, err := cmd.StdoutPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		cancel()
		slog.Error("malware scan", "err", err)
		return userErr("the scanner could not be started")
	}
	m.id, m.running, m.stopped, m.err, m.progress, m.findings, m.cancel = id, true, false, "", ScanProgress{Step: "files"}, nil, cancel
	go func() {
		defer cancel()
		done := m.read(out)
		err := cmd.Wait()
		m.mu.Lock()
		defer m.mu.Unlock()
		m.running = false
		if !done && !m.stopped {
			m.err = "the scanner stopped unexpectedly"
			slog.Error("malware scan", "err", err, "output", clipTo(errOut.String(), 500))
		}
	}()
	return nil
}

// read collects the scanner's messages and reports whether it got to the end.
func (m *malService) read(out io.Reader) (done bool) {
	sc := bufio.NewScanner(out)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var x scanMsg
		if json.Unmarshal(sc.Bytes(), &x) != nil {
			continue
		}
		m.mu.Lock()
		if x.Finding != nil {
			m.findings = append(m.findings, *x.Finding)
		}
		if x.Progress != nil {
			m.progress = *x.Progress
		}
		m.mu.Unlock()
		done = done || x.Done
	}
	return done
}

func (r *RPC) malwarePoll(_ context.Context, req protocol.Request) (any, error) {
	var q struct {
		ID    string `json:"id"`
		After int    `json:"after"`
	}
	if err := params(req, &q); err != nil {
		return nil, err
	}
	m := malScan
	m.mu.Lock()
	defer m.mu.Unlock()
	mem := memory()
	out := protocol.MalwarePoll{ClamAV: hasClam(), MemTotal: mem.total, MemFree: mem.free, SwapFree: mem.swap, ClamLacks: clamLacks(mem, clamDiskFree())}
	if q.ID == "" || q.ID != m.id || q.After < 0 {
		return out, nil
	}
	out.Known, out.Running, out.Stopped, out.Error = true, m.running, m.stopped, m.err
	out.Progress, _ = json.Marshal(m.progress)
	from := min(q.After, len(m.findings))
	to := min(from+scanPage, len(m.findings))
	out.Findings, _ = json.Marshal(m.findings[from:to])
	out.More = to < len(m.findings)
	return out, nil
}

func (r *RPC) malwareStop(_ context.Context, _ protocol.Request) (any, error) {
	malScan.mu.Lock()
	defer malScan.mu.Unlock()
	if malScan.running {
		malScan.stopped = true
		malScan.cancel()
	}
	return map[string]any{"ok": true}, nil
}

// --- quarantine ---

func (r *RPC) box() quarantineBox { return quarantineBox{dir: siteDiskPath(quarantineRoot)} }

func (r *RPC) malwareQuarantine(_ context.Context, req protocol.Request) (any, error) {
	var q struct {
		ID     string `json:"id"`
		Path   string `json:"path"`
		SHA256 string `json:"sha256"`
	}
	if err := params(req, &q); err != nil {
		return nil, err
	}
	if r.DryRun && (fsSandbox == "" || !strings.HasPrefix(q.Path, fsSandbox+"/")) {
		return nil, userErr("not available in dry-run mode")
	}
	if err := r.box().add(q.ID, q.Path, q.SHA256); err != nil {
		return nil, userErr(err.Error())
	}
	slog.Warn("file quarantined", "path", q.Path, "id", q.ID)
	return map[string]any{"ok": true}, nil
}

func (r *RPC) malwareBox(fn func(quarantineBox, string) error) rpcHandler {
	return func(_ context.Context, req protocol.Request) (any, error) {
		var q struct {
			ID string `json:"id"`
		}
		if err := params(req, &q); err != nil {
			return nil, err
		}
		if err := fn(r.box(), q.ID); err != nil {
			return nil, userErr(err.Error())
		}
		return map[string]any{"ok": true}, nil
	}
}
