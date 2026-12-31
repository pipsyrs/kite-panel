package agent

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
)

// Uploads arrive in chunks into BackupRoot/.upload/<id>.part (root only). When the last chunk
// is in, the content decides what kind of backup it is (identify.go), and the file is moved to
// BackupRoot/<kind>/<name>/<name>_<time>-up.<ext>, where it is listed and restored like any backup.

type uploadReq struct {
	Kind   string `json:"kind"` // "" for any backup, or plesk
	Name   string `json:"name"` // the file's own name: a hint for what it is a backup of
	ID     string `json:"id"`   // random, chosen by the browser
	Offset int64  `json:"offset"`
	Size   int64  `json:"size"` // whole file, checked against free space at the start
	Done   bool   `json:"done"`
	Data   string `json:"data"`
}

var uploadIDRe = regexp.MustCompile(`^[a-f0-9]{16,64}$`)

// uploadStale is how long an unfinished upload is kept.
const uploadStale = 24 * time.Hour

func (q uploadReq) validate() error {
	if !uploadIDRe.MatchString(q.ID) || q.Offset < 0 || q.Size < 0 {
		return userErr("invalid upload")
	}
	if q.Kind != "" && q.Kind != spec.PleskBackupName {
		return userErr("invalid backup kind")
	}
	return nil
}

func (r *RPC) backupUpload(_ context.Context, req protocol.Request) (any, error) {
	var q uploadReq
	if err := params(req, &q); err != nil {
		return nil, err
	}
	if err := q.validate(); err != nil {
		return nil, err
	}
	data, err := base64.StdEncoding.DecodeString(q.Data)
	if err != nil {
		return nil, userErr("invalid chunk")
	}
	base := backupBaseRPC(r.DryRun)
	dir := filepath.Join(base, ".upload")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	part := filepath.Join(dir, q.ID+".part")
	if q.Offset == 0 {
		cleanUploads(dir)
		if free, ok := freeBytes(base); ok && q.Size > 0 && free < uint64(q.Size)+256<<20 {
			return nil, userErr("not enough free disk space on the server for this file")
		}
	}
	flag := os.O_WRONLY
	if q.Offset == 0 {
		flag |= os.O_CREATE | os.O_TRUNC
	}
	f, err := os.OpenFile(part, flag|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, userErr("upload not found: start again")
	}
	if fi, err := f.Stat(); err != nil || fi.Size() != q.Offset {
		f.Close()
		return nil, userErr("upload out of order: start again")
	}
	if _, err := f.WriteAt(data, q.Offset); err != nil {
		f.Close()
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	if !q.Done {
		return map[string]any{"ok": true}, nil
	}
	found, err := identifyBackup(part, q.Name, q.Kind == spec.PleskBackupName)
	if err != nil {
		_ = os.Remove(part)
		return nil, err
	}
	dest := filepath.Join(base, found.kind, found.name)
	if err := os.MkdirAll(dest, 0o700); err != nil {
		return nil, err
	}
	for t := time.Now(); ; t = t.Add(time.Second) {
		name := found.name + "_" + t.Format("20060102-150405") + "-up" + found.ext
		p := filepath.Join(dest, name)
		if _, err := os.Lstat(p); err == nil {
			continue
		}
		if err := os.Rename(part, p); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "file": name, "kind": found.kind}, nil
	}
}

// cleanUploads removes unfinished uploads older than uploadStale.
func cleanUploads(dir string) {
	ents, _ := os.ReadDir(dir)
	for _, en := range ents {
		if fi, err := en.Info(); err == nil && strings.HasSuffix(en.Name(), ".part") && time.Since(fi.ModTime()) > uploadStale {
			_ = os.Remove(filepath.Join(dir, en.Name()))
		}
	}
}

func freeBytes(p string) (uint64, bool) {
	var st syscall.Statfs_t
	if syscall.Statfs(p, &st) != nil {
		return 0, false
	}
	return st.Bavail * uint64(st.Bsize), true
}
