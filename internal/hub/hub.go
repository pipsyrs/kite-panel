// Package hub tracks connected agents, dispatches jobs and fans realtime events out to browsers.
package hub

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/store"
)

var (
	ErrOffline  = errors.New("server is offline")
	ErrTooLarge = errors.New("too much data for the server agent")
)

// Event is what browsers receive. SiteID/AdminOnly only control who receives it.
type Event struct {
	Type      string `json:"type"`
	Data      any    `json:"data,omitempty"`
	SiteID    string `json:"-"`
	UserID    string `json:"-"` // only this user and admins
	AdminOnly bool   `json:"-"`
}

// JobEvent scopes a job event: website jobs go to that site's users, the rest to admins.
func JobEvent(typ string, j *store.Job, data any) Event {
	ev := Event{Type: typ, Data: data, AdminOnly: j.SiteID == nil}
	if j.SiteID != nil {
		ev.SiteID = *j.SiteID
	}
	return ev
}

type agentConn struct {
	serverID string
	send     chan []byte
	cancel   context.CancelFunc
	hello    protocol.Hello
	since    int64 // unix time the connection opened
}

// Client is one browser WebSocket.
type Client struct {
	UserID  string
	Session string          // session token hash: revoking the session closes the socket
	All     bool            // admin: sees every website and server-level event
	Sites   map[string]bool // when !All
	Send    chan []byte
	Close   context.CancelFunc
	Silent  bool // registered only to be closed on revoke (terminal): gets no events
}

func (c *Client) sees(ev Event) bool {
	switch {
	case c.Silent:
		return false
	case c.All:
		return true
	case ev.AdminOnly:
		return false
	case ev.UserID != "":
		return c.UserID == ev.UserID
	case ev.SiteID != "":
		return c.Sites[ev.SiteID]
	}
	return true
}

// TermSink receives a terminal session's output.
type TermSink struct {
	ServerID string
	Out      chan []byte
	Done     chan struct{}
	once     sync.Once
}

func (t *TermSink) close() { t.once.Do(func() { close(t.Done) }) }

// minuteAgg sums the samples of one minute.
type minuteAgg struct {
	minute int64
	n      int
	sum    [metricFields]float64
	nets   map[string][2]float64 // interface: rx, tx
	full   bool                  // the agent reports disk operations and interfaces
}

const metricFields = 13

// The live charts show the last 3 minutes (one sample every 2 seconds).
const (
	recentSamples = 90
	recentSeconds = 180
)

type Hub struct {
	store   *store.Store
	mu      sync.RWMutex
	agents  map[string]*agentConn
	clients map[*Client]struct{}
	latest  map[string]protocol.Metrics
	recent  map[string][]protocol.Metrics // what the live charts show, oldest first
	agg     map[string]*minuteAgg
	reqSeq  int64
	pending map[string]chan protocol.Response
	terms   map[string]*TermSink
	sent    map[string]*agentConn // open jobs and the connection each was sent on
	local   map[string]bool       // open jobs the panel runs itself
	// OnJobDone runs after an agent reports a job result (used to update sites, databases…).
	OnJobDone func(ctx context.Context, j *store.Job, res protocol.JobResult)
	// OnWAFLive receives the number of requests the WAF just blocked (attack spike alerts).
	OnWAFLive func(n int)
	// KeepMetrics says whether minutes are stored for the charts (nil = yes). Live values always flow.
	KeepMetrics func() bool
	// OnConnect runs when an agent says hello (used to re-sync cron after downtime).
	OnConnect func(ctx context.Context, serverID string)
}

func New(s *store.Store) *Hub {
	return &Hub{store: s, agents: map[string]*agentConn{}, clients: map[*Client]struct{}{},
		latest: map[string]protocol.Metrics{}, recent: map[string][]protocol.Metrics{}, agg: map[string]*minuteAgg{},
		pending: map[string]chan protocol.Response{}, terms: map[string]*TermSink{}, sent: map[string]*agentConn{}, local: map[string]bool{}}
}

func (h *Hub) Online(id string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	_, ok := h.agents[id]
	return ok
}

// DryRun reports whether the connected agent runs in dry-run mode.
func (h *Hub) DryRun(id string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	a := h.agents[id]
	return a != nil && a.hello.DryRun
}

func (h *Hub) Latest() map[string]protocol.Metrics {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make(map[string]protocol.Metrics, len(h.latest))
	for k, v := range h.latest {
		out[k] = v
	}
	return out
}

// Recent returns the server's last samples, oldest first, so a page that just opened has its live charts filled.
func (h *Hub) Recent(id string) []protocol.Metrics {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return slices.Clone(h.recent[id])
}

// addRecent keeps the sample for Recent and drops the ones too old for the live charts. Needs h.mu.
func (h *Hub) addRecent(id string, m protocol.Metrics) {
	r := slices.DeleteFunc(h.recent[id], func(x protocol.Metrics) bool { return x.TS <= m.TS-recentSeconds })
	if len(r) >= recentSamples {
		r = slices.Delete(r, 0, len(r)-recentSamples+1)
	}
	h.recent[id] = append(r, m)
}

// Dispatch sends a job to an online agent.
func (h *Hub) Dispatch(serverID, jobID string, job protocol.Job) error {
	msg, err := encode(protocol.TypeJob, jobID, job)
	if err != nil {
		return err
	}
	h.mu.Lock()
	a := h.agents[serverID]
	if a != nil {
		h.sent[jobID] = a // before it is queued: if this connection ends, its clean-up finds the job
	}
	h.mu.Unlock()
	if err := a.queue(msg); err != nil {
		h.forgetJob(jobID)
		return err
	}
	return nil
}

func (h *Hub) forgetJob(jobID string) {
	h.mu.Lock()
	delete(h.sent, jobID)
	h.mu.Unlock()
}

// Control asks the agent to pause, resume or stop a job.
func (h *Hub) Control(serverID, jobID, action string) error {
	return h.send(serverID, protocol.TypeJobCtl, jobID, protocol.JobControl{Action: action})
}

// KeyPinned reports whether the server's agent is online and pins the controller's key.
func (h *Hub) KeyPinned(serverID string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	a := h.agents[serverID]
	return a != nil && a.hello.KeyPinned
}

// AgentVersion is the version the connected agent reported, or "" when offline.
func (h *Hub) AgentVersion(serverID string) string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if a := h.agents[serverID]; a != nil {
		return a.hello.AgentVersion
	}
	return ""
}

// oldAgent replaces an old agent's "unknown request" with what to do about it.
const oldAgent = "the server agent is older than the panel and cannot do this yet: click the version number and update it"

func encode(typ string, id string, data any) ([]byte, error) {
	msg, err := protocol.Encode(typ, id, data)
	if err == nil && len(msg) > protocol.MaxMessage { // the agent would drop the connection and every job with it
		return nil, ErrTooLarge
	}
	return msg, err
}

func (h *Hub) send(serverID string, typ string, id string, data any) error {
	msg, err := encode(typ, id, data)
	if err != nil {
		return err
	}
	h.mu.RLock()
	a := h.agents[serverID]
	h.mu.RUnlock()
	return a.queue(msg)
}

// queue hands a message to the connection's writer; a nil connection is an offline agent.
func (a *agentConn) queue(msg []byte) error {
	if a == nil {
		return ErrOffline
	}
	select {
	case a.send <- msg:
		return nil
	case <-time.After(5 * time.Second):
		return ErrOffline
	}
}

// Request asks the agent a read-only question and waits for the answer.
func (h *Hub) Request(ctx context.Context, serverID string, req protocol.Request) (protocol.Response, error) {
	ch := make(chan protocol.Response, 1)
	h.mu.Lock()
	h.reqSeq++
	id := "r" + strconv.FormatInt(h.reqSeq, 10)
	h.pending[id] = ch
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.pending, id)
		h.mu.Unlock()
	}()
	if err := h.send(serverID, protocol.TypeRequest, id, req); err != nil {
		return protocol.Response{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, protocol.RequestTime(req.Kind)+time.Second)
	defer cancel()
	select {
	case r := <-ch:
		if r.Error == protocol.UnknownRequest {
			r.Error = oldAgent
		}
		return r, nil
	case <-ctx.Done():
		return protocol.Response{}, errors.New("agent did not answer")
	}
}

// OpenTerminal starts a shell on the agent; output arrives on the returned sink.
func (h *Hub) OpenTerminal(serverID string, o protocol.TermOpen) (*TermSink, error) {
	session := o.Session
	sink := &TermSink{ServerID: serverID, Out: make(chan []byte, 256), Done: make(chan struct{})}
	h.mu.Lock()
	h.terms[session] = sink
	h.mu.Unlock()
	if err := h.send(serverID, protocol.TypeTermOpen, "", o); err != nil {
		h.CloseTerminal(session)
		return nil, err
	}
	return sink, nil
}

func (h *Hub) TerminalInput(session string, data []byte) {
	if sink := h.term(session); sink != nil {
		_ = h.send(sink.ServerID, protocol.TypeTermInput, "", protocol.TermData{Session: session, Data: data})
	}
}

func (h *Hub) TerminalResize(session string, cols, rows int) {
	if sink := h.term(session); sink != nil {
		_ = h.send(sink.ServerID, protocol.TypeTermSize, "", protocol.TermData{Session: session, Cols: cols, Rows: rows})
	}
}

func (h *Hub) CloseTerminal(session string) {
	h.mu.Lock()
	sink := h.terms[session]
	delete(h.terms, session)
	h.mu.Unlock()
	if sink != nil {
		_ = h.send(sink.ServerID, protocol.TypeTermClose, "", protocol.TermData{Session: session})
		sink.close()
	}
}

func (h *Hub) term(session string) *TermSink {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.terms[session]
}

// Kick disconnects a server's agent (e.g. when the server is deleted).
func (h *Hub) Kick(serverID string) {
	h.mu.RLock()
	a := h.agents[serverID]
	h.mu.RUnlock()
	if a != nil {
		a.cancel()
	}
}

// ServeAgent runs the read/write loops of an authenticated agent connection.
func (h *Hub) ServeAgent(ctx context.Context, conn *websocket.Conn, serverID string, ip string) {
	ctx, cancel := context.WithCancel(ctx)
	a := &agentConn{serverID: serverID, send: make(chan []byte, 32), cancel: cancel, since: time.Now().Unix()}
	h.mu.Lock()
	if old := h.agents[serverID]; old != nil {
		old.cancel() // newest connection wins
	}
	h.agents[serverID] = a
	h.mu.Unlock()

	conn.SetReadLimit(protocol.MaxMessage)
	defer func() {
		cancel()
		conn.CloseNow()
		lostBefore := time.Now().Unix() + 1 // every open job died with this connection
		h.mu.Lock()
		if cur := h.agents[serverID]; cur != nil && cur != a {
			lostBefore = cur.since
		}
		if h.agents[serverID] == a {
			delete(h.agents, serverID)
			delete(h.latest, serverID)
			for id, t := range h.terms {
				if t.ServerID == serverID {
					delete(h.terms, id)
					t.close()
				}
			}
		}
		h.mu.Unlock()
		bg := context.Background()
		h.failJobs(bg, serverID, lostBefore, "agent disconnected", func(_ string, on *agentConn) bool {
			return on != nil && on != a // jobs sent on a newer connection go on
		})
		h.mu.Lock()
		maps.DeleteFunc(h.sent, func(_ string, on *agentConn) bool { return on == a })
		h.mu.Unlock()
		if !h.Online(serverID) {
			_ = h.store.TouchServer(bg, serverID)
			h.Broadcast(Event{Type: "server.offline"})
		}
	}()

	go func() {
		ping := time.NewTicker(25 * time.Second)
		defer ping.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case msg := <-a.send:
				wctx, c := context.WithTimeout(ctx, 10*time.Second)
				err := conn.Write(wctx, websocket.MessageText, msg)
				c()
				if err != nil {
					cancel()
					return
				}
			case <-ping.C:
				pctx, c := context.WithTimeout(ctx, 10*time.Second)
				err := conn.Ping(pctx)
				c()
				if err != nil {
					cancel()
					return
				}
			}
		}
	}()

	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		var env protocol.Envelope
		if json.Unmarshal(data, &env) != nil {
			continue
		}
		h.handleAgent(ctx, a, ip, env)
	}
}

// maxJobData caps a job's result. A full restore returns the panel rows of every website,
// and a repair the log tails of failed services: well over a few KB. Below the read limit.
const maxJobData = 6 << 20

// dataLost tells the user why a finished job's changes may not show in the panel.
const dataLost = "done on the server, but the report was too large for the panel: some changes may not show here"

func (h *Hub) handleAgent(ctx context.Context, a *agentConn, ip string, env protocol.Envelope) {
	id := a.serverID
	switch env.Type {
	case protocol.TypeHello:
		var hello protocol.Hello
		if json.Unmarshal(env.Data, &hello) != nil {
			return
		}
		h.mu.Lock()
		a.hello = hello
		h.mu.Unlock()
		_ = h.store.UpdateServerInfo(ctx, id, store.AgentInfo{Hostname: trunc(hello.Hostname, 255), OS: trunc(hello.OS, 32),
			OSVersion: trunc(hello.OSVersion, 64), Arch: trunc(hello.Arch, 16), AgentVersion: trunc(hello.AgentVersion, 32),
			IP: ip, CPUs: hello.CPUs, MemTotal: hello.MemTotal})
		h.Broadcast(Event{Type: "server.online"})
		if hello.ReportsJobs {
			h.failLostJobs(ctx, a, hello.Jobs)
		}
		if h.OnConnect != nil {
			go h.OnConnect(context.WithoutCancel(ctx), id)
		}
	case protocol.TypeMetrics:
		var m protocol.Metrics
		if json.Unmarshal(env.Data, &m) != nil {
			return
		}
		m.TS = time.Now().Unix() // trust controller clock
		h.mu.Lock()
		h.latest[id] = m
		h.addRecent(id, m)
		h.mu.Unlock()
		h.aggregate(ctx, id, m)
		h.Broadcast(Event{Type: "metrics", Data: m})
	case protocol.TypeApps:
		var apps []store.InstalledApp
		if json.Unmarshal(env.Data, &apps) != nil {
			return
		}
		if len(apps) > 200 {
			apps = apps[:200]
		}
		_ = h.store.SetServerApps(ctx, id, apps)
		h.Broadcast(Event{Type: "server.apps", Data: apps})
	case protocol.TypeWAFLive:
		var l protocol.WAFLive
		if json.Unmarshal(env.Data, &l) != nil {
			return
		}
		if b, ok := cleanWAFLive(l); ok {
			h.Broadcast(Event{Type: "waf.live", Data: b, AdminOnly: true})
			if h.OnWAFLive != nil {
				go h.OnWAFLive(len(b.Events) + b.Dropped)
			}
		}
	case protocol.TypeJobLog:
		var l protocol.JobLog
		j := h.activeJob(ctx, env.ID, id)
		if j == nil || json.Unmarshal(env.Data, &l) != nil {
			return
		}
		line := trunc(l.Line, 4096)
		if j.Status == store.JobQueued {
			_ = h.store.SetJobStatus(ctx, env.ID, store.JobRunning)
		}
		_ = h.store.AppendJobOutput(ctx, env.ID, line)
		h.Broadcast(JobEvent("job.log", j, map[string]any{"job_id": env.ID, "line": line}))
	case protocol.TypeJobState:
		var st protocol.JobState
		j := h.activeJob(ctx, env.ID, id)
		if j == nil || json.Unmarshal(env.Data, &st) != nil || !store.JobOpen(st.State) || st.State == j.Status {
			return
		}
		_ = h.store.SetJobStatus(ctx, env.ID, st.State)
		j.Status = st.State
		j.Output = ""
		h.Broadcast(JobEvent("job.state", j, j))
	case protocol.TypeJobResult:
		// The connection may end meanwhile: a finished job must still settle its records.
		ctx := context.WithoutCancel(ctx)
		var r protocol.JobResult
		if h.activeJob(ctx, env.ID, id) == nil || json.Unmarshal(env.Data, &r) != nil {
			return
		}
		if len(r.Data) > maxJobData {
			slog.Warn("job result dropped: too large", "job", env.ID, "bytes", len(r.Data))
			r.Data, r.DataLost = nil, true
		}
		if r.DataLost && r.OK {
			r.Error = strings.TrimSuffix(dataLost+"; "+r.Error, "; ")
		}
		if strings.HasPrefix(r.Error, protocol.UnknownAction) {
			r.Error = oldAgent
		}
		h.forgetJob(env.ID)
		switch {
		case r.Stopped:
			_ = h.store.FinishJobAs(ctx, env.ID, store.JobStopped, trunc(r.Error, 2048))
		default:
			_ = h.store.FinishJob(ctx, env.ID, r.OK, trunc(r.Error, 2048))
		}
		if j, err := h.store.JobByID(ctx, env.ID); err == nil {
			if h.OnJobDone != nil {
				h.OnJobDone(ctx, j, r)
			}
			j.Output = ""
			h.Broadcast(JobEvent("job.done", j, j))
		}
	case protocol.TypeResponse:
		var r protocol.Response
		if json.Unmarshal(env.Data, &r) != nil {
			return
		}
		h.mu.RLock()
		ch := h.pending[env.ID]
		h.mu.RUnlock()
		if ch != nil {
			select {
			case ch <- r:
			default:
			}
		}
	case protocol.TypeTermOut, protocol.TypeTermExit:
		var d protocol.TermData
		if json.Unmarshal(env.Data, &d) != nil {
			return
		}
		sink := h.term(d.Session)
		if sink == nil || sink.ServerID != id {
			return
		}
		if env.Type == protocol.TypeTermExit {
			h.mu.Lock()
			delete(h.terms, d.Session)
			h.mu.Unlock()
			sink.close()
			return
		}
		select {
		case sink.Out <- d.Data:
		case <-sink.Done:
		case <-time.After(5 * time.Second): // browser too slow: drop the session
			h.CloseTerminal(d.Session)
		}
	}
}

// activeJob returns the job if it belongs to this agent and is still open, so an agent
// cannot write to another server's or a finished job.
func (h *Hub) activeJob(ctx context.Context, jobID, serverID string) *store.Job {
	j, err := h.store.JobByID(ctx, jobID)
	if err != nil || j.ServerID != serverID || !store.JobOpen(j.Status) {
		return nil
	}
	return j
}

// aggregate averages samples per minute and persists the previous minute.
func (h *Hub) aggregate(ctx context.Context, id string, m protocol.Metrics) {
	minute := m.TS / 60 * 60
	pct := func(used, total int64) float64 {
		if total <= 0 {
			return 0
		}
		return float64(used) * 100 / float64(total)
	}
	h.mu.Lock()
	a := h.agg[id]
	var flush *store.MetricPoint
	if a != nil && a.minute != minute && a.n > 0 {
		flush = a.point()
	}
	if a == nil || a.minute != minute {
		a = &minuteAgg{minute: minute, nets: map[string][2]float64{}}
		h.agg[id] = a
	}
	a.n++
	for i, v := range [metricFields]float64{m.CPU, pct(m.MemUsed, m.MemTotal), pct(m.DiskUsed, m.DiskTotal), m.Load[0], m.NetRx, m.NetTx,
		m.Load[1], m.Load[2], pct(m.SwapUsed, m.SwapTotal), m.DiskRead, m.DiskWrite, m.DiskOps, m.DiskWait} {
		a.sum[i] += v
	}
	a.full = m.Nets != nil
	for _, n := range m.Nets {
		v := a.nets[n.Name]
		a.nets[n.Name] = [2]float64{v[0] + n.Rx, v[1] + n.Tx}
	}
	h.mu.Unlock()
	if flush != nil && (h.KeepMetrics == nil || h.KeepMetrics()) {
		if err := h.store.InsertMetric(ctx, id, *flush); err != nil {
			slog.Warn("store metric", "server", id, "err", err)
		}
	}
}

// point averages the minute.
func (a *minuteAgg) point() *store.MetricPoint {
	n := float64(a.n)
	v := a.sum
	for i := range v {
		v[i] /= n
	}
	p := &store.MetricPoint{TS: a.minute, CPU: v[0], Mem: v[1], Disk: v[2], Load1: v[3], NetRx: v[4], NetTx: v[5],
		Load5: &v[6], Load15: &v[7], Swap: &v[8], DiskRead: &v[9], DiskWrite: &v[10]}
	if a.full {
		p.DiskOps, p.DiskWait = &v[11], &v[12]
	}
	for _, name := range slices.Sorted(maps.Keys(a.nets)) {
		p.Nets = append(p.Nets, store.NetPoint{Iface: name, Rx: a.nets[name][0] / n, Tx: a.nets[name][1] / n})
	}
	return p
}

// Browser clients

func (h *Hub) AddClient(c *Client) {
	h.mu.Lock()
	h.clients[c] = struct{}{}
	h.mu.Unlock()
}

func (h *Hub) RemoveClient(c *Client) {
	h.mu.Lock()
	delete(h.clients, c)
	h.mu.Unlock()
}

// DisconnectUser closes every browser socket of a user (role/access change, logout everywhere).
func (h *Hub) DisconnectUser(userID string) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for c := range h.clients {
		if c.UserID == userID {
			c.Close()
		}
	}
}

// DisconnectSessions closes a user's sockets except those of session keep ("" closes all).
func (h *Hub) DisconnectSessions(userID, keep string) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for c := range h.clients {
		if c.UserID == userID && (keep == "" || c.Session != keep) {
			c.Close()
		}
	}
}

// DisconnectSession closes every socket opened with one session.
func (h *Hub) DisconnectSession(session string) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for c := range h.clients {
		if session != "" && c.Session == session {
			c.Close()
		}
	}
}

// lossy events may be dropped for a slow browser: a newer one follows soon.
func lossy(typ string) bool {
	return typ == "job.log" || typ == "metrics" || typ == "waf.live" || typ == "waf.updated" || typ == "audit.new"
}

// slowSend is how long a state event (job.done, …) waits for a slow browser's queue.
const slowSend = 15 * time.Second

// Broadcast delivers an event to every client allowed to see it; slow clients drop lossy events.
func (h *Hub) Broadcast(ev Event) {
	msg, err := json.Marshal(ev)
	if err != nil {
		return
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	for c := range h.clients {
		if !c.sees(ev) {
			continue
		}
		select {
		case c.Send <- msg:
		default:
			if lossy(ev.Type) {
				continue
			}
			// A burst of log lines filled the queue: a state change must still arrive,
			// or the page waits for a finished job forever. Send is never closed.
			go func(c *Client) {
				t := time.NewTimer(slowSend)
				defer t.Stop()
				select {
				case c.Send <- msg:
				case <-t.C:
				}
			}(c)
		}
	}
}

// cleanWAFLive caps a live WAF batch before it reaches browsers.
func cleanWAFLive(l protocol.WAFLive) (protocol.WAFLive, bool) {
	if len(l.Events) > protocol.MaxWAFLive {
		l.Dropped += len(l.Events) - protocol.MaxWAFLive
		l.Events = l.Events[:protocol.MaxWAFLive]
	}
	l.Dropped = max(l.Dropped, 0)
	for i := range l.Events {
		e := &l.Events[i]
		e.IP, e.Site, e.Rule, e.Method, e.Path = trunc(e.IP, 64), trunc(e.Site, 255), trunc(e.Rule, 32), trunc(e.Method, 16), trunc(e.Path, 300)
		if len(e.Country) != 2 {
			e.Country = ""
		}
	}
	if l.Events == nil {
		l.Events = []protocol.WAFLiveEvent{}
	}
	return l, len(l.Events) > 0 || l.Dropped > 0
}

func trunc(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// failLostJobs ends the server's open jobs that its agent no longer runs: a restart of the
// agent or the controller cut them off. Jobs sent on this connection are not touched.
func (h *Hub) failLostJobs(ctx context.Context, a *agentConn, running []string) {
	h.mu.RLock()
	cur := h.agents[a.serverID]
	h.mu.RUnlock()
	if cur != nil && cur != a {
		return // a late hello on a replaced connection knows nothing of the new one's jobs
	}
	h.failJobs(ctx, a.serverID, a.since, "interrupted: the agent or the panel restarted while this job ran; run it again",
		func(id string, on *agentConn) bool { return on == a || slices.Contains(running, id) })
}

// failJobs ends the server's open jobs that were sent on a connection, or created before t,
// except those keep wants to go on (it gets the connection the job was sent on, if known).
// It settles the records that wait for them (a database "deleting", a website "pending").
func (h *Hub) failJobs(ctx context.Context, serverID string, t int64, msg string, keep func(id string, on *agentConn) bool) {
	ctx = context.WithoutCancel(ctx) // a job marked as failed must also settle its records
	open, err := h.store.OpenJobs(ctx, serverID)
	if err != nil {
		return
	}
	for _, j := range open {
		h.mu.RLock()
		on, local := h.sent[j.ID], h.local[j.ID]
		h.mu.RUnlock()
		if local || keep(j.ID, on) || on == nil && j.CreatedAt >= t {
			continue
		}
		h.forgetJob(j.ID)
		if ok, err := h.store.FailOpenJob(ctx, j.ID, msg); err != nil || !ok {
			continue // another connection settled it
		}
		if j, err := h.store.JobByID(ctx, j.ID); err == nil {
			if h.OnJobDone != nil {
				h.OnJobDone(ctx, j, protocol.JobResult{OK: false, Error: msg, Lost: true})
			}
			j.Output = ""
			h.Broadcast(JobEvent("job.done", j, j))
		}
	}
}
