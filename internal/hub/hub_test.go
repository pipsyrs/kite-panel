package hub

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/store"
)

// Agent state and stop results move a job through paused and stopped; another agent cannot touch it.
func TestJobStateAndStoppedResult(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	sv, other := &store.Server{Name: "a"}, &store.Server{Name: "b"}
	_ = st.CreateServer(ctx, sv)
	_ = st.CreateServer(ctx, other)
	j := &store.Job{ServerID: sv.ID, Action: "app.install", Params: "{}"}
	_ = st.CreateJob(ctx, j)
	h := New(st)
	env := func(typ string, data any) protocol.Envelope {
		raw, _ := json.Marshal(data)
		return protocol.Envelope{Type: typ, ID: j.ID, Data: raw}
	}
	status := func() string { got, _ := st.JobByID(ctx, j.ID); return got.Status }

	h.handleAgent(ctx, &agentConn{serverID: sv.ID}, "", env(protocol.TypeJobState, protocol.JobState{State: "paused"}))
	if s := status(); s != store.JobPaused {
		t.Fatalf("after paused state: %s", s)
	}
	h.handleAgent(ctx, &agentConn{serverID: sv.ID}, "", env(protocol.TypeJobState, protocol.JobState{State: "success"}))
	if s := status(); s != store.JobPaused {
		t.Fatalf("an agent state must not finish a job: %s", s)
	}
	h.handleAgent(ctx, &agentConn{serverID: other.ID}, "", env(protocol.TypeJobResult, protocol.JobResult{OK: true}))
	if s := status(); s != store.JobPaused {
		t.Fatalf("another server finished the job: %s", s)
	}
	h.handleAgent(ctx, &agentConn{serverID: sv.ID}, "", env(protocol.TypeJobResult, protocol.JobResult{Error: "stopped by user", Stopped: true}))
	if s := status(); s != store.JobStopped {
		t.Fatalf("after stop: %s", s)
	}
}

// On connect the agent lists the jobs it still runs; its other open jobs were cut off.
func TestHelloFailsLostJobs(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	sv, other := &store.Server{Name: "a"}, &store.Server{Name: "b"}
	_ = st.CreateServer(ctx, sv)
	_ = st.CreateServer(ctx, other)
	mk := func(server string) *store.Job {
		j := &store.Job{ServerID: server, Action: "app.install", Params: "{}"}
		if err := st.CreateJob(ctx, j); err != nil {
			t.Fatal(err)
		}
		return j
	}
	lost, running, fresh, elsewhere := mk(sv.ID), mk(sv.ID), mk(sv.ID), mk(other.ID)
	since := time.Now().Unix() + 1
	_, _ = st.DB.ExecContext(ctx, `UPDATE jobs SET created_at=? WHERE id=?`, since, fresh.ID) // sent on this connection
	h := New(st)
	var done []string
	h.OnJobDone = func(_ context.Context, j *store.Job, r protocol.JobResult) {
		if !r.OK {
			done = append(done, j.ID)
		}
	}
	hello := func(conn *agentConn, h0 protocol.Hello) {
		raw, _ := json.Marshal(h0)
		h.handleAgent(ctx, conn, "", protocol.Envelope{Type: protocol.TypeHello, Data: raw})
	}
	status := func(j *store.Job) string { got, _ := st.JobByID(ctx, j.ID); return got.Status }

	// An agent that does not report its jobs changes nothing.
	hello(&agentConn{serverID: sv.ID, since: since}, protocol.Hello{})
	if status(lost) != store.JobQueued {
		t.Fatalf("old agent failed a job: %s", status(lost))
	}

	hello(&agentConn{serverID: sv.ID, since: since}, protocol.Hello{ReportsJobs: true, Jobs: []string{running.ID}})
	if status(lost) != "failed" || status(running) != store.JobQueued || status(fresh) != store.JobQueued || status(elsewhere) != store.JobQueued {
		t.Fatalf("lost=%s running=%s fresh=%s elsewhere=%s", status(lost), status(running), status(fresh), status(elsewhere))
	}
	if len(done) != 1 || done[0] != lost.ID {
		t.Fatalf("job done hooks: %v", done)
	}
	if got, _ := st.JobByID(ctx, lost.ID); !strings.Contains(got.Error, "interrupted") {
		t.Fatalf("error: %q", got.Error)
	}
}

// A browser whose queue is full of log lines still gets job.done once it catches up.
func TestBroadcastKeepsStateEvents(t *testing.T) {
	h := New(nil)
	c := &Client{All: true, Send: make(chan []byte, 2)}
	h.AddClient(c)
	for range 5 {
		h.Broadcast(Event{Type: "job.log", Data: "line"})
	}
	h.Broadcast(Event{Type: "job.done", Data: map[string]string{"id": "j1"}})
	deadline := time.After(3 * time.Second)
	for {
		select {
		case msg := <-c.Send:
			if strings.Contains(string(msg), `"job.done"`) {
				return
			}
		case <-deadline:
			t.Fatal("job.done was dropped")
		}
	}
}

// Live WAF batches reach admins only, capped and trimmed.
func TestWAFLiveGoesToAdmins(t *testing.T) {
	h := New(nil)
	admin := &Client{All: true, Send: make(chan []byte, 4)}
	dev := &Client{Sites: map[string]bool{"s1": true}, Send: make(chan []byte, 4)}
	h.AddClient(admin)
	h.AddClient(dev)
	evs := make([]protocol.WAFLiveEvent, protocol.MaxWAFLive+3)
	for i := range evs {
		evs[i] = protocol.WAFLiveEvent{IP: "203.0.113.1", Country: "XYZ", Path: strings.Repeat("a", 1000), Rule: "sqli"}
	}
	raw, _ := json.Marshal(protocol.WAFLive{Events: evs, Dropped: 2})
	h.handleAgent(context.Background(), &agentConn{serverID: "srv"}, "", protocol.Envelope{Type: protocol.TypeWAFLive, Data: raw})
	var got struct {
		Type string           `json:"type"`
		Data protocol.WAFLive `json:"data"`
	}
	select {
	case msg := <-admin.Send:
		if err := json.Unmarshal(msg, &got); err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("admin got nothing")
	}
	if got.Type != "waf.live" || len(got.Data.Events) != protocol.MaxWAFLive || got.Data.Dropped != 5 {
		t.Fatalf("type %s events %d dropped %d", got.Type, len(got.Data.Events), got.Data.Dropped)
	}
	if e := got.Data.Events[0]; len(e.Path) > 300 || e.Country != "" {
		t.Errorf("not trimmed: %d %q", len(e.Path), e.Country)
	}
	select {
	case <-dev.Send:
		t.Error("a developer received WAF events")
	default:
	}
	if _, ok := cleanWAFLive(protocol.WAFLive{}); ok {
		t.Error("empty batch broadcast")
	}
}

// A lost connection settles its jobs' records, but not jobs sent on a newer connection.
func TestDisconnectSettlesJobs(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	sv := &store.Server{Name: "a"}
	_ = st.CreateServer(ctx, sv)
	j := &store.Job{ServerID: sv.ID, Action: "db.delete", Params: "{}"}
	_ = st.CreateJob(ctx, j)
	h := New(st)
	done := make(chan string, 4)
	h.OnJobDone = func(_ context.Context, j *store.Job, r protocol.JobResult) {
		if !r.OK {
			done <- j.ID
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		h.ServeAgent(r.Context(), c, sv.ID, "")
	}))
	defer srv.Close()
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; !h.Online(sv.ID) && i < 100; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	c.CloseNow()
	select {
	case id := <-done:
		if id != j.ID {
			t.Fatalf("settled %s", id)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the job's record was not settled")
	}
	if got, _ := st.JobByID(ctx, j.ID); got.Status != store.JobFailed {
		t.Fatalf("status %s", got.Status)
	}
}

// A full restore's result holds the records of every website: far more than 4 KB.
func TestLargeJobResultIsKept(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	sv := &store.Server{Name: "a"}
	_ = st.CreateServer(ctx, sv)
	j := &store.Job{ServerID: sv.ID, Action: "full.restore", Params: "{}"}
	_ = st.CreateJob(ctx, j)
	h := New(st)
	got := 0
	h.OnJobDone = func(_ context.Context, _ *store.Job, r protocol.JobResult) { got = len(r.Data) }
	data, _ := json.Marshal(strings.Repeat("x", 200_000))
	raw, _ := json.Marshal(protocol.JobResult{OK: true, Data: data})
	h.handleAgent(ctx, &agentConn{serverID: sv.ID}, "", protocol.Envelope{Type: protocol.TypeJobResult, ID: j.ID, Data: raw})
	if got != len(data) {
		t.Fatalf("got %d of %d bytes", got, len(data))
	}
}

// A result that is dropped for its size must not look like a complete success.
func TestTooLargeJobResultIsReported(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	sv := &store.Server{Name: "a"}
	_ = st.CreateServer(ctx, sv)
	j := &store.Job{ServerID: sv.ID, Action: "backup.full_restore", Params: "{}"}
	_ = st.CreateJob(ctx, j)
	h := New(st)
	var got protocol.JobResult
	h.OnJobDone = func(_ context.Context, _ *store.Job, r protocol.JobResult) { got = r }
	data, _ := json.Marshal(strings.Repeat("x", maxJobData))
	raw, _ := json.Marshal(protocol.JobResult{OK: true, Error: "part missed", Data: data})
	h.handleAgent(ctx, &agentConn{serverID: sv.ID}, "", protocol.Envelope{Type: protocol.TypeJobResult, ID: j.ID, Data: raw})
	if !got.OK || !got.DataLost || got.Data != nil {
		t.Fatalf("ok %v, lost %v, %d bytes", got.OK, got.DataLost, len(got.Data))
	}
	if r, _ := st.JobByID(ctx, j.ID); r.Status != store.JobSuccess || r.Error != dataLost+"; part missed" {
		t.Fatalf("%s: %q", r.Status, r.Error)
	}
}

// The connection may end while a result is handled: the job and its records are settled anyway.
func TestResultSurvivesTheConnection(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	bg := context.Background()
	sv := &store.Server{Name: "a"}
	_ = st.CreateServer(bg, sv)
	j := &store.Job{ServerID: sv.ID, Action: "site.apply", Params: "{}"}
	_ = st.CreateJob(bg, j)
	h := New(st)
	calls := 0
	h.OnJobDone = func(ctx context.Context, _ *store.Job, _ protocol.JobResult) {
		calls++
		if ctx.Err() != nil {
			t.Error("the records are settled with an ended context")
		}
	}
	ctx, cancel := context.WithCancel(bg)
	cancel()
	raw, _ := json.Marshal(protocol.JobResult{OK: true})
	h.handleAgent(ctx, &agentConn{serverID: sv.ID}, "", protocol.Envelope{Type: protocol.TypeJobResult, ID: j.ID, Data: raw})
	if r, _ := st.JobByID(bg, j.ID); calls != 1 || r.Status != store.JobSuccess {
		t.Fatalf("%d calls, status %s", calls, r.Status)
	}
}

// A message the agent cannot read would end its connection and every running job.
func TestTooLargeMessageIsRefused(t *testing.T) {
	h := New(nil)
	a := &agentConn{serverID: "s", send: make(chan []byte, 1)}
	h.agents["s"] = a
	big, _ := json.Marshal(strings.Repeat("x", protocol.MaxMessage))
	if err := h.Dispatch("s", "j", protocol.Job{Action: "site.apply", Payload: big}); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("got %v", err)
	}
	if len(a.send) != 0 {
		t.Fatal("the message was queued")
	}
	if err := h.Dispatch("s", "j", protocol.Job{Action: "site.apply"}); err != nil || len(a.send) != 1 {
		t.Fatalf("a small message: %v", err)
	}
}

// A job sent on the old connection in the same second the agent reconnects must not stay open,
// and one sent on the new connection must go on.
func TestReconnectInTheSameSecond(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	sv := &store.Server{Name: "a"}
	_ = st.CreateServer(ctx, sv)
	h := New(st)
	lost := make(chan bool, 4)
	h.OnJobDone = func(_ context.Context, _ *store.Job, r protocol.JobResult) { lost <- r.Lost }
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c, err := websocket.Accept(w, r, nil); err == nil {
			h.ServeAgent(r.Context(), c, sv.ID, "")
		}
	}))
	defer srv.Close()
	conn := func() *agentConn { h.mu.RLock(); defer h.mu.RUnlock(); return h.agents[sv.ID] }
	dial := func() {
		old := conn()
		c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.CloseNow() })
		for i := 0; conn() == old && i < 200; i++ {
			time.Sleep(5 * time.Millisecond)
		}
	}
	dispatch := func(at int64) *store.Job {
		j := &store.Job{ServerID: sv.ID, Action: "site.apply", Params: "{}"}
		_ = st.CreateJob(ctx, j)
		if err := h.Dispatch(sv.ID, j.ID, protocol.Job{Action: "site.apply"}); err != nil {
			t.Fatal(err)
		}
		_, _ = st.DB.Exec(`UPDATE jobs SET created_at=? WHERE id=?`, at, j.ID)
		return j
	}
	dial()
	at := time.Now().Unix() + 5 // not before the new connection opens: the time cannot tell
	onOld := dispatch(at)
	dial()
	onNew := dispatch(at)
	select {
	case l := <-lost:
		if !l {
			t.Fatal("not marked as lost")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the job on the old connection stays open")
	}
	time.Sleep(100 * time.Millisecond)
	a, _ := st.JobByID(ctx, onOld.ID)
	b, _ := st.JobByID(ctx, onNew.ID)
	if a.Status != store.JobFailed || b.Status != store.JobQueued {
		t.Fatalf("old %s, new %s", a.Status, b.Status)
	}
	// The new connection's own hello must not end its job either, nor a late one on the old.
	raw, _ := json.Marshal(protocol.Hello{ReportsJobs: true})
	h.handleAgent(ctx, conn(), "", protocol.Envelope{Type: protocol.TypeHello, Data: raw})
	h.handleAgent(ctx, &agentConn{serverID: sv.ID, since: at + 10}, "", protocol.Envelope{Type: protocol.TypeHello, Data: raw})
	if b, _ = st.JobByID(ctx, onNew.ID); b.Status != store.JobQueued {
		t.Fatalf("after hello: %s", b.Status)
	}
}

// Recent holds what the live charts show: the last 90 samples, none from before a long gap.
func TestRecentMetrics(t *testing.T) {
	h := New(nil)
	for i := range int64(200) {
		h.addRecent("a", protocol.Metrics{TS: 1000 + i*2})
	}
	got := h.Recent("a")
	if len(got) != recentSamples || got[0].TS != 1220 || got[len(got)-1].TS != 1398 {
		t.Fatalf("got %d samples, %d to %d", len(got), got[0].TS, got[len(got)-1].TS)
	}
	got[0].TS = 1 // a copy: the caller reads it without the lock
	if h.Recent("a")[0].TS != 1220 {
		t.Fatal("Recent must return a copy")
	}
	h.addRecent("a", protocol.Metrics{TS: 9000})
	if got := h.Recent("a"); len(got) != 1 || got[0].TS != 9000 {
		t.Fatalf("after a gap: %v", got)
	}
	if len(h.Recent("b")) != 0 {
		t.Fatal("samples of another server")
	}
}

// An agent older than the panel does not know newer jobs: the user is told to update it.
func TestOldAgent(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	sv := &store.Server{Name: "a"}
	_ = st.CreateServer(ctx, sv)
	j := &store.Job{ServerID: sv.ID, Action: "new.job", Params: "{}"}
	_ = st.CreateJob(ctx, j)
	h := New(st)
	a := &agentConn{serverID: sv.ID, send: make(chan []byte, 1)}
	h.agents[sv.ID] = a

	go func() {
		var req protocol.Envelope
		_ = json.Unmarshal(<-a.send, &req)
		raw, _ := json.Marshal(protocol.Response{Error: protocol.UnknownRequest})
		h.handleAgent(ctx, a, "", protocol.Envelope{Type: protocol.TypeResponse, ID: req.ID, Data: raw})
	}()
	if r, err := h.Request(ctx, sv.ID, protocol.Request{Kind: "new.request"}); err != nil || r.Error != oldAgent {
		t.Fatalf("request: %q %v", r.Error, err)
	}
	raw, _ := json.Marshal(protocol.JobResult{Error: protocol.UnknownAction + ` "new.job"`})
	h.handleAgent(ctx, a, "", protocol.Envelope{Type: protocol.TypeJobResult, ID: j.ID, Data: raw})
	if got, _ := st.JobByID(ctx, j.ID); got.Error != oldAgent {
		t.Fatalf("job: %q", got.Error)
	}
}
