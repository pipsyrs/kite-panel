package vulndb

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Extension is a plugin or theme in the wordpress.org directory.
type Extension struct {
	Slug     string `json:"slug"`
	Title    string `json:"title"`
	Version  string `json:"version"`
	Installs int64  `json:"installs"`
	Text     string `json:"text"`
}

var tagRe = regexp.MustCompile(`<[^>]*>`)

func plain(s string, n int) string {
	s = strings.TrimSpace(html.UnescapeString(tagRe.ReplaceAllString(s, "")))
	for i := range s {
		if i > n && utf8.RuneStart(s[i]) {
			return s[:i] + "…"
		}
	}
	return s
}

// Search looks a plugin or theme up by name; without one it lists the popular ones.
func (c *Client) Search(ctx context.Context, kind, q string) ([]Extension, error) {
	if kind != "plugin" && kind != "theme" {
		return nil, errors.New("choose plugin or theme")
	}
	v := url.Values{"action": {"query_" + kind + "s"}, "request[per_page]": {"24"}, "request[fields][sections]": {"0"}, "request[fields][icons]": {"0"},
		"request[fields][active_installs]": {"1"}, "request[fields][short_description]": {"1"}, "request[fields][description]": {map[string]string{"theme": "1", "plugin": "0"}[kind]}}
	if q == "" {
		v.Set("request[browse]", "popular")
	} else {
		v.Set("request[search]", q)
	}
	raw, err := c.get(ctx, http.MethodGet, c.WordPress+"/"+kind+"s/info/1.2/?"+v.Encode(), nil)
	if err != nil {
		return nil, err
	}
	var out map[string]json.RawMessage
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	var items []struct {
		Slug     string `json:"slug"`
		Name     string `json:"name"`
		Version  any    `json:"version"`
		Installs int64  `json:"active_installs"`
		Text     string `json:"short_description"`
		Long     string `json:"description"` // themes have only this
	}
	if err := json.Unmarshal(out[kind+"s"], &items); err != nil {
		return nil, errors.New("wordpress.org gave an answer the panel cannot read")
	}
	list := []Extension{}
	for _, i := range items {
		version, _ := i.Version.(string)
		list = append(list, Extension{Slug: i.Slug, Title: plain(i.Name, 120), Version: plain(version, 40), Installs: i.Installs, Text: plain(cmp.Or(i.Text, i.Long), 200)})
	}
	return list, nil
}
