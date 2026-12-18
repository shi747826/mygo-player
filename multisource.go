package main

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"
	"mygo-player/internal/catalog"
	"mygo-player/internal/plugins"
	"mygo-player/pluginapi"
)

const aggregatedSearchMaxConcurrency = 6

type aggregatedSearchGroup struct {
	SourceID   string
	SourceName string
	Items      []catalog.Series
	Err        string
}

type crossSourceHistoryItem struct {
	SourceID   string
	SourceName string
	Progress   catalog.Progress
}

// collectCrossSourceHistory aggregates playback history across isolated per-source stores,
// filters by optional case-insensitive title substring, and sorts descending by UpdatedAt
// (tie-breaking by SourceID, then Series.ID).
func collectCrossSourceHistory(stores map[string]*catalog.Client, names map[string]string, query string) []crossSourceHistoryItem {
	if len(stores) == 0 {
		return nil
	}
	needle := strings.ToLower(strings.TrimSpace(query))
	var items []crossSourceHistoryItem
	for sourceID, store := range stores {
		if store == nil {
			continue
		}
		lib, err := store.Library()
		if err != nil || len(lib.History) == 0 {
			continue
		}
		sourceName := strings.TrimSpace(names[sourceID])
		if sourceName == "" {
			sourceName = sourceID
		}
		for _, prog := range lib.History {
			if needle != "" && !strings.Contains(strings.ToLower(prog.Series.Title), needle) {
				continue
			}
			items = append(items, crossSourceHistoryItem{
				SourceID:   sourceID,
				SourceName: sourceName,
				Progress:   prog,
			})
		}
	}
	sort.Slice(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if !a.Progress.UpdatedAt.Equal(b.Progress.UpdatedAt) {
			return a.Progress.UpdatedAt.After(b.Progress.UpdatedAt)
		}
		if a.SourceID != b.SourceID {
			return a.SourceID < b.SourceID
		}
		return a.Progress.Series.ID < b.Progress.Series.ID
	})
	return items
}

// runAggregatedSearch concurrently searches all provided sources with bounded concurrency,
// preserving the input source order and isolating per-source errors.
func runAggregatedSearch(ctx context.Context, sources []struct {
	ID, Name string
	Client   plugins.Source
}, query string, pageSize int) []aggregatedSearchGroup {
	if len(sources) == 0 {
		return nil
	}
	out := make([]aggregatedSearchGroup, len(sources))
	sem := make(chan struct{}, aggregatedSearchMaxConcurrency)
	var wg sync.WaitGroup
	for i, src := range sources {
		name := strings.TrimSpace(src.Name)
		if name == "" {
			name = src.ID
		}
		if src.Client == nil {
			out[i] = aggregatedSearchGroup{
				SourceID:   src.ID,
				SourceName: name,
				Err:        friendly(pluginapi.ErrUnsupported),
			}
			continue
		}
		wg.Add(1)
		go func(idx int, id, displayName string, client plugins.Source) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				out[idx] = aggregatedSearchGroup{
					SourceID:   id,
					SourceName: displayName,
					Err:        friendly(ctx.Err()),
				}
				return
			}
			page, err := searchSourcePage(ctx, client, query, "", pageSize)
			if err != nil {
				out[idx] = aggregatedSearchGroup{
					SourceID:   id,
					SourceName: displayName,
					Err:        friendly(err),
				}
				return
			}
			out[idx] = aggregatedSearchGroup{
				SourceID:   id,
				SourceName: displayName,
				Items:      page.Items,
			}
		}(i, src.ID, name, src.Client)
	}
	wg.Wait()
	return out
}

// ensureAllEnabledSourceStores opens isolated local stores under libraries/<sourceID>/library.json
// for every enabled plugin in pluginManager.
func (a *app) ensureAllEnabledSourceStores() {
	if a == nil || a.pluginManager == nil {
		return
	}
	for _, m := range a.pluginManager.Manifests() {
		if !a.pluginManager.Enabled(m.ID) {
			continue
		}
		_ = a.ensureSourceStore(m.ID)
	}
}

// crossSourceHistoryItems collects unified recent watch history across all enabled sources.
func (a *app) crossSourceHistoryItems(query string) []crossSourceHistoryItem {
	if a == nil {
		return nil
	}
	a.ensureAllEnabledSourceStores()
	stores := map[string]*catalog.Client{}
	names := map[string]string{}
	if a.pluginManager != nil {
		for _, m := range a.pluginManager.Manifests() {
			if !a.pluginManager.Enabled(m.ID) {
				continue
			}
			names[m.ID] = m.Name
			if c := a.sourceStores[m.ID]; c != nil {
				stores[m.ID] = c
			}
		}
	} else {
		for id, c := range a.sourceStores {
			if c != nil {
				stores[id] = c
			}
		}
	}
	return collectCrossSourceHistory(stores, names, query)
}

func (a *app) aggregatedSearchView(c *ui.Context, groups []aggregatedSearchGroup, busy bool, onOpen func(sourceID string, s catalog.Series, play bool)) {
	if busy && len(groups) == 0 {
		ui.Column(c).Grow(1).FillWidth().Center().Gap(10).Children(func() {
			ui.Spinner(c)
			ui.Text(c, "正在聚合搜索各来源…").FontSize(14).TextColor(appleMuted)
		})
		return
	}
	if !busy && len(groups) == 0 {
		ui.Column(c).Grow(1).FillWidth().Center().Gap(10).Children(func() {
			ui.Text(c, "暂无聚合搜索结果").FontSize(22).FontWeight(600).TextColor(appleInk)
			ui.Text(c, "请确认已启用至少一个数据源插件，或尝试其他关键词。").FontSize(13).TextColor(appleMuted).Wrap()
		})
		return
	}
	w, _ := c.Size()
	cols := gridColumns(w)
	if cols < 1 {
		cols = 1
	}
	ui.Scroll(c.Key("aggregated-search-list")).Grow(1).FillWidth().MinHeight(0).Children(func() {
		ui.Column(c).FillWidth().Gap(20).Children(func() {
			if busy {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Spinner(c)
					ui.Text(c, "正在聚合搜索各来源…").FontSize(13).TextColor(appleMuted)
				})
			}
			for _, g := range groups {
				grp := g
				name := strings.TrimSpace(grp.SourceName)
				if name == "" {
					name = grp.SourceID
				}
				ui.Column(c.Key("agg-group-"+grp.SourceID)).FillWidth().Gap(10).Children(func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
						ui.Text(c, name).FontSize(16).FontWeight(600).TextColor(appleInk).SingleLine()
						meta := fmt.Sprintf("%d 条结果", len(grp.Items))
						if grp.Err != "" {
							meta = "搜索失败"
						}
						ui.Text(c, meta).FontSize(12).TextColor(appleMuted).SingleLine()
					})
					if grp.Err != "" {
						ui.Box(c).FillWidth().Padding(10, 12).Radius(8).Background(appleParchment).Border(1, appleHairline).Children(func() {
							ui.Text(c, grp.Err).FontSize(13).TextColor(appleMuted).Wrap()
						})
						return
					}
					if len(grp.Items) == 0 {
						ui.Text(c, "该来源暂无匹配结果").FontSize(13).TextColor(appleMuted)
						return
					}
					ui.Grid(c.Key("agg-grid-"+grp.SourceID)).Columns(cols).Gap(16).FillWidth().Children(func() {
						for _, item := range grp.Items {
							s := item
							srcID := grp.SourceID
							cardKey := srcID + ":" + s.ID
							ui.Column(c.Key("agg-card-"+cardKey)).Padding(0).Gap(8).MinWidth(0).Children(func() {
								cover := ui.Box(c).FillWidth().AspectRatio(gridAspect).Radius(8).Background(appleCanvas).Center().Cursor(ui.CursorPointer).Label("播放 " + s.Title).OnClick(func() {
									if onOpen != nil {
										onOpen(srcID, s, true)
									}
								})
								hovered := cover.Hovered()
								cover.Children(func() {
									if b := a.cover(s.Cover); b != nil {
										ui.Image(c, b).Fill().Fit(ui.Cover).Radius(8)
									} else {
										ui.Text(c, posterText(s.Title)).FontSize(26).FontWeight(600).TextColor(appleMuted)
									}
									if hovered {
										ui.Box(c).Absolute().Top(0).Bottom(0).Left(0).Right(0).Radius(8).Background(ui.RGBA(0, 0, 0, .18)).IgnoreInput(true).Center().Children(func() {
											symbol(c, "play.circle.fill", 44, ui.Hex("#ffffff"))
										})
									}
									if s.Episodes > 0 {
										ui.Box(c).Label("总集数").Absolute().Top(8).Left(8).Padding(3, 6).Radius(4).Background(ui.RGBA(0, 0, 0, .65)).IgnoreInput(true).Children(func() {
											ui.Text(c, fmt.Sprintf("%d 集", s.Episodes)).FontSize(11).FontWeight(500).TextColor(ui.Hex("#ffffff")).SingleLine()
										})
									}
								})
								ui.Column(c).FillWidth().MinWidth(0).Gap(12).Children(func() {
									ui.Text(c, s.Title).FontSize(14).FontWeight(500).FillWidth().MinWidth(0).SingleLine().Height(20)
									ui.Row(c).FillWidth().Height(30).Gap(6).AlignItems(ui.Center).Children(func() {
										button(c.Key("agg-play-"+cardKey), "播放").Height(28).PaddingX(10).OnClick(func() {
											if onOpen != nil {
												onOpen(srcID, s, true)
											}
										})
										button(c.Key("agg-ep-"+cardKey), "选集").Height(28).PaddingX(10).OnClick(func() {
											if onOpen != nil {
												onOpen(srcID, s, false)
											}
										})
									})
								})
							})
						}
					})
				})
			}
		})
	})
}

func (a *app) crossSourceHistoryView(c *ui.Context, items []crossSourceHistoryItem, onOpen func(sourceID string, s catalog.Series, play bool), onDelete func(sourceID, seriesID string)) {
	if len(items) == 0 {
		ui.Column(c).Grow(1).FillWidth().Center().Gap(10).Children(func() {
			ui.Text(c, "暂无最近观看记录").FontSize(22).FontWeight(600).TextColor(appleInk)
			ui.Text(c, "在任意已启用的来源播放短剧后，会按最近观看时间汇总显示在这里。").FontSize(13).TextColor(appleMuted).Wrap()
		})
		return
	}
	w, _ := c.Size()
	cols := gridColumns(w)
	if cols < 1 {
		cols = 1
	}
	ui.Scroll(c.Key("cross-source-history-list")).Grow(1).FillWidth().MinHeight(0).Children(func() {
		ui.Grid(c.Key("cross-source-history-grid")).Columns(cols).Gap(16).FillWidth().Children(func() {
			for _, it := range items {
				item := it
				srcID := item.SourceID
				srcName := strings.TrimSpace(item.SourceName)
				if srcName == "" {
					srcName = srcID
				}
				p := item.Progress
				s := p.Series
				cardKey := srcID + ":" + s.ID
				ui.Column(c.Key("xhist-card-"+cardKey)).Padding(0).Gap(8).MinWidth(0).Children(func() {
					cover := ui.Box(c).FillWidth().AspectRatio(gridAspect).Radius(8).Background(appleCanvas).Center().Cursor(ui.CursorPointer).Label("播放 " + s.Title).OnClick(func() {
						if onOpen != nil {
							onOpen(srcID, s, true)
						}
					})
					hovered := cover.Hovered()
					cover.Children(func() {
						if b := a.cover(s.Cover); b != nil {
							ui.Image(c, b).Fill().Fit(ui.Cover).Radius(8)
						} else {
							ui.Text(c, posterText(s.Title)).FontSize(26).FontWeight(600).TextColor(appleMuted)
						}
						if hovered {
							ui.Box(c).Absolute().Top(0).Bottom(0).Left(0).Right(0).Radius(8).Background(ui.RGBA(0, 0, 0, .18)).IgnoreInput(true).Center().Children(func() {
								symbol(c, "play.circle.fill", 44, ui.Hex("#ffffff"))
							})
						}
						if srcName != "" {
							ui.Box(c).Label("来源 " + srcName).Absolute().Top(8).Left(8).Padding(3, 6).Radius(4).Background(appleBlue.Alpha(.88)).IgnoreInput(true).Children(func() {
								ui.Text(c, srcName).FontSize(11).FontWeight(600).TextColor(ui.Hex("#ffffff")).SingleLine()
							})
						}
						if s.Episodes > 0 {
							ui.Box(c).Label("总集数").Absolute().Top(8).Right(8).Padding(3, 6).Radius(4).Background(ui.RGBA(0, 0, 0, .65)).IgnoreInput(true).Children(func() {
								ui.Text(c, fmt.Sprintf("%d 集", s.Episodes)).FontSize(11).FontWeight(500).TextColor(ui.Hex("#ffffff")).SingleLine()
							})
						}
						ui.Box(c).Label("观看进度").Absolute().Bottom(8).Left(8).Right(8).Padding(4, 6).Radius(4).Background(ui.RGBA(0, 0, 0, .65)).IgnoreInput(true).Children(func() {
							ui.Text(c, fmt.Sprintf("看到第 %d 集 · %s", p.Episode.Number, clock(p.Position))).FontSize(11).TextColor(ui.Hex("#ffffff")).FillWidth().MinWidth(0).SingleLine()
						})
					})
					ui.Column(c).FillWidth().MinWidth(0).Gap(12).Children(func() {
						ui.Text(c, s.Title).FontSize(14).FontWeight(500).FillWidth().MinWidth(0).SingleLine().Height(20)
						ui.Row(c).FillWidth().Height(30).Gap(6).AlignItems(ui.Center).Children(func() {
							button(c.Key("xhist-play-"+cardKey), "播放").Height(28).PaddingX(10).OnClick(func() {
								if onOpen != nil {
									onOpen(srcID, s, true)
								}
							})
							button(c.Key("xhist-ep-"+cardKey), "选集").Height(28).PaddingX(10).OnClick(func() {
								if onOpen != nil {
									onOpen(srcID, s, false)
								}
							})
							ui.Spacer(c)
							if onDelete != nil {
								shellIconButton(c.Key("xhist-del-"+cardKey), "xmark", "删除历史 "+s.Title).Size(28, 28).OnClick(func() {
									onDelete(srcID, s.ID)
								})
							}
						})
					})
				})
			}
		})
	})
}
