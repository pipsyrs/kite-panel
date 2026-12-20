package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kitepanel/kitepanel/internal/protocol"
)

type logBuf struct {
	mu    sync.Mutex
	lines []string
}

func (l *logBuf) add(s string) { l.mu.Lock(); l.lines = append(l.lines, s); l.mu.Unlock() }
func (l *logBuf) text() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.lines, "\n")
}

// A package script that starts a daemon keeps the output pipe open; the command must still end.
func TestCmdReturnsWhenBackgroundProcessHoldsOutput(t *testing.T) {
	old := outputGrace
	outputGrace = 300 * time.Millisecond
	defer func() { outputGrace = old }()
	var lb logBuf
	e := &Executor{Log: lb.add}
	start := time.Now()
	err := e.cmdEnv(t.Context(), os.Environ(), "sh", "-c", "sleep 30 & echo started")
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("took %s: waited for the background process", d)
	}
	if !strings.Contains(lb.text(), "started") {
		t.Fatalf("output lost: %q", lb.text())
	}
}

// The daemon must survive writing to the inherited output after the command has returned.
func TestBackgroundProcessKeepsWorkingAfterCommand(t *testing.T) {
	old := outputGrace
	outputGrace = 100 * time.Millisecond
	defer func() { outputGrace = old }()
	mark := filepath.Join(t.TempDir(), "alive")
	e := &Executor{Log: func(string) {}}
	script := `(sleep 0.5; i=0; while [ $i -lt 2000 ]; do echo late line $i; i=$((i+1)); done; echo ok > ` + mark + `) & echo started`
	if err := e.cmdEnv(t.Context(), os.Environ(), "sh", "-c", script); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if _, err := os.Stat(mark); err == nil {
			return
		}
	}
	t.Fatal("background process died (SIGPIPE?) or blocked after the command returned")
}

func TestPauseResumeStop(t *testing.T) {
	dir := t.TempDir()
	mark := filepath.Join(dir, "tick")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ctl := newJobCtl(cancel)
	e := &Executor{Log: func(string) {}}
	done := make(chan error, 1)
	// Writes a counter every 50 ms; a frozen process stops counting.
	go func() {
		done <- e.cmdEnv(withJobCtl(ctx, ctl), os.Environ(), "sh", "-c",
			`i=0; while true; do i=$((i+1)); echo $i > `+mark+`; sleep 0.05; done`)
	}()
	read := func() string { b, _ := os.ReadFile(mark); return string(b) }
	waitFor := func(cond func() bool) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			if cond() {
				return
			}
		}
		t.Fatal("timed out")
	}
	waitFor(func() bool { return read() != "" })

	if !ctl.Pause() || ctl.Pause() {
		t.Fatal("first pause must succeed, second must be refused")
	}
	time.Sleep(150 * time.Millisecond)
	frozen := read()
	time.Sleep(300 * time.Millisecond)
	if read() != frozen {
		t.Fatal("paused process kept running")
	}

	if !ctl.Resume() {
		t.Fatal("resume refused")
	}
	waitFor(func() bool { return read() != frozen })

	ctl.Pause() // stop must also end a paused job
	ctl.Stop()
	select {
	case err := <-done:
		if !errors.Is(err, errStopped) {
			t.Fatalf("err = %v, want errStopped", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stop did not end the command")
	}
	if !ctl.Stopped() || ctl.Paused() {
		t.Fatal("state after stop")
	}
}

// A paused job does not start its next command until resumed.
func TestPausedJobWaitsBeforeNextCommand(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ctl := newJobCtl(cancel)
	ctl.Pause()
	e := &Executor{Log: func(string) {}}
	done := make(chan error, 1)
	go func() { done <- e.cmdEnv(withJobCtl(ctx, ctl), os.Environ(), "true") }()
	select {
	case <-done:
		t.Fatal("command started while paused")
	case <-time.After(200 * time.Millisecond):
	}
	ctl.Resume()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// job_control messages reach the job and its new state is reported back.
func TestControlMessages(t *testing.T) {
	a := New(&Config{}, "test", true)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ctl := newJobCtl(cancel)
	a.jobs["j1"] = ctl
	var mu sync.Mutex
	var sent []string
	send := func(typ, id string, data any) {
		mu.Lock()
		defer mu.Unlock()
		if st, ok := data.(protocol.JobState); ok {
			sent = append(sent, id+":"+st.State)
		}
	}
	msg := func(action string) protocol.Envelope {
		raw, _ := json.Marshal(protocol.JobControl{Action: action})
		return protocol.Envelope{Type: protocol.TypeJobCtl, ID: "j1", Data: raw}
	}
	a.handle(ctx, msg(protocol.JobPause), send)
	a.handle(ctx, msg(protocol.JobPause), send) // already paused: no second state
	a.handle(ctx, msg(protocol.JobResume), send)
	a.handle(ctx, protocol.Envelope{Type: protocol.TypeJobCtl, ID: "other", Data: msg(protocol.JobStop).Data}, send)
	if ctl.Stopped() {
		t.Fatal("a stop for another job reached this one")
	}
	a.handle(ctx, msg(protocol.JobStop), send)
	if !ctl.Stopped() || ctx.Err() == nil {
		t.Fatal("stop did not cancel the job")
	}
	if got := strings.Join(sent, ","); got != "j1:paused,j1:running" {
		t.Fatalf("states = %s", got)
	}
}

// A cancelled dump must not wait for, or leave behind, the child of runuser.
func TestGroupCommandKillsChildren(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pid := filepath.Join(t.TempDir(), "pid")
	var stderr bytes.Buffer
	c := groupCommand(ctx, "sh", "-c", `sleep 60 & echo $! > "$0.tmp"; mv "$0.tmp" "$0"; wait`, pid)
	c.Stderr = &stderr // a pipe the child holds open too
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	var child int
	for range 500 {
		if b, err := os.ReadFile(pid); err == nil {
			child, _ = strconv.Atoi(strings.TrimSpace(string(b)))
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if child == 0 {
		t.Fatal("the child did not start")
	}
	start := time.Now()
	cancel()
	if err := c.Wait(); err == nil || time.Since(start) > 10*time.Second {
		t.Fatalf("err %v after %s", err, time.Since(start))
	}
}
