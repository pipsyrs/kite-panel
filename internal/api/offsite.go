package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"

	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
)

// offsiteKey holds the sealed off-site storage settings (never returned by GET /api/settings).
const offsiteKey = "offsite"

type offsiteConfig struct {
	Enabled bool `json:"enabled"` // copy every new backup to the bucket
	spec.RemoteStore
}

// offsite returns the stored settings with secrets, or nil when none are saved.
func (s *Server) offsite(ctx context.Context) *offsiteConfig {
	kv, err := s.store.Settings(ctx)
	if err != nil || kv[offsiteKey] == "" {
		return nil
	}
	plain, err := s.sealer.Open(kv[offsiteKey])
	if err != nil {
		slog.Error("cannot decrypt the off-site storage settings")
		return nil
	}
	var c offsiteConfig
	if json.Unmarshal([]byte(plain), &c) != nil {
		return nil
	}
	return &c
}

// offsiteRemote is what a new backup job carries, or nil when copying is off.
func (s *Server) offsiteRemote(ctx context.Context) *spec.RemoteStore {
	if c := s.offsite(ctx); c != nil && c.Enabled {
		r := c.RemoteStore
		return &r
	}
	return nil
}

type offsiteView struct {
	Enabled bool   `json:"enabled"`
	Type    string `json:"type"` // s3 | sftp
	// SFTP
	Host       string `json:"host"`
	User       string `json:"user"`
	Password   string `json:"password,omitempty"`    // write only
	PrivateKey string `json:"private_key,omitempty"` // write only
	HostKey    string `json:"host_key"`
	Dir        string `json:"dir"`
	PassSet    bool   `json:"password_set"`
	KeySet     bool   `json:"private_key_set"`
	ClearPw    bool   `json:"clear_password,omitempty"`
	ClearKey   bool   `json:"clear_private_key,omitempty"`
	// S3
	Endpoint      string `json:"endpoint"`
	Region        string `json:"region"`
	Bucket        string `json:"bucket"`
	Prefix        string `json:"prefix"`
	AccessKey     string `json:"access_key"`
	SecretKey     string `json:"secret_key,omitempty"` // write only
	PathStyle     bool   `json:"path_style"`
	Passphrase    string `json:"passphrase,omitempty"` // write only
	Keep          int    `json:"keep"`
	Configured    bool   `json:"configured"`
	SecretSet     bool   `json:"secret_key_set"`
	PassphraseSet bool   `json:"passphrase_set"`
	ClearPass     bool   `json:"clear_passphrase,omitempty"`
}

func (s *Server) getOffsite(w http.ResponseWriter, r *http.Request) {
	v := offsiteView{Type: "s3", Region: "auto", Keep: 14, Dir: "kitepanel-backups"}
	if c := s.offsite(r.Context()); c != nil {
		v = offsiteView{Enabled: c.Enabled, Type: c.Type, Endpoint: c.Endpoint, Region: c.Region, Bucket: c.Bucket, Prefix: c.Prefix,
			AccessKey: c.AccessKey, PathStyle: c.PathStyle, Keep: c.Keep, Configured: true,
			SecretSet: c.SecretKey != "", PassphraseSet: c.Passphrase != "",
			Host: c.Host, User: c.User, HostKey: c.HostKey, Dir: c.Dir, PassSet: c.Password != "", KeySet: c.PrivateKey != ""}
		if v.Type == "" {
			v.Type = "s3"
		}
	}
	writeJSON(w, 200, v)
}

// offsiteInput merges the form with the stored secrets (empty secret fields keep them).
func (s *Server) offsiteInput(w http.ResponseWriter, r *http.Request, test bool) (*offsiteConfig, bool) {
	var in offsiteView
	if !readJSON(w, r, &in) {
		return nil, false
	}
	c := offsiteConfig{Enabled: in.Enabled, RemoteStore: spec.RemoteStore{Passphrase: in.Passphrase, Keep: in.Keep}}
	if in.Type == spec.RemoteSFTP {
		c.Type = spec.RemoteSFTP
		c.Host, c.User = strings.TrimSpace(strings.TrimPrefix(in.Host, "sftp://")), strings.TrimSpace(in.User)
		c.Password, c.PrivateKey = in.Password, strings.TrimSpace(strings.ReplaceAll(in.PrivateKey, "\r\n", "\n"))
		if c.PrivateKey != "" {
			c.PrivateKey += "\n"
		}
		c.HostKey, c.Dir = strings.TrimSpace(in.HostKey), strings.TrimSuffix(strings.TrimSpace(in.Dir), "/")
	} else if in.Type == "s3" || in.Type == "" {
		c.Endpoint = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(in.Endpoint, "https://"), "http://")))
		c.Region, c.Bucket, c.Prefix = strings.TrimSpace(in.Region), strings.TrimSpace(in.Bucket), strings.Trim(strings.TrimSpace(in.Prefix), "/")
		c.AccessKey, c.SecretKey, c.PathStyle = strings.TrimSpace(in.AccessKey), in.SecretKey, in.PathStyle
		c.Endpoint = strings.TrimSuffix(c.Endpoint, "/")
	} else {
		writeErr(w, 422, "invalid storage type")
		return nil, false
	}
	if old := s.offsite(r.Context()); old != nil {
		// Empty secret fields keep the stored ones, unless the storage itself changed.
		sameSFTP := old.Type == c.Type && old.Host == c.Host && old.User == c.User
		if c.Type == "" && old.Type == "" && c.SecretKey == "" {
			c.SecretKey = old.SecretKey
		}
		if c.Type == spec.RemoteSFTP && sameSFTP {
			if c.Password == "" && !in.ClearPw {
				c.Password = old.Password
			}
			if c.PrivateKey == "" && !in.ClearKey {
				c.PrivateKey = old.PrivateKey
			}
		}
		if c.Passphrase == "" && !in.ClearPass {
			c.Passphrase = old.Passphrase
		}
	}
	check := c.RemoteStore
	if test && check.Type == spec.RemoteSFTP && check.HostKey == "" {
		check.HostKey = "SHA256:" + strings.Repeat("A", 43) // the test fetches the real one
	}
	if err := check.Validate(); err != nil {
		writeErr(w, 422, err.Error())
		return nil, false
	}
	return &c, true
}

func (s *Server) putOffsite(w http.ResponseWriter, r *http.Request) {
	c, ok := s.offsiteInput(w, r, false)
	if !ok {
		return
	}
	b, _ := json.Marshal(c)
	if err := s.store.SetSettings(r.Context(), map[string]string{offsiteKey: s.sealer.Seal(string(b))}); err != nil {
		internalErr(w, r, err)
		return
	}
	detail := c.Describe()
	if c.Passphrase != "" {
		detail += " (encrypted)"
	}
	s.audit(r, "backup.offsite", detail)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) deleteOffsite(w http.ResponseWriter, r *http.Request) {
	if err := s.store.SetSettings(r.Context(), map[string]string{offsiteKey: ""}); err != nil {
		internalErr(w, r, err)
		return
	}
	s.audit(r, "backup.offsite", "removed")
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// testOffsite checks the form's values (with stored secrets) from the server itself. An SFTP
// server without a trusted host key answers with its key instead.
func (s *Server) testOffsite(w http.ResponseWriter, r *http.Request) {
	c, ok := s.offsiteInput(w, r, true)
	if !ok {
		return
	}
	data, code, msg := s.agentFS(r.Context(), protocol.ReqOffsiteTest, toMap(c.RemoteStore))
	if code != 0 {
		writeErr(w, code, msg)
		return
	}
	writeRaw(w, data)
}

func (s *Server) listOffsite(w http.ResponseWriter, r *http.Request) {
	c := s.offsite(r.Context())
	if c == nil {
		writeErr(w, 409, "set up off-site storage first")
		return
	}
	if data, ok := s.fileCall(w, r, protocol.ReqOffsiteList, toMap(c.RemoteStore)); ok {
		writeRaw(w, data)
	}
}

// fetchOffsite copies a backup from the bucket back to this server, ready to restore.
func (s *Server) fetchOffsite(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Kind string `json:"kind"`
		Name string `json:"name"`
		File string `json:"file"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	c := s.offsite(r.Context())
	if c == nil {
		writeErr(w, 409, "set up off-site storage first")
		return
	}
	f := spec.OffsiteFetch{Remote: &c.RemoteStore, Kind: in.Kind, Name: in.Name, File: in.File}
	if err := f.Validate(); err != nil {
		writeErr(w, 422, err.Error())
		return
	}
	job, err := s.queueJobOnce(r.Context(), actorID(r), nil, spec.ActionOffsiteFetch, "Download backup "+in.File+" from off-site storage", "", f,
		map[string]any{"kind": in.Kind, "name": in.Name, "file": in.File})
	if err != nil {
		jobErr(w, r, err)
		return
	}
	s.audit(r, "backup.offsite_fetch", in.Kind+"/"+in.Name+"/"+in.File)
	writeJSON(w, 202, job)
}

func toMap(v any) map[string]any {
	b, _ := json.Marshal(v)
	m := map[string]any{}
	_ = json.Unmarshal(b, &m)
	return m
}
