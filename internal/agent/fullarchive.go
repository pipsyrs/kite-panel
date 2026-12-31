package agent

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"

	"github.com/kitepanel/kitepanel/internal/spec"
)

// packFull writes the staged parts as one .tar.gz, or a plain .tar. The parts are compressed
// already, so the outer gzip only stores them: compressing twice costs time and saves nothing.
func (e *Executor) packFull(ctx context.Context, stage, dst string, names []string, zip bool) error {
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	var out io.Writer = f
	done := func() error { return nil }
	if zip {
		gz, err := gzip.NewWriterLevel(f, gzip.NoCompression)
		if err != nil {
			return err
		}
		out, done = gz, gz.Close
	}
	// The manifest goes first so a restore can plan before reading the big parts.
	args := append([]string{"--create", "--file", "-", "-C", stage}, names...)
	e.Log("$ tar " + strings.Join(args, " ") + " > " + dst)
	c := groupCommand(ctx, "tar", args...)
	var stderr bytes.Buffer
	c.Stdout, c.Stderr = out, &stderr
	if err := c.Run(); err != nil {
		e.logOutput(stderr.String())
		return errors.New("could not write the backup archive")
	}
	if err := done(); err != nil {
		return err
	}
	return f.Sync()
}

// openFull opens a full backup: .tar.gz, or the plain .tar of versions before 0.31.
func openFull(p string) (io.Reader, io.Closer, error) {
	fi, err := os.Lstat(p)
	if err != nil || !fi.Mode().IsRegular() {
		return nil, nil, errors.New("backup file not found")
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, nil, err
	}
	br := bufio.NewReaderSize(f, 1<<20)
	if head, _ := br.Peek(2); !bytes.Equal(head, []byte{0x1f, 0x8b}) {
		return br, f, nil
	}
	gz, err := gzip.NewReader(br)
	if err != nil {
		f.Close()
		return nil, nil, errFullDamaged
	}
	return gz, f, nil
}

var (
	errFullDamaged = errors.New("the backup archive is damaged")
	errNotFull     = errors.New("this is not a KitePanel full backup")
)

// fullMembers are the files the manifest promises.
func (m *fullManifest) fullMembers() []string {
	var out []string
	if len(m.Configs) > 0 {
		out = append(out, "config.tar.gz")
	}
	if m.Cert {
		out = append(out, certMember)
	}
	if m.Panel != "" {
		out = append(out, m.Panel)
	}
	if m.Mail != nil {
		out = append(out, mailMember)
	}
	for _, d := range m.Databases {
		b := spec.BackupJob{Kind: "database", Engine: d.Engine, DBName: d.Name}
		out = append(out, "databases/"+b.Name()+backupExt(b))
	}
	for _, s := range m.Sites {
		out = append(out, "sites/"+s.Domain+".tar.gz")
	}
	for _, c := range m.Compose {
		for _, v := range c.Volumes {
			out = append(out, volumeMember(v.Name))
		}
	}
	return out
}

// peekFull reads only the manifest, which comes first.
func peekFull(p string) *fullManifest {
	r, closer, err := openFull(p)
	if err != nil {
		return nil
	}
	defer closer.Close()
	tr, m := tar.NewReader(r), &fullManifest{}
	if h, err := tr.Next(); err != nil || path.Clean(h.Name) != "manifest.json" || json.NewDecoder(io.LimitReader(tr, 32<<20)).Decode(m) != nil {
		return nil
	}
	return m
}

// checkFull reads a whole full backup, every checksum included, and compares it with its
// manifest. A backup is only kept, and only restored, when this passes.
func (e *Executor) checkFull(ctx context.Context, p string) (*fullManifest, error) {
	r, closer, err := openFull(p)
	if err != nil {
		return nil, err
	}
	defer closer.Close()
	if fi, err := os.Stat(p); err == nil { // the outer gzip only stores, so the sizes match
		r = &stepReader{e: e, ctx: ctx, r: r, size: fi.Size()}
	}
	tr := tar.NewReader(r)
	var m *fullManifest
	seen := map[string]bool{}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, errFullDamaged
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		name := path.Clean(strings.TrimPrefix(h.Name, "./"))
		if m == nil {
			m = &fullManifest{}
			if name != "manifest.json" || json.NewDecoder(io.LimitReader(tr, 32<<20)).Decode(m) != nil || m.Format != fullFormat {
				return nil, errNotFull
			}
			continue
		}
		seen[name] = true
		var body io.Reader = tr
		if strings.HasSuffix(name, ".gz") && !e.DryRun {
			if body, err = gzip.NewReader(tr); err != nil {
				return nil, fmt.Errorf("the backup is damaged: %s", name)
			}
		}
		if _, err := io.Copy(io.Discard, body); err != nil {
			return nil, fmt.Errorf("the backup is damaged: %s", name)
		}
	}
	if _, err := io.Copy(io.Discard, r); err != nil { // the checksum of the whole file comes last
		return nil, errFullDamaged
	}
	if m == nil {
		return nil, errNotFull
	}
	for _, want := range m.fullMembers() {
		if !seen[want] {
			return nil, fmt.Errorf("the backup is incomplete: %s is missing", want)
		}
	}
	return m, nil
}
