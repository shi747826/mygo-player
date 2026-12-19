package main

import (
	"testing"

	"mygo-player/internal/plugins"
	"mygo-player/pluginapi"
)

func TestEffectiveFiltersReplacesAndAppends(t *testing.T) {
	manifest := []plugins.Filter{{Label: "文件夹", Value: "channel", Options: []plugins.Option{{Label: "全部", Value: ""}}}}
	dynamic := sanitizeDynamicFilters([]pluginapi.Filter{
		{Label: "文件夹", Value: "channel", Options: []pluginapi.FilterOption{{Label: "全部", Value: ""}, {Label: "电影", Value: "电影"}, {Label: "重复", Value: "电影"}, {Label: "", Value: "x"}}},
		{Label: "未知", Value: "other", Options: []pluginapi.FilterOption{{Label: "a", Value: "a"}}},
		{Label: "空", Value: "sort"},
	})
	if len(dynamic) != 1 || len(dynamic[0].Options) != 2 {
		t.Fatalf("sanitize = %#v", dynamic)
	}
	got := effectiveFilters(manifest, dynamic)
	if len(got) != 1 || len(got[0].Options) != 2 || got[0].Options[1].Value != "电影" {
		t.Fatalf("effective = %#v", got)
	}
	if len(manifest[0].Options) != 1 {
		t.Fatal("manifest filters must not be mutated")
	}
	if got := effectiveFilters(manifest, nil); len(got) != 1 || len(got[0].Options) != 1 {
		t.Fatalf("without dynamic filters = %#v", got)
	}
}

func TestBrowserURLAcceptsOnlyHTTP(t *testing.T) {
	for raw, want := range map[string]bool{
		"http://127.0.0.1:8080/login": true, "https://pan.example.com/": true,
		"file:///etc/passwd": false, "javascript:alert(1)": false, "": false, "http://": false,
	} {
		if browserURL(raw) != want {
			t.Fatalf("browserURL(%q) != %v", raw, want)
		}
	}
}
