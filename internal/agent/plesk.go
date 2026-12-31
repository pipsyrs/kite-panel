package agent

import (
	"archive/tar"
	"bufio"
	"bytes"
	"cmp"
	"compress/bzip2"
	"compress/gzip"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
)

// Plesk backups: a .tar (or .tar.gz) holding XML descriptions (backup_info_*.xml,
// <domain>_info_*.xml) and one compressed archive per content: user-data (the vhost folder,
// httpdocs/…) and sqldump (a database). Only the names the XML gives are read.

const (
	maxPleskXML      = 64 << 20  // one description
	maxPleskXMLTotal = 256 << 20 // all descriptions
	maxPleskEntries  = 500_000
)

func pleskDir(dry bool) string {
	return filepath.Join(backupBaseRPC(dry), spec.PleskBackupName, spec.PleskBackupName)
}

// isPleskBackup reports whether a tar holds a Plesk description; limit is how many bytes of it
// are read to find out (0: all).
func isPleskBackup(p string, limit int64) bool {
	r, c, err := openOuter(p)
	if err != nil {
		return false
	}
	defer c.Close()
	if limit > 0 {
		r = io.LimitReader(r, limit)
	}
	tr := tar.NewReader(r)
	for i := 0; i < 100_000; i++ {
		h, err := tr.Next()
		if err != nil {
			return false
		}
		if isPleskXML(h.Name) {
			return true
		}
	}
	return false
}

func isPleskXML(name string) bool {
	b := path.Base(name)
	return strings.HasSuffix(b, ".xml") && strings.Contains(b, "_info_")
}

// openOuter opens the backup: a plain tar stays seekable, so tar skips contents quickly.
func openOuter(p string) (io.Reader, io.Closer, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, nil, err
	}
	head := make([]byte, 2)
	if _, err := io.ReadFull(f, head); err != nil {
		f.Close()
		return nil, nil, errors.New("the backup is empty")
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		f.Close()
		return nil, nil, err
	}
	if !bytes.Equal(head, []byte{0x1f, 0x8b}) {
		return f, f, nil
	}
	gz, err := gzip.NewReader(bufio.NewReaderSize(f, 1<<20))
	if err != nil {
		f.Close()
		return nil, nil, errors.New("the backup archive is damaged")
	}
	return gz, f, nil
}

// --- RPC: list, scan (in the background) and delete ---

var pleskScans sync.Map // file -> struct{} while a scan runs

type pleskFile struct {
	File     string `json:"file"`
	Size     int64  `json:"size"`
	Time     int64  `json:"time"`
	Scanned  bool   `json:"scanned"`
	Scanning bool   `json:"scanning"`
}

func (r *RPC) plesk(_ context.Context, req protocol.Request) (any, error) {
	var q struct {
		Op   string `json:"op"` // list | scan | delete
		File string `json:"file"`
	}
	if err := params(req, &q); err != nil {
		return nil, err
	}
	dir := pleskDir(r.DryRun)
	if q.Op == "list" {
		out := []pleskFile{}
		ents, _ := os.ReadDir(dir)
		for _, en := range ents {
			fi, err := en.Info()
			if err != nil || !fi.Mode().IsRegular() || !spec.ValidPleskFile(en.Name()) {
				continue
			}
			_, running := pleskScans.Load(en.Name())
			out = append(out, pleskFile{File: en.Name(), Size: fi.Size(), Time: fi.ModTime().Unix(), Scanned: fileExists(filepath.Join(dir, "."+en.Name()+".json")), Scanning: running})
		}
		sort.Slice(out, func(i, j int) bool { return out[i].File > out[j].File })
		return map[string]any{"files": out}, nil
	}
	if !spec.ValidPleskFile(q.File) {
		return nil, userErr("invalid backup file")
	}
	p := filepath.Join(dir, q.File)
	if fi, err := os.Lstat(p); err != nil || !fi.Mode().IsRegular() {
		return nil, userErr("backup file not found")
	}
	cache := filepath.Join(dir, "."+q.File+".json")
	switch q.Op {
	case "delete":
		if _, running := pleskScans.Load(q.File); running {
			return nil, userErr("the backup is being read: try again in a moment")
		}
		_ = os.Remove(cache)
		if err := os.Remove(p); err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, nil
	case "scan":
		if b, err := os.ReadFile(cache); err == nil {
			var s spec.PleskScan
			if json.Unmarshal(b, &s) == nil {
				return map[string]any{"scan": s}, nil
			}
		}
		if _, running := pleskScans.LoadOrStore(q.File, struct{}{}); !running {
			go func() {
				defer pleskScans.Delete(q.File)
				s, err := scanPlesk(p)
				if err != nil {
					s = &spec.PleskScan{Domains: []spec.PleskDomain{}, Warnings: []string{err.Error()}}
				}
				b, _ := json.Marshal(s)
				_ = os.WriteFile(cache, b, 0o600)
			}()
		}
		return map[string]any{"scanning": true}, nil
	}
	return nil, userErr("unknown operation")
}

// scanPlesk reads the descriptions and checks that the archives they name are there.
func scanPlesk(p string) (*spec.PleskScan, error) {
	r, c, err := openOuter(p)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	entries := map[string]bool{}
	byBase := map[string][]string{}
	xmls := map[string][]byte{}
	total := 0
	tr := tar.NewReader(r)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, errors.New("the backup archive is damaged")
		}
		if len(entries) >= maxPleskEntries {
			return nil, errors.New("the backup holds too many files")
		}
		name := cleanEntry(h.Name)
		if name == "" || h.Typeflag != tar.TypeReg {
			continue
		}
		entries[name] = true
		byBase[path.Base(name)] = append(byBase[path.Base(name)], name)
		if isPleskXML(name) && h.Size <= maxPleskXML && total+int(h.Size) <= maxPleskXMLTotal {
			b, err := io.ReadAll(io.LimitReader(tr, maxPleskXML))
			if err != nil {
				return nil, errors.New("the backup archive is damaged")
			}
			xmls[name], total = b, total+len(b)
		}
	}
	if len(xmls) == 0 {
		return nil, errors.New("this is not a Plesk backup: no backup_info XML found")
	}
	resolve := func(xmlName, dir, file string) string {
		for _, cand := range []string{cleanEntry(dir + "/" + file), cleanEntry(path.Dir(xmlName) + "/" + dir + "/" + file), cleanEntry(path.Dir(xmlName) + "/" + file)} {
			if entries[cand] {
				return cand
			}
		}
		if l := byBase[path.Base(file)]; len(l) == 1 {
			return l[0]
		}
		return ""
	}
	scan := &spec.PleskScan{Domains: []spec.PleskDomain{}}
	names := make([]string, 0, len(xmls))
	for n := range xmls {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		doms, err := parsePleskXML(xmls[n], func(dir, file string) string { return resolve(n, dir, file) })
		if err != nil {
			scan.Warnings = append(scan.Warnings, n+": "+err.Error())
			continue
		}
		for _, d := range doms {
			mergePleskDomain(scan, d)
		}
	}
	sort.Slice(scan.Domains, func(i, j int) bool { return scan.Domains[i].Name < scan.Domains[j].Name })
	return scan, nil
}

// cleanEntry is a tar entry's name without ./ or /; "" when it leaves the archive.
func cleanEntry(n string) string {
	n = path.Clean("/" + strings.ReplaceAll(n, "\\", "/"))
	n = strings.TrimPrefix(n, "/")
	if n == "." || n == "" || len(n) > 1024 {
		return ""
	}
	return n
}

func mergePleskDomain(s *spec.PleskScan, d spec.PleskDomain) {
	i := slices.IndexFunc(s.Domains, func(x spec.PleskDomain) bool { return x.Name == d.Name })
	if i < 0 {
		s.Domains = append(s.Domains, d)
		return
	}
	x := &s.Domains[i]
	if x.WWWRoot == "" {
		x.WWWRoot = d.WWWRoot
	}
	for _, f := range d.Files {
		if !slices.Contains(x.Files, f) {
			x.Files = append(x.Files, f)
		}
	}
	for _, db := range d.Databases {
		j := slices.IndexFunc(x.Databases, func(y spec.PleskDatabase) bool { return y.Name == db.Name && y.Engine == db.Engine })
		if j < 0 {
			x.Databases = append(x.Databases, db)
			continue
		}
		if x.Databases[j].User == "" {
			x.Databases[j].User = db.User
		}
		for _, c := range db.Dumps {
			if !slices.Contains(x.Databases[j].Dumps, c) {
				x.Databases[j].Dumps = append(x.Databases[j].Dumps, c)
			}
		}
	}
	for k, v := range d.Manual {
		if x.Manual == nil {
			x.Manual = map[string]int{}
		}
		x.Manual[k] = max(x.Manual[k], v)
	}
}

// pleskCounted are elements set up again by hand, by the key they are reported under.
var pleskCounted = map[string]string{
	"mailuser": "mailboxes", "dnsrec": "dns_records", "ftpuser": "ftp_accounts", "sysuser": "ftp_accounts",
	"scheduled-task": "cron_jobs", "certificate": "certificates", "subdomain": "subdomains", "site": "additional_domains",
	"domain-alias": "domain_aliases", "protected-dir": "protected_folders", "maillist": "mailing_lists",
}

// parsePleskXML reads the domains of one description. resolve maps a content's folder and
// file name to the archive entry ("" when it is missing).
func parsePleskXML(b []byte, resolve func(dir, file string) string) ([]spec.PleskDomain, error) {
	dec := xml.NewDecoder(bytes.NewReader(b))
	dec.Strict = false
	dec.CharsetReader = func(_ string, in io.Reader) (io.Reader, error) { return in, nil }
	var out []spec.PleskDomain
	var dom *spec.PleskDomain
	var db *spec.PleskDatabase
	domDepth, dbDepth, depth := 0, 0, 0
	var cid *struct{ typ, dir string }
	var text strings.Builder
	attr := func(se xml.StartElement, name string) string {
		for _, a := range se.Attr {
			if a.Name.Local == name {
				return strings.TrimSpace(a.Value)
			}
		}
		return ""
	}
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return out, errors.New("unreadable XML")
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			text.Reset()
			el := t.Name.Local
			switch {
			case el == "domain" && dom == nil:
				if name := spec.NormalizeDomain(attr(t, "name")); spec.ValidDomain(name) {
					dom, domDepth = &spec.PleskDomain{Name: name, Manual: map[string]int{}}, depth
				}
			case dom == nil:
			case el == "database" && db == nil:
				name, engine := attr(t, "name"), strings.ToLower(attr(t, "type"))
				if engine == "" || engine == "mariadb" {
					engine = "mysql"
				}
				if spec.ValidPleskName(name) && (engine == "mysql" || engine == "postgresql") {
					db, dbDepth = &spec.PleskDatabase{Name: name, Engine: engine}, depth
				}
			case el == "dbuser" && db != nil && db.User == "":
				if u := attr(t, "name"); spec.ValidPleskName(u) {
					db.User = u
				}
			case el == "cid":
				cid = &struct{ typ, dir string }{attr(t, "type"), attr(t, "path")}
			case el == "phosting" || el == "hosting":
				if w := attr(t, "www-root"); w != "" {
					dom.WWWRoot = w
				}
			default:
				if k := pleskCounted[el]; k != "" && depth > domDepth {
					dom.Manual[k]++
				}
			}
		case xml.CharData:
			if text.Len() < 4096 {
				text.Write(t)
			}
		case xml.EndElement:
			el := t.Name.Local
			switch {
			case el == "content-file" && cid != nil && dom != nil:
				if p := resolve(cid.dir, strings.TrimSpace(text.String())); p != "" {
					c := spec.PleskContent{Path: p, Type: cid.typ}
					switch {
					case db != nil:
						c.Type = "sqldump"
						db.Dumps = append(db.Dumps, c)
					case cid.typ == "user-data" || cid.typ == "docroot":
						dom.Files = append(dom.Files, c)
					}
				}
			case el == "cid":
				cid = nil
			case el == "database" && db != nil && depth == dbDepth:
				dom.Databases = append(dom.Databases, *db)
				db = nil
			case el == "domain" && dom != nil && depth == domDepth:
				dom.WWWRoot = pleskWWWRoot(dom.WWWRoot)
				out = append(out, *dom)
				dom = nil
			}
			text.Reset()
			depth--
		}
	}
	return out, nil
}

// pleskWWWRoot turns Plesk's document root ("httpdocs/public") into one below httpdocs.
func pleskWWWRoot(w string) string {
	w = strings.Trim(path.Clean("/"+strings.ReplaceAll(w, "\\", "/")), "/")
	rest, ok := strings.CutPrefix(w, "httpdocs")
	if !ok || (rest != "" && rest[0] != '/') || len(rest) > 200 {
		return "" // outside httpdocs: its files are not imported
	}
	return strings.TrimPrefix(rest, "/")
}

// --- the import job ---

// PleskImport creates a website from a scanned Plesk backup.
func (e *Executor) PleskImport(ctx context.Context, p spec.PleskImport) (json.RawMessage, error) {
	if err := p.Validate(); err != nil {
		return nil, err
	}
	var done spec.SiteCloneResult
	err := e.pleskImport(ctx, p, &done)
	b, _ := json.Marshal(done)
	return b, err
}

func (e *Executor) pleskImport(ctx context.Context, p spec.PleskImport, done *spec.SiteCloneResult) error {
	file := filepath.Join(pleskDir(e.DryRun), p.File)
	var dom spec.PleskDomain
	if !e.DryRun {
		b, err := os.ReadFile(filepath.Join(pleskDir(false), "."+p.File+".json"))
		var s spec.PleskScan
		if err != nil || json.Unmarshal(b, &s) != nil {
			return errors.New("read the backup first (Backups → Plesk)")
		}
		i := slices.IndexFunc(s.Domains, func(d spec.PleskDomain) bool { return d.Name == p.Domain })
		if i < 0 {
			return errors.New(p.Domain + " is not in this backup")
		}
		dom = s.Domains[i]
		if err := folderEmpty(spec.SiteBase(p.Site.Domain)); err != nil {
			return err
		}
	}
	return e.importSite(ctx, p.Site, p.SSL, p.Databases, importSource{
		files:  func(ctx context.Context, site spec.Site) error { return e.pleskFiles(ctx, file, dom, site) },
		dump:   func(ctx context.Context, d spec.CloneDB) error { return e.pleskDumps(ctx, file, dom, d) },
		manual: func() { e.reportManual(dom.Manual) },
	}, done)
}

// importSource is where an imported website comes from.
type importSource struct {
	files  func(ctx context.Context, site spec.Site) error // writes them into the website's folder
	dump   func(ctx context.Context, d spec.CloneDB) error // loads d.From into d.To, which exists
	manual func()                                          // says what was not brought over
}

// importSite creates a website, closed until its files and databases are in place.
func (e *Executor) importSite(ctx context.Context, site spec.Site, ssl bool, dbs []spec.CloneDB, src importSource, done *spec.SiteCloneResult) error {
	c := spec.SiteClone{From: site, Site: site, SSL: ssl, Databases: dbs}
	steps := 4 + len(dbs)
	if ssl {
		steps++
	}
	e.startSteps(steps)
	e.beginStep("Website " + site.Domain)
	closed := func(s spec.Site) spec.Site { s.Enabled = false; return s }
	if _, err := e.SiteApply(ctx, closed(site), false); err != nil {
		return err
	}
	if ssl {
		e.beginStep("SSL certificate")
		s := site
		s.SSL = true
		if raw, err := e.SiteApply(ctx, closed(s), true); err == nil {
			c.Site, c.From = s, s
			_ = json.Unmarshal(raw, done)
		} else if ctx.Err() == nil {
			e.Log("no certificate yet, going on without: " + err.Error())
		}
	}
	err := e.importContent(ctx, c, src, done)
	if err == nil {
		e.beginStep("Opening the website")
		if _, err = e.SiteApply(ctx, c.Site, false); err == nil {
			done.Site = true
			src.manual()
			e.Log("==> imported: " + siteURL(c.Site))
			return nil
		}
	}
	e.undoClone(ctx, c, done, err)
	err = fmt.Errorf("the website was created, but the import failed: %w", err)
	ctx, cancel := cleanupContext(ctx)
	defer cancel()
	if _, oerr := e.SiteApply(ctx, c.Site, false); oerr != nil {
		return errors.Join(err, fmt.Errorf("could not open the website: %w", oerr))
	}
	done.Site = true
	return err
}

func (e *Executor) importContent(ctx context.Context, c spec.SiteClone, src importSource, done *spec.SiteCloneResult) error {
	e.beginStep("Files")
	if err := src.files(ctx, c.Site); err != nil {
		return err
	}
	for _, d := range c.Databases {
		e.beginStep("Database " + d.From.Name + " → " + d.To.Name)
		if err := e.Database(ctx, spec.ActionDBCreate, d.To); err != nil {
			return fmt.Errorf("could not create the database %s: %w", d.To.Name, err)
		}
		done.Databases = append(done.Databases, d.To.Name)
		if err := src.dump(ctx, d); err != nil {
			return err
		}
	}
	e.beginStep("Configuration")
	return e.cloneConfigure(ctx, c)
}

func (e *Executor) pleskFiles(ctx context.Context, file string, dom spec.PleskDomain, site spec.Site) error {
	if len(dom.Files) == 0 && !e.DryRun {
		e.Log("NOTE: the backup holds no files for " + dom.Name)
	}
	for _, f := range dom.Files {
		strip := "httpdocs"
		if f.Type == "docroot" {
			strip = ""
		}
		if err := e.pleskExtract(ctx, file, f.Path, strip, site); err != nil {
			return err
		}
	}
	return nil
}

func (e *Executor) pleskDumps(ctx context.Context, file string, dom spec.PleskDomain, d spec.CloneDB) error {
	if e.DryRun {
		return nil
	}
	i := slices.IndexFunc(dom.Databases, func(x spec.PleskDatabase) bool { return x.Name == d.From.Name && x.Engine == d.From.Engine })
	if i < 0 {
		return errors.New("the database " + d.From.Name + " is not in this backup")
	}
	dumps := dom.Databases[i].Dumps
	if len(dumps) == 0 {
		e.Log("NOTE: the backup holds no dump of " + d.From.Name + ": the new database is empty")
	}
	for _, dump := range dumps {
		if err := e.pleskImportDump(ctx, file, dump.Path, d); err != nil {
			return err
		}
	}
	return nil
}

// openEntry opens one archive of the backup.
func openEntry(file, name string) (io.Reader, io.Closer, error) {
	r, c, err := openOuter(file)
	if err != nil {
		return nil, nil, err
	}
	tr := tar.NewReader(r)
	for {
		h, err := tr.Next()
		if err != nil {
			c.Close()
			return nil, nil, errors.New(name + " is missing from the backup")
		}
		if h.Typeflag == tar.TypeReg && cleanEntry(h.Name) == name {
			return tr, c, nil
		}
	}
}

// decompress unpacks gzip, bzip2 or zstd (with the zstd command); anything else is read as is.
func (e *Executor) decompress(ctx context.Context, r io.Reader) (io.Reader, func() error, error) {
	br := bufio.NewReaderSize(r, 1<<20)
	head, _ := br.Peek(4)
	nop := func() error { return nil }
	switch {
	case bytes.HasPrefix(head, []byte{0x1f, 0x8b}):
		gz, err := gzip.NewReader(br)
		if err != nil {
			return nil, nil, errors.New("damaged gzip content")
		}
		gz.Multistream(true)
		return gz, nop, nil
	case bytes.HasPrefix(head, []byte("BZh")):
		return bzip2.NewReader(br), nop, nil
	case bytes.Equal(head, []byte{0x28, 0xb5, 0x2f, 0xfd}):
		if _, err := exec.LookPath("zstd"); err != nil {
			_ = e.cmd(ctx, "apt-get", "install", "-y", "-q", "zstd")
		}
		c := exec.CommandContext(ctx, "zstd", "-dc", "-q")
		c.Stdin = br
		var stderr bytes.Buffer
		c.Stderr = &limitBuf{b: &stderr, n: 4096}
		out, err := c.StdoutPipe()
		if err != nil {
			return nil, nil, err
		}
		if err := c.Start(); err != nil {
			return nil, nil, errors.New("this backup is compressed with zstd: install it (apt install zstd)")
		}
		return out, func() error {
			_, _ = io.Copy(io.Discard, out)
			if err := c.Wait(); err != nil {
				return errors.New("zstd: " + strings.TrimSpace(stderr.String()))
			}
			return nil
		}, nil
	}
	return br, nop, nil
}

// isTar reports whether a stream starts with a tar header.
func isTar(br *bufio.Reader) bool {
	head, _ := br.Peek(512)
	return len(head) == 512 && bytes.Equal(head[257:262], []byte("ustar"))
}

// pleskExtract writes the part of an archive below strip into the website's folder, as the
// website's user.
func (e *Executor) pleskExtract(ctx context.Context, file, entry, strip string, site spec.Site) error {
	e.Log("extract " + entry + " (" + map[bool]string{true: "everything", false: strip + "/"}[strip == ""] + ")")
	if e.DryRun {
		return nil
	}
	raw, c, err := openEntry(file, entry)
	if err != nil {
		return err
	}
	defer c.Close()
	r, wait, err := e.decompress(ctx, raw)
	if err != nil {
		return err
	}
	xerr := e.extractInto(ctx, r, entry, strip, site)
	werr := wait()
	return cmp.Or(xerr, werr)
}

// extractInto unpacks the part of a tar stream below strip into the website's folder, as the
// website's user.
func (e *Executor) extractInto(ctx context.Context, r io.Reader, what, strip string, site spec.Site) error {
	br := bufio.NewReaderSize(r, 1<<16)
	if !isTar(br) {
		return errors.New(what + " is not a tar archive")
	}
	cred, err := userCred(site.User)
	if err != nil {
		return err
	}
	pr, pw, err := os.Pipe()
	if err != nil {
		return err
	}
	var n int
	ferr := make(chan error, 1)
	go func() {
		var err error
		n, err = filterTar(br, pw, strip)
		pw.Close()
		ferr <- err
	}()
	xerr := e.cmdInputAs(ctx, cloneEnv, cred, pr, "tar", "-C", spec.SiteBase(site.Domain), "--no-same-owner", "--no-overwrite-dir", "-xpf", "-")
	pr.Close()
	switch err = <-ferr; {
	case xerr != nil:
		return errors.New("could not write the files (see log)")
	case err != nil:
		return fmt.Errorf("%s: %w", what, err)
	}
	e.Log(strconv.Itoa(n) + " files and folders")
	return nil
}

// filterTar copies the entries below strip (renamed without it) into a new tar stream:
// files, folders and links only, without owners or set-id bits.
func filterTar(r io.Reader, w io.Writer, strip string) (int, error) {
	tr, tw := tar.NewReader(r), tar.NewWriter(w)
	cut := func(n string) (string, bool) {
		n = cleanEntry(n)
		if strip == "" {
			return n, n != ""
		}
		if n == strip {
			return "", false
		}
		rest, ok := strings.CutPrefix(n, strip+"/")
		return rest, ok && rest != ""
	}
	n := 0
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return n, errors.New("damaged archive")
		}
		name, ok := cut(h.Name)
		if !ok {
			continue
		}
		out := &tar.Header{Name: name, Mode: h.Mode & 0o1777, ModTime: h.ModTime, Typeflag: h.Typeflag, Format: tar.FormatPAX}
		switch h.Typeflag {
		case tar.TypeReg:
			out.Size = h.Size
		case tar.TypeDir:
			out.Name += "/"
		case tar.TypeSymlink:
			out.Linkname = h.Linkname
		case tar.TypeLink:
			link, ok := cut(h.Linkname)
			if !ok {
				continue
			}
			out.Linkname = link
		default:
			continue
		}
		if err := tw.WriteHeader(out); err != nil {
			return n, err
		}
		if out.Typeflag == tar.TypeReg {
			if _, err := io.Copy(tw, tr); err != nil {
				return n, err
			}
		}
		n++
	}
	return n, tw.Close()
}

// pleskImportDump loads a dump into the new database as that database's own login.
func (e *Executor) pleskImportDump(ctx context.Context, file, entry string, d spec.CloneDB) error {
	e.Log("import " + entry + " into " + d.To.Name)
	raw, c, err := openEntry(file, entry)
	if err != nil {
		return err
	}
	defer c.Close()
	r, wait, err := e.decompress(ctx, raw)
	if err != nil {
		return err
	}
	br := bufio.NewReaderSize(r, 1<<16)
	var in io.Reader = br
	if isTar(br) { // some versions pack the .sql file in a tar
		tr := tar.NewReader(br)
		for {
			h, err := tr.Next()
			if err != nil {
				_ = wait()
				return errors.New(entry + " holds no SQL file")
			}
			if h.Typeflag == tar.TypeReg {
				in = tr
				break
			}
		}
	}
	pbr := bufio.NewReaderSize(in, 1<<16)
	name := ".sql"
	if head, _ := pbr.Peek(5); bytes.Equal(head, []byte("PGDMP")) {
		name = ".dump"
	}
	ierr := e.importOwned(ctx, loginFor(d.To, d.Port), pbr, entry+name)
	werr := wait()
	if ierr != nil {
		return fmt.Errorf("could not import into %s (see log)", d.To.Name)
	}
	return werr
}

// reportManual lists what an import did not bring over.
func (e *Executor) reportManual(manual map[string]int) {
	labels := map[string]string{"mailboxes": "mailboxes (Mail)", "dns_records": "DNS records (DNS)", "ftp_accounts": "FTP accounts (FTP)",
		"cron_jobs": "cron jobs (Cron)", "certificates": "SSL certificates (SSL tab)", "subdomains": "subdomains (new websites)",
		"additional_domains": "additional domains (new websites)", "domain_aliases": "domain aliases (Settings)",
		"protected_folders": "password-protected folders (Access)", "mailing_lists": "mailing lists",
		"postgresql": "PostgreSQL databases (Databases)"}
	keys := make([]string, 0, len(manual))
	for k, v := range manual {
		if v > 0 {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return
	}
	sort.Strings(keys)
	e.Log("Set up again by hand:")
	for _, k := range keys {
		e.Log(fmt.Sprintf("  - %d %s", manual[k], cmp.Or(labels[k], k)))
	}
}
