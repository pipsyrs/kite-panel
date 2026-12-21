package spec

import (
	"errors"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Service control

type Service struct {
	App     string `json:"app"`
	Version string `json:"version"`
	Op      string `json:"op"` // start | stop | restart | reload
}

func (s *Service) Validate() error {
	if !slices.Contains([]string{"start", "stop", "restart", "reload"}, s.Op) {
		return errors.New("invalid service operation")
	}
	return nil
}

// AppConfig carries user-tuned settings for an installed app.
type AppConfig struct {
	App     string            `json:"app"`
	Version string            `json:"version"`
	Values  map[string]string `json:"values"`
}

// AppFile replaces a raw configuration file listed in the app's catalog entry.
type AppFile struct {
	App     string `json:"app"`
	Version string `json:"version"`
	Path    string `json:"path"`
	Content string `json:"content"`
}

const MaxAppFile = 1 << 20

func (f AppFile) Validate() error {
	if !strings.HasPrefix(f.Path, "/") || strings.Contains(f.Path, "..") || len(f.Content) > MaxAppFile || !utf8.ValidString(f.Content) || strings.ContainsRune(f.Content, 0) {
		return errors.New("invalid file")
	}
	return nil
}

// DBTools publishes phpMyAdmin / pgAdmin on a separate HTTPS port under a secret path.
type DBTools struct {
	Port       int    `json:"port"`
	Secret     string `json:"secret"`
	PHP        string `json:"php,omitempty"` // PHP version that runs phpMyAdmin
	PhpMyAdmin bool   `json:"phpmyadmin"`
	PgAdmin    bool   `json:"pgadmin"`
	Webmail    bool   `json:"webmail,omitempty"`  // Roundcube, in phpMyAdmin's PHP pool
	PgEmail    string `json:"pg_email,omitempty"` // first pgAdmin login (only on first setup)
	PgPassword string `json:"pg_password,omitempty"`
}

var (
	toolSecretRe = regexp.MustCompile(`^[A-Za-z0-9]{16,40}$`)
	phpVersionRe = regexp.MustCompile(`^[0-9]\.[0-9]{1,2}$`)
	emailRe      = regexp.MustCompile(`^[A-Za-z0-9._%+-]{1,64}@[A-Za-z0-9.-]{1,190}\.[A-Za-z]{2,24}$`)
)

func (t DBTools) Validate() error {
	switch {
	case t.Port < 1 || t.Port > 65535 || t.Port == 22 || t.Port == 80 || t.Port == 443:
		return errors.New("choose a free port other than 22, 80 and 443")
	case !toolSecretRe.MatchString(t.Secret):
		return errors.New("invalid secret path")
	case !t.PhpMyAdmin && !t.PgAdmin && !t.Webmail:
		return errors.New("nothing to publish")
	case (t.PhpMyAdmin || t.Webmail) && !phpVersionRe.MatchString(t.PHP):
		return errors.New("phpMyAdmin and webmail need a PHP version")
	case t.PgEmail != "" && !emailRe.MatchString(t.PgEmail):
		return errors.New("invalid email address")
	case t.PgEmail != "" && (len(t.PgPassword) < 8 || len(t.PgPassword) > 128 || strings.ContainsFunc(t.PgPassword, unicode.IsControl)):
		return errors.New("the pgAdmin password needs 8–128 characters")
	}
	return nil
}
