package agent

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Progress of long jobs, as log lines the panel turns into a bar:
//
//	==> [2/5] Website example.com
//	==> [2/5] Website example.com · 40%

const (
	stepUpload = "Uploading to off-site storage"
	stepCheck  = "Checking the archive"
	// The panel keeps its page locked after this one, until it is back (web/src/components/backuplock.tsx).
	stepRestart = "Restarting the panel"
)

type jobSteps struct {
	n, total int
	title    string
	pct      int
	at       time.Time
}

// startSteps announces how many steps the job has.
func (e *Executor) startSteps(total int) { e.steps = jobSteps{total: total} }

func (e *Executor) beginStep(title string) {
	s := &e.steps
	s.n, s.title, s.pct, s.at = min(s.n+1, s.total), title, 0, time.Now()
	e.Log(fmt.Sprintf("==> [%d/%d] %s", s.n, s.total, title))
}

// stepDone reports how much of the current step is done. It only goes up, and is logged at
// most once a second and every 5%, so it does not fill the log.
func (e *Executor) stepDone(done, size int64) {
	s := &e.steps
	if s.n == 0 || size <= 0 {
		return
	}
	pct := int(min(done*100/size, 99)) // the size is an estimate
	if pct < s.pct+5 || time.Since(s.at) < time.Second {
		return
	}
	s.pct, s.at = pct, time.Now()
	e.Log(fmt.Sprintf("==> [%d/%d] %s · %d%%", s.n, s.total, s.title, pct))
}

// stepReader counts what a step has read of size bytes.
type stepReader struct {
	e          *Executor
	ctx        context.Context // optional: ends the reading
	r          io.Reader
	done, size int64
}

func (s *stepReader) Read(p []byte) (int, error) {
	if s.ctx != nil && s.ctx.Err() != nil {
		return 0, s.ctx.Err()
	}
	n, err := s.r.Read(p)
	s.done += int64(n)
	s.e.stepDone(s.done, s.size)
	return n, err
}

// stepFile is an open backup file whose reading counts as progress.
func (e *Executor) stepFile(f *os.File) io.Reader {
	fi, err := f.Stat()
	if err != nil {
		return f
	}
	return &stepReader{e: e, r: f, size: fi.Size()}
}

const (
	tarRecord     = 10240 // GNU tar's default record size
	tarCheckpoint = 500   // records between two checkpoints (5 MB)
	tarMark       = "kp-records "
)

// tarOutput is tar's stderr: checkpoints go to onBytes, everything else is kept for the log.
type tarOutput struct {
	rest    bytes.Buffer
	line    []byte
	onBytes func(int64)
}

func (t *tarOutput) Write(p []byte) (int, error) {
	t.line = append(t.line, p...)
	for {
		i := bytes.IndexByte(t.line, '\n')
		if i < 0 {
			return len(p), nil
		}
		l := string(t.line[:i])
		t.line = t.line[i+1:]
		if _, n, ok := strings.Cut(l, tarMark); ok {
			if rec, err := strconv.ParseInt(strings.TrimSpace(n), 10, 64); err == nil {
				t.onBytes(rec * tarRecord)
				continue
			}
		}
		t.rest.WriteString(l + "\n")
	}
}

func (t *tarOutput) String() string { return t.rest.String() + string(t.line) }

// tarSize estimates the uncompressed size of a tar of base without the given ./paths.
func tarSize(ctx context.Context, base string, exclude []string) int64 {
	var n int64
	_ = filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return nil // unreadable or gone meanwhile: only an estimate
		}
		if rel, _ := filepath.Rel(base, p); slices.Contains(exclude, "./"+rel) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		n += 512 // the header
		if d.Type().IsRegular() {
			if fi, err := d.Info(); err == nil {
				n += (fi.Size() + 511) / 512 * 512
			}
		}
		return nil
	})
	return n
}
