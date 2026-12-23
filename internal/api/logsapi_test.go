package api

import (
	"encoding/json"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/kitepanel/kitepanel/internal/agent"
	"github.com/kitepanel/kitepanel/internal/store"
)

// The published description of the Logs API names every address and field, and nothing else.
func TestLogsAPIDescription(t *testing.T) {
	raw, err := os.ReadFile("../../docs/logs-api.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Paths      map[string]any
		Components struct {
			Schemas map[string]struct{ Properties map[string]any }
		}
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	same := func(what string, got, want []string) {
		t.Helper()
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("%s: described %v, served %v", what, got, want)
		}
	}
	same("addresses", slices.Collect(maps.Keys(doc.Paths)), append(slices.Collect(maps.Keys((&Server{}).logRoutes())), "/me"))
	for name, v := range map[string]any{"LogEntry": agent.LogEntry{}, "LogPage": agent.LogPage{}, "PanelEntry": store.AuditEntry{}} {
		var fields []string
		for _, f := range reflect.VisibleFields(reflect.TypeOf(v)) {
			if f.IsExported() {
				fields = append(fields, strings.Split(f.Tag.Get("json"), ",")[0])
			}
		}
		same(name, slices.Collect(maps.Keys(doc.Components.Schemas[name].Properties)), fields)
	}
}
