package offsite

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// Store is where backups are copied to: an S3 bucket or a folder on an SFTP server. Keys are
// slash-separated paths below the store's root.
type Store interface {
	Put(ctx context.Context, key string, f *os.File) error
	List(ctx context.Context, prefix string) ([]Object, error)
	Get(ctx context.Context, key string, w io.Writer) error
	Delete(ctx context.Context, key string) error
}

var _ Store = (*Client)(nil)

// SFTPConfig is a folder on an SFTP server. The server's host key must be pinned: a backup
// sent to an impostor would hand it the data of every website.
type SFTPConfig struct {
	Host       string // host[:port], port 22 by default
	User       string
	Password   string
	PrivateKey string // PEM; tried before the password
	HostKey    string // SHA256:... as ssh-keygen -lf prints it
	Dir        string // folder backups go below (cleaned, not empty); relative to the login's home unless it starts with /
}

// ErrHostKey reports the server's key when it is not the pinned one (or none is pinned yet).
type ErrHostKey struct{ Fingerprint string }

func (e ErrHostKey) Error() string {
	return "the server's host key " + e.Fingerprint + " is not the trusted one"
}

type SFTPClient struct{ cfg SFTPConfig }

func NewSFTP(cfg SFTPConfig) *SFTPClient { return &SFTPClient{cfg: cfg} }

var _ Store = (*SFTPClient)(nil)

// Dial connects and logs in over SSH. The connection is closed when ctx ends, which also stops
// a transfer in progress; close ends it earlier.
func Dial(ctx context.Context, cfg SFTPConfig) (*ssh.Client, func(), error) {
	addr := cfg.Host
	if _, _, err := net.SplitHostPort(addr); err != nil {
		addr = net.JoinHostPort(addr, "22")
	}
	var auth []ssh.AuthMethod
	if cfg.PrivateKey != "" {
		signer, err := ssh.ParsePrivateKey([]byte(cfg.PrivateKey))
		if err != nil {
			return nil, nil, errors.New("the private key cannot be read (an OpenSSH or PEM key without a passphrase is needed)")
		}
		auth = append(auth, ssh.PublicKeys(signer))
	}
	if cfg.Password != "" {
		auth = append(auth, ssh.Password(cfg.Password))
	}
	conf := &ssh.ClientConfig{
		User: cfg.User,
		Auth: auth,
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			if fp := ssh.FingerprintSHA256(key); fp != cfg.HostKey {
				return ErrHostKey{fp}
			}
			return nil
		},
		Timeout: 20 * time.Second,
	}
	d := net.Dialer{Timeout: 20 * time.Second, Control: dialGuard}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		if errors.Is(err, errBlocked) {
			return nil, nil, errors.New("this address cannot be used: it is this server itself or an internal one")
		}
		return nil, nil, fmt.Errorf("could not connect to %s: %w", addr, err)
	}
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second)) // the handshake only
	sc, chans, reqs, err := ssh.NewClientConn(conn, addr, conf)
	if err != nil {
		conn.Close()
		var hk ErrHostKey
		if errors.As(err, &hk) {
			return nil, nil, hk
		}
		if strings.Contains(err.Error(), "unable to authenticate") {
			return nil, nil, errors.New("the server refused the user name, password or key")
		}
		return nil, nil, fmt.Errorf("SSH connection failed: %w", err)
	}
	_ = conn.SetDeadline(time.Time{})
	client := ssh.NewClient(sc, chans, reqs)
	stop := context.AfterFunc(ctx, func() { client.Close() })
	return client, func() { stop(); client.Close() }, nil
}

// session connects and starts SFTP; close ends both.
func (c *SFTPClient) session(ctx context.Context) (*sftp.Client, func(), error) {
	client, done, err := Dial(ctx, c.cfg)
	if err != nil {
		return nil, nil, err
	}
	s, err := sftp.NewClient(client, sftp.UseConcurrentWrites(true))
	if err != nil {
		done()
		return nil, nil, errors.New("the server does not offer SFTP")
	}
	return s, func() { s.Close(); done() }, nil
}

// HostKeyOf connects only far enough to read the server's host key.
func HostKeyOf(ctx context.Context, cfg SFTPConfig) (string, error) {
	cfg.HostKey = "-" // never matches: the handshake stops at the key
	_, _, err := Dial(ctx, cfg)
	var hk ErrHostKey
	if errors.As(err, &hk) {
		return hk.Fingerprint, nil
	}
	if err == nil {
		return "", errors.New("the server sent no host key")
	}
	return "", err
}

// remote is the server path of a key.
func (c *SFTPClient) remote(key string) string {
	return path.Join(c.cfg.Dir, key)
}

func (c *SFTPClient) Put(ctx context.Context, key string, f *os.File) error {
	s, done, err := c.session(ctx)
	if err != nil {
		return err
	}
	defer done()
	dst := c.remote(key)
	if err := s.MkdirAll(path.Dir(dst)); err != nil {
		return fmt.Errorf("could not create the folder %s: %w", path.Dir(dst), err)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	part := dst + ".part"
	w, err := s.OpenFile(part, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		return fmt.Errorf("could not write %s: %w", part, err)
	}
	if _, err := w.ReadFrom(f); err != nil {
		w.Close()
		_ = s.Remove(part)
		return ctxErr(ctx, fmt.Errorf("upload failed: %w", err))
	}
	if err := w.Close(); err != nil {
		_ = s.Remove(part)
		return fmt.Errorf("upload failed: %w", err)
	}
	// A finished name only once the whole file is there.
	if err := s.PosixRename(part, dst); err != nil {
		_ = s.Remove(dst)
		if err := s.Rename(part, dst); err != nil {
			_ = s.Remove(part)
			return fmt.Errorf("could not rename the upload: %w", err)
		}
	}
	return nil
}

// List returns the files whose key starts with prefix, walking the folders below it.
func (c *SFTPClient) List(ctx context.Context, prefix string) ([]Object, error) {
	s, done, err := c.session(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	base := c.cfg.Dir
	start := c.remote(prefix)
	if !strings.HasSuffix(prefix, "/") && prefix != "" {
		start = path.Dir(start) // a file name prefix: look in its folder
	}
	out := []Object{}
	w := s.Walk(start)
	for w.Step() {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err := w.Err(); err != nil {
			if errors.Is(err, fs.ErrNotExist) || errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, fmt.Errorf("could not list %s: %w", w.Path(), err)
		}
		fi := w.Stat()
		if !fi.Mode().IsRegular() || strings.HasSuffix(fi.Name(), ".part") {
			continue
		}
		key, ok := strings.CutPrefix(w.Path(), base+"/")
		if ok && strings.HasPrefix(key, prefix) {
			out = append(out, Object{Key: key, Size: fi.Size(), Modified: fi.ModTime().Unix()})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, nil
}

func (c *SFTPClient) Get(ctx context.Context, key string, w io.Writer) error {
	s, done, err := c.session(ctx)
	if err != nil {
		return err
	}
	defer done()
	f, err := s.Open(c.remote(key))
	if err != nil {
		return fmt.Errorf("could not open %s: %w", key, err)
	}
	defer f.Close()
	if _, err := f.WriteTo(w); err != nil {
		return ctxErr(ctx, fmt.Errorf("download failed: %w", err))
	}
	return nil
}

func (c *SFTPClient) Delete(ctx context.Context, key string) error {
	s, done, err := c.session(ctx)
	if err != nil {
		return err
	}
	defer done()
	if err := s.Remove(c.remote(key)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("could not delete %s: %w", key, err)
	}
	return nil
}

func ctxErr(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}
