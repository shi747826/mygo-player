package main

import "github.com/egoist/mygo/ui"

func (a *app) pluginFilters(c *ui.Context) {
	for _, m := range a.pluginManager.Manifests() {
		if m.ID != a.source {
			continue
		}
		for _, filter := range effectiveFilters(m.Filters, a.dynamicFilters[m.ID]) {
			f := filter
			current := a.channel
			if f.Value == "sort" {
				current = a.hgSort
			}
			labels := make([]string, len(f.Options))
			selected := 0
			for i, o := range f.Options {
				labels[i] = o.Label
				if o.Value == current {
					selected = i
				}
			}
			choose := func(index int) {
				if index < 0 || index >= len(f.Options) {
					return
				}
				if f.Value == "sort" {
					a.hgSort = f.Options[index].Value
					a.hgSortSel = index
				} else {
					a.channel = f.Options[index].Value
					a.channelSel = index
				}
				a.loadPage("推荐", false)
			}
			if liquidGlass() {
				ui.ScrollHorizontal(c.Key("plugin-filter-scroll-" + f.Value)).FillWidth().Height(36).Shrink(0).Children(func() {
					ui.Row(c.Key("plugin-filter-" + f.Value)).Gap(8).AlignItems(ui.Center).Label(f.Label).Children(func() {
						for i, label := range labels {
							index := i
							b := ui.ButtonBase(c.Key(f.Options[i].Value)).Height(32).PaddingX(16).Radius(16).Shrink(0).Label(label).Cursor(ui.CursorPointer)
							glassControl(b, i == selected).TextColor(appleInk)
							b.Children(func() { ui.Text(c, label).FontSize(13).SingleLine() })
							b.OnClick(func() { choose(index) })
						}
					})
				})
			} else {
				ui.ScrollHorizontal(c.Key("plugin-filter-scroll-" + f.Value)).FillWidth().Height(36).Shrink(0).Children(func() {
					if ui.Segmented(c.Key("plugin-filter-"+f.Value), &selected, labels...).Label(f.Label).Changed() {
						choose(selected)
					}
				})
			}
		}
	}
}
