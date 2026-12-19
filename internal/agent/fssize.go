package agent

import (
	"context"
	"io/fs"
	"os"
	"path"
	"sync"
	"syscall"
	"time"
)

// sizeBudget bounds one request; the panel waits 15 seconds for an answer.
const sizeBudget = 6 * time.Second

// sizeSlots bounds how many folders are counted at once, over all requests.
var sizeSlots = make(chan struct{}, 4)

type folderSize struct {
	Size    int64 `json:"size"`
	Partial bool  `json:"partial,omitempty"` // out of time: the folder is at least this large
}

// fsSizes adds up the folders directly inside a folder. Links are not followed. Folders there
// was no time for, and those without files on a disk (/proc, /sys), are left out.
func fsSizes(ctx context.Context, root *os.Root, q fsReq) (any, error) {
	p, err := rel(q.Path)
	if err != nil {
		return nil, err
	}
	d, err := root.Open(p)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	ents, err := d.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, sizeBudget)
	defer cancel()
	out := map[string]folderSize{}
	var mu sync.Mutex
	var wg sync.WaitGroup
loop:
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		select {
		case <-ctx.Done():
			break loop
		case sizeSlots <- struct{}{}:
		}
		wg.Go(func() {
			defer func() { <-sizeSlots }()
			if s, ok := countFolder(ctx, root, path.Join(p, e.Name())); ok {
				mu.Lock()
				out[e.Name()] = s
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	return map[string]any{"sizes": out}, nil
}

// countFolder adds up the files below p that are on the same disk as p.
func countFolder(ctx context.Context, root *os.Root, p string) (folderSize, bool) {
	var s folderSize
	if ctx.Err() != nil {
		return s, false
	}
	dev, ok := diskOf(root, p)
	if !ok {
		return s, false
	}
	linked := map[uint64]bool{} // a file with several names takes its space once
	_ = fs.WalkDir(root.FS(), p, func(_ string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			s.Partial = true
			return fs.SkipAll
		}
		if err != nil {
			return nil // unreadable or just deleted: count the rest
		}
		if !d.IsDir() && !d.Type().IsRegular() {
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
		if d.IsDir() {
			if st.Dev != dev {
				return fs.SkipDir
			}
			return nil
		}
		if st.Nlink > 1 {
			if linked[st.Ino] {
				return nil
			}
			linked[st.Ino] = true
		}
		s.Size += fi.Size()
		return nil
	})
	return s, true
}

// diskOf returns the device of folder p; ok is false for kernel folders, which have no blocks.
func diskOf(root *os.Root, p string) (dev uint64, ok bool) {
	f, err := root.Open(p)
	if err != nil {
		return 0, false
	}
	defer f.Close()
	var sfs syscall.Statfs_t
	if syscall.Fstatfs(int(f.Fd()), &sfs) != nil || sfs.Blocks == 0 {
		return 0, false
	}
	fi, err := f.Stat()
	if err != nil {
		return 0, false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return st.Dev, true
}
