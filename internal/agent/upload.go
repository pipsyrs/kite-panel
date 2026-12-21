package agent

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
)

// Uploads arrive in chunks into BackupRoot/.upload/<id>.part (root only). When the last
// chunk is in, the content (not the name) decides the type, and the file is moved to
// BackupRoot/<kind>/<name>/<name>_<time>-up.<ext>, where it is listed and restored like
// any backup.

type uploadReq struct {
	Kind   string `json:"kind"`   // site | database | full
	Name   string `json:"name"`   // backup folder: domain, <engine>-<db> or "server"
	Engine string `json:"engine"` // database only
	ID     string `json:"id"`     // random, chosen by the browser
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
	switch q.Kind {
	case "site":
		if !spec.ValidDomain(q.Name) {
			return userErr("invalid website")
		}
	case "database":
		name, ok := strings.CutPrefix(q.Name, q.Engine+"-")
		d := spec.Database{Engine: q.Engine, Name: name, User: "upload"}
		if !ok || d.Validate(false) != nil {
			return userErr("invalid database")
		}
	case "full":
		if q.Name != spec.FullBackupName {
			return userErr("invalid upload")
		}
	case spec.PleskBackupName:
		if q.Name != spec.PleskBackupName {
			return userErr("invalid upload")
		}
	default:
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
	ext, err := detectBackup(part, q.Kind, q.Engine)
	if err != nil {
		_ = os.Remove(part)
		return nil, err
	}
	dest := filepath.Join(base, q.Kind, q.Name)
	if err := os.MkdirAll(dest, 0o700); err != nil {
		return nil, err
	}
	for t := time.Now(); ; t = t.Add(time.Second) {
		name := q.Name + "_" + t.Format("20060102-150405") + "-up" + ext
		p := filepath.Join(dest, name)
		if _, err := os.Lstat(p); err == nil {
			continue
		}
		if err := os.Rename(part, p); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "file": name}, nil
	}
}

// detectBackup reads the file's first bytes and returns the extension it is stored with.
func detectBackup(p, kind, engine string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	head := make([]byte, 512)
	n, _ := io.ReadFull(f, head)
	head = head[:n]
	isGzip := bytes.HasPrefix(head, []byte{0x1f, 0x8b})
	switch kind {
	case "site":
		switch {
		case bytes.HasPrefix(head, []byte("PK\x03\x04")) || bytes.HasPrefix(head, []byte("PK\x05\x06")):
			return ".zip", nil
		case isGzip && gzipTar(p):
			return ".tar.gz", nil
		}
		return "", userErr("a website backup must be a .tar.gz or .zip archive")
	case "database":
		switch {
		case engine == "postgresql" && bytes.HasPrefix(head, []byte("PGDMP")):
			return ".dump", nil
		case isGzip:
			return ".sql.gz", nil
		case n > 0 && !bytes.Contains(head, []byte{0}):
			return ".sql", nil
		}
		return "", userErr("a database backup must be a .sql, .sql.gz or PostgreSQL .dump file")
	case "full":
		r, c, err := openFull(p)
		if err == nil {
			defer c.Close()
			if h, err := tar.NewReader(r).Next(); err == nil && strings.TrimPrefix(h.Name, "./") == "manifest.json" {
				if isGzip {
					return ".tar.gz", nil
				}
				return ".tar", nil
			}
		}
		return "", userErr("this is not a KitePanel full server backup (server_*.tar.gz)")
	case spec.PleskBackupName:
		if isPleskBackup(p) {
			if isGzip {
				return ".tar.gz", nil
			}
			return ".tar", nil
		}
		return "", userErr("this is not a Plesk backup: download it from Plesk as one .tar file, without a password")
	}
	return "", userErr("invalid backup kind")
}

// gzipTar reports whether a gzip file holds a tar archive.
func gzipTar(p string) bool {
	f, err := os.Open(p)
	if err != nil {
		return false
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return false
	}
	_, err = tar.NewReader(gz).Next()
	return err == nil || errors.Is(err, io.EOF)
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
