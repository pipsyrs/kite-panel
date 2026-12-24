package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"

	"github.com/kitepanel/kitepanel/internal/auth"
	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
)

// File manager. The scope is decided here, never by the browser: admins get the whole
// server, everyone else only the folders of websites assigned to them.

const uploadChunk = 2 << 20

type fileReq struct {
	Site      string   `json:"site,omitempty"`
	Path      string   `json:"path"`
	To        string   `json:"to,omitempty"`
	Paths     []string `json:"paths,omitempty"`
	Content   *string  `json:"content,omitempty"`
	Mode      string   `json:"mode,omitempty"`
	Owner     string   `json:"owner,omitempty"`
	Group     string   `json:"group,omitempty"`
	Recursive bool     `json:"recursive,omitempty"`
	CreateNew bool     `json:"create_new,omitempty"`
	Name      string   `json:"name,omitempty"`
	Format    string   `json:"format,omitempty"`
}

// fileScope resolves ?site= (or body.site) to a scope the user may use.
func (s *Server) fileScope(ctx context.Context, siteID string) (spec.FSScope, string, bool) {
	u := userFrom(ctx)
	if siteID == "" {
		if !auth.AllSites(u.Role) {
			return spec.FSScope{}, "", false
		}
		return spec.FSScope{Root: "/"}, "server", true
	}
	if !s.canAccessSite(ctx, u, siteID) {
		return spec.FSScope{}, "", false
	}
	site, err := s.store.SiteByID(ctx, siteID)
	if err != nil {
		return spec.FSScope{}, "", false
	}
	return spec.FSScope{Root: spec.WebRoot + "/" + site.Domain, Owner: site.SysUser, Flat: site.Flat}, site.Domain, true
}

func cleanPath(p string) string { return path.Clean("/" + p) }

// agentFS sends one fs.* request; code/msg describe a failure.
func (s *Server) agentFS(ctx context.Context, kind string, p map[string]any) (json.RawMessage, int, string) {
	sv, err := s.onlineHost(ctx)
	if err != nil {
		return nil, 409, "the server agent is offline"
	}
	raw, _ := json.Marshal(p)
	res, err := s.hub.Request(ctx, sv.ID, protocol.Request{Kind: kind, Params: raw})
	switch {
	case err != nil:
		return nil, 504, "the server agent did not answer"
	case res.Error != "":
		return nil, 422, res.Error
	}
	return res.Data, 0, ""
}

// fileCall is agentFS that writes the error response itself.
func (s *Server) fileCall(w http.ResponseWriter, r *http.Request, kind string, p map[string]any) (json.RawMessage, bool) {
	data, code, msg := s.agentFS(r.Context(), kind, p)
	if code != 0 {
		writeErr(w, code, msg)
		return nil, false
	}
	return data, true
}

func (s *Server) filesGet(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		site := q.Get("site")
		scope, _, ok := s.fileScope(r.Context(), site)
		if !ok {
			writeErr(w, 404, "folder not found")
			return
		}
		if data, ok := s.fileCall(w, r, kind, map[string]any{"scope": scope, "path": cleanPath(q.Get("path"))}); ok {
			writeRaw(w, data)
		}
	}
}

// filesPost handles every JSON mutation; audit records what was done where.
func (s *Server) filesPost(kind, action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in fileReq
		if !readJSONLimit(w, r, &in, 6<<20) {
			return
		}
		scope, label, ok := s.fileScope(r.Context(), in.Site)
		if !ok {
			writeErr(w, 404, "folder not found")
			return
		}
		if len(in.Paths) > 1000 {
			writeErr(w, 400, "too many items")
			return
		}
		for i := range in.Paths {
			in.Paths[i] = cleanPath(in.Paths[i])
		}
		p := map[string]any{"scope": scope, "path": cleanPath(in.Path), "paths": in.Paths, "mode": in.Mode, "owner": in.Owner,
			"group": in.Group, "recursive": in.Recursive, "create_new": in.CreateNew}
		if in.To != "" {
			p["to"] = cleanPath(in.To)
		}
		if in.Content != nil {
			p["content"] = *in.Content
		}
		data, ok := s.fileCall(w, r, kind, p)
		if !ok {
			return
		}
		target := label + ":" + cleanPath(in.Path)
		if len(in.Paths) > 0 {
			target = label + ":" + strings.Join(in.Paths, ", ")
		}
		if in.To != "" {
			target += " -> " + cleanPath(in.To)
		}
		if in.Mode != "" {
			target += " " + in.Mode
		}
		if in.Owner != "" {
			target += " " + in.Owner + ":" + in.Group
		}
		s.audit(r, action, truncate(target, 500))
		writeRaw(w, data)
	}
}

// filesUpload takes one raw chunk: ?site=&path=&offset=&done=1.
func (s *Server) filesUpload(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	site := q.Get("site")
	scope, label, ok := s.fileScope(r.Context(), site)
	if !ok {
		writeErr(w, 404, "folder not found")
		return
	}
	offset, err := strconv.ParseInt(q.Get("offset"), 10, 64)
	if err != nil || offset < 0 {
		writeErr(w, 400, "invalid offset")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, uploadChunk))
	if err != nil {
		writeErr(w, 413, "chunk too large")
		return
	}
	done := q.Get("done") == "1"
	p := cleanPath(q.Get("path"))
	data, ok := s.fileCall(w, r, protocol.ReqFSUpload, map[string]any{"scope": scope, "path": p, "offset": offset, "done": done,
		"data": base64.StdEncoding.EncodeToString(body)})
	if !ok {
		return
	}
	if done {
		s.audit(r, "file.upload", truncate(label+":"+p, 500))
	}
	writeRaw(w, data)
}

// filesDownload streams a file from the agent in 1 MiB chunks.
func (s *Server) filesDownload(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	site := q.Get("site")
	scope, label, ok := s.fileScope(r.Context(), site)
	if !ok {
		writeErr(w, 404, "file not found")
		return
	}
	p := cleanPath(q.Get("path"))
	var offset int64
	for {
		data, code, msg := s.agentFS(r.Context(), protocol.ReqFSChunk, map[string]any{"scope": scope, "path": p, "offset": offset})
		if code != 0 {
			if offset == 0 {
				writeErr(w, code, msg)
			}
			return // mid-stream: the short body fails the download
		}
		var c struct {
			Data string `json:"data"`
			Size int64  `json:"size"`
			EOF  bool   `json:"eof"`
		}
		if json.Unmarshal(data, &c) != nil {
			return
		}
		b, err := base64.StdEncoding.DecodeString(c.Data)
		if err != nil {
			return
		}
		if offset == 0 {
			s.audit(r, "file.download", truncate(label+":"+p, 500))
			h := w.Header()
			h.Set("Content-Type", "application/octet-stream")
			h.Set("Content-Length", strconv.FormatInt(c.Size, 10))
			h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(p)}))
			h.Set("X-Content-Type-Options", "nosniff")
			h.Set("Cache-Control", "no-store")
		}
		if _, err := w.Write(b); err != nil {
			return
		}
		offset += int64(len(b))
		if c.EOF || len(b) == 0 || r.Context().Err() != nil {
			return
		}
	}
}

// filesArchive queues compress / extract as a job.
func (s *Server) filesArchive(action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in fileReq
		if !readJSON(w, r, &in) {
			return
		}
		scope, label, ok := s.fileScope(r.Context(), in.Site)
		if !ok {
			writeErr(w, 404, "folder not found")
			return
		}
		a := spec.FilesArchive{Scope: scope, Dir: cleanPath(in.Path), Name: in.Name, Format: in.Format}
		if action == spec.ActionCompress {
			if in.Format != "zip" && in.Format != "tar.gz" {
				writeErr(w, 400, "format must be zip or tar.gz")
				return
			}
			if len(in.Paths) == 0 || len(in.Paths) > 1000 {
				writeErr(w, 400, "choose 1-1000 items")
				return
			}
			for _, p := range in.Paths {
				if p == "" || p == "." || p == ".." || strings.ContainsAny(p, "/\x00") {
					writeErr(w, 400, "invalid item name")
					return
				}
			}
			a.Paths = in.Paths
		}
		if in.Name == "" || in.Name == "." || in.Name == ".." || len(in.Name) > 255 || strings.ContainsAny(in.Name, "/\x00") {
			writeErr(w, 400, "invalid archive name")
			return
		}
		u := userFrom(r.Context())
		var siteID *string
		if in.Site != "" {
			siteID = &in.Site
		}
		verb := map[string]string{spec.ActionCompress: "Compress", spec.ActionExtract: "Extract"}[action]
		job, err := s.queueJobOnce(r.Context(), &u.ID, siteID, action, verb+" "+in.Name, "", a, map[string]any{"path": path.Join(a.Dir, in.Name)})
		if err != nil {
			jobErr(w, r, err)
			return
		}
		s.audit(r, "file."+strings.ToLower(verb), truncate(label+":"+path.Join(a.Dir, in.Name), 500))
		writeJSON(w, 202, job)
	}
}

// fileSites lists the scopes the user can open.
func (s *Server) fileSites(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r.Context())
	ids, err := s.allowedSites(r.Context(), u)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	sites, err := s.userSites(r.Context(), ids)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	type scope struct {
		Site   string `json:"site"`
		Label  string `json:"label"`
		Root   string `json:"root"`
		Server bool   `json:"server,omitempty"`
	}
	out := []scope{}
	if auth.AllSites(u.Role) {
		out = append(out, scope{Label: "Server", Root: "/", Server: true})
	}
	for _, x := range sites {
		out = append(out, scope{Site: x.ID, Label: x.Domain, Root: spec.WebRoot + "/" + x.Domain})
	}
	writeJSON(w, 200, out)
}
