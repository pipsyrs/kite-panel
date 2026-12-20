package agent

import (
	"context"
	"errors"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

// errStopped is returned by a job that was stopped from the panel.
var errStopped = errors.New("cancelled by user")

// jobCtl pauses, resumes and stops one job. Each command of the job runs in its own
// process group, so a signal reaches apt, dpkg and the package scripts they start.
type jobCtl struct {
	mu      sync.Mutex
	cancel  context.CancelFunc
	groups  map[int]struct{}
	paused  bool
	stopped bool
	resumed chan struct{} // closed when a pause ends
}

func newJobCtl(cancel context.CancelFunc) *jobCtl {
	return &jobCtl{cancel: cancel, groups: map[int]struct{}{}}
}

type jobCtlKey struct{}

func withJobCtl(ctx context.Context, c *jobCtl) context.Context {
	return context.WithValue(ctx, jobCtlKey{}, c)
}

func jobCtlFrom(ctx context.Context) *jobCtl {
	c, _ := ctx.Value(jobCtlKey{}).(*jobCtl)
	return c
}

func (c *jobCtl) signalLocked(sig syscall.Signal) {
	for pg := range c.groups {
		_ = syscall.Kill(-pg, sig)
	}
}

// add registers a started command's process group; a paused job freezes it at once.
func (c *jobCtl) add(pgid int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.groups[pgid] = struct{}{}
	if c.paused {
		_ = syscall.Kill(-pgid, syscall.SIGSTOP)
	}
}

func (c *jobCtl) remove(pgid int) {
	c.mu.Lock()
	delete(c.groups, pgid)
	c.mu.Unlock()
}

func (c *jobCtl) Pause() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.paused || c.stopped {
		return false
	}
	c.paused = true
	c.resumed = make(chan struct{})
	c.signalLocked(syscall.SIGSTOP)
	return true
}

func (c *jobCtl) Resume() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.paused {
		return false
	}
	c.paused = false
	c.signalLocked(syscall.SIGCONT)
	close(c.resumed)
	return true
}

// Stop wakes a paused job and cancels it; running commands get SIGTERM, then SIGKILL.
func (c *jobCtl) Stop() {
	c.mu.Lock()
	c.stopped = true
	if c.paused {
		c.paused = false
		c.signalLocked(syscall.SIGCONT)
		close(c.resumed)
	}
	c.mu.Unlock()
	c.cancel()
}

func (c *jobCtl) Stopped() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stopped
}

func (c *jobCtl) Paused() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.paused
}

// waitResumed blocks before the next command while the job is paused.
func (c *jobCtl) waitResumed(ctx context.Context) error {
	c.mu.Lock()
	ch, paused := c.resumed, c.paused
	c.mu.Unlock()
	if !paused {
		return nil
	}
	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// killGroup ends a process group: wake it and ask it to stop. The returned timer forces it
// after a grace period; stop the timer once the command has exited.
func killGroup(pgid int) *time.Timer {
	_ = syscall.Kill(-pgid, syscall.SIGCONT)
	_ = syscall.Kill(-pgid, syscall.SIGTERM)
	return time.AfterFunc(10*time.Second, func() { _ = syscall.Kill(-pgid, syscall.SIGKILL) })
}

// groupCommand is exec.CommandContext for programs that only read: when ctx ends, the whole
// process group is killed. Killing runuser alone would leave pg_dump running behind it.
func groupCommand(ctx context.Context, name string, args ...string) *exec.Cmd {
	c := exec.CommandContext(ctx, name, args...)
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c.Cancel = func() error { return syscall.Kill(-c.Process.Pid, syscall.SIGKILL) }
	return c
}
