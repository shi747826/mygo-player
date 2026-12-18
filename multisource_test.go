package main

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"mygo-player/internal/catalog"
	"mygo-player/internal/plugins"
	"mygo-player/pluginapi"
)

type mockSearchSource struct {
	unavailableSource
	searchFn func(ctx context.Context, query, cursor string) (catalog.Page, error)
}

func (m *mockSearchSource) Search(ctx context.Context, query, cursor string) (catalog.Page, error) {
	if m.searchFn != nil {
		return m.searchFn(ctx, query, cursor)
	}
	return catalog.Page{}, nil
}

func TestCollectCrossSourceHistory(t *testing.T) {
	dir := t.TempDir()
	storeA, err := catalog.New(filepath.Join(dir, "libraries", "source-a"))
	if err != nil {
		t.Fatal(err)
	}
	storeB, err := catalog.New(filepath.Join(dir, "libraries", "source-b"))
	if err != nil {
		t.Fatal(err)
	}
	storeEmpty, err := catalog.New(filepath.Join(dir, "libraries", "source-empty"))
	if err != nil {
		t.Fatal(err)
	}

	t1 := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 5, 1, 14, 0, 0, 0, time.UTC)

	save := func(store *catalog.Client, id, title string, ep int, pos float64, at time.Time) {
		t.Helper()
		if err := store.SaveProgress(catalog.Progress{
			Series:    catalog.Series{ID: id, Title: title},
			Episode:   catalog.Episode{ID: id + "-ep", Number: ep},
			Position:  pos,
			UpdatedAt: at,
		}); err != nil {
			t.Fatal(err)
		}
	}

	// Same timestamp t2 across source-a and source-b, plus two items at t2 in source-a to test tie-breaking.
	save(storeA, "s-2", "Alpha Story", 2, 30, t2)
	save(storeA, "s-1", "Beta Story", 1, 15, t2)
	save(storeB, "s-9", "Alpha Returns", 5, 90, t3)
	save(storeB, "s-3", "Gamma Tale", 3, 45, t2)
	save(storeB, "s-4", "Old Show", 1, 10, t1)

	stores := map[string]*catalog.Client{
		"source-a":     storeA,
		"source-b":     storeB,
		"source-empty": storeEmpty,
		"source-nil":   nil,
	}
	names := map[string]string{
		"source-a": "来源甲",
		"source-b": "来源乙",
	}

	got := collectCrossSourceHistory(stores, names, "")
	if len(got) != 5 {
		t.Fatalf("expected 5 items, got %d: %+v", len(got), got)
	}

	wantOrder := []struct {
		srcID   string
		srcName string
		serID   string
	}{
		{"source-b", "来源乙", "s-9"}, // t3
		{"source-a", "来源甲", "s-1"}, // t2, source-a < source-b, s-1 < s-2
		{"source-a", "来源甲", "s-2"}, // t2, source-a < source-b, s-2
		{"source-b", "来源乙", "s-3"}, // t2, source-b
		{"source-b", "来源乙", "s-4"}, // t1
	}
	for i, want := range wantOrder {
		if got[i].SourceID != want.srcID || got[i].SourceName != want.srcName || got[i].Progress.Series.ID != want.serID {
			t.Fatalf("index %d: got (%s, %s, %s), want (%s, %s, %s)",
				i, got[i].SourceID, got[i].SourceName, got[i].Progress.Series.ID,
				want.srcID, want.srcName, want.serID)
		}
	}

	// Case-insensitive substring filtering.
	filtered := collectCrossSourceHistory(stores, names, "  aLpHa ")
	if len(filtered) != 2 {
		t.Fatalf("expected 2 filtered items, got %d: %+v", len(filtered), filtered)
	}
	if filtered[0].Progress.Series.ID != "s-9" || filtered[1].Progress.Series.ID != "s-2" {
		t.Fatalf("unexpected filtered order: %+v", filtered)
	}

	// Empty stores only.
	empty := collectCrossSourceHistory(map[string]*catalog.Client{
		"source-empty": storeEmpty,
		"source-nil":   nil,
	}, names, "")
	if len(empty) != 0 {
		t.Fatalf("expected 0 items for empty stores, got %d", len(empty))
	}

	// Fallback to SourceID when display name is omitted.
	noNames := collectCrossSourceHistory(map[string]*catalog.Client{"source-a": storeA}, nil, "Beta")
	if len(noNames) != 1 || noNames[0].SourceName != "source-a" {
		t.Fatalf("expected fallback SourceName=source-a, got %+v", noNames)
	}
}

func TestRunAggregatedSearch(t *testing.T) {
	var inFlight atomic.Int32
	var maxConcurrent atomic.Int32
	bothStarted := make(chan struct{})
	var startedCount atomic.Int32

	recordConcurrency := func() func() {
		cur := inFlight.Add(1)
		for {
			prev := maxConcurrent.Load()
			if cur <= prev || maxConcurrent.CompareAndSwap(prev, cur) {
				break
			}
		}
		if startedCount.Add(1) == 2 {
			close(bothStarted)
		}
		return func() { inFlight.Add(-1) }
	}

	src1 := &mockSearchSource{
		searchFn: func(ctx context.Context, query, cursor string) (catalog.Page, error) {
			done := recordConcurrency()
			defer done()
			select {
			case <-bothStarted:
			case <-time.After(2 * time.Second):
			}
			return catalog.Page{
				Items: []catalog.Series{
					{ID: "a-1", Title: query + " 第一部"},
					{ID: "a-2", Title: query + " 第二部"},
				},
			}, nil
		},
	}
	src2 := &mockSearchSource{
		searchFn: func(ctx context.Context, query, cursor string) (catalog.Page, error) {
			done := recordConcurrency()
			defer done()
			select {
			case <-bothStarted:
			case <-time.After(2 * time.Second):
			}
			return catalog.Page{}, pluginapi.ErrTransport
		},
	}
	src3 := &mockSearchSource{
		searchFn: func(ctx context.Context, query, cursor string) (catalog.Page, error) {
			return catalog.Page{
				Items: []catalog.Series{
					{ID: "c-1", Title: query + " 外传"},
				},
			}, nil
		},
	}

	sources := []struct {
		ID, Name string
		Client   plugins.Source
	}{
		{ID: "src-first", Name: "来源一", Client: src1},
		{ID: "src-second", Name: "来源二", Client: src2},
		{ID: "src-third", Name: "来源三", Client: src3},
	}

	groups := runAggregatedSearch(context.Background(), sources, "测试剧", 20)
	if len(groups) != 3 {
		t.Fatalf("expected 3 groups, got %d", len(groups))
	}
	if maxConcurrent.Load() < 2 {
		t.Fatalf("expected concurrent execution (maxConcurrent >= 2), got %d", maxConcurrent.Load())
	}

	// Verify order preservation and partial failure isolation.
	if groups[0].SourceID != "src-first" || groups[0].SourceName != "来源一" || groups[0].Err != "" || len(groups[0].Items) != 2 {
		t.Fatalf("unexpected group[0]: %+v", groups[0])
	}
	if groups[1].SourceID != "src-second" || groups[1].SourceName != "来源二" || groups[1].Err == "" || len(groups[1].Items) != 0 {
		t.Fatalf("expected error isolation for group[1], got %+v", groups[1])
	}
	if groups[2].SourceID != "src-third" || groups[2].SourceName != "来源三" || groups[2].Err != "" || len(groups[2].Items) != 1 || groups[2].Items[0].ID != "c-1" {
		t.Fatalf("unexpected group[2]: %+v", groups[2])
	}
}
