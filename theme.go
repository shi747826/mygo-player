package main

import (
	"strings"
	"sync"
	"sync/atomic"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const (
	themeModeSystem = "system"
	themeModeLight  = "light"
	themeModeDark   = "dark"
)

var (
	themeModes      sync.Map // map[*app]string
	darkThemeActive atomic.Bool
)

var lightPalette = func() *ui.Theme {
	t := ui.LightTheme()
	t.Background = ui.Hex("#ffffff")
	t.Surface = ui.Hex("#ffffff")
	t.SurfaceHover = ui.Hex("#f0f0f2")
	t.SurfacePressed = ui.Hex("#e8e8ea")
	t.Border = ui.Hex("#d2d2d7")
	t.Text = ui.Hex("#1d1d1f")
	t.TextMuted = ui.Hex("#6e6e73")
	t.Accent = ui.Hex("#d42f45")
	t.AccentHover = ui.Hex("#be293e")
	t.AccentPressed = ui.Hex("#a92337")
	t.AccentText = ui.Hex("#ffffff")
	t.InactiveAccent = ui.Hex("#d42f45")
	t.Radius = 10
	t.Spacing = 4
	return t
}()

var darkPalette = func() *ui.Theme {
	t := ui.DarkTheme()
	t.Background = ui.Hex("#141416")
	t.Surface = ui.Hex("#1e1e22")
	t.SurfaceHover = ui.Hex("#2a2a30")
	t.SurfacePressed = ui.Hex("#34343c")
	t.Border = ui.Hex("#38383f")
	t.Text = ui.Hex("#f5f5f7")
	t.TextMuted = ui.Hex("#a1a1a6")
	t.Accent = ui.Hex("#ff4d63")
	t.AccentHover = ui.Hex("#ff6679")
	t.AccentPressed = ui.Hex("#e03c51")
	t.AccentText = ui.Hex("#ffffff")
	t.InactiveAccent = ui.Hex("#ff4d63")
	t.Radius = 10
	t.Spacing = 4
	return t
}()

func normalizeThemeMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case themeModeLight:
		return themeModeLight
	case themeModeDark:
		return themeModeDark
	default:
		return themeModeSystem
	}
}

func resolveDarkTheme(mode string, systemDark bool) bool {
	switch normalizeThemeMode(mode) {
	case themeModeLight:
		return false
	case themeModeDark:
		return true
	default:
		return systemDark
	}
}

func isDarkThemeActive() bool {
	return darkThemeActive.Load()
}

func applyThemeTokens(dark bool) {
	darkThemeActive.Store(dark)
	if dark {
		palette = darkPalette
		appleInk = ui.Hex("#f5f5f7")
		appleMuted = ui.Hex("#a1a1a6")
		appleCanvas = ui.Hex("#1c1c1e")
		appleSurface = ui.Hex("#242428")
		appleBlue = ui.Hex("#ff4d63")
		appleBlueHov = ui.Hex("#ff6679")
		appleHairline = ui.RGBA(255, 255, 255, .12)
		appleParchment = ui.Hex("#2c2c31")
		return
	}
	palette = lightPalette
	appleInk = ui.Hex("#1d1d1f")
	appleMuted = ui.Hex("#6e6e73")
	appleCanvas = ui.Hex("#f4f4f6")
	appleSurface = ui.Hex("#ffffff")
	appleBlue = ui.Hex("#d42f45")
	appleBlueHov = ui.Hex("#be293e")
	appleHairline = ui.RGBA(0, 0, 0, .07)
	appleParchment = ui.Hex("#fafafc")
}

func (a *app) getThemeMode() string {
	if a == nil {
		return themeModeSystem
	}
	if v, ok := themeModes.Load(a); ok {
		if s, ok := v.(string); ok {
			return normalizeThemeMode(s)
		}
	}
	return themeModeSystem
}

func (a *app) setThemeMode(mode string) {
	if a == nil {
		return
	}
	themeModes.Store(a, normalizeThemeMode(mode))
}

func (a *app) effectiveDarkTheme() bool {
	mode := a.getThemeMode()
	if mode != themeModeSystem {
		return resolveDarkTheme(mode, false)
	}
	systemDark := false
	if a != nil && a.win != nil {
		systemDark = mygo.Theme.IsDark()
	}
	return resolveDarkTheme(mode, systemDark)
}

func (a *app) syncTheme() bool {
	dark := a.effectiveDarkTheme()
	applyThemeTokens(dark)
	return dark
}
