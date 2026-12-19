// Package updater updates the panel and agent binaries from signed GitHub releases.
//
// A release must carry kitepanel_linux_<arch>.tar.gz and kitepanel_linux_<arch>.tar.gz.sig,
// where .sig is the base64 ed25519 signature of the tarball made with the release key.
// The tarball holds a VERSION file, so the signature covers the version too: an old signed
// release offered under a newer tag is refused.
// The public key is compiled in (-ldflags "-X .../updater.PublicKey=<base64>"); without it
// updates are refused, so an unsigned build can never auto-update.
package updater

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// PublicKey is set at build time.
var PublicKey = ""

type Release struct {
	Version     string `json:"version"`
	Notes       string `json:"notes"`
	URL         string `json:"url"`
	PublishedAt string `json:"published_at"`
	Prerelease  bool   `json:"prerelease"`
	assetURL    string
	sigURL      string
}

type Updater struct {
	Repo    string
	Current string
	BinPath string
	Member  string // file in the release tarball that replaces BinPath
	APIBase string // GitHub API root; tests point it elsewhere
	WebBase string // GitHub itself
	client  *http.Client
}

// New updates the running panel binary.
func New(repo, current string) *Updater {
	return ForMember(repo, current, "kitepanel")
}

// ForMember updates the running program with another file of the tarball (the agent).
func ForMember(repo, current, member string) *Updater {
	bin, _ := os.Executable()
	bin, _ = filepath.EvalSymlinks(bin)
	return &Updater{Repo: repo, Current: current, BinPath: bin, Member: member, APIBase: "https://api.github.com", WebBase: "https://github.com", client: &http.Client{Timeout: 5 * time.Minute}}
}

// AgentMember is the agent's file name in the release tarball.
func AgentMember() string { return "kite-agent-linux-" + runtime.GOARCH }

// ApplyVersion installs exactly the given release version; it refuses downgrades.
func (u *Updater) ApplyVersion(ctx context.Context, version string) error {
	if !u.Newer(version) {
		return fmt.Errorf("version %s is not newer than %s", version, u.Current)
	}
	r, err := u.byTag(ctx, "v"+version)
	if err != nil {
		return err
	}
	return u.Apply(ctx, r)
}

func (u *Updater) Signed() bool { return PublicKey != "" }

type ghRelease struct {
	TagName     string `json:"tag_name"`
	Body        string `json:"body"`
	HTMLURL     string `json:"html_url"`
	PublishedAt string `json:"published_at"`
	Prerelease  bool   `json:"prerelease"`
	Draft       bool   `json:"draft"`
	Assets      []struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
	} `json:"assets"`
}

var tagPathRe = regexp.MustCompile(`/releases/tag/v([0-9][0-9A-Za-z.+-]{0,60})$`)

// NewestTag returns the version of the newest stable release from where GitHub's
// /releases/latest points. It costs no API request; Latest has the details.
func (u *Updater) NewestTag(ctx context.Context) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, u.WebBase+"/"+u.Repo+"/releases/latest", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "KitePanel")
	c := *u.client
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := c.Do(req)
	if err != nil {
		return "", err
	}
	res.Body.Close()
	m := tagPathRe.FindStringSubmatch(res.Header.Get("Location"))
	if m == nil {
		return "", fmt.Errorf("github: no newest release (HTTP %d)", res.StatusCode)
	}
	return m[1], nil
}

// Latest returns the newest release for the channel ("stable" or "beta").
func (u *Updater) Latest(ctx context.Context, channel string) (*Release, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u.APIBase+"/repos/"+u.Repo+"/releases?per_page=20", nil)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "KitePanel")
	res, err := u.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("github: HTTP %d", res.StatusCode)
	}
	var rels []ghRelease
	if err := json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(&rels); err != nil {
		return nil, err
	}
	asset := fmt.Sprintf("kitepanel_linux_%s.tar.gz", runtime.GOARCH)
	for _, r := range rels {
		if r.Draft || (r.Prerelease && channel != "beta") {
			continue
		}
		out := &Release{Version: strings.TrimPrefix(r.TagName, "v"), Notes: r.Body, URL: r.HTMLURL, PublishedAt: r.PublishedAt, Prerelease: r.Prerelease}
		if !strings.HasPrefix(out.URL, "https://") {
			out.URL = "" // the panel links to it: never a javascript: or http: address
		}
		for _, a := range r.Assets {
			switch a.Name {
			case asset:
				out.assetURL = a.URL
			case asset + ".sig":
				out.sigURL = a.URL
			}
		}
		if out.assetURL != "" && out.sigURL != "" {
			return out, nil
		}
	}
	return nil, errors.New("no release with assets for this platform")
}

// Newer reports whether v is a higher semantic version than the running one.
func (u *Updater) Newer(v string) bool { return compare(v, u.Current) > 0 }

// Compare compares two versions like "1.2.3" or "1.2.3-dev" (a suffix sorts before the release).
func Compare(a, b string) int { return compare(a, b) }

// Apply downloads, verifies and swaps the binary. The caller restarts the process afterwards.
func (u *Updater) Apply(ctx context.Context, r *Release) error {
	return u.ApplyLog(ctx, r, func(string) {}, func(string, int) {})
}

// ApplyLog is Apply reporting each stage to log, and to step as "download" (with the
// percentage downloaded) then "install".
func (u *Updater) ApplyLog(ctx context.Context, r *Release, log func(string), step func(name string, pct int)) error {
	log(fmt.Sprintf("Downloading kitepanel_linux_%s.tar.gz (v%s) and verifying its signature", runtime.GOARCH, r.Version))
	step("download", 0)
	bin, err := u.verified(ctx, r, func(pct int) { step("download", pct) })
	if err != nil {
		return err
	}
	log("Signature verified: installing the new binary (the current one is kept for roll back)")
	step("install", 0)
	return u.swap(bin)
}

// Reinstall downloads the running version again and replaces the binary when it differs
// (a damaged or tampered file). It reports whether the binary was replaced.
func (u *Updater) Reinstall(ctx context.Context) (bool, error) {
	if !u.Signed() {
		return false, ErrUnsigned
	}
	r, err := u.byTag(ctx, "v"+u.Current)
	if err != nil {
		return false, err
	}
	bin, err := u.verified(ctx, r, nil)
	if err != nil {
		return false, err
	}
	cur, err := os.ReadFile(u.BinPath)
	if err == nil && sha256.Sum256(cur) == sha256.Sum256(bin) {
		return false, nil
	}
	return true, u.swap(bin)
}

// ErrUnsigned means the build cannot verify releases.
var ErrUnsigned = errors.New("this build has no release public key; self-update is disabled")

func (u *Updater) byTag(ctx context.Context, tag string) (*Release, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u.APIBase+"/repos/"+u.Repo+"/releases/tags/"+tag, nil)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "KitePanel")
	res, err := u.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("github: HTTP %d", res.StatusCode)
	}
	var g ghRelease
	if err := json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(&g); err != nil {
		return nil, err
	}
	asset := fmt.Sprintf("kitepanel_linux_%s.tar.gz", runtime.GOARCH)
	out := &Release{Version: strings.TrimPrefix(g.TagName, "v")}
	for _, a := range g.Assets {
		switch a.Name {
		case asset:
			out.assetURL = a.URL
		case asset + ".sig":
			out.sigURL = a.URL
		}
	}
	if out.assetURL == "" || out.sigURL == "" {
		return nil, errors.New("release has no assets for this platform")
	}
	return out, nil
}

// verified downloads a release and returns its panel binary once the signature checks out.
func (u *Updater) verified(ctx context.Context, r *Release, progress func(pct int)) ([]byte, error) {
	if !u.Signed() {
		return nil, ErrUnsigned
	}
	pub, err := base64.StdEncoding.DecodeString(PublicKey)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return nil, errors.New("invalid embedded public key")
	}
	tarball, err := u.fetch(ctx, r.assetURL, 200<<20, progress)
	if err != nil {
		return nil, err
	}
	sigB64, err := u.fetch(ctx, r.sigURL, 4096, nil)
	if err != nil {
		return nil, err
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(sigB64)))
	if err != nil || !ed25519.Verify(pub, tarball, sig) {
		return nil, errors.New("signature verification failed, nothing was installed: if this version uses a new signing key, run the installer from the README once")
	}
	v, err := extract(tarball, "VERSION")
	if err != nil {
		return nil, errors.New("the signed release does not state its version")
	}
	if got := strings.TrimSpace(string(v)); got != r.Version {
		return nil, fmt.Errorf("the signed release is version %.40q, not %s", got, r.Version)
	}
	return extract(tarball, u.Member)
}

func (u *Updater) swap(bin []byte) error {
	tmp := u.BinPath + ".new"
	if err := os.WriteFile(tmp, bin, 0o755); err != nil {
		return err
	}
	if err := os.Rename(u.BinPath, u.BinPath+".bak"); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, u.BinPath); err != nil {
		_ = os.Rename(u.BinPath+".bak", u.BinPath)
		return err
	}
	return nil
}

// Rollback restores the previous binary kept by Apply.
func (u *Updater) Rollback() error {
	bak := u.BinPath + ".bak"
	if _, err := os.Stat(bak); err != nil {
		return errors.New("no previous version to roll back to")
	}
	return os.Rename(bak, u.BinPath)
}

// fetch downloads url (at most max bytes), reporting whole percentages to progress when
// the size is known.
func (u *Updater) fetch(ctx context.Context, url string, max int64, progress func(pct int)) ([]byte, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	req.Header.Set("User-Agent", "KitePanel")
	res, err := u.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download: HTTP %d", res.StatusCode)
	}
	var body io.Reader = io.LimitReader(res.Body, max+1)
	if progress != nil && res.ContentLength > 0 {
		body = &progressReader{r: body, total: res.ContentLength, report: progress, last: -1}
	}
	b, err := io.ReadAll(body)
	if int64(len(b)) > max {
		return nil, errors.New("download too large")
	}
	return b, err
}

type progressReader struct {
	r      io.Reader
	n      int64
	total  int64
	last   int
	report func(int)
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	p.n += int64(n)
	if pct := int(min(p.n*100/p.total, 100)); pct != p.last {
		p.last = pct
		p.report(pct)
	}
	return n, err
}

func extract(tgz []byte, name string) ([]byte, error) {
	gz, err := gzip.NewReader(bytes.NewReader(tgz))
	if err != nil {
		return nil, err
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err != nil {
			return nil, fmt.Errorf("%s not found in archive", name)
		}
		if h.Typeflag == tar.TypeReg && filepath.Base(h.Name) == name {
			return io.ReadAll(io.LimitReader(tr, 200<<20))
		}
	}
}

// compare compares dotted versions with an optional -pre suffix (pre < release).
func compare(a, b string) int {
	a, b = strings.TrimPrefix(a, "v"), strings.TrimPrefix(b, "v")
	ab, apre, _ := strings.Cut(a, "-")
	bb, bpre, _ := strings.Cut(b, "-")
	as, bs := strings.Split(ab, "."), strings.Split(bb, ".")
	for i := 0; i < 3; i++ {
		var x, y int
		if i < len(as) {
			x, _ = strconv.Atoi(as[i])
		}
		if i < len(bs) {
			y, _ = strconv.Atoi(bs[i])
		}
		if x != y {
			if x > y {
				return 1
			}
			return -1
		}
	}
	switch {
	case apre == bpre:
		return 0
	case apre == "":
		return 1
	case bpre == "":
		return -1
	case apre > bpre:
		return 1
	default:
		return -1
	}
}
