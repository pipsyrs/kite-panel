package api

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
)

// Backup uploads come in chunks (as file manager uploads do): POST
// /api/backups/upload?name=&id=&offset=&size=&done=1 with the raw bytes. What the file is a backup
// of is found out from its content. Panel backups stay here, all others go to the agent. With
// kind=plesk only a Plesk backup is accepted.

var uploadIDRe = regexp.MustCompile(`^[a-f0-9]{16,64}$`)

func (s *Server) uploadBackup(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	kind, id := q.Get("kind"), q.Get("id")
	offset, err1 := strconv.ParseInt(q.Get("offset"), 10, 64)
	size, err2 := strconv.ParseInt(q.Get("size"), 10, 64)
	if !uploadIDRe.MatchString(id) || err1 != nil || err2 != nil || offset < 0 || size < 0 || offset > size {
		writeErr(w, 400, "invalid upload")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, uploadChunk))
	if err != nil {
		writeErr(w, 413, "chunk too large")
		return
	}
	done := q.Get("done") == "1"
	if kind == "" && (offset == 0 && isPanelArchive(body) || offset > 0 && s.panelUploadOpen(id)) {
		file, err := s.uploadPanelChunk(id, offset, size, done, body)
		if err != nil {
			writeErr(w, 422, err.Error())
			return
		}
		if done {
			s.audit(r, "backup.uploaded", "panel "+file)
		}
		writeJSON(w, 200, map[string]any{"ok": true, "file": file, "kind": "panel"})
		return
	}
	if kind != "" && kind != spec.PleskBackupName {
		writeErr(w, 422, "invalid backup kind")
		return
	}
	name := []rune(q.Get("name"))
	data, ok := s.fileCall(w, r, protocol.ReqBackupUpload, map[string]any{"kind": kind, "name": string(name[:min(len(name), 255)]), "id": id,
		"offset": offset, "size": size, "done": done, "data": base64.StdEncoding.EncodeToString(body)})
	if !ok {
		return
	}
	if done {
		var res struct {
			File string `json:"file"`
			Kind string `json:"kind"`
		}
		_ = json.Unmarshal(data, &res)
		s.audit(r, "backup.uploaded", res.Kind+" "+res.File)
	}
	writeRaw(w, data)
}

// isPanelArchive reports whether the first bytes of a file are those of a panel backup.
func isPanelArchive(head []byte) bool {
	gz, err := gzip.NewReader(bytes.NewReader(head))
	if err != nil {
		return false
	}
	h, err := tar.NewReader(gz).Next()
	return err == nil && (h.Name == "kitepanel.db" || h.Name == "secret.key")
}

func (s *Server) panelUploadDir() string { return filepath.Join(s.panelBackupDir(), ".upload") }

// panelUploadOpen reports whether an upload was found to be a panel backup at its first chunk.
func (s *Server) panelUploadOpen(id string) bool {
	_, err := os.Lstat(filepath.Join(s.panelUploadDir(), id+".part"))
	return err == nil
}

// uploadPanelChunk writes a panel backup upload into <data>/backups. The finished file must
// hold exactly the panel database and key, like the archives the panel makes.
func (s *Server) uploadPanelChunk(id string, offset, size int64, done bool, data []byte) (string, error) {
	dir := s.panelUploadDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	part := filepath.Join(dir, id+".part")
	flag := os.O_WRONLY
	if offset == 0 {
		cleanStaleUploads(dir)
		var st syscall.Statfs_t
		if syscall.Statfs(dir, &st) == nil && uint64(size)+64<<20 > st.Bavail*uint64(st.Bsize) {
			return "", errors.New("not enough free disk space for this file")
		}
		flag |= os.O_CREATE | os.O_TRUNC
	}
	f, err := os.OpenFile(part, flag, 0o600)
	if err != nil {
		return "", errors.New("upload not found: start again")
	}
	if fi, err := f.Stat(); err != nil || fi.Size() != offset {
		f.Close()
		return "", errors.New("upload out of order: start again")
	}
	_, err = f.WriteAt(data, offset)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil || !done {
		return "", err
	}
	if err := checkPanelArchive(part); err != nil {
		_ = os.Remove(part)
		return "", err
	}
	for t := time.Now(); ; t = t.Add(time.Second) {
		name := "panel_" + t.Format("20060102-150405") + "-up.tar.gz"
		dst := filepath.Join(s.panelBackupDir(), name)
		if _, err := os.Lstat(dst); err == nil {
			continue
		}
		return name, os.Rename(part, dst)
	}
}

// checkPanelArchive accepts a gzip tar with only kitepanel.db and secret.key.
func checkPanelArchive(p string) error {
	bad := errors.New("this is not a KitePanel panel backup (panel_*.tar.gz)")
	f, err := os.Open(p)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return bad
	}
	tr := tar.NewReader(gz)
	seen := map[string]bool{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil || h.Typeflag != tar.TypeReg || (h.Name != "kitepanel.db" && h.Name != "secret.key") || seen[h.Name] {
			return bad
		}
		seen[h.Name] = true
	}
	if !seen["kitepanel.db"] || !seen["secret.key"] {
		return bad
	}
	return nil
}

func cleanStaleUploads(dir string) {
	ents, _ := os.ReadDir(dir)
	for _, en := range ents {
		if fi, err := en.Info(); err == nil && strings.HasSuffix(en.Name(), ".part") && time.Since(fi.ModTime()) > 24*time.Hour {
			_ = os.Remove(filepath.Join(dir, en.Name()))
		}
	}
}
