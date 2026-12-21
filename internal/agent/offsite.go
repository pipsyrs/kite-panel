package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/kitepanel/kitepanel/internal/offsite"
	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
)

func offsiteClient(r *spec.RemoteStore) offsite.Store {
	if r.Type == spec.RemoteSFTP {
		return offsite.NewSFTP(sftpConfig(r))
	}
	return offsite.New(offsite.Config{Endpoint: r.Endpoint, Region: r.Region, Bucket: r.Bucket,
		AccessKey: r.AccessKey, SecretKey: r.SecretKey, PathStyle: r.PathStyle})
}

func sftpConfig(r *spec.RemoteStore) offsite.SFTPConfig {
	return offsite.SFTPConfig{Host: r.Host, User: r.User, Password: r.Password, PrivateKey: r.PrivateKey, HostKey: r.HostKey, Dir: r.Dir}
}

// uploadOffsite copies a finished backup to the bucket, encrypted when a passphrase is set,
// then keeps only the newest r.Keep copies of that backup name there.
func (e *Executor) uploadOffsite(ctx context.Context, r *spec.RemoteStore, kind, name, path string) error {
	if r == nil {
		return nil
	}
	file := filepath.Base(path)
	key := r.ObjectDir(kind, name) + file
	src := path
	if r.Passphrase != "" {
		key += offsite.EncryptedExt
		enc := path + offsite.EncryptedExt + ".part"
		e.Log("encrypt " + file + " (AES-256-GCM)")
		if !e.DryRun {
			if err := encryptFile(path, enc, r.Passphrase); err != nil {
				_ = os.Remove(enc)
				return fmt.Errorf("could not encrypt the backup: %w", err)
			}
			defer os.Remove(enc)
		}
		src = enc
	}
	e.Log(fmt.Sprintf("upload to %s/%s", r.Describe(), key))
	if e.DryRun {
		return nil
	}
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	start := time.Now()
	c := offsiteClient(r)
	if err := c.Put(ctx, key, f); err != nil {
		return err
	}
	e.Log(fmt.Sprintf("uploaded in %s", time.Since(start).Round(time.Second)))
	if r.Keep > 0 {
		e.pruneOffsite(ctx, c, r, kind, name)
	}
	return nil
}

func encryptFile(src, dst, pass string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if err := offsite.Encrypt(out, in, pass); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// pruneOffsite deletes the oldest copies; uploaded ("-up") files are never removed.
func (e *Executor) pruneOffsite(ctx context.Context, c offsite.Store, r *spec.RemoteStore, kind, name string) {
	objs, err := c.List(ctx, r.ObjectDir(kind, name))
	if err != nil {
		e.Log("could not list old off-site copies: " + err.Error())
		return
	}
	var mine []string
	for _, o := range objs {
		f := strings.TrimSuffix(strings.TrimPrefix(o.Key, r.ObjectDir(kind, name)), offsite.EncryptedExt)
		if spec.ValidBackupFile(f) && strings.HasPrefix(f, name+"_") && !spec.UploadedBackup(f) {
			mine = append(mine, o.Key)
		}
	}
	sort.Strings(mine) // names carry the time, so this is oldest first
	for len(mine) > r.Keep {
		if err := c.Delete(ctx, mine[0]); err != nil {
			e.Log("could not delete an old off-site copy: " + err.Error())
			return
		}
		e.Log("removed old off-site copy " + mine[0])
		mine = mine[1:]
	}
}

// offsiteErr marks a job whose backup was kept here although the upload failed.
func offsiteErr(err error) error {
	return fmt.Errorf("the backup was saved on this server, but the off-site copy failed: %w", err)
}

// OffsiteFetch downloads a backup from the bucket into the local backups, decrypting it,
// so the normal restore can use it. An existing local file is never overwritten.
func (e *Executor) OffsiteFetch(ctx context.Context, f spec.OffsiteFetch) (json.RawMessage, error) {
	if err := f.Validate(); err != nil {
		return nil, err
	}
	dir := filepath.Join(e.backupBase(), f.Kind, f.Name)
	final := filepath.Join(dir, f.File)
	if fileExists(final) {
		return nil, errors.New("this backup is already on the server")
	}
	c := offsiteClient(f.Remote)
	key := f.Remote.ObjectDir(f.Kind, f.Name) + f.File
	objs, err := c.List(ctx, key)
	if err != nil {
		return nil, err
	}
	enc := false
	found := false
	for _, o := range objs {
		if o.Key == key+offsite.EncryptedExt {
			found, enc = true, true
		} else if o.Key == key && !enc {
			found = true
		}
	}
	if !found {
		return nil, errors.New("this backup is not in the off-site storage")
	}
	if enc {
		key += offsite.EncryptedExt
		if f.Remote.Passphrase == "" {
			return nil, errors.New("this backup is encrypted: set the passphrase in the off-site storage settings")
		}
	}
	e.Log(fmt.Sprintf("download %s/%s", f.Remote.Describe(), key))
	if e.DryRun {
		return json.Marshal(map[string]any{"file": f.File})
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	_ = os.Chmod(e.backupBase(), 0o700)
	part := final + ".part"
	out, err := os.OpenFile(part, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	defer os.Remove(part)
	if enc {
		// Download to a temporary file first: decryption must see the whole file to check it.
		raw := part + ".enc"
		defer os.Remove(raw)
		rf, err := os.OpenFile(raw, os.O_CREATE|os.O_TRUNC|os.O_RDWR, 0o600)
		if err != nil {
			out.Close()
			return nil, err
		}
		err = c.Get(ctx, key, rf)
		if err == nil {
			_, err = rf.Seek(0, 0)
		}
		if err == nil {
			err = offsite.Decrypt(out, rf, f.Remote.Passphrase)
		}
		rf.Close()
		if err != nil {
			out.Close()
			return nil, err
		}
	} else if err := c.Get(ctx, key, out); err != nil {
		out.Close()
		return nil, err
	}
	if err := out.Close(); err != nil {
		return nil, err
	}
	if err := os.Rename(part, final); err != nil {
		return nil, err
	}
	fi, _ := os.Stat(final)
	e.Log(fmt.Sprintf("saved %s (%d bytes)", final, fi.Size()))
	return json.Marshal(map[string]any{"file": f.File, "size": fi.Size()})
}

// offsiteTest writes and deletes a small object, so a bad key or bucket shows at once. An SFTP
// server whose host key is not pinned yet answers with its key, for the user to trust.
func (r *RPC) offsiteTest(ctx context.Context, req protocol.Request) (any, error) {
	var rs spec.RemoteStore
	if err := params(req, &rs); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 13*time.Second) // the panel waits 15s for an answer
	defer cancel()
	if rs.Type == spec.RemoteSFTP && rs.HostKey == "" {
		probe := rs
		probe.HostKey = "SHA256:" + strings.Repeat("A", 43) // only to check the other fields
		if err := probe.Validate(); err != nil {
			return nil, userErr(err.Error())
		}
		if r.DryRun {
			return map[string]any{"host_key": "SHA256:" + strings.Repeat("0", 43)}, nil
		}
		fp, err := offsite.NewSFTP(sftpConfig(&rs)).HostKeyOf(ctx)
		if err != nil {
			return nil, userErr(err.Error())
		}
		return map[string]any{"host_key": fp}, nil
	}
	if err := rs.Validate(); err != nil {
		return nil, userErr(err.Error())
	}
	if r.DryRun {
		return map[string]bool{"ok": true}, nil
	}
	tmp, err := os.CreateTemp("", "kp-offsite-")
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	tmp.WriteString("KitePanel connection test " + time.Now().UTC().Format(time.RFC3339) + "\n")
	c := offsiteClient(&rs)
	key := rs.Root() + spec.OffsiteTestKey
	if err := c.Put(ctx, key, tmp); err != nil {
		return nil, userErr(err.Error())
	}
	if err := c.Delete(ctx, key); err != nil {
		return nil, userErr("upload works, but deleting failed (old copies cannot be removed): " + err.Error())
	}
	return map[string]bool{"ok": true}, nil
}

// offsiteList returns the backups in the bucket, grouped like the local list.
func (r *RPC) offsiteList(ctx context.Context, req protocol.Request) (any, error) {
	var rs spec.RemoteStore
	if err := params(req, &rs); err != nil {
		return nil, err
	}
	if err := rs.Validate(); err != nil {
		return nil, userErr(err.Error())
	}
	type item struct {
		Kind      string `json:"kind"`
		Name      string `json:"name"`
		File      string `json:"file"`
		Size      int64  `json:"size"`
		Time      int64  `json:"time"`
		Encrypted bool   `json:"encrypted"`
	}
	out := []item{}
	if r.DryRun {
		return out, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 13*time.Second)
	defer cancel()
	base := rs.Root()
	objs, err := offsiteClient(&rs).List(ctx, base)
	if err != nil {
		return nil, userErr(err.Error())
	}
	for _, o := range objs {
		parts := strings.Split(strings.TrimPrefix(o.Key, base), "/")
		if len(parts) != 3 {
			continue
		}
		f := strings.TrimSuffix(parts[2], offsite.EncryptedExt)
		fe := spec.OffsiteFetch{Remote: &rs, Kind: parts[0], Name: parts[1], File: f}
		if fe.Validate() != nil {
			continue
		}
		out = append(out, item{Kind: parts[0], Name: parts[1], File: f, Size: o.Size, Time: o.Modified, Encrypted: f != parts[2]})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Time > out[j].Time })
	return out, nil
}
