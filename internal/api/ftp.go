package api

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
	"github.com/kitepanel/kitepanel/internal/store"
)

// FTP / SFTP accounts. Passwords are returned once and never stored by the panel.

func ftpSpec(a *store.FTPAccount) spec.FTPAccount {
	return spec.FTPAccount{Username: a.Username, SiteUser: a.SiteUser, Domain: a.Domain, SFTP: a.SFTP, FTP: a.FTP}
}

// ftpAll lists every account except skip, for rebuilding the SSH configuration.
func (s *Server) ftpAll(ctx context.Context, skip string) ([]spec.FTPAccount, error) {
	list, err := s.store.ListFTP(ctx, nil)
	if err != nil {
		return nil, err
	}
	out := []spec.FTPAccount{}
	for _, a := range list {
		if a.ID != skip && a.Status != "deleting" {
			out = append(out, ftpSpec(a))
		}
	}
	return out, nil
}

func (s *Server) listFTP(w http.ResponseWriter, r *http.Request) {
	ids, err := s.allowedSites(r.Context(), userFrom(r.Context()))
	if err != nil {
		internalErr(w, r, err)
		return
	}
	list, err := s.store.ListFTP(r.Context(), ids)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	pure := false
	if sv, ok := s.local(r.Context()); ok {
		pure = hasApp(sv, "pureftpd", "")
	}
	writeJSON(w, 200, map[string]any{"accounts": list, "pureftpd": pure})
}

func (s *Server) loadFTP(w http.ResponseWriter, r *http.Request) (*store.FTPAccount, bool) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, 404, "account not found")
		return nil, false
	}
	a, err := s.store.FTPByID(r.Context(), id)
	if err != nil || !s.canAccessSite(r.Context(), userFrom(r.Context()), a.SiteID) {
		writeErr(w, 404, "account not found")
		return nil, false
	}
	return a, true
}

func (s *Server) createFTP(w http.ResponseWriter, r *http.Request) {
	var in struct {
		SiteID   string `json:"site_id"`
		Username string `json:"username"`
		Password string `json:"password"`
		SFTP     bool   `json:"sftp"`
		FTP      bool   `json:"ftp"`
		Note     string `json:"note"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if !s.canAccessSite(r.Context(), userFrom(r.Context()), in.SiteID) {
		writeErr(w, 422, "choose one of your websites")
		return
	}
	site, err := s.store.SiteByID(r.Context(), in.SiteID)
	if err != nil {
		writeErr(w, 422, "choose one of your websites")
		return
	}
	if site.Status == "deleting" {
		writeErr(w, 409, errSiteDeleting)
		return
	}
	if in.Password == "" {
		in.Password = randomPassword()
	}
	acc := spec.FTPAccount{Username: strings.ToLower(strings.TrimSpace(in.Username)), SiteUser: site.SysUser, Domain: site.Domain, SFTP: in.SFTP, FTP: in.FTP}
	if err := acc.ValidateNew(); err != nil {
		writeErr(w, 422, err.Error())
		return
	}
	if !spec.ValidFTPPassword(in.Password) {
		writeErr(w, 422, "password must be 12-64 characters: letters, digits and !@#%^*_+=.,:~-")
		return
	}
	if len(in.Note) > 255 {
		writeErr(w, 422, "note is too long")
		return
	}
	sv, err := s.onlineHost(r.Context())
	if err != nil {
		jobErr(w, r, err)
		return
	}
	if in.FTP && !hasApp(sv, "pureftpd", "") {
		writeErr(w, 409, "FTP needs Pure-FTPd: install it from the App Store (Tools) first, or use SFTP only")
		return
	}
	rec := &store.FTPAccount{SiteID: site.ID, Domain: site.Domain, Username: acc.Username, SFTP: acc.SFTP, FTP: acc.FTP, Note: strings.TrimSpace(in.Note)}
	if err := s.store.CreateFTP(r.Context(), rec); err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeErr(w, 409, "this username is already taken")
			return
		}
		internalErr(w, r, err)
		return
	}
	all, err := s.ftpAll(r.Context(), "")
	if err != nil {
		_ = s.store.DeleteFTP(r.Context(), rec.ID)
		internalErr(w, r, err)
		return
	}
	job, err := s.queueJob(r.Context(), actorID(r), &site.ID, spec.ActionFTP, "Create FTP account "+acc.Username, rec.ID,
		spec.FTPJob{Op: "create", Account: acc, Password: in.Password, All: all})
	if err != nil {
		_ = s.store.DeleteFTP(r.Context(), rec.ID)
		jobErr(w, r, err)
		return
	}
	s.audit(r, "ftp.created", acc.Username+" → "+site.Domain)
	writeJSON(w, 201, map[string]any{"account": rec, "password": in.Password, "job": job})
}

func (s *Server) ftpPassword(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Password string `json:"password"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	a, ok := s.loadFTP(w, r)
	if !ok {
		return
	}
	if a.Status == "pending" || a.Status == "deleting" {
		writeErr(w, 409, "wait for the current change to finish")
		return
	}
	if in.Password == "" {
		in.Password = randomPassword()
	}
	if !spec.ValidFTPPassword(in.Password) {
		writeErr(w, 422, "password must be 12-64 characters: letters, digits and !@#%^*_+=.,:~-")
		return
	}
	all, err := s.ftpAll(r.Context(), "")
	if err != nil {
		internalErr(w, r, err)
		return
	}
	job, err := s.queueJob(r.Context(), actorID(r), &a.SiteID, spec.ActionFTP, "Reset password of FTP account "+a.Username, a.ID,
		spec.FTPJob{Op: "password", Account: ftpSpec(a), Password: in.Password, All: all})
	if err != nil {
		jobErr(w, r, err)
		return
	}
	s.audit(r, "ftp.password_reset", a.Username)
	writeJSON(w, 202, map[string]any{"password": in.Password, "job": job})
}

func (s *Server) deleteFTP(w http.ResponseWriter, r *http.Request) {
	a, ok := s.loadFTP(w, r)
	if !ok {
		return
	}
	all, err := s.ftpAll(r.Context(), a.ID)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	// Marked first: the job may finish before this request does.
	if err := s.store.SetFTPStatus(r.Context(), a.ID, "deleting"); err != nil {
		internalErr(w, r, err)
		return
	}
	job, err := s.queueJob(r.Context(), actorID(r), &a.SiteID, spec.ActionFTP, "Delete FTP account "+a.Username, a.ID,
		spec.FTPJob{Op: "delete", Account: ftpSpec(a), All: all})
	if err != nil {
		_ = s.store.SetFTPStatus(context.WithoutCancel(r.Context()), a.ID, a.Status)
		jobErr(w, r, err)
		return
	}
	s.audit(r, "ftp.delete_requested", a.Username)
	writeJSON(w, 202, job)
}

// ftpDone settles the account record once its job ends.
func (s *Server) ftpDone(ctx context.Context, id string, res protocol.JobResult) {
	a, err := s.store.FTPByID(ctx, id)
	if err != nil {
		return
	}
	switch {
	case a.Status == "pending" && res.OK:
		_ = s.store.SetFTPStatus(ctx, id, "active")
	case a.Status == "pending" && res.Lost:
		// The login may exist on the server: keep it visible, so it can be deleted.
		_ = s.store.SetFTPStatus(ctx, id, "error")
	case a.Status == "pending":
		_ = s.store.DeleteFTP(ctx, id) // nothing was created; allow retrying the name
	case a.Status == "deleting" && res.OK:
		_ = s.store.DeleteFTP(ctx, id)
	case a.Status == "deleting":
		_ = s.store.SetFTPStatus(ctx, id, "error")
	}
}

// ftpServer changes Pure-FTPd's passive port range.
func (s *Server) ftpServer(w http.ResponseWriter, r *http.Request) {
	var in spec.FTPServer
	if !readJSON(w, r, &in) {
		return
	}
	if err := in.Validate(); err != nil {
		writeErr(w, 422, err.Error())
		return
	}
	sv, err := s.onlineHost(r.Context())
	if err != nil {
		jobErr(w, r, err)
		return
	}
	if !hasApp(sv, "pureftpd", "") {
		writeErr(w, 409, "install Pure-FTPd from the App Store first")
		return
	}
	job, err := s.queueJob(r.Context(), actorID(r), nil, spec.ActionFTPServer, "Configure Pure-FTPd", "", in)
	if err != nil {
		jobErr(w, r, err)
		return
	}
	s.audit(r, "ftp.server_configured", "")
	writeJSON(w, 202, job)
}
