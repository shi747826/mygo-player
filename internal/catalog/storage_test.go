package catalog

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDeleteAndClearHistory(t *testing.T) {
	dir := t.TempDir()
	c, err := New(dir)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	now := time.Now().UTC()
	if err := c.SaveProgress(Progress{
		Series:    Series{ID: "s1", Title: "剧一"},
		Episode:   Episode{ID: "e1", Number: 1},
		Position:  12,
		UpdatedAt: now.Add(-time.Minute),
	}); err != nil {
		t.Fatalf("SaveProgress s1: %v", err)
	}
	if err := c.SaveProgress(Progress{
		Series:    Series{ID: "s2", Title: "剧二"},
		Episode:   Episode{ID: "e2", Number: 2},
		Position:  34,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("SaveProgress s2: %v", err)
	}
	if _, err := c.ToggleFavorite(Series{ID: "fav1", Title: "收藏剧"}); err != nil {
		t.Fatalf("ToggleFavorite: %v", err)
	}

	if err := c.DeleteHistory("s1"); err != nil {
		t.Fatalf("DeleteHistory: %v", err)
	}
	lib, err := c.Library()
	if err != nil {
		t.Fatalf("Library: %v", err)
	}
	if _, ok := lib.History["s1"]; ok {
		t.Fatalf("expected s1 deleted from history")
	}
	if _, ok := lib.History["s2"]; !ok {
		t.Fatalf("expected s2 retained in history")
	}
	if _, ok := lib.Favorites["fav1"]; !ok {
		t.Fatalf("expected favorite untouched")
	}

	if err := c.ClearHistory(); err != nil {
		t.Fatalf("ClearHistory: %v", err)
	}
	lib, err = c.Library()
	if err != nil {
		t.Fatalf("Library after clear: %v", err)
	}
	if len(lib.History) != 0 {
		t.Fatalf("expected empty history, got %d", len(lib.History))
	}
	if _, ok := lib.Favorites["fav1"]; !ok {
		t.Fatalf("expected favorite preserved after ClearHistory")
	}
}

func TestFavoriteAddedAtAndLegacyCompatibility(t *testing.T) {
	dir := t.TempDir()
	// Write a legacy library.json without added_at field.
	legacy := `{
  "favorites": {
    "old": { "id": "old", "title": "旧收藏" }
  },
  "history": {}
}`
	if err := os.WriteFile(filepath.Join(dir, "library.json"), []byte(legacy), 0o600); err != nil {
		t.Fatalf("write legacy: %v", err)
	}
	c, err := New(dir)
	if err != nil {
		t.Fatalf("New legacy: %v", err)
	}
	added, err := c.ToggleFavorite(Series{ID: "new", Title: "新收藏"})
	if err != nil || !added {
		t.Fatalf("ToggleFavorite new: added=%v err=%v", added, err)
	}
	lib, err := c.Library()
	if err != nil {
		t.Fatalf("Library: %v", err)
	}
	if !lib.Favorites["old"].AddedAt.IsZero() {
		t.Fatalf("expected legacy favorite AddedAt to stay zero, got %v", lib.Favorites["old"].AddedAt)
	}
	if lib.Favorites["new"].AddedAt.IsZero() {
		t.Fatalf("expected new favorite AddedAt to be populated")
	}
}
