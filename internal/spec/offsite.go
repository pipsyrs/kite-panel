package spec

import (
	"errors"
	"regexp"
	"strings"
)

// RemoteStore is S3-compatible storage or an SFTP server that backups are copied to after they
// are made. It travels with the job only: the panel keeps it sealed and never stores it in job rows.
type RemoteStore struct {
	Type string `json:"type,omitempty"` // s3 ("") | sftp
	// SFTP: a folder on a server whose host key is pinned.
	Host       string `json:"host,omitempty"` // host[:port]
	User       string `json:"user,omitempty"`
	Password   string `json:"password,omitempty"`
	PrivateKey string `json:"private_key,omitempty"`
	HostKey    string `json:"host_key,omitempty"` // SHA256:...
	Dir        string `json:"dir,omitempty"`
	// S3
	Endpoint   string `json:"endpoint"` // host[:port], reached over HTTPS
	Region     string `json:"region"`
	Bucket     string `json:"bucket"`
	Prefix     string `json:"prefix"` // folder in the bucket, may be ""
	AccessKey  string `json:"access_key"`
	SecretKey  string `json:"secret_key"`
	PathStyle  bool   `json:"path_style"`
	Passphrase string `json:"passphrase,omitempty"` // "" = upload unencrypted
	Keep       int    `json:"keep"`                 // newest copies kept per website/database; 0 = all
}

const (
	ActionOffsiteFetch = "backup.fetch"
	// OffsiteTestKey is written and deleted again by the connection test.
	OffsiteTestKey = ".kitepanel-test"
)

var (
	endpointRe  = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,62}\.)*[a-z0-9-]{1,63}(:[0-9]{1,5})?$`)
	regionRe    = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)
	bucketRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)
	s3PrefixRe  = regexp.MustCompile(`^[A-Za-z0-9._-]+(/[A-Za-z0-9._-]+)*$`)
	accessKeyRe = regexp.MustCompile(`^[A-Za-z0-9_+/=.-]{3,128}$`)
	secretKeyRe = regexp.MustCompile(`^[\x21-\x7e]{8,256}$`)
)

func (r *RemoteStore) Validate() error {
	if r == nil {
		return errors.New("no off-site storage")
	}
	if r.Passphrase != "" && (len(r.Passphrase) < 12 || len(r.Passphrase) > 256) {
		return errors.New("the encryption passphrase must be 12 to 256 characters")
	}
	if r.Keep < 0 || r.Keep > 1000 {
		return errors.New("keep between 0 and 1000 copies")
	}
	switch r.Type {
	case "":
	case RemoteSFTP:
		return r.validateSFTP()
	default:
		return errors.New("invalid storage type")
	}
	switch {
	case !endpointRe.MatchString(r.Endpoint):
		return errors.New("invalid storage endpoint: use a host name like s3.eu-central-1.amazonaws.com")
	case r.Region != "" && !regionRe.MatchString(r.Region):
		return errors.New("invalid region")
	case !bucketRe.MatchString(r.Bucket):
		return errors.New("invalid bucket name")
	case r.Prefix != "" && (!s3PrefixRe.MatchString(r.Prefix) || len(r.Prefix) > 100 || strings.Contains("/"+r.Prefix+"/", "/../") || strings.Contains("/"+r.Prefix+"/", "/./")):
		return errors.New("invalid folder in the bucket")
	case !accessKeyRe.MatchString(r.AccessKey):
		return errors.New("invalid access key")
	case !secretKeyRe.MatchString(r.SecretKey):
		return errors.New("invalid secret key")
	}
	return nil
}

const RemoteSFTP = "sftp"

var (
	sftpHostRe    = regexp.MustCompile(`^([A-Za-z0-9]([A-Za-z0-9-]{0,62}\.)*[A-Za-z0-9-]{1,63}|\[[0-9A-Fa-f:.]+\])(:[0-9]{1,5})?$`)
	sftpUserRe    = regexp.MustCompile(`^[A-Za-z0-9._@-]{1,64}$`)
	hostKeyRe     = regexp.MustCompile(`^SHA256:[A-Za-z0-9+/]{43}$`)
	sftpDirRe     = regexp.MustCompile(`^/?[A-Za-z0-9._-]+(/[A-Za-z0-9._-]+)*$`)
	sftpPasswdMax = 256
)

func (r *RemoteStore) validateSFTP() error {
	switch {
	case !sftpHostRe.MatchString(r.Host) || len(r.Host) > 260:
		return errors.New("invalid SFTP server: use a host name or IP address, optionally with :port")
	case !sftpUserRe.MatchString(r.User):
		return errors.New("invalid SFTP user name")
	case r.Password == "" && r.PrivateKey == "":
		return errors.New("enter a password or a private key")
	case len(r.Password) > sftpPasswdMax || strings.ContainsAny(r.Password, "\x00\n\r"):
		return errors.New("invalid SFTP password")
	case len(r.PrivateKey) > 16<<10 || (r.PrivateKey != "" && !strings.Contains(r.PrivateKey, "PRIVATE KEY-----")):
		return errors.New("the private key must be in OpenSSH or PEM format")
	case !hostKeyRe.MatchString(r.HostKey):
		return errors.New("test the connection and trust the server's host key first")
	case !sftpDirRe.MatchString(r.Dir) || len(r.Dir) > 200 || strings.Contains("/"+r.Dir+"/", "/../") || strings.Contains("/"+r.Dir+"/", "/./"):
		return errors.New("invalid folder on the server: use letters, digits, . _ - and /")
	case r.Prefix != "":
		return errors.New("SFTP storage has no bucket folder")
	}
	return nil
}

// Describe names the storage in logs and the audit, without secrets.
func (r *RemoteStore) Describe() string {
	if r.Type == RemoteSFTP {
		return "sftp://" + r.User + "@" + r.Host + "/" + strings.TrimPrefix(r.Dir, "/")
	}
	return r.Endpoint + "/" + r.Bucket
}

// Root is the bucket folder all backups go below ("" or "<prefix>/").
func (r *RemoteStore) Root() string {
	if r.Prefix == "" {
		return ""
	}
	return r.Prefix + "/"
}

// ObjectDir is the bucket folder for one backup name: <prefix>/<kind>/<name>/.
func (r *RemoteStore) ObjectDir(kind, name string) string {
	return r.Root() + kind + "/" + name + "/"
}

// OffsiteFetch copies one backup from off-site storage back into the local backups.
type OffsiteFetch struct {
	Remote *RemoteStore `json:"remote"`
	Kind   string       `json:"kind"` // site | database | full
	Name   string       `json:"name"` // domain, engine-db or "server"
	File   string       `json:"file"` // backup file name, without .kpenc
}

var backupNameRe = regexp.MustCompile(`^(mysql|postgresql)-[a-z][a-z0-9_]{1,31}$`)

func (f *OffsiteFetch) Validate() error {
	if err := f.Remote.Validate(); err != nil {
		return err
	}
	switch f.Kind {
	case "site":
		if !ValidDomain(f.Name) {
			return errors.New("invalid website")
		}
	case "database":
		if !backupNameRe.MatchString(f.Name) {
			return errors.New("invalid database")
		}
	case "full":
		if f.Name != FullBackupName {
			return errors.New("invalid backup")
		}
	default:
		return errors.New("invalid backup kind")
	}
	if !ValidBackupFile(f.File) || !strings.HasPrefix(f.File, f.Name+"_") {
		return errors.New("invalid backup file")
	}
	return nil
}
