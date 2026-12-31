package wpkit

import (
	"strings"
	"testing"

	"github.com/kitepanel/kitepanel/internal/protocol"
)

func TestClean(t *testing.T) {
	i := &protocol.WPInfo{New: "7.3<script>", URL: "javascript:x", Prefix: "wp_`", Title: strings.Repeat("a", 500),
		Plugins: []protocol.WPItem{{Name: "../../x.php"}, {Name: "a/a.php", New: "2.0"}}, Tables: []protocol.WPTable{{Name: "posts"}, {Name: "a`b"}}}
	Clean(i)
	if i.New != "" || i.URL != "" || i.Prefix != "" || len(i.Title) > 210 || len(i.Plugins) != 1 || i.Plugins[0].New != "2.0" || len(i.Tables) != 1 || i.Themes == nil || i.Admins == nil {
		t.Fatalf("%+v", i)
	}
}
