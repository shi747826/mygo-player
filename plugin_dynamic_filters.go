package main

import (
	"context"
	"strings"
	"time"

	"mygo-player/internal/plugins"
	"mygo-player/pluginapi"
)

// sanitizeDynamicFilters keeps only channel/sort filters with unique non-empty options.
func sanitizeDynamicFilters(in []pluginapi.Filter) []pluginapi.Filter {
	var out []pluginapi.Filter
	seen := map[string]bool{}
	for _, f := range in {
		if (f.Value != "channel" && f.Value != "sort") || seen[f.Value] || strings.TrimSpace(f.Label) == "" {
			continue
		}
		var opts []pluginapi.FilterOption
		values := map[string]bool{}
		for _, o := range f.Options {
			if strings.TrimSpace(o.Label) == "" || values[o.Value] || len(opts) >= 200 {
				continue
			}
			values[o.Value] = true
			opts = append(opts, o)
		}
		if len(opts) == 0 {
			continue
		}
		seen[f.Value] = true
		out = append(out, pluginapi.Filter{Label: f.Label, Value: f.Value, Options: opts})
	}
	return out
}

// effectiveFilters overlays runtime filters on the manifest filters of the active source.
func effectiveFilters(manifest []plugins.Filter, dynamic []pluginapi.Filter) []plugins.Filter {
	out := make([]plugins.Filter, len(manifest))
	copy(out, manifest)
	for _, d := range dynamic {
		opts := make([]plugins.Option, len(d.Options))
		for i, o := range d.Options {
			opts[i] = plugins.Option{Label: o.Label, Value: o.Value}
		}
		replaced := false
		for i := range out {
			if out[i].Value == d.Value {
				out[i].Options, replaced = opts, true
				break
			}
		}
		if !replaced {
			out = append(out, plugins.Filter{Label: d.Label, Value: d.Value, Options: opts})
		}
	}
	return out
}

// refreshDynamicFilters asks the active worker for runtime filters off the UI thread.
func (a *app) refreshDynamicFilters() {
	if a.closed || a.win == nil || !a.sourceHas("dynamicFilters") {
		return
	}
	client, ok := a.sourceAPI().(*plugins.Client)
	if !ok || client == nil {
		return
	}
	source := a.source
	ctx, cancel := context.WithTimeout(a.ctx, 20*time.Second)
	go func() {
		defer cancel()
		filters, err := client.Filters(ctx)
		if err != nil {
			return
		}
		filters = sanitizeDynamicFilters(filters)
		a.win.Update(func() {
			if a.closed || a.source != source {
				return
			}
			if a.dynamicFilters == nil {
				a.dynamicFilters = map[string][]pluginapi.Filter{}
			}
			a.dynamicFilters[source] = filters
			// A folder that no longer exists must not leave an empty feed behind.
			if a.channel != "" {
				for _, f := range filters {
					if f.Value != "channel" {
						continue
					}
					found := false
					for _, o := range f.Options {
						found = found || o.Value == a.channel
					}
					if !found {
						a.channel, a.channelSel = "", 0
					}
				}
			}
		})
	}()
}
