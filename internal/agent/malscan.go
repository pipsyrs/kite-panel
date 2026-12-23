package agent

import (
	"bufio"
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash/fnv"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/user"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// The malware scanner. It runs as a separate process of low priority ("kite-agent malware-scan"),
// reads every file on the server's own disks and reports what looks bad. It never changes a file.

type ScanFinding struct {
	Kind    string `json:"kind"` // file | process | system
	Path    string `json:"path"`
	Rule    string `json:"rule"`
	Name    string `json:"name"`
	Level   string `json:"level"` // high | medium
	Detail  string `json:"detail,omitempty"`
	SHA256  string `json:"sha256,omitempty"`
	Size    int64  `json:"size,omitempty"`
	MTime   int64  `json:"mtime,omitempty"`
	Owner   string `json:"owner,omitempty"`
	Movable bool   `json:"movable"` // can go to the quarantine
}

type scanOptions struct {
	Root     string   `json:"root"`            // "/"; tests use a folder
	Paths    []string `json:"paths,omitempty"` // only these folders; empty = everything
	WebRoots []string `json:"web_roots"`
	Skip     []string `json:"skip"`
	Cache    string   `json:"cache"`
	Full     bool     `json:"full"` // read unchanged files again too
	Clam     bool     `json:"clam"`
}

type ScanProgress struct {
	Files    int64  `json:"files"`   // seen
	Checked  int64  `json:"checked"` // read; the others did not change since the last scan
	Bytes    int64  `json:"bytes"`
	Dir      string `json:"dir,omitempty"`
	Step     string `json:"step"` // files | clamav
	Findings int    `json:"findings"`
	Clam     string `json:"clam,omitempty"` // "" not used, ok, or why it could not run
}

// scanMsg is one line the scanner prints.
type scanMsg struct {
	Finding  *ScanFinding  `json:"finding,omitempty"`
	Progress *ScanProgress `json:"progress,omitempty"`
	Done     bool          `json:"done,omitempty"`
}

const (
	maxScanFindings = 2000
	maxScriptSize   = 8 << 20
	maxELFSize      = 64 << 20
	maxClamFile     = 100 << 20
)

// diskTypes are file systems on the server's own disks. Everything else (network shares, kernel
// file systems, container layers mounted a second time) is left out.
var diskTypes = map[string]bool{"ext2": true, "ext3": true, "ext4": true, "xfs": true, "btrfs": true, "zfs": true, "f2fs": true, "jfs": true, "reiserfs": true, "bcachefs": true, "tmpfs": true, "vfat": true}

type scanner struct {
	opt      scanOptions
	out      *json.Encoder
	p        ScanProgress
	last     time.Time
	buf      []byte
	skipDirs map[string]bool
	owners   map[uint32]string
	packages map[string][16]byte // path -> md5 from the package manager
	merged   bool                // /bin is a link to /usr/bin
	old, now map[uint64]struct{}
	clam     *bufio.Writer
}

// RunMalwareScan is the scanner process: options on in, one JSON message per line on out.
func RunMalwareScan(ctx context.Context, in io.Reader, out io.Writer) error {
	var opt scanOptions
	if err := json.NewDecoder(in).Decode(&opt); err != nil {
		return err
	}
	s := &scanner{opt: opt, out: json.NewEncoder(out), buf: make([]byte, 0, 1<<20), skipDirs: map[string]bool{},
		owners: map[uint32]string{}, now: map[uint64]struct{}{}}
	s.p.Step = "files"
	return s.run(ctx)
}

func (s *scanner) run(ctx context.Context) error {
	root := s.opt.Root == "/"
	for _, d := range s.opt.Skip {
		s.skipDirs[d] = true
	}
	if root {
		for _, d := range []string{"/proc", "/sys", "/dev/pts", "/dev/mqueue", "/var/lib/clamav", "/lost+found"} {
			s.skipDirs[d] = true
		}
		for _, d := range foreignMounts() {
			s.skipDirs[d] = true
		}
	}
	s.packages, s.merged = packageSums(s.opt.Root)
	if !s.opt.Full {
		s.old = readScanCache(s.opt.Cache, s.cacheID())
	}
	var list string
	if s.opt.Clam {
		f, err := os.CreateTemp(filepath.Dir(s.opt.Cache), "clam-*.list")
		if err == nil {
			list = f.Name()
			defer os.Remove(list)
			defer f.Close()
			s.clam = bufio.NewWriter(f)
		}
	}
	if root {
		s.processes()
	}
	s.system()
	walk := func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return nil // gone meanwhile
		}
		if d.IsDir() {
			if s.skipDirs[p] || (d.Name() == "merged" && strings.HasPrefix(p, "/var/lib/docker/overlay2/")) {
				return fs.SkipDir
			}
			s.progress(p)
			return nil
		}
		if d.Type().IsRegular() {
			s.file(p, d)
		}
		return nil
	}
	var err error
	if len(s.opt.Paths) == 0 {
		err = filepath.WalkDir(s.opt.Root, walk)
	}
	for _, p := range s.opt.Paths {
		if err == nil {
			err = filepath.WalkDir(path.Join(s.opt.Root, p), walk)
		}
	}
	if err == nil && s.clam != nil {
		_ = s.clam.Flush()
		err = s.clamav(ctx, list)
	}
	// Stopped: keep what was read, unless ClamAV has not seen it yet.
	if err == nil || !s.opt.Clam {
		if err != nil || len(s.opt.Paths) > 0 {
			for k := range s.old {
				s.now[k] = struct{}{}
			}
		}
		writeScanCache(s.opt.Cache, s.cacheID(), s.now)
	}
	if err != nil {
		return err
	}
	s.p.Dir = ""
	s.send(scanMsg{Progress: &s.p, Done: true})
	return nil
}

func (s *scanner) send(m scanMsg) { _ = s.out.Encode(m) }

func (s *scanner) progress(dir string) {
	if time.Since(s.last) < time.Second {
		return
	}
	s.last = time.Now()
	s.p.Dir = strings.ToValidUTF8(dir, "?")
	s.send(scanMsg{Progress: &s.p})
}

func (s *scanner) found(f ScanFinding) {
	if s.p.Findings >= maxScanFindings {
		return
	}
	s.p.Findings++
	f.Path, f.Detail = strings.ToValidUTF8(f.Path, "?"), strings.ToValidUTF8(f.Detail, "?")
	s.send(scanMsg{Finding: &f})
}

func (s *scanner) owner(uid uint32) string {
	n, ok := s.owners[uid]
	if !ok {
		n = strconv.Itoa(int(uid))
		if u, err := user.LookupId(n); err == nil {
			n = u.Username
		}
		s.owners[uid] = n
	}
	return n
}

func (s *scanner) web(p string) bool {
	return slices.ContainsFunc(s.opt.WebRoots, func(r string) bool { return strings.HasPrefix(p, r+"/") })
}

// rel is the path as it would be on a real server, for the rules about places.
func (s *scanner) rel(p string) string {
	if s.opt.Root == "/" {
		return p
	}
	return strings.TrimPrefix(p, s.opt.Root)
}

func (s *scanner) file(p string, d fs.DirEntry) {
	fi, err := d.Info()
	if err != nil {
		return
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return
	}
	s.p.Files++
	key := scanKey(p, st)
	if _, ok := s.old[key]; ok {
		s.now[key] = struct{}{}
		return
	}
	if fi.Size() == 0 {
		return
	}
	f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|unix.O_NOATIME, 0)
	if errors.Is(err, syscall.EPERM) { // O_NOATIME is for the owner and root
		f, err = os.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	}
	if err != nil {
		return
	}
	defer f.Close()
	s.p.Checked++
	s.progress(path.Dir(p))
	hit, trusted := s.inspect(f, s.rel(p), fi)
	if hit != nil {
		sum := ""
		if fi.Size() <= maxClamFile {
			h := sha256.New()
			if _, err := f.Seek(0, io.SeekStart); err == nil {
				if _, err := io.Copy(h, f); err == nil {
					sum = hex.EncodeToString(h.Sum(nil))
				}
			}
		}
		_, packaged := s.packages[s.pkgPath(s.rel(p))]
		s.found(ScanFinding{Kind: "file", Path: p, Rule: hit.id, Name: hit.name, Level: hit.level, Detail: hit.detail, SHA256: sum, Size: fi.Size(),
			MTime: fi.ModTime().Unix(), Owner: s.owner(st.Uid), Movable: sum != "" && !packaged && quarantinable(p) == nil})
		return // looked at again next time
	}
	s.now[key] = struct{}{}
	if s.clam != nil && !trusted && fi.Size() <= maxClamFile && !strings.Contains(p, "\n") {
		_, _ = s.clam.WriteString(p + "\n")
	}
}

// read returns up to limit bytes of the file; the buffer is reused.
func (s *scanner) read(f *os.File, limit int64) []byte {
	b := bytes.NewBuffer(s.buf[:0])
	n, _ := io.Copy(b, io.LimitReader(f, limit))
	s.p.Bytes += n
	if b.Cap() > cap(s.buf) {
		s.buf = b.Bytes()[:0]
	}
	return b.Bytes()
}

// inspect applies the rules that fit the file. trusted: exactly the file its package installed.
func (s *scanner) inspect(f *os.File, p string, fi fs.FileInfo) (hit *malHit, trusted bool) {
	want, packaged := s.packages[s.pkgPath(p)]
	if packaged {
		h := md5.New()
		n, err := io.Copy(h, f)
		s.p.Bytes += n
		if err == nil && [16]byte(h.Sum(nil)) == want {
			return nil, true
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return nil, false
		}
	}
	head := make([]byte, 512)
	n, _ := io.ReadFull(f, head)
	head = head[:n]
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, false
	}
	if n < 200 && bytes.HasPrefix(head, eicar) {
		return &malHit{"eicar", "EICAR test file (harmless)", "high", ""}, false
	}
	if bytes.HasPrefix(head, []byte("\x7fELF")) {
		if hit := checkELF(p, s.read(f, maxELFSize)); hit != nil {
			return hit, false
		}
		if packaged && !s.packageChanged(p, want) {
			return &malHit{"changed-program", "System program differs from its package", "high", ""}, false
		}
		if fi.Mode()&fs.ModeSetuid != 0 && !packaged && !strings.HasPrefix(p, "/var/lib/docker/") && !strings.HasPrefix(p, "/var/lib/containerd/") && !strings.HasPrefix(p, "/snap/") {
			if st, ok := fi.Sys().(*syscall.Stat_t); ok && st.Uid == 0 {
				return &malHit{"setuid", "Program that runs as root for everyone", "medium", ""}, false
			}
		}
		return nil, false
	}
	if persistPath(p) {
		return checkText(s.read(f, maxScriptSize)), false
	}
	ext := strings.ToLower(path.Ext(p))
	script := bytes.HasPrefix(head, []byte("#!"))
	if scriptExts[ext] || script && bytes.Contains(head, []byte("php")) {
		if b := s.read(f, maxScriptSize); phpOpen.Match(b) {
			return checkPHP(p, b), false
		}
		return nil, false
	}
	if s.web(p) || tempPath(p) {
		b := s.read(f, 2<<20)
		if imageExts[ext] && phpLongTag.Match(b) {
			return checkPHP(p, b), false
		}
		if script {
			return checkText(b), false
		}
	}
	return nil, false
}

// --- packages ---

func (s *scanner) pkgPath(p string) string {
	if s.merged {
		for _, d := range []string{"/bin/", "/sbin/", "/lib/", "/lib64/", "/lib32/"} {
			if strings.HasPrefix(p, d) {
				return "/usr" + p
			}
		}
	}
	return p
}

// packageSums reads the checksums dpkg keeps of the files it installed.
func packageSums(root string) (map[string][16]byte, bool) {
	out := map[string][16]byte{}
	li, err := os.Lstat(path.Join(root, "bin"))
	merged := err == nil && li.Mode()&fs.ModeSymlink != 0
	norm := (&scanner{merged: merged}).pkgPath
	files, _ := filepath.Glob(path.Join(root, "var/lib/dpkg/info/*.md5sums"))
	for _, name := range files {
		raw, err := os.ReadFile(name)
		if err != nil {
			continue
		}
		for l := range strings.Lines(string(raw)) {
			sum, file, ok := strings.Cut(strings.TrimRight(l, "\n"), "  ")
			b, err := hex.DecodeString(sum)
			if ok && err == nil && len(b) == 16 {
				out[norm("/"+file)] = [16]byte(b)
			}
		}
	}
	// Moved aside on purpose: the file at that place is another package's.
	raw, _ := os.ReadFile(path.Join(root, "var/lib/dpkg/diversions"))
	for l := range strings.Lines(string(raw)) {
		delete(out, norm(strings.TrimSpace(l)))
	}
	return out, merged
}

// packageChanged reports whether the package was updated since the scan started.
func (s *scanner) packageChanged(p string, old [16]byte) bool {
	now, _ := packageSums(s.opt.Root)
	sum, ok := now[s.pkgPath(p)]
	return !ok || sum != old
}

// --- places outside single files ---

func (s *scanner) system() {
	p := path.Join(s.opt.Root, "etc/ld.so.preload")
	raw, _ := os.ReadFile(p)
	for l := range strings.Lines(string(raw)) {
		for _, lib := range strings.FieldsFunc(strings.SplitN(l, "#", 2)[0], func(r rune) bool { return r == ':' || r == ' ' || r == '\t' || r == '\n' }) {
			if _, ok := s.packages[s.pkgPath(lib)]; !ok {
				s.found(ScanFinding{Kind: "system", Path: p, Rule: "preload", Name: "Library loaded into every program", Level: "high", Detail: lib})
			}
		}
	}
}

func (s *scanner) processes() {
	dirs, _ := filepath.Glob("/proc/[0-9]*")
	for _, d := range dirs {
		exe, err := os.Readlink(d + "/exe")
		if err != nil {
			continue // kernel thread, or gone
		}
		comm, _ := os.ReadFile(d + "/comm")
		cmd, _ := os.ReadFile(d + "/cmdline")
		if hit := checkProcess(exe, strings.TrimSpace(string(comm)), string(bytes.ReplaceAll(cmd, []byte{0}, []byte(" ")))); hit != nil {
			f := ScanFinding{Kind: "process", Path: exe, Rule: hit.id, Name: hit.name, Level: hit.level, Detail: "PID " + path.Base(d) + " · " + hit.detail}
			if fi, err := os.Stat(d); err == nil {
				f.Owner = s.owner(fi.Sys().(*syscall.Stat_t).Uid)
			}
			s.found(f)
		}
	}
}

func checkProcess(exe, comm, cmd string) *malHit {
	cmd = clipTo(strings.TrimSpace(cmd), 200)
	file, deleted := strings.CutSuffix(exe, " (deleted)")
	switch {
	case badProcesses[comm] || badProcesses[path.Base(file)] || persistRules[4].re.MatchString(cmd):
		return &malHit{"process-miner", "Crypto miner or malware is running", "high", cmd}
	case deleted && tempPath(file):
		return &malHit{"process-deleted", "Running program whose file was deleted", "high", cmd}
	case tempPath(file):
		return &malHit{"process-temp", "Program running from a temporary folder", "medium", cmd}
	}
	return nil
}

// foreignMounts lists mount points that are not on this server's own disks.
func foreignMounts() []string {
	raw, _ := os.ReadFile("/proc/self/mountinfo")
	return parseMounts(string(raw))
}

func parseMounts(info string) []string {
	var out []string
	seen := map[string]bool{}
	for l := range strings.Lines(info) {
		pre, post, ok := strings.Cut(l, " - ")
		f, g := strings.Fields(pre), strings.Fields(post)
		if !ok || len(f) < 5 || len(g) < 1 {
			continue
		}
		at := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`).Replace(f[4])
		// The same folder of the same disk mounted again would be read twice.
		id := f[2] + " " + f[3]
		if at != "/" && (!diskTypes[g[0]] || seen[id]) {
			out = append(out, at)
		}
		seen[id] = true
	}
	return out
}

// --- cache of unchanged files ---

func (s *scanner) cacheID() uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte("kp" + malRulesVersion + strconv.FormatBool(s.opt.Clam) + strings.Join(s.opt.WebRoots, "|")))
	return h.Sum64()
}

// scanKey changes with the content: the change time cannot be set back by a website's user.
func scanKey(p string, st *syscall.Stat_t) uint64 {
	h := sha256.New()
	_, _ = io.WriteString(h, p)
	_ = binary.Write(h, binary.LittleEndian, []int64{st.Size, st.Mtim.Nano(), st.Ctim.Nano(), int64(st.Ino), int64(st.Mode)})
	return binary.LittleEndian.Uint64(h.Sum(nil))
}

func readScanCache(file string, id uint64) map[uint64]struct{} {
	out := map[uint64]struct{}{}
	raw, err := os.ReadFile(file)
	if err != nil || len(raw) < 8 || binary.LittleEndian.Uint64(raw) != id {
		return out
	}
	for raw = raw[8:]; len(raw) >= 8; raw = raw[8:] {
		out[binary.LittleEndian.Uint64(raw)] = struct{}{}
	}
	return out
}

func writeScanCache(file string, id uint64, keys map[uint64]struct{}) {
	if file == "" {
		return
	}
	b := make([]byte, 0, 8*len(keys)+8)
	b = binary.LittleEndian.AppendUint64(b, id)
	for k := range keys {
		b = binary.LittleEndian.AppendUint64(b, k)
	}
	if os.WriteFile(file+".tmp", b, 0o600) == nil {
		_ = os.Rename(file+".tmp", file)
	}
}

// --- ClamAV ---

// clamav checks the new and changed files with ClamAV, when it is installed and there is memory for it.
func (s *scanner) clamav(ctx context.Context, list string) error {
	s.p.Step, s.p.Dir = "clamav", ""
	s.send(scanMsg{Progress: &s.p})
	if fi, err := os.Stat(list); err != nil || fi.Size() == 0 {
		s.p.Clam = "ok"
		return nil
	}
	cmd := exec.CommandContext(ctx, "clamscan", "--no-summary", "--infected", "--file-list="+list, "--max-filesize=100M", "--max-scansize=200M")
	if clamDaemon(ctx) {
		cmd = exec.CommandContext(ctx, "clamdscan", "--no-summary", "--infected", "--fdpass", "--file-list="+list)
	} else if freeMemory() < 1600<<20 {
		s.p.Clam = "not enough free memory (1.6 GB)"
		return nil
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		s.p.Clam = "could not be started"
		return nil
	}
	sc := bufio.NewScanner(out)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		if p, sig, ok := parseClam(sc.Text()); ok {
			s.clamHit(p, sig)
		}
	}
	err = cmd.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	s.p.Clam = "ok"
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() > 1 && s.p.Findings == 0 { // 1 = something was found
		s.p.Clam = "stopped with an error"
	}
	return nil
}

func parseClam(l string) (file, sig string, ok bool) {
	l, ok = strings.CutSuffix(strings.TrimSpace(l), " FOUND")
	i := strings.LastIndex(l, ": ")
	if !ok || i < 1 {
		return "", "", false
	}
	return l[:i], l[i+2:], true
}

func (s *scanner) clamHit(p, sig string) {
	fi, err := os.Lstat(p)
	if err != nil || !fi.Mode().IsRegular() {
		return
	}
	st := fi.Sys().(*syscall.Stat_t)
	delete(s.now, scanKey(p, st))
	sum := fileSum(p)
	_, packaged := s.packages[s.pkgPath(p)]
	level := "high"
	if strings.HasPrefix(sig, "Heuristics.") || strings.HasPrefix(sig, "PUA.") {
		level = "medium"
	}
	s.found(ScanFinding{Kind: "file", Path: p, Rule: "clamav", Name: "Found by ClamAV", Level: level, Detail: sig, SHA256: sum, Size: fi.Size(),
		MTime: fi.ModTime().Unix(), Owner: s.owner(st.Uid), Movable: sum != "" && !packaged && quarantinable(p) == nil})
}

func fileSum(p string) string {
	f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return ""
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}

func clamDaemon(ctx context.Context) bool {
	if !haveCmd("clamdscan") {
		return false
	}
	_, err := output(ctx, "systemctl", "is-active", "--quiet", "clamav-daemon")
	return err == nil
}

func freeMemory() int64 {
	raw, _ := os.ReadFile("/proc/meminfo")
	for l := range strings.Lines(string(raw)) {
		if v, ok := strings.CutPrefix(l, "MemAvailable:"); ok {
			n, _ := strconv.ParseInt(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(v), "kB")), 10, 64)
			return n << 10
		}
	}
	return 0
}
