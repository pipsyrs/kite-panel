package store

import (
	"context"
	"errors"
	"testing"

	"github.com/kitepanel/kitepanel/internal/spec"
)

func TestWPSets(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	x := &WPSet{Name: "Shop", Items: []spec.WPSetItem{{Kind: "plugin", Slug: "a", Title: "A", Activate: true}}}
	if err := s.CreateWPSet(ctx, x); err != nil || x.ID == "" {
		t.Fatal(x.ID, err)
	}
	if err := s.CreateWPSet(ctx, &WPSet{Name: "shop", Items: x.Items}); !errors.Is(err, ErrConflict) {
		t.Fatalf("same name: %v", err)
	}
	x.Name = "Blog"
	if err := s.UpdateWPSet(ctx, x); err != nil {
		t.Fatal(err)
	}
	l, err := s.ListWPSets(ctx)
	if err != nil || len(l) != 1 || l[0].Name != "Blog" || len(l[0].Items) != 1 || l[0].Items[0] != x.Items[0] {
		t.Fatal(l, err)
	}
	if err := s.DeleteWPSet(ctx, x.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateWPSet(ctx, x); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a deleted set: %v", err)
	}
}
