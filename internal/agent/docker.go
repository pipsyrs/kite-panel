package agent

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
)

// Docker Engine API over the local unix socket. No SDK: the few endpoints we use are
// stable across Engine versions, and unversioned paths take the daemon's current API.

const dockerSock = "/var/run/docker.sock"

var dockerHTTP = &http.Client{
	Timeout: 12 * time.Second,
	Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", dockerSock)
	}},
}

type dockerErr struct {
	Message string `json:"message"`
}

func dockerDo(ctx context.Context, method, path string, q url.Values, out any) error {
	u := "http://docker" + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, nil)
	if err != nil {
		return err
	}
	res, err := dockerHTTP.Do(req)
	if err != nil {
		return userErr("Docker is not running")
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	if res.StatusCode >= 300 {
		var e dockerErr
		_ = json.Unmarshal(body, &e)
		switch {
		case e.Message != "":
			return userErr(e.Message) // Docker's own messages are safe and useful ("conflict: ...")
		case res.StatusCode == 404:
			return userErr("not found")
		}
		return userErr(fmt.Sprintf("Docker answered %d", res.StatusCode))
	}
	if out == nil {
		return nil
	}
	if raw, ok := out.(*[]byte); ok {
		*raw = body
		return nil
	}
	return json.Unmarshal(body, out)
}

func dockerAvailable() bool {
	_, err := os.Stat(dockerSock)
	return err == nil
}

// --- view models ---

type DContainer struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Image   string   `json:"image"`
	State   string   `json:"state"`
	Status  string   `json:"status"`
	Created int64    `json:"created"`
	Ports   []string `json:"ports"`
	Project string   `json:"project,omitempty"`
	Service string   `json:"service,omitempty"`
}

type DImage struct {
	ID      string   `json:"id"`
	Tags    []string `json:"tags"`
	Size    int64    `json:"size"`
	Created int64    `json:"created"`
	Used    int      `json:"used"`
}

type DVolume struct {
	Name    string `json:"name"`
	Driver  string `json:"driver"`
	Created string `json:"created"`
	Project string `json:"project,omitempty"`
	Used    int    `json:"used"`
}

type DNetwork struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Driver  string `json:"driver"`
	Scope   string `json:"scope"`
	Subnet  string `json:"subnet"`
	Builtin bool   `json:"builtin"`
	Used    int    `json:"used"`
}

type DProject struct {
	Name       string `json:"name"`
	Running    int    `json:"running"`
	Containers int    `json:"containers"`
	Managed    bool   `json:"managed"` // has a folder under ComposeRoot
	Modified   int64  `json:"modified,omitempty"`
}

const (
	labelProject = "com.docker.compose.project"
	labelService = "com.docker.compose.service"
)

type apiContainer struct {
	ID      string   `json:"Id"`
	Names   []string `json:"Names"`
	Image   string   `json:"Image"`
	ImageID string   `json:"ImageID"`
	State   string   `json:"State"`
	Status  string   `json:"Status"`
	Created int64    `json:"Created"`
	Ports   []struct {
		IP          string `json:"IP"`
		PrivatePort int    `json:"PrivatePort"`
		PublicPort  int    `json:"PublicPort"`
		Type        string `json:"Type"`
	} `json:"Ports"`
	Labels map[string]string `json:"Labels"`
	Mounts []struct {
		Name string `json:"Name"`
		Type string `json:"Type"`
	} `json:"Mounts"`
	NetworkSettings struct {
		Networks map[string]struct {
			NetworkID string `json:"NetworkID"`
		} `json:"Networks"`
	} `json:"NetworkSettings"`
}

func (c apiContainer) view() DContainer {
	d := DContainer{ID: shortID(c.ID), Image: c.Image, State: c.State, Status: c.Status, Created: c.Created,
		Project: c.Labels[labelProject], Service: c.Labels[labelService], Ports: []string{}}
	if len(c.Names) > 0 {
		d.Name = strings.TrimPrefix(c.Names[0], "/")
	}
	seen := map[string]bool{}
	for _, p := range c.Ports {
		s := fmt.Sprintf("%d/%s", p.PrivatePort, p.Type)
		if p.PublicPort > 0 {
			s = fmt.Sprintf("%d→%d/%s", p.PublicPort, p.PrivatePort, p.Type)
		}
		if !seen[s] {
			seen[s] = true
			d.Ports = append(d.Ports, s)
		}
	}
	return d
}

func shortID(id string) string {
	id = strings.TrimPrefix(id, "sha256:")
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

func containers(ctx context.Context) ([]apiContainer, error) {
	var list []apiContainer
	err := dockerDo(ctx, "GET", "/containers/json", url.Values{"all": {"1"}}, &list)
	return list, err
}

// --- RPC handlers ---

type dockerReq struct {
	ID     string `json:"id"`
	Action string `json:"action"`
	Tail   int    `json:"tail"`
	Name   string `json:"name"`
	File   string `json:"file"` // compose.yaml content
	Env    string `json:"env"`  // .env content
}

func (r *RPC) docker(fn func(context.Context, dockerReq) (any, error)) rpcHandler {
	return func(ctx context.Context, req protocol.Request) (any, error) {
		var q dockerReq
		if err := params(req, &q); err != nil {
			return nil, err
		}
		if q.ID != "" && !spec.ValidDockerID(q.ID) {
			return nil, userErr("invalid id")
		}
		if r.DryRun {
			return fakeDocker.handle(req.Kind, q)
		}
		if !dockerAvailable() && req.Kind != protocol.ReqDockerInfo {
			return nil, userErr("Docker is not installed. Install Docker Engine from the App Store.")
		}
		return fn(ctx, q)
	}
}

func dockerInfo(ctx context.Context, _ dockerReq) (any, error) {
	if !dockerAvailable() {
		return map[string]any{"installed": false}, nil
	}
	var info struct {
		ServerVersion     string `json:"ServerVersion"`
		Containers        int    `json:"Containers"`
		ContainersRunning int    `json:"ContainersRunning"`
		ContainersPaused  int    `json:"ContainersPaused"`
		ContainersStopped int    `json:"ContainersStopped"`
		Images            int    `json:"Images"`
		Driver            string `json:"Driver"`
		DockerRootDir     string `json:"DockerRootDir"`
		NCPU              int    `json:"NCPU"`
		MemTotal          int64  `json:"MemTotal"`
	}
	if err := dockerDo(ctx, "GET", "/info", nil, &info); err != nil {
		return map[string]any{"installed": true, "running": false}, nil
	}
	return map[string]any{"installed": true, "running": true, "version": info.ServerVersion, "containers": info.Containers,
		"running_containers": info.ContainersRunning, "paused": info.ContainersPaused, "stopped": info.ContainersStopped,
		"images": info.Images, "driver": info.Driver, "root": info.DockerRootDir, "cpus": info.NCPU, "memory": info.MemTotal}, nil
}

func dockerContainers(ctx context.Context, _ dockerReq) (any, error) {
	list, err := containers(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]DContainer, 0, len(list))
	for _, c := range list {
		out = append(out, c.view())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// containerActions: the Docker page only deletes; containers are run by Compose websites.
var containerActions = []string{"remove"}

func dockerAction(ctx context.Context, q dockerReq) (any, error) {
	if q.ID == "" || !slices.Contains(containerActions, q.Action) {
		return nil, userErr("invalid action")
	}
	err := dockerDo(ctx, "DELETE", "/containers/"+url.PathEscape(q.ID), url.Values{"force": {"1"}}, nil)
	return map[string]any{"ok": err == nil}, err
}

func dockerInspect(ctx context.Context, q dockerReq) (any, error) {
	var c struct {
		ID      string `json:"Id"`
		Name    string `json:"Name"`
		Created string `json:"Created"`
		Path    string `json:"Path"`
		Args    []string
		State   struct {
			Status    string `json:"Status"`
			StartedAt string `json:"StartedAt"`
			ExitCode  int    `json:"ExitCode"`
			Health    *struct {
				Status string `json:"Status"`
			} `json:"Health"`
		} `json:"State"`
		RestartCount int `json:"RestartCount"`
		Config       struct {
			Image  string            `json:"Image"`
			Env    []string          `json:"Env"`
			Labels map[string]string `json:"Labels"`
			Tty    bool              `json:"Tty"`
		} `json:"Config"`
		HostConfig struct {
			RestartPolicy struct {
				Name string `json:"Name"`
			} `json:"RestartPolicy"`
			Privileged  bool     `json:"Privileged"`
			NetworkMode string   `json:"NetworkMode"`
			CapAdd      []string `json:"CapAdd"`
		} `json:"HostConfig"`
		Mounts []struct {
			Type        string `json:"Type"`
			Name        string `json:"Name"`
			Source      string `json:"Source"`
			Destination string `json:"Destination"`
			RW          bool   `json:"RW"`
		} `json:"Mounts"`
		NetworkSettings struct {
			Networks map[string]struct {
				IPAddress string `json:"IPAddress"`
			} `json:"Networks"`
		} `json:"NetworkSettings"`
	}
	if err := dockerDo(ctx, "GET", "/containers/"+url.PathEscape(q.ID)+"/json", nil, &c); err != nil {
		return nil, err
	}
	// Environment values often hold secrets: only names leave the agent.
	env := make([]string, 0, len(c.Config.Env))
	for _, e := range c.Config.Env {
		k, _, _ := strings.Cut(e, "=")
		env = append(env, k)
	}
	nets := map[string]string{}
	for n, v := range c.NetworkSettings.Networks {
		nets[n] = v.IPAddress
	}
	health := ""
	if c.State.Health != nil {
		health = c.State.Health.Status
	}
	return map[string]any{"id": shortID(c.ID), "name": strings.TrimPrefix(c.Name, "/"), "created": c.Created, "command": strings.TrimSpace(c.Path + " " + strings.Join(c.Args, " ")),
		"status": c.State.Status, "started_at": c.State.StartedAt, "exit_code": c.State.ExitCode, "health": health, "restarts": c.RestartCount,
		"image": c.Config.Image, "env": env, "restart_policy": c.HostConfig.RestartPolicy.Name, "privileged": c.HostConfig.Privileged,
		"network_mode": c.HostConfig.NetworkMode, "cap_add": c.HostConfig.CapAdd, "mounts": c.Mounts, "networks": nets,
		"project": c.Config.Labels[labelProject]}, nil
}

func dockerLogs(ctx context.Context, q dockerReq) (any, error) {
	tail := q.Tail
	if tail <= 0 || tail > 5000 {
		tail = 500
	}
	var tty struct {
		Config struct {
			Tty bool `json:"Tty"`
		} `json:"Config"`
	}
	if err := dockerDo(ctx, "GET", "/containers/"+url.PathEscape(q.ID)+"/json", nil, &tty); err != nil {
		return nil, err
	}
	var raw []byte
	if err := dockerDo(ctx, "GET", "/containers/"+url.PathEscape(q.ID)+"/logs", url.Values{"stdout": {"1"}, "stderr": {"1"}, "timestamps": {"1"}, "tail": {strconv.Itoa(tail)}}, &raw); err != nil {
		return nil, err
	}
	if !tty.Config.Tty {
		raw = demux(raw)
	}
	return map[string]any{"output": string(bytes.ToValidUTF8(lastLines(raw, maxDockerLog), []byte("�")))}, nil
}

// maxDockerLog is how much of a container's log is shown. Control characters grow to six
// bytes in JSON, and the answer must stay below protocol.MaxMessage.
const maxDockerLog = 1 << 20

// lastLines keeps the whole lines in the last n bytes.
func lastLines(b []byte, n int) []byte {
	if len(b) <= n {
		return b
	}
	b = b[len(b)-n:]
	if i := bytes.IndexByte(b, '\n'); i >= 0 {
		b = b[i+1:]
	}
	return b
}

// demux strips Docker's 8-byte stream headers from non-TTY log output.
func demux(b []byte) []byte {
	var out bytes.Buffer
	for len(b) >= 8 {
		n := int(binary.BigEndian.Uint32(b[4:8]))
		if b[0] > 2 || n > len(b)-8 {
			return append(out.Bytes(), b...) // not multiplexed after all
		}
		out.Write(b[8 : 8+n])
		b = b[8+n:]
	}
	return out.Bytes()
}

func dockerImages(ctx context.Context, _ dockerReq) (any, error) {
	var list []struct {
		ID       string   `json:"Id"`
		RepoTags []string `json:"RepoTags"`
		Size     int64    `json:"Size"`
		Created  int64    `json:"Created"`
	}
	if err := dockerDo(ctx, "GET", "/images/json", nil, &list); err != nil {
		return nil, err
	}
	cs, _ := containers(ctx)
	used := map[string]int{}
	for _, c := range cs {
		used[c.ImageID]++
	}
	out := make([]DImage, 0, len(list))
	for _, i := range list {
		tags := slices.DeleteFunc(i.RepoTags, func(t string) bool { return t == "<none>:<none>" })
		if tags == nil {
			tags = []string{}
		}
		out = append(out, DImage{ID: shortID(i.ID), Tags: tags, Size: i.Size, Created: i.Created, Used: used[i.ID]})
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Created > out[b].Created })
	return out, nil
}

func dockerImageRemove(ctx context.Context, q dockerReq) (any, error) {
	if q.ID == "" {
		return nil, userErr("invalid image")
	}
	return map[string]any{"ok": true}, dockerDo(ctx, "DELETE", "/images/"+url.PathEscape(q.ID), nil, nil)
}

func dockerVolumes(ctx context.Context, _ dockerReq) (any, error) {
	var res struct {
		Volumes []struct {
			Name      string            `json:"Name"`
			Driver    string            `json:"Driver"`
			CreatedAt string            `json:"CreatedAt"`
			Labels    map[string]string `json:"Labels"`
		} `json:"Volumes"`
	}
	if err := dockerDo(ctx, "GET", "/volumes", nil, &res); err != nil {
		return nil, err
	}
	cs, _ := containers(ctx)
	used := map[string]int{}
	for _, c := range cs {
		for _, m := range c.Mounts {
			if m.Type == "volume" {
				used[m.Name]++
			}
		}
	}
	out := make([]DVolume, 0, len(res.Volumes))
	for _, v := range res.Volumes {
		out = append(out, DVolume{Name: v.Name, Driver: v.Driver, Created: v.CreatedAt, Project: v.Labels[labelProject], Used: used[v.Name]})
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Name < out[b].Name })
	return out, nil
}

func dockerVolumeRemove(ctx context.Context, q dockerReq) (any, error) {
	if q.ID == "" {
		return nil, userErr("invalid volume")
	}
	return map[string]any{"ok": true}, dockerDo(ctx, "DELETE", "/volumes/"+url.PathEscape(q.ID), nil, nil)
}

var builtinNetworks = []string{"bridge", "host", "none"}

func dockerNetworks(ctx context.Context, _ dockerReq) (any, error) {
	var list []struct {
		ID     string `json:"Id"`
		Name   string `json:"Name"`
		Driver string `json:"Driver"`
		Scope  string `json:"Scope"`
		IPAM   struct {
			Config []struct {
				Subnet string `json:"Subnet"`
			} `json:"Config"`
		} `json:"IPAM"`
	}
	if err := dockerDo(ctx, "GET", "/networks", nil, &list); err != nil {
		return nil, err
	}
	cs, _ := containers(ctx)
	used := map[string]int{}
	for _, c := range cs {
		for _, n := range c.NetworkSettings.Networks {
			used[n.NetworkID]++
		}
	}
	out := make([]DNetwork, 0, len(list))
	for _, n := range list {
		d := DNetwork{ID: shortID(n.ID), Name: n.Name, Driver: n.Driver, Scope: n.Scope, Builtin: slices.Contains(builtinNetworks, n.Name), Used: used[n.ID]}
		if len(n.IPAM.Config) > 0 {
			d.Subnet = n.IPAM.Config[0].Subnet
		}
		out = append(out, d)
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Name < out[b].Name })
	return out, nil
}

func dockerNetworkRemove(ctx context.Context, q dockerReq) (any, error) {
	if q.ID == "" || slices.Contains(builtinNetworks, q.ID) {
		return nil, userErr("this network cannot be removed")
	}
	return map[string]any{"ok": true}, dockerDo(ctx, "DELETE", "/networks/"+url.PathEscape(q.ID), nil, nil)
}

// --- Compose projects (files under spec.ComposeRoot) ---

func composeRoot() string {
	if fsSandbox != "" {
		return strings.TrimSuffix(fsSandbox, "/") + spec.ComposeRoot
	}
	return spec.ComposeRoot
}

func composeDir(name string) string { return filepath.Join(composeRoot(), name) }

// projectList merges panel-managed folders with the projects running containers belong to.
func projectList(cs []DContainer) []DProject {
	byName := map[string]*DProject{}
	if ents, err := os.ReadDir(composeRoot()); err == nil {
		for _, e := range ents {
			if e.IsDir() && spec.ValidComposeName(e.Name()) {
				p := &DProject{Name: e.Name(), Managed: true}
				if fi, err := os.Stat(filepath.Join(composeDir(e.Name()), "compose.yaml")); err == nil {
					p.Modified = fi.ModTime().Unix()
				}
				byName[e.Name()] = p
			}
		}
	}
	for _, c := range cs {
		if c.Project == "" {
			continue
		}
		p := byName[c.Project]
		if p == nil {
			p = &DProject{Name: c.Project}
			byName[c.Project] = p
		}
		p.Containers++
		if c.State == "running" {
			p.Running++
		}
	}
	out := make([]DProject, 0, len(byName))
	for _, p := range byName {
		out = append(out, *p)
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Name < out[b].Name })
	return out
}

func dockerProjects(ctx context.Context, _ dockerReq) (any, error) {
	list, _ := containers(ctx)
	cs := make([]DContainer, 0, len(list))
	for _, c := range list {
		cs = append(cs, c.view())
	}
	return projectList(cs), nil
}

func projectGet(_ context.Context, q dockerReq) (any, error) {
	if !spec.ValidComposeName(q.Name) {
		return nil, userErr("invalid project name")
	}
	file, err := os.ReadFile(filepath.Join(composeDir(q.Name), "compose.yaml"))
	if err != nil {
		return nil, userErr("project not found")
	}
	env, _ := os.ReadFile(filepath.Join(composeDir(q.Name), ".env"))
	return map[string]any{"name": q.Name, "file": string(file), "env": string(env), "dir": filepath.Join(spec.ComposeRoot, q.Name)}, nil
}

// DockerRun executes a docker.job.
func (e *Executor) DockerRun(ctx context.Context, j spec.DockerJob) error {
	if err := j.Validate(); err != nil {
		return err
	}
	if !e.DryRun && !dockerAvailable() {
		return errors.New("Docker is not installed")
	}
	compose := func(args ...string) error {
		dir := composeDir(j.Project)
		if _, err := os.Stat(filepath.Join(dir, "compose.yaml")); err != nil && !e.DryRun {
			return errors.New("project has no compose.yaml in " + filepath.Join(spec.ComposeRoot, j.Project))
		}
		return e.cmd(ctx, "docker", append([]string{"compose", "--project-directory", dir, "-p", j.Project}, args...)...)
	}
	switch j.Op {
	case "compose_delete":
		args := []string{"down", "--remove-orphans"}
		if j.Volumes {
			args = append(args, "--volumes")
		}
		_ = compose(args...)
		e.Log("remove " + filepath.Join(spec.ComposeRoot, j.Project))
		if fsSandbox != "" || !e.DryRun {
			return os.RemoveAll(composeDir(j.Project))
		}
		return nil
	case "prune":
		args := []string{"system", "prune", "--force"}
		if j.Volumes {
			args = append(args, "--volumes")
		}
		return e.cmd(ctx, "docker", args...)
	}
	return nil
}

// --- dry-run fake daemon so the UI can be built without Docker ---

type fakeDaemon struct {
	sync.Mutex
	containers []DContainer
	images     []DImage
	volumes    []DVolume
	networks   []DNetwork
}

var fakeDocker = func() *fakeDaemon {
	now := time.Now().Unix()
	return &fakeDaemon{
		containers: []DContainer{
			{ID: "3f2a9c1d7e40", Name: "blog-db-1", Image: "mariadb:11", State: "running", Status: "Up 3 days", Created: now - 260000, Ports: []string{"3306/tcp"}, Project: "blog", Service: "db"},
			{ID: "8b71e0a4c912", Name: "blog-web-1", Image: "ghost:5-alpine", State: "running", Status: "Up 3 days", Created: now - 259000, Ports: []string{"127.0.0.1:2368→2368/tcp"}, Project: "blog", Service: "web"},
			{ID: "c04d55f1aa37", Name: "uptime-kuma", Image: "louislam/uptime-kuma:1", State: "exited", Status: "Exited (0) 2 hours ago", Created: now - 900000, Ports: []string{}},
		},
		images: []DImage{
			{ID: "a1b2c3d4e5f6", Tags: []string{"mariadb:11"}, Size: 402_000_000, Created: now - 2_000_000, Used: 1},
			{ID: "b2c3d4e5f6a1", Tags: []string{"ghost:5-alpine"}, Size: 580_000_000, Created: now - 1_500_000, Used: 1},
			{ID: "c3d4e5f6a1b2", Tags: []string{"louislam/uptime-kuma:1"}, Size: 470_000_000, Created: now - 5_000_000, Used: 1},
			{ID: "d4e5f6a1b2c3", Tags: []string{}, Size: 120_000_000, Created: now - 9_000_000},
		},
		volumes: []DVolume{
			{Name: "blog_db", Driver: "local", Created: time.Unix(now-260000, 0).Format(time.RFC3339), Project: "blog", Used: 1},
			{Name: "kuma-data", Driver: "local", Created: time.Unix(now-900000, 0).Format(time.RFC3339), Used: 1},
		},
		networks: []DNetwork{
			{ID: "1a2b3c4d5e6f", Name: "bridge", Driver: "bridge", Scope: "local", Subnet: "172.17.0.0/16", Builtin: true, Used: 1},
			{ID: "2b3c4d5e6f1a", Name: "host", Driver: "host", Scope: "local", Builtin: true},
			{ID: "3c4d5e6f1a2b", Name: "none", Driver: "null", Scope: "local", Builtin: true},
			{ID: "4d5e6f1a2b3c", Name: "blog_default", Driver: "bridge", Scope: "local", Subnet: "172.18.0.0/16", Used: 2},
		},
	}
}()

func (f *fakeDaemon) handle(kind string, q dockerReq) (any, error) {
	f.Lock()
	defer f.Unlock()
	switch kind {
	case protocol.ReqDockerInfo:
		running := 0
		for _, c := range f.containers {
			if c.State == "running" {
				running++
			}
		}
		return map[string]any{"installed": true, "running": true, "version": "28.3.0 (dry-run)", "containers": len(f.containers), "running_containers": running,
			"stopped": len(f.containers) - running, "images": len(f.images), "driver": "overlay2", "root": "/var/lib/docker", "cpus": 4, "memory": int64(8 << 30)}, nil
	case protocol.ReqDockerContainers:
		return slices.Clone(f.containers), nil
	case protocol.ReqDockerAction:
		i := slices.IndexFunc(f.containers, func(c DContainer) bool { return c.ID == q.ID || c.Name == q.ID })
		if i < 0 || !slices.Contains(containerActions, q.Action) {
			return nil, userErr("not found")
		}
		f.containers = slices.Delete(f.containers, i, i+1)
		return map[string]any{"ok": true}, nil
	case protocol.ReqDockerInspect:
		i := slices.IndexFunc(f.containers, func(c DContainer) bool { return c.ID == q.ID || c.Name == q.ID })
		if i < 0 {
			return nil, userErr("not found")
		}
		c := f.containers[i]
		return map[string]any{"id": c.ID, "name": c.Name, "image": c.Image, "status": c.State, "command": "docker-entrypoint.sh", "env": []string{"PATH", "TZ"},
			"restart_policy": "unless-stopped", "network_mode": "bridge", "networks": map[string]string{"bridge": "172.17.0.2"}, "mounts": []any{}, "restarts": 0, "project": c.Project}, nil
	case protocol.ReqDockerLogs:
		var b strings.Builder
		for i := 0; i < 20; i++ {
			fmt.Fprintf(&b, "%s [dry-run] sample log line %d for %s\n", time.Now().Add(time.Duration(i-20)*time.Minute).UTC().Format(time.RFC3339), i+1, q.ID)
		}
		return map[string]any{"output": b.String()}, nil
	case protocol.ReqDockerImages:
		return slices.Clone(f.images), nil
	case protocol.ReqDockerImageRemove:
		i := slices.IndexFunc(f.images, func(x DImage) bool { return x.ID == q.ID })
		if i < 0 {
			return nil, userErr("not found")
		}
		if f.images[i].Used > 0 {
			return nil, userErr("conflict: unable to delete " + q.ID + " (image is being used by a container)")
		}
		f.images = slices.Delete(f.images, i, i+1)
		return map[string]any{"ok": true}, nil
	case protocol.ReqDockerVolumes:
		return slices.Clone(f.volumes), nil
	case protocol.ReqDockerVolumeRemove:
		i := slices.IndexFunc(f.volumes, func(x DVolume) bool { return x.Name == q.ID })
		if i < 0 {
			return nil, userErr("not found")
		}
		if f.volumes[i].Used > 0 {
			return nil, userErr("volume is in use")
		}
		f.volumes = slices.Delete(f.volumes, i, i+1)
		return map[string]any{"ok": true}, nil
	case protocol.ReqDockerNetworks:
		return slices.Clone(f.networks), nil
	case protocol.ReqDockerNetworkRemove:
		i := slices.IndexFunc(f.networks, func(x DNetwork) bool { return x.ID == q.ID || x.Name == q.ID })
		if i < 0 || f.networks[i].Builtin {
			return nil, userErr("this network cannot be removed")
		}
		f.networks = slices.Delete(f.networks, i, i+1)
		return map[string]any{"ok": true}, nil
	case protocol.ReqDockerProjects:
		return projectList(f.containers), nil
	case protocol.ReqDockerProjectGet:
		return projectGet(context.Background(), q)
	}
	return nil, userErr(protocol.UnknownRequest)
}
