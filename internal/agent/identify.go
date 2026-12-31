package agent

import (
	"archive/tar"
	"bufio"
	"bytes"
	"cmp"
	"compress/gzip"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/kitepanel/kitepanel/internal/spec"
)

// foundBackup is what an uploaded file turned out to be, and where it is kept.
type foundBackup struct {
	kind string // site | database | full | plesk
	name string // folder: a domain (or the file's name), <engine>-<db>, "server"
	ext  string
}

const (
	sniffSize = 64 << 10 // text read to recognise an SQL dump
	// A Plesk backup that is one big .tar.gz is only looked for this far: the rest of it would have
	// to be unpacked, for every website archive too.
	sniffPlesk = 64 << 20
)

// ownBackupRe matches the names backups made here have, also after a browser added " (1)".
var ownBackupRe = regexp.MustCompile(`^([a-z0-9][a-z0-9._-]{0,119}?)_[0-9]{8}-[0-9]{6}(-up)?( ?\([0-9]+\))?\.[a-z.]+$`)

// identifyBackup tells from its content what a file is a backup of. Its name only helps to find
// the website or database. With plesk set nothing but a Plesk backup is accepted.
func identifyBackup(p, file string, plesk bool) (foundBackup, error) {
	f, err := os.Open(p)
	if err != nil {
		return foundBackup{}, err
	}
	defer f.Close()
	head := make([]byte, 512)
	n, _ := io.ReadFull(f, head)
	head = head[:n]
	file = strings.ToLower(filepath.Base(strings.ReplaceAll(file, `\`, "/")))
	isGzip := bytes.HasPrefix(head, []byte{0x1f, 0x8b})
	tarExt := map[bool]string{true: ".tar.gz", false: ".tar"}[isGzip]
	if plesk {
		if !isPleskBackup(p, 0) {
			return foundBackup{}, userErr("this is not a Plesk backup: download it from Plesk as one .tar file, without a password")
		}
		return foundBackup{spec.PleskBackupName, spec.PleskBackupName, tarExt}, nil
	}
	if bytes.HasPrefix(head, []byte("PK\x03\x04")) || bytes.HasPrefix(head, []byte("PK\x05\x06")) {
		return foundBackup{"site", siteFolder(file), ".zip"}, nil
	}
	if bytes.HasPrefix(head, []byte("PGDMP")) {
		return foundBackup{"database", dbFolder("postgresql", file, ""), ".dump"}, nil
	}
	if first, ok := firstMember(p); ok {
		switch {
		case first == "manifest.json":
			m := peekFull(p)
			if m == nil || m.Format != fullFormat {
				return foundBackup{}, userErr("this backup is damaged or was made by a newer version of KitePanel")
			}
			if m.Domain == "" {
				return foundBackup{"full", spec.FullBackupName, tarExt}, nil
			}
			if !spec.ValidDomain(m.Domain) {
				return foundBackup{}, userErr("this backup is damaged or was made by a newer version of KitePanel")
			}
			return foundBackup{"site", m.Domain, spec.SiteBackupExt}, nil
		case isPleskBackup(p, map[bool]int64{true: sniffPlesk}[isGzip]):
			return foundBackup{spec.PleskBackupName, spec.PleskBackupName, tarExt}, nil
		case isGzip:
			return foundBackup{"site", siteFolder(file), ".tar.gz"}, nil
		}
		return foundBackup{}, userErr("a website archive must be a .tar.gz or .zip file")
	}
	if text := sniffText(f, isGzip); sqlRe.Match(text) && !bytes.Contains(text, []byte{0}) {
		engine := "mysql"
		if postgresRe.Match(text) {
			engine = "postgresql"
		}
		name := ""
		if m := dumpDBRe.FindSubmatch(text); m != nil {
			name = string(m[1])
		}
		return foundBackup{"database", dbFolder(engine, file, name), map[bool]string{true: ".sql.gz", false: ".sql"}[isGzip]}, nil
	}
	return foundBackup{}, userErr("this is not a backup the panel can restore: use a KitePanel or Plesk backup, a .tar.gz or .zip with website files, or a .sql, .sql.gz or .dump database dump")
}

// firstMember returns the name of the first file in a .tar or .tar.gz.
func firstMember(p string) (string, bool) {
	r, c, err := openOuter(p)
	if err != nil {
		return "", false
	}
	defer c.Close()
	h, err := tar.NewReader(r).Next()
	if err == io.EOF {
		// An empty .tar.gz is still an archive; a file of zeros is not.
		_, gz := r.(*gzip.Reader)
		return "", gz
	}
	if err != nil {
		return "", false
	}
	return path.Clean(strings.TrimPrefix(h.Name, "./")), true
}

var (
	sqlRe = regexp.MustCompile(`(?im)^\s*(/\*!|--\s.*(dump|database|server version)|(create|drop|alter)\s+(table|database|schema|function|view|sequence|extension|type|index|or\s)|insert\s+(ignore\s+)?into\s|(set|use|copy|lock\s+tables|start\s+transaction|begin)\b[^{\n]*;)`)
	// Statements only pg_dump writes.
	postgresRe = regexp.MustCompile(`(?im)^(-- PostgreSQL database|SET (statement_timeout|lock_timeout|client_encoding|standard_conforming_strings|search_path)\b|SELECT pg_catalog\.|COPY .+ FROM stdin;|CREATE EXTENSION\b|\\(connect|restrict)\b|ALTER .+ OWNER TO )`)
	// The database a dump of mysqldump or phpMyAdmin names in its header.
	dumpDBRe = regexp.MustCompile("(?m)^-- (?:Host: .*\\s)?Database: `?([A-Za-z0-9_$.-]+)`?\\s*$")
)

func sniffText(f *os.File, gz bool) []byte {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil
	}
	var r io.Reader = bufio.NewReader(f)
	if gz {
		z, err := gzip.NewReader(r)
		if err != nil {
			return nil
		}
		r = z
	}
	b, _ := io.ReadAll(io.LimitReader(r, sniffSize))
	return bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))
}

// ownName is the website or database in the name of a backup made here, "" for other files.
func ownName(file string) string {
	if m := ownBackupRe.FindStringSubmatch(file); m != nil {
		return m[1]
	}
	return ""
}

// fileStem is a file name without the endings backups have.
func fileStem(file string) string {
	for _, x := range []string{".tar.gz", ".sql.gz", ".tgz", ".tar", ".zip", ".sql", ".dump", ".gz"} {
		if s, ok := strings.CutSuffix(file, x); ok {
			return s
		}
	}
	return file
}

var notFolderRe = regexp.MustCompile(`[^a-z0-9.-]+`)

func siteFolder(file string) string {
	n := cmp.Or(ownName(file), fileStem(file))
	if !spec.ValidDomain(n) || len(n) > 120 {
		n = notFolderRe.ReplaceAllString(n, "-")
		n = strings.Trim(n[:min(len(n), 60)], "-.")
	}
	return cmp.Or(n, "website")
}

// dbFolder is <engine>-<name>: the name a backup made here has, else the one in the dump, else
// the file's.
func dbFolder(engine, file, inDump string) string {
	for _, n := range []string{strings.TrimPrefix(ownName(file), engine+"-"), spec.DBIdent(inDump), spec.DBIdent(fileStem(file))} {
		if d := (spec.Database{Engine: engine, Name: n, User: "upload"}); d.Validate(false) == nil {
			return engine + "-" + n
		}
	}
	return engine + "-imported"
}
