package agent

import (
	"context"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kitepanel/kitepanel/internal/catalog"
)

// App Store settings (App Store → Configure) live in one override file per app. They are
// restored one by one, each tested and rolled back if its service does not start with it.

// tuningGlobs are the override files of every catalog app, with {version} as a wildcard.
func tuningGlobs() []string {
	var out []string
	for _, a := range catalog.Default.Apps {
		if a.Config == nil {
			continue
		}
		for _, f := range append([]string{a.Config.File}, a.Config.Also...) {
			g := strings.ReplaceAll(f, "{version}", "*")
			if !slices.Contains(out, g) {
				out = append(out, g)
			}
		}
	}
	return out
}

func isTuning(p string) bool {
	return slices.ContainsFunc(tuningGlobs(), func(g string) bool { ok, _ := filepath.Match(g, p); return ok })
}

// restoreTuning writes the saved override files of software that is installed here in the
// same version as on the backed up server. files is keyed by absolute path.
func (e *Executor) restoreTuning(ctx context.Context, files map[string][]byte, had []fullApp, warn func(string)) {
	if len(files) == 0 {
		return
	}
	for _, in := range installedApps(ctx) {
		app := catalog.Default.App(in.ID)
		if app == nil || app.Config == nil || !slices.ContainsFunc(had, func(a fullApp) bool { return a.ID == in.ID && a.Version == in.Version }) {
			continue
		}
		env := catalog.Env{Version: in.Version}
		main := env.Expand(app.Config.File)
		body, ok := files[main]
		if !ok {
			continue
		}
		svc, err := serviceName(in.ID, in.Version)
		if err != nil {
			continue
		}
		if app.Config.Include != "" {
			if err := e.ensureInclude(env.Expand(app.Config.Include), main); err != nil {
				warn(app.Name + " settings: " + err.Error())
				continue
			}
		}
		for _, f := range app.Config.Also {
			if b, ok := files[env.Expand(f)]; ok {
				_ = e.writeFile(env.Expand(f), b, 0o644)
			}
		}
		var test []string
		for _, t := range app.Config.Test {
			test = append(test, env.Expand(t))
		}
		if err := e.withRollback(ctx, main, body, 0o644, test, []string{"systemctl", "restart", svc}); err != nil {
			warn(app.Name + " " + in.Version + " settings: " + err.Error())
		}
	}
}
