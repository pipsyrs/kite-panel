package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"

	"github.com/kitepanel/kitepanel/internal/spec"
	"github.com/kitepanel/kitepanel/internal/store"
)

// protectCost keeps nginx fast: it checks the hash on every request to a protected page.
const protectCost = 8

func siteExtras(x *store.Site) *spec.SiteExtras {
	if x.Extras == "" {
		return nil
	}
	var e spec.SiteExtras
	if err := json.Unmarshal([]byte(x.Extras), &e); err != nil {
		slog.Error("cannot read website extras", "site", x.ID)
		return nil
	}
	return &e
}

type protectUserView struct {
	Name     string `json:"name"`
	Password string `json:"password,omitempty"` // write only; "" keeps the current one
}

type extrasView struct {
	Redirects []spec.Redirect `json:"redirects"`
	Protect   struct {
		Enabled bool              `json:"enabled"`
		Path    string            `json:"path"`
		Users   []protectUserView `json:"users"`
	} `json:"protect"`
	Maintenance spec.Maintenance `json:"maintenance"`
	PHP         spec.PHPSettings `json:"php"`
}

// getExtras never returns the password hashes.
func (s *Server) getExtras(w http.ResponseWriter, r *http.Request) {
	x, ok := s.loadSite(w, r)
	if !ok {
		return
	}
	var v extrasView
	v.Redirects, v.Protect.Path, v.Protect.Users = []spec.Redirect{}, "/", []protectUserView{}
	v.Maintenance.AllowIPs = []string{}
	if e := siteExtras(x); e != nil {
		if e.Redirects != nil {
			v.Redirects = e.Redirects
		}
		if p := e.Protect; p != nil {
			v.Protect.Enabled, v.Protect.Path = p.Enabled, p.Path
			for _, u := range p.Users {
				v.Protect.Users = append(v.Protect.Users, protectUserView{Name: u.Name})
			}
		}
		if m := e.Maintenance; m != nil {
			v.Maintenance.Enabled = m.Enabled
			if m.AllowIPs != nil {
				v.Maintenance.AllowIPs = m.AllowIPs
			}
		}
		if e.PHP != nil {
			v.PHP = *e.PHP
		}
	}
	writeJSON(w, 200, v)
}

// buildExtras turns the form into stored extras; users without a new password keep their hash.
func buildExtras(in extrasView, old *spec.SiteExtras) (*spec.SiteExtras, error) {
	e := &spec.SiteExtras{Redirects: in.Redirects}
	hashes := map[string]string{}
	if old != nil && old.Protect != nil {
		for _, u := range old.Protect.Users {
			hashes[u.Name] = u.Hash
		}
	}
	if in.Protect.Enabled || len(in.Protect.Users) > 0 {
		// Checked before hashing: every bcrypt hash costs CPU time.
		if len(in.Protect.Users) > spec.MaxProtectUsers {
			return nil, fmt.Errorf("at most %d users", spec.MaxProtectUsers)
		}
		p := &spec.Protect{Enabled: in.Protect.Enabled, Path: in.Protect.Path}
		if p.Path == "" {
			p.Path = "/"
		}
		for _, u := range in.Protect.Users {
			h := hashes[u.Name]
			if u.Password != "" {
				n := utf8.RuneCountInString(u.Password)
				if n < 8 || len(u.Password) > 72 {
					return nil, errors.New("passwords must be 8 to 72 characters")
				}
				b, err := bcrypt.GenerateFromPassword([]byte(u.Password), protectCost)
				if err != nil {
					return nil, err
				}
				h = string(b)
			}
			if h == "" {
				return nil, errors.New("set a password for " + u.Name)
			}
			p.Users = append(p.Users, spec.ProtectUser{Name: u.Name, Hash: h})
		}
		e.Protect = p
	}
	if in.Maintenance.Enabled || len(in.Maintenance.AllowIPs) > 0 {
		m := in.Maintenance
		e.Maintenance = &m
	}
	if in.PHP != (spec.PHPSettings{}) {
		ps := in.PHP
		e.PHP = &ps
	}
	if len(e.Redirects) == 0 {
		e.Redirects = nil
	}
	return e, nil
}

func (s *Server) putExtras(w http.ResponseWriter, r *http.Request) {
	var in extrasView
	if !readJSONLimit(w, r, &in, 256<<10) {
		return
	}
	x, ok := s.loadSiteForChange(w, r)
	if !ok {
		return
	}
	e, err := buildExtras(in, siteExtras(x))
	if err != nil {
		writeErr(w, 422, err.Error())
		return
	}
	if e.PHP != nil && x.Type != "php" {
		e.PHP = nil
	}
	if err := e.Validate(); err != nil {
		writeErr(w, 422, err.Error())
		return
	}
	raw := ""
	if !e.Empty() {
		b, _ := json.Marshal(e)
		raw = string(b)
	}
	if err := s.store.SetSiteExtras(r.Context(), x.ID, raw); err != nil {
		internalErr(w, r, err)
		return
	}
	x.Extras = raw
	detail := "updated"
	if e.Maintenance != nil && e.Maintenance.Enabled {
		detail = "maintenance on"
	}
	s.applySite(w, r, x, "site.extras", detail)
}
