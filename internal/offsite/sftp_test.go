package offsite

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// sftpServer serves root over SFTP on a loopback port, for user "kp" with password "secret".
func sftpServer(t *testing.T, root string) (addr, fingerprint string) {
	t.Helper()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	conf := &ssh.ServerConfig{PasswordCallback: func(c ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
		if c.User() == "kp" && string(pw) == "secret" {
			return nil, nil
		}
		return nil, errors.New("denied")
	}}
	conf.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				_, chans, reqs, err := ssh.NewServerConn(nc, conf)
				if err != nil {
					return
				}
				go ssh.DiscardRequests(reqs)
				for nch := range chans {
					ch, in, err := nch.Accept()
					if err != nil {
						continue
					}
					go func() {
						for req := range in {
							_ = req.Reply(req.Type == "subsystem" && string(req.Payload[4:]) == "sftp", nil)
						}
					}()
					srv, err := sftp.NewServer(ch, sftp.WithServerWorkingDirectory(root))
					if err == nil {
						_ = srv.Serve()
					}
					ch.Close()
				}
			}()
		}
	}()
	return ln.Addr().String(), ssh.FingerprintSHA256(signer.PublicKey())
}

func TestSFTPStore(t *testing.T) {
	AllowPrivate = true
	defer func() { AllowPrivate = false }()
	root := t.TempDir()
	addr, fp := sftpServer(t, root)
	ctx := context.Background()

	got, err := NewSFTP(SFTPConfig{Host: addr, User: "kp", Password: "secret", Dir: "backups"}).HostKeyOf(ctx)
	if err != nil || got != fp {
		t.Fatalf("host key: %q %v, want %q", got, err, fp)
	}
	// An unpinned or different key is refused before logging in.
	_, err = NewSFTP(SFTPConfig{Host: addr, User: "kp", Password: "secret", HostKey: "SHA256:" + string(bytes.Repeat([]byte("A"), 43)), Dir: "backups"}).List(ctx, "")
	var hk ErrHostKey
	if !errors.As(err, &hk) || hk.Fingerprint != fp {
		t.Fatalf("wrong host key accepted: %v", err)
	}
	if _, err := NewSFTP(SFTPConfig{Host: addr, User: "kp", Password: "nope", HostKey: fp, Dir: "backups"}).List(ctx, ""); err == nil {
		t.Fatal("wrong password accepted")
	}

	c := NewSFTP(SFTPConfig{Host: addr, User: "kp", Password: "secret", HostKey: fp, Dir: "backups"})
	src := filepath.Join(t.TempDir(), "b.tar.gz")
	body := bytes.Repeat([]byte("kitepanel"), 50000)
	if err := os.WriteFile(src, body, 0o600); err != nil {
		t.Fatal(err)
	}
	f, _ := os.Open(src)
	defer f.Close()
	key := "site/example.com/example.com_20261201-010203.tar.gz"
	if err := c.Put(ctx, key, f); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(root, "backups", key)); err != nil || !bytes.Equal(b, body) {
		t.Fatalf("uploaded file differs: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "backups", key+".part")); err == nil {
		t.Fatal("the partial upload was left behind")
	}
	objs, err := c.List(ctx, "site/example.com/")
	if err != nil || len(objs) != 1 || objs[0].Key != key || objs[0].Size != int64(len(body)) {
		t.Fatalf("list: %+v %v", objs, err)
	}
	if all, err := c.List(ctx, ""); err != nil || len(all) != 1 {
		t.Fatalf("list all: %+v %v", all, err)
	}
	if one, err := c.List(ctx, key); err != nil || len(one) != 1 {
		t.Fatalf("list one file: %+v %v", one, err)
	}
	var out bytes.Buffer
	if err := c.Get(ctx, key, &out); err != nil || !bytes.Equal(out.Bytes(), body) {
		t.Fatalf("get: %v", err)
	}
	if err := c.Delete(ctx, key); err != nil {
		t.Fatal(err)
	}
	if objs, _ := c.List(ctx, ""); len(objs) != 0 {
		t.Fatalf("still listed after delete: %+v", objs)
	}
	if err := c.Get(ctx, key, io.Discard); err == nil {
		t.Fatal("deleted file still downloads")
	}
}

func TestSFTPRefusesLoopback(t *testing.T) {
	_, err := NewSFTP(SFTPConfig{Host: "127.0.0.1:22", User: "kp", Password: "x", HostKey: "x", Dir: "b"}).List(context.Background(), "")
	if err == nil || err.Error() != "this address cannot be used for backups" {
		t.Fatalf("loopback reached: %v", err)
	}
}
