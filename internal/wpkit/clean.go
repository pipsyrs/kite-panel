package wpkit

import (
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/kitepanel/kitepanel/internal/protocol"
	"github.com/kitepanel/kitepanel/internal/spec"
)

func clip(s string, n int) string {
	if len(s) > n {
		return strings.ToValidUTF8(s[:n], "") + "…"
	}
	return s
}

var (
	prefixRe  = regexp.MustCompile(`^[A-Za-z0-9_]{0,40}$`)
	versionRe = regexp.MustCompile(`^v?[0-9][\w.+-]{0,40}$`)
)

// Clean drops what is not in the form the panel works with.
func Clean(i *protocol.WPInfo) {
	i.New, i.Title, i.URL, i.DB = Version(i.New), clip(i.Title, 200), clip(i.URL, 300), clip(i.DB, 64)
	if u, err := url.Parse(i.URL); err != nil || u.Scheme != "http" && u.Scheme != "https" {
		i.URL = ""
	}
	if !prefixRe.MatchString(i.Prefix) {
		i.Prefix = ""
	}
	items := func(l []protocol.WPItem, ok func(string) bool) []protocol.WPItem {
		out := []protocol.WPItem{}
		for _, x := range l[:min(len(l), 1000)] {
			if ok(x.Name) {
				x.Title, x.Version, x.New, x.NeedsPHP = clip(x.Title, 200), clip(x.Version, 40), Version(x.New), Version(x.NeedsPHP)
				out = append(out, x)
			}
		}
		return out
	}
	i.Plugins, i.Themes = items(i.Plugins, spec.ValidWPPlugin), items(i.Themes, spec.ValidWPFolder)
	i.Admins = append([]protocol.WPAdmin{}, i.Admins[:min(len(i.Admins), 50)]...)
	for n := range i.Admins {
		i.Admins[n].Login = clip(i.Admins[n].Login, 60)
	}
	i.Tables = slices.DeleteFunc(append([]protocol.WPTable{}, i.Tables[:min(len(i.Tables), 2000)]...), func(t protocol.WPTable) bool { return !spec.ValidWPTable(t.Name) })
}

// Version is v when it looks like a version, or empty.
func Version(v string) string {
	if versionRe.MatchString(v) {
		return v
	}
	return ""
}
