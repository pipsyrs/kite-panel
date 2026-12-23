package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"regexp"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// The quarantine: suspicious files are moved into a folder only root can read, and can be put back.
// Website users control the folders these files are in, so everything works on open handles and
// never follows a link.

type quarantineMeta struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
	UID    int    `json:"uid"`
	GID    int    `json:"gid"`
	Mode   uint32 `json:"mode"`
	MTime  int64  `json:"mtime"`
	At     int64  `json:"at"`
}

type quarantineBox struct{ dir string }

var (
	quarantineIDRe = regexp.MustCompile(`^[0-9a-f-]{36}$`)
	quarantineRoot = "/var/lib/kite-agent/quarantine"
)

// Moving these away breaks the server or the panel; they are reported only.
var quarantineKeep = []string{"/boot/", "/opt/kitepanel/", "/var/lib/kitepanel/", "/var/lib/kite-agent/", "/var/lib/docker/", "/var/lib/containerd/", "/var/lib/dpkg/", "/snap/", "/proc/", "/sys/", "/dev/pts/"}

func quarantinable(p string) error {
	if !path.IsAbs(p) || path.Clean(p) != p || strings.ContainsRune(p, 0) {
		return errors.New("invalid path")
	}
	for _, d := range quarantineKeep {
		if strings.HasPrefix(p, d) {
			return errors.New("files in " + strings.TrimSuffix(d, "/") + " cannot be quarantined")
		}
	}
	switch p {
	case "/etc/passwd", "/etc/shadow", "/etc/group", "/etc/gshadow", "/etc/sudoers", "/etc/fstab", "/etc/crontab":
		return errors.New("this system file cannot be quarantined; edit it instead")
	}
	return nil
}

// openParent opens the folder of p without following any link on the way.
func openParent(p string) (int, error) {
	fd, err := unix.Openat2(unix.AT_FDCWD, path.Dir(p), &unix.OpenHow{Flags: unix.O_DIRECTORY | unix.O_RDONLY | unix.O_CLOEXEC, Resolve: unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_MAGICLINKS})
	if err != nil {
		return -1, fmt.Errorf("open folder: %w", err)
	}
	return fd, nil
}

func (q quarantineBox) file(id string) string { return q.dir + "/" + id }

// add moves the file into the quarantine if its content is still what the scan saw.
func (q quarantineBox) add(id, p, sum string) error {
	if !quarantineIDRe.MatchString(id) {
		return errors.New("invalid id")
	}
	if err := quarantinable(p); err != nil {
		return err
	}
	dir, err := openParent(p)
	if err != nil {
		return err
	}
	defer unix.Close(dir)
	fd, err := unix.Openat(dir, path.Base(p), unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		if errors.Is(err, unix.ENOENT) {
			return errFileGone
		}
		return err
	}
	src := os.NewFile(uintptr(fd), p)
	defer src.Close()
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		return errors.New("not a regular file")
	}
	if err := os.MkdirAll(q.dir, 0o700); err != nil {
		return err
	}
	dst, err := os.OpenFile(q.file(id), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	fail := func(err error) error {
		dst.Close()
		_ = os.Remove(q.file(id))
		_ = os.Remove(q.file(id) + ".json")
		return err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(dst, h), src)
	if err != nil {
		return fail(err)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != sum {
		return fail(errFileChanged)
	}
	if err := dst.Sync(); err != nil {
		return fail(err)
	}
	meta, _ := json.Marshal(quarantineMeta{Path: p, SHA256: sum, Size: n, UID: int(st.Uid), GID: int(st.Gid), Mode: st.Mode & 0o777, MTime: st.Mtim.Sec, At: time.Now().Unix()})
	if err := os.WriteFile(q.file(id)+".json", meta, 0o600); err != nil {
		return fail(err)
	}
	var now unix.Stat_t
	if err := unix.Fstatat(dir, path.Base(p), &now, unix.AT_SYMLINK_NOFOLLOW); err != nil || now.Ino != st.Ino || now.Dev != st.Dev {
		return fail(errFileChanged)
	}
	err = unix.Unlinkat(dir, path.Base(p), 0)
	if errors.Is(err, unix.EPERM) {
		// Malware likes to protect itself with "chattr +i" or "+a".
		if flags, ferr := unix.IoctlGetInt(fd, unix.FS_IOC_GETFLAGS); ferr == nil {
			_ = unix.IoctlSetPointerInt(fd, unix.FS_IOC_SETFLAGS, flags&^0x30) // FS_IMMUTABLE_FL | FS_APPEND_FL
			err = unix.Unlinkat(dir, path.Base(p), 0)
		}
	}
	if err != nil {
		return fail(err)
	}
	return dst.Close()
}

func (q quarantineBox) meta(id string) (m quarantineMeta, err error) {
	if !quarantineIDRe.MatchString(id) {
		return m, errors.New("invalid id")
	}
	raw, err := os.ReadFile(q.file(id) + ".json")
	if err != nil {
		return m, errFileGone
	}
	return m, json.Unmarshal(raw, &m)
}

// restore puts a file back where it was, never over another one.
func (q quarantineBox) restore(id string) error {
	m, err := q.meta(id)
	if err != nil {
		return err
	}
	if err := quarantinable(m.Path); err != nil {
		return err
	}
	src, err := os.Open(q.file(id))
	if err != nil {
		return errFileGone
	}
	defer src.Close()
	dir, err := openParent(m.Path)
	if err != nil {
		return err
	}
	defer unix.Close(dir)
	name := path.Base(m.Path)
	fd, err := unix.Openat(dir, name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if errors.Is(err, unix.EEXIST) {
		return errors.New("there is a file at the old place again")
	}
	if err != nil {
		return err
	}
	dst := os.NewFile(uintptr(fd), m.Path)
	_, err = io.Copy(dst, src)
	if err == nil {
		err = dst.Chown(m.UID, m.GID)
	}
	if err == nil {
		err = dst.Chmod(os.FileMode(m.Mode & 0o777)) // never setuid again
	}
	if err == nil {
		t := unix.NsecToTimeval(m.MTime * int64(time.Second))
		_ = unix.Futimes(fd, []unix.Timeval{t, t})
	}
	if cerr := dst.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = unix.Unlinkat(dir, name, 0)
		return err
	}
	return q.remove(id)
}

func (q quarantineBox) remove(id string) error {
	if _, err := q.meta(id); err != nil {
		return err
	}
	if err := os.Remove(q.file(id)); err != nil && !errors.Is(err, syscall.ENOENT) {
		return err
	}
	return os.Remove(q.file(id) + ".json")
}

var (
	errFileGone    = errors.New("the file no longer exists")
	errFileChanged = errors.New("the file changed since the scan; scan again")
)
