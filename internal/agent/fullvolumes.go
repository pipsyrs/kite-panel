package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/kitepanel/kitepanel/internal/spec"
)

// Docker Compose websites keep databases and uploads in named volumes, outside the website
// folder. A full backup carries them, and whether the project was running.

type fullCompose struct {
	Domain  string       `json:"domain"`
	Running bool         `json:"running"`
	Volumes []fullVolume `json:"volumes,omitempty"`
}

type fullVolume struct {
	Name string `json:"name"` // in Docker, e.g. kp_shop_com_db
	Key  string `json:"key"`  // in compose.yaml, e.g. db
}

const (
	composeProjectLabel = "com.docker.compose.project"
	composeVolumeLabel  = "com.docker.compose.volume"
)

var volumeNameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,200}$`)

func volumeMember(name string) string { return "volumes/" + name + ".tar.gz" }

// validFor reports whether the volume belongs to the website: a crafted manifest must not
// reach the volumes of other projects.
func (v fullVolume) validFor(domain string) bool {
	return volumeNameRe.MatchString(v.Name) && volumeNameRe.MatchString(v.Key) && v.Name == spec.ComposeProject(domain)+"_"+v.Key
}

func runningContainers(ctx context.Context, project string) []string {
	ids, _ := dockerLines(ctx, "ps", "-q", "--filter", "label="+composeProjectLabel+"="+project, "--filter", "status=running")
	return ids
}

// volumeDir is where Docker keeps a local volume's files.
func volumeDir(ctx context.Context, name string) (dir, key string, err error) {
	out, err := exec.CommandContext(ctx, "docker", "volume", "inspect", name).Output()
	if err != nil {
		return "", "", errors.New("volume not found")
	}
	var vols []struct {
		Driver     string
		Mountpoint string
		Labels     map[string]string
		Options    map[string]string
	}
	if json.Unmarshal(out, &vols) != nil || len(vols) != 1 {
		return "", "", errors.New("volume not found")
	}
	v := vols[0]
	if v.Driver != "local" || len(v.Options) > 0 || !filepath.IsAbs(v.Mountpoint) || filepath.Base(v.Mountpoint) != "_data" {
		return "", "", errors.New("only plain local volumes can be backed up")
	}
	return v.Mountpoint, v.Labels[composeVolumeLabel], nil
}

// backupCompose archives the volumes of a compose website into dir. Running containers are
// paused meanwhile: a database copied while it writes may not open again.
func (e *Executor) backupCompose(ctx context.Context, domain, dir string, warn func(string)) *fullCompose {
	if e.DryRun || !fileExists(composeConfPath(domain)) || !dockerAvailable() {
		return nil
	}
	project := spec.ComposeProject(domain)
	running := runningContainers(ctx, project)
	c := &fullCompose{Domain: domain, Running: len(running) > 0}
	names, err := dockerLines(ctx, "volume", "ls", "-q", "--filter", "label="+composeProjectLabel+"="+project)
	if err != nil {
		warn("website " + domain + " volumes: " + err.Error())
	}
	if len(names) == 0 {
		return c
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		warn("website " + domain + " volumes: " + err.Error())
		return c
	}
	if len(running) > 0 {
		// Also after a stopped job: the website must not stay frozen.
		defer func() {
			cctx, cancel := cleanupContext(ctx)
			defer cancel()
			_ = e.cmd(cctx, "docker", append([]string{"unpause"}, running...)...)
		}()
		if err := e.cmd(ctx, "docker", append([]string{"pause"}, running...)...); err != nil {
			warn("website " + domain + ": its containers could not be paused, so their data may be inconsistent")
		}
	}
	for _, n := range names {
		src, key, err := volumeDir(ctx, n)
		v := fullVolume{Name: n, Key: key}
		if err == nil && !v.validFor(domain) {
			err = errors.New("unexpected volume name")
		}
		if err == nil {
			err = e.cmdQuietTar(ctx, "--create", "--gzip", "--numeric-owner", "--file", filepath.Join(dir, n+".tar.gz"), "--warning=no-file-changed", "-C", src, ".")
		}
		if err != nil {
			warn("website " + domain + " volume " + n + ": " + err.Error())
			_ = os.Remove(filepath.Join(dir, n+".tar.gz"))
			continue
		}
		c.Volumes = append(c.Volumes, v)
	}
	return c
}

// cmdQuietTar runs tar; exit code 1 only means that files changed while they were read.
func (e *Executor) cmdQuietTar(ctx context.Context, args ...string) error {
	e.Log("$ tar " + strings.Join(args, " "))
	out, err := exec.CommandContext(ctx, "tar", args...).CombinedOutput()
	e.logOutput(string(out))
	var ee *exec.ExitError
	if err != nil && !(errors.As(err, &ee) && ee.ExitCode() == 1) {
		return errors.New("could not create the archive")
	}
	return nil
}

func manifestVolume(m *fullManifest, member string) (domain string, v fullVolume, ok bool) {
	for _, c := range m.Compose {
		for _, v := range c.Volumes {
			if volumeMember(v.Name) == member {
				return c.Domain, v, v.validFor(c.Domain)
			}
		}
	}
	return "", fullVolume{}, false
}

// restoreVolume replaces a volume's contents; its project's containers are stopped first.
func (e *Executor) restoreVolume(ctx context.Context, domain string, v fullVolume, r io.Reader) error {
	if e.DryRun {
		e.Log("would restore the volume " + v.Name)
		return nil
	}
	if !dockerAvailable() {
		return errors.New("Docker is not installed")
	}
	project := spec.ComposeProject(domain)
	if ids := runningContainers(ctx, project); len(ids) > 0 {
		if err := e.cmd(ctx, "docker", append([]string{"stop"}, ids...)...); err != nil {
			return errors.New("its containers could not be stopped")
		}
	}
	all, err := dockerLines(ctx, "volume", "ls", "-q")
	if err != nil {
		return err
	}
	if !slices.Contains(all, v.Name) {
		if err := e.cmd(ctx, "docker", "volume", "create", "--label", composeProjectLabel+"="+project, "--label", composeVolumeLabel+"="+v.Key, v.Name); err != nil {
			return errors.New("the volume could not be created")
		}
	}
	dst, key, err := volumeDir(ctx, v.Name)
	if err != nil {
		return err
	}
	if key != v.Key {
		return errors.New("a volume with this name belongs to something else")
	}
	// Unpacked next to the data and swapped in, so a damaged archive changes nothing.
	stage := filepath.Join(filepath.Dir(dst), ".kp-restore")
	_ = os.RemoveAll(stage)
	if err := os.Mkdir(stage, 0o700); err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	c := exec.CommandContext(ctx, "tar", "--extract", "--gzip", "--numeric-owner", "--preserve-permissions", "--file", "-", "-C", stage)
	c.Stdin = r
	e.Log("$ " + strings.Join(c.Args, " ") + " < " + volumeMember(v.Name))
	if out, err := c.CombinedOutput(); err != nil {
		e.logOutput(string(out))
		return errors.New("could not extract the volume: its files were not changed")
	}
	old := dst + ".kp-old"
	_ = os.RemoveAll(old)
	if err := os.Rename(dst, old); err != nil {
		return err
	}
	if err := os.Rename(stage, dst); err != nil {
		_ = os.Rename(old, dst)
		return err
	}
	return os.RemoveAll(old)
}

// startCompose brings back the projects that were running when the backup was made.
func (e *Executor) startCompose(ctx context.Context, m *fullManifest, sites []spec.FullSite, warn func(string)) {
	for _, c := range m.Compose {
		i := slices.IndexFunc(sites, func(s spec.FullSite) bool { return s.Domain == c.Domain })
		if i < 0 || !c.Running {
			continue
		}
		if e.DryRun {
			e.Log("would start the containers of " + c.Domain)
			continue
		}
		err := errors.New("Docker is not installed")
		if dockerAvailable() {
			err = e.composeUp(ctx, spec.Site{Domain: c.Domain, User: sites[i].User, Flat: sites[i].Flat})
		}
		if err != nil && e.startStopped(ctx, spec.ComposeProject(c.Domain)) {
			err = nil // not created anew, but running again with the restored data
		}
		if err != nil {
			warn(fmt.Sprintf("website %s: its containers did not start (%s). Start them in its App tab", c.Domain, err))
		}
	}
}

// startStopped starts a project's existing containers again.
func (e *Executor) startStopped(ctx context.Context, project string) bool {
	ids, err := dockerLines(ctx, "ps", "-aq", "--filter", "label="+composeProjectLabel+"="+project)
	return err == nil && len(ids) > 0 && e.cmd(ctx, "docker", append([]string{"start"}, ids...)...) == nil
}
