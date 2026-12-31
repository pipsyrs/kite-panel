package api

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kitepanel/kitepanel/internal/spec"
	"github.com/kitepanel/kitepanel/internal/store"
	"github.com/kitepanel/kitepanel/internal/wpkit"
	"github.com/kitepanel/kitepanel/internal/wpremote"
)

// WordPress websites on other servers, reached through the connector plugin. They belong to no
// website of this server, so only admins see them.

const maxRemotes = 500

type remoteRow struct {
	ID        string `json:"id"`
	URL       string `json:"url"`
	Name      string `json:"name"` // the address without https://
	Title     string `json:"title,omitempty"`
	Version   string `json:"version,omitempty"`
	New       string `json:"new,omitempty"`
	PHP       string `json:"php_version,omitempty"`
	Connector string `json:"connector,omitempty"`
	Updates   int    `json:"updates"`
	CreatedAt int64  `json:"created_at"`
	CheckedAt int64  `json:"checked_at"` // 0: not looked at yet
	Checking  bool   `json:"checking,omitempty"`
	Error     string `json:"error,omitempty"`
}

func remoteName(x *store.WPRemote) string { return strings.TrimPrefix(x.URL, "https://") }

func remoteInfo(x *store.WPRemote) *wpremote.Info {
	var i wpremote.Info
	if x.Data == "" || json.Unmarshal([]byte(x.Data), &i) != nil {
		return nil
	}
	return &i
}

func (s *Server) remoteRow(x *store.WPRemote) *remoteRow {
	row := &remoteRow{ID: x.ID, URL: x.URL, Name: remoteName(x), CreatedAt: x.CreatedAt, CheckedAt: x.CheckedAt, Error: x.Error, Checking: s.wpRemote.busy(x.ID)}
	if i := remoteInfo(x); i != nil {
		row.Title, row.Version, row.New, row.PHP, row.Connector, row.Updates = i.Title, i.Version, i.New, i.PHP, i.Connector, wpUpdates(&i.WPInfo)
	}
	return row
}

// remoteSite opens the key of a connection.
func (s *Server) remoteSite(x *store.WPRemote) (wpremote.Site, error) {
	plain, err := s.sealer.Open(x.Key)
	if err != nil {
		return wpremote.Site{}, errors.New("the key of this connection cannot be read: connect the website again")
	}
	seed, err := base64.StdEncoding.DecodeString(plain)
	if err != nil || len(seed) != ed25519.SeedSize {
		return wpremote.Site{}, errors.New("the key of this connection cannot be read: connect the website again")
	}
	return wpremote.Site{URL: x.URL, ID: x.RemoteID, Key: ed25519.NewKeyFromSeed(seed)}, nil
}

// lookRemote asks a website about itself and keeps the answer.
func (s *Server) lookRemote(ctx context.Context, x *store.WPRemote, refresh bool) (*wpremote.Info, error) {
	site, err := s.remoteSite(x)
	if err != nil {
		return nil, err
	}
	i, err := s.remotes.Info(ctx, site, refresh)
	if err != nil {
		_ = s.store.SetWPRemoteInfo(ctx, x.ID, "", err.Error())
		return nil, err
	}
	b, err := json.Marshal(i)
	if err != nil {
		return nil, err
	}
	return i, s.store.SetWPRemoteInfo(ctx, x.ID, string(b), "")
}

func (s *Server) startRemoteChecks(ctx context.Context, l []*store.WPRemote) {
	ctx = context.WithoutCancel(ctx)
	by := map[string]*store.WPRemote{}
	ids := []string{}
	for _, x := range l {
		by[x.ID] = x
		ids = append(ids, x.ID)
	}
	s.wpRemote.start(ids, func(id string) { _, _ = s.lookRemote(ctx, by[id], true) }) // a failure is shown in the list
}

func (s *Server) listRemotes(w http.ResponseWriter, r *http.Request) {
	l, err := s.store.ListWPRemotes(r.Context())
	if err != nil {
		internalErr(w, r, err)
		return
	}
	due := []*store.WPRemote{}
	for _, x := range l {
		if age := time.Since(time.Unix(x.CheckedAt, 0)); age > wpCheckEvery || age > wpRetryAfter && x.Error != "" {
			due = append(due, x)
		}
	}
	s.startRemoteChecks(r.Context(), due)
	rows := []*remoteRow{}
	for _, x := range l {
		rows = append(rows, s.remoteRow(x))
	}
	writeJSON(w, 200, map[string]any{"sites": rows, "connector": wpkit.ConnectorVersion})
}

// addRemote connects a website with a connection code, or with a sign-in that installs the
// plugin. The password is used for that one sign-in and neither stored nor logged.
func (s *Server) addRemote(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Code     string `json:"code"`
		URL      string `json:"url"` // the website, or its sign-in page
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	ctx := r.Context()
	l, err := s.store.ListWPRemotes(ctx)
	if err != nil {
		internalErr(w, r, err)
		return
	}
	if len(l) >= maxRemotes {
		writeErr(w, 409, "no more than "+strconv.Itoa(maxRemotes)+" websites can be connected")
		return
	}
	way := "code"
	if in.Code == "" {
		if in.URL == "" || in.Username == "" || in.Password == "" || len(in.Username) > 200 || len(in.Password) > 1000 {
			writeErr(w, 422, "enter the address, user name and password")
			return
		}
		way = "sign-in"
		if in.Code, err = s.remotes.Install(ctx, in.URL, in.Username, in.Password); err != nil {
			writeErr(w, 422, err.Error())
			return
		}
	} else if err := s.sameSite(in.URL, in.Code); err != nil {
		writeErr(w, 422, err.Error())
		return
	}
	site, err := s.remotes.Pair(ctx, in.Code, s.panelName())
	if err != nil {
		writeErr(w, 422, err.Error())
		return
	}
	x := &store.WPRemote{URL: site.URL, RemoteID: site.ID, Key: s.sealer.Seal(base64.StdEncoding.EncodeToString(site.Key.Seed()))}
	if err := s.store.SaveWPRemote(ctx, x); err != nil {
		internalErr(w, r, err)
		return
	}
	s.audit(r, "wpremote.connected", remoteName(x)+" ("+way+")")
	s.startRemoteChecks(ctx, []*store.WPRemote{x})
	writeJSON(w, 201, s.remoteRow(x))
}

// sameSite catches a code copied from another website than the one that was typed.
func (s *Server) sameSite(typed, code string) error {
	if typed == "" {
		return nil
	}
	if !strings.Contains(typed, "://") {
		typed = "https://" + typed
	}
	u, err := url.Parse(strings.TrimSpace(typed))
	if err != nil {
		return errors.New("the address of the website is not valid")
	}
	from, err := wpremote.CodeSite(code)
	if err != nil {
		return err
	}
	c, _ := url.Parse(from)
	bare := func(h string) string { return strings.TrimPrefix(strings.ToLower(h), "www.") }
	if bare(u.Host) != bare(c.Host) {
		return fmt.Errorf("this code belongs to %s, not to %s", c.Host, u.Host)
	}
	return nil
}

func (s *Server) connectorFile(w http.ResponseWriter, r *http.Request) {
	b, err := wpkit.ConnectorZip()
	if err != nil {
		internalErr(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="kitepanel-connector.zip"`)
	_, _ = w.Write(b)
}

func (s *Server) checkRemotes(w http.ResponseWriter, r *http.Request) {
	var in struct {
		IDs []string `json:"ids"` // none: all
	}
	if !readJSON(w, r, &in) {
		return
	}
	l, err := s.store.ListWPRemotes(r.Context())
	if err != nil {
		internalErr(w, r, err)
		return
	}
	if len(in.IDs) > 0 {
		l = slices.DeleteFunc(l, func(x *store.WPRemote) bool { return !slices.Contains(in.IDs, x.ID) })
	}
	s.startRemoteChecks(r.Context(), l)
	writeJSON(w, 202, map[string]int{"sites": len(l)})
}

func (s *Server) loadRemote(w http.ResponseWriter, r *http.Request) (*store.WPRemote, bool) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, 404, "website not found")
		return nil, false
	}
	x, err := s.store.WPRemoteByID(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, 404, "website not found")
		return nil, false
	}
	if err != nil {
		internalErr(w, r, err)
		return nil, false
	}
	return x, true
}

type remoteDetail struct {
	*remoteRow
	Info *wpremote.Info `json:"info"` // null: it never answered
}

func (s *Server) writeRemote(w http.ResponseWriter, x *store.WPRemote, i *wpremote.Info) {
	writeJSON(w, 200, remoteDetail{s.remoteRow(x), i})
}

func (s *Server) getRemote(w http.ResponseWriter, r *http.Request) {
	if x, ok := s.loadRemote(w, r); ok {
		s.writeRemote(w, x, remoteInfo(x))
	}
}

func (s *Server) checkRemote(w http.ResponseWriter, r *http.Request) {
	x, ok := s.loadRemote(w, r)
	if !ok {
		return
	}
	i, err := s.lookRemote(r.Context(), x, true)
	if err != nil {
		writeErr(w, 502, err.Error())
		return
	}
	if x, err = s.store.WPRemoteByID(r.Context(), x.ID); err != nil {
		internalErr(w, r, err)
		return
	}
	s.writeRemote(w, x, i)
}

func (s *Server) loginRemote(w http.ResponseWriter, r *http.Request) {
	var in wpUserInput
	if !readJSON(w, r, &in) {
		return
	}
	x, ok := s.loadRemote(w, r)
	if !ok {
		return
	}
	site, err := s.remoteSite(x)
	if err != nil {
		writeErr(w, 409, err.Error())
		return
	}
	link, err := s.remotes.Login(r.Context(), site, in.User)
	if err != nil {
		writeErr(w, 502, err.Error())
		return
	}
	s.audit(r, "wpremote.login", remoteName(x))
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]string{"url": link})
}

// dropRemote takes a website off the list. The website itself stays; it is told to forget the
// panel, and when it cannot be reached the key is gone here all the same.
func (s *Server) dropRemote(w http.ResponseWriter, r *http.Request) {
	x, ok := s.loadRemote(w, r)
	if !ok {
		return
	}
	told := false
	if site, err := s.remoteSite(x); err == nil {
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		told = s.remotes.Disconnect(ctx, site) == nil
		cancel()
	}
	if err := s.store.DeleteWPRemote(context.WithoutCancel(r.Context()), x.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
		internalErr(w, r, err)
		return
	}
	s.audit(r, "wpremote.disconnected", remoteName(x))
	writeJSON(w, 200, map[string]bool{"told": told})
}

func (s *Server) changeRemote(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Ops       []spec.WPOp `json:"ops"`
		UpdateAll bool        `json:"update_all"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	x, ok := s.loadRemote(w, r)
	if !ok {
		return
	}
	before := remoteInfo(x)
	title := "Change WordPress of "
	if in.UpdateAll {
		if before == nil {
			writeErr(w, 409, "check the website first")
			return
		}
		in.Ops = wpUpdateOps(&before.WPInfo)
		if len(in.Ops) == 0 {
			writeErr(w, 409, "everything is up to date")
			return
		}
	}
	if len(in.Ops) == 0 || len(in.Ops) > spec.MaxWPOps {
		writeErr(w, 422, "invalid WordPress task")
		return
	}
	names := []string{}
	for _, o := range in.Ops {
		if err := o.Validate(); err != nil {
			writeErr(w, 422, err.Error())
			return
		}
		names = append(names, o.Title())
	}
	if !slices.ContainsFunc(in.Ops, func(o spec.WPOp) bool { return o.Do != "update" }) {
		title = "Update WordPress of "
	}
	site, err := s.remoteSite(x)
	if err != nil {
		writeErr(w, 409, err.Error())
		return
	}
	job, err := s.runJobOnce(r.Context(), actorID(r), spec.ActionWPRemote, title+remoteName(x), x.ID, func(ctx context.Context, log func(string)) error {
		return s.runRemote(ctx, x, site, in.Ops, before, log)
	})
	if err != nil {
		jobErr(w, r, err)
		return
	}
	s.audit(r, "wpremote.changed", remoteName(x)+": "+strings.Join(names[:min(len(names), 5)], ", "))
	writeJSON(w, 202, job)
}

func (s *Server) runRemote(ctx context.Context, x *store.WPRemote, site wpremote.Site, ops []spec.WPOp, before *wpremote.Info, log func(string)) error {
	var failed []string
	refresh := false
	for n, o := range ops {
		log(fmt.Sprintf("==> [%d/%d] %s", n+1, len(ops)+1, o.Title()))
		refresh = refresh || o.Do != "activate" && o.Do != "deactivate"
		if err := s.remotes.Change(ctx, site, o, before, log); err != nil {
			log("ERROR: " + err.Error())
			failed = append(failed, o.Title())
		}
	}
	log(fmt.Sprintf("==> [%d/%d] Checking the website", len(ops)+1, len(ops)+1))
	if _, err := s.lookRemote(ctx, x, refresh); err != nil {
		return fmt.Errorf("the website does not answer after the change: %w", err)
	}
	if len(failed) > 0 {
		return fmt.Errorf("%d of %d did not work (see log): %s", len(failed), len(ops), strings.Join(failed[:min(len(failed), 5)], ", "))
	}
	return nil
}

// runJobOnce is queueJobOnce for work the panel does itself.
func (s *Server) runJobOnce(ctx context.Context, userID *string, action, title, ref string, run func(context.Context, func(string)) error) (*store.Job, error) {
	sv, ok := s.local(ctx)
	if !ok {
		return nil, conflict("no server agent is enrolled: run the installer first")
	}
	target, _ := json.Marshal(map[string]string{"id": ref})
	params, _ := json.Marshal(map[string]string{"title": title, "id": ref})
	s.onceMu.Lock()
	defer s.onceMu.Unlock()
	open, err := s.store.ListJobs(ctx, nil, "", action, true, 500)
	if err != nil {
		return nil, err
	}
	for _, j := range open {
		if jobTarget(j.Params) == string(target) {
			return nil, errJobRunning
		}
	}
	job := &store.Job{ServerID: sv.ID, UserID: userID, Action: action, Params: string(params)}
	if err := s.store.CreateJob(ctx, job); err != nil {
		return nil, err
	}
	s.hub.RunLocal(ctx, job, run)
	return job, nil
}
