package agent

import (
	"context"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
)

// Disk usage per website: counting a large website takes longer than a request may, so it is
// done in the background and requests answer with the last count.

// diskFresh is how old a count may be before a request starts a new one.
var diskFresh = 15 * time.Minute

type siteDisk struct {
	Files int64 `json:"files"` // the website folder
	Data  int64 `json:"data"`  // logs/, tmp/ and caches of flat websites (/www/sitedata)
	At    int64 `json:"at"`
}

type diskState struct {
	mu       sync.Mutex
	sites    map[string]siteDisk
	dbs      map[string]int64 // "mysql:name" -> bytes
	dbAt     int64
	running  bool
	lastScan time.Time
}

var diskCache = &diskState{sites: map[string]siteDisk{}, dbs: map[string]int64{}}

// siteDiskPath maps a host path into the dry-run agent's sandbox.
func siteDiskPath(p string) string {
	if fsSandbox != "" {
		return filepath.Join(fsSandbox, p)
	}
	return p
}

// siteDisk answers with the last counts and starts a new count when they are old.
func (r *RPC) siteDisk(_ context.Context, req protocol.Request) (any, error) {
	var q struct {
		Domains []string `json:"domains"`
		Refresh bool     `json:"refresh"`
	}
	if err := params(req, &q); err != nil {
		return nil, err
	}
	if len(q.Domains) > 5000 {
		return nil, userErr("too many websites")
	}
	domains := make([]string, 0, len(q.Domains))
	for _, d := range q.Domains {
		if spec.ValidDomain(d) {
			domains = append(domains, d)
		}
	}
	c := diskCache
	c.mu.Lock()
	sites := map[string]siteDisk{}
	stale := q.Refresh && time.Since(c.lastScan) > time.Minute
	for _, d := range domains {
		v, ok := c.sites[d]
		if ok {
			sites[d] = v
		}
		if !ok || time.Since(time.Unix(v.At, 0)) > diskFresh {
			stale = true
		}
	}
	dbs := make(map[string]int64, len(c.dbs))
	for k, v := range c.dbs {
		dbs[k] = v
	}
	running := c.running
	if stale && !running {
		c.running, c.lastScan = true, time.Now()
		running = true
		go c.scan(domains, !r.DryRun)
	}
	c.mu.Unlock()
	return map[string]any{"sites": sites, "databases": dbs, "databases_at": c.dbAt, "counting": running, "disk_total": webDiskTotal()}, nil
}

// scan counts every website one after another (the disk is shared with the websites).
func (c *diskState) scan(domains []string, withDBs bool) {
	defer func() {
		c.mu.Lock()
		c.running = false
		c.mu.Unlock()
	}()
	ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
	defer cancel()
	for _, d := range domains {
		v := siteDisk{At: time.Now().Unix()}
		v.Files = dirUsage(ctx, siteDiskPath(spec.SiteBase(d)))
		if data := siteDiskPath(spec.SiteDataRoot + "/" + d); fileExists(data) {
			v.Data = dirUsage(ctx, data)
		}
		if ctx.Err() != nil {
			return
		}
		c.mu.Lock()
		c.sites[d] = v
		c.mu.Unlock()
	}
	if !withDBs {
		return
	}
	dbs := databaseSizes(ctx)
	c.mu.Lock()
	c.dbs, c.dbAt = dbs, time.Now().Unix()
	c.mu.Unlock()
}

// dirUsage adds up the disk space of the files below dir on its own disk, like du: links are
// not followed and a file with several names counts once.
func dirUsage(ctx context.Context, dir string) int64 {
	var root syscall.Stat_t
	if err := syscall.Lstat(dir, &root); err != nil || root.Mode&syscall.S_IFMT != syscall.S_IFDIR {
		return 0
	}
	var total int64
	linked := map[uint64]bool{}
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return fs.SkipAll
		}
		if err != nil {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		st, ok := fi.Sys().(*syscall.Stat_t)
		if !ok {
			return nil
		}
		if d.IsDir() && st.Dev != root.Dev {
			return fs.SkipDir
		}
		if !d.IsDir() && st.Nlink > 1 {
			if linked[st.Ino] {
				return nil
			}
			linked[st.Ino] = true
		}
		total += st.Blocks * 512
		return nil
	})
	return total
}

// databaseSizes asks MySQL/MariaDB and PostgreSQL for the size of each database.
func databaseSizes(ctx context.Context) map[string]int64 {
	out := map[string]int64{}
	add := func(engine, text string) {
		for _, line := range strings.Split(text, "\n") {
			name, size, ok := strings.Cut(strings.TrimSpace(line), "\t")
			if !ok {
				name, size, ok = strings.Cut(strings.TrimSpace(line), "|")
			}
			n, err := strconv.ParseFloat(strings.TrimSpace(size), 64)
			if ok && err == nil && n >= 0 {
				out[engine+":"+strings.TrimSpace(name)] = int64(n)
			}
		}
	}
	if haveCmd(mysqlCLI()) {
		if text, err := dbQuery(ctx, "mysql", "SELECT table_schema, SUM(data_length+index_length) FROM information_schema.tables GROUP BY table_schema"); err == nil {
			add("mysql", text)
		}
	}
	if haveCmd("psql") {
		if text, err := dbQuery(ctx, "postgresql", "SELECT datname, pg_database_size(datname) FROM pg_database WHERE NOT datistemplate"); err == nil {
			add("postgresql", text)
		}
	}
	return out
}

// webDiskTotal is the size of the disk holding the websites, for the share each one takes.
func webDiskTotal() int64 {
	var st syscall.Statfs_t
	if err := syscall.Statfs(siteDiskPath(spec.WebRoot), &st); err != nil {
		if err := syscall.Statfs("/", &st); err != nil {
			return 0
		}
	}
	return int64(st.Blocks) * st.Bsize
}
