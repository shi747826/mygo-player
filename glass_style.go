package main

import (
	"runtime"

	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/ui"
)

// Window-level VibrancyGlass supplies the desktop backdrop on macOS.
func liquidGlass() bool { return runtime.GOOS == "darwin" }

// Large panels share the window material instead of stacking opaque sheets or
// shader glass, whose backdrop is limited to the app's own painted surface.
func glassPane(e ui.Element, _ float32) ui.Element {
	if !liquidGlass() {
		return e
	}
	if isDarkThemeActive() {
		return e.Background(ui.RGBA(20, 20, 24, .32)).Border(.5, ui.RGBA(255, 255, 255, .14))
	}
	return e.Background(ui.RGBA(255, 255, 255, .08)).Border(.5, ui.RGBA(255, 255, 255, .28))
}

func glassControl(e ui.Element, accent bool) ui.Element {
	if !liquidGlass() {
		return e
	}
	tint := ui.RGBA(255, 255, 255, .08)
	border := ui.RGBA(255, 255, 255, .45)
	shadow := ui.RGBA(30, 48, 70, .18)
	if isDarkThemeActive() {
		tint = ui.RGBA(32, 32, 38, .36)
		border = ui.RGBA(255, 255, 255, .16)
		shadow = ui.RGBA(0, 0, 0, .42)
	}
	if accent {
		if isDarkThemeActive() {
			tint = appleBlue.Alpha(.28)
		} else {
			tint = appleBlue.Alpha(.18)
		}
	}
	// Interactive's pressed wrapper uses a shader; leave it off so Native is
	// honored throughout the control's lifetime. Buttons retain their UI input.
	return e.Background(ui.Transparent).Border(.5, border).
		Material(glass.Glass{Native: true, Style: glass.Clear, Tint: tint}).
		Shadow(0, 2, 7, -3, shadow)
}

func glassCard(e ui.Element) ui.Element {
	if !liquidGlass() {
		return e
	}
	if isDarkThemeActive() {
		return e.Background(ui.RGBA(28, 28, 34, .44)).Border(.5, ui.RGBA(255, 255, 255, .14)).
			Shadow(0, 10, 28, -14, ui.RGBA(0, 0, 0, .45))
	}
	return e.Background(ui.RGBA(255, 255, 255, .12)).Border(.5, ui.RGBA(255, 255, 255, .36)).
		Shadow(0, 10, 28, -14, ui.RGBA(40, 58, 82, .15))
}

func glassBar(e ui.Element) ui.Element {
	if !liquidGlass() {
		return e
	}
	return e.Background(ui.Transparent).Border(0, ui.Transparent).
		Material(glass.Glass{Native: true, Tint: ui.RGBA(18, 18, 24, .38)})
}

func glassSelection(e ui.Element) ui.Element {
	if !liquidGlass() {
		return e
	}
	if isDarkThemeActive() {
		return e.Background(ui.RGBA(255, 255, 255, .12)).Border(.5, ui.RGBA(255, 255, 255, .16))
	}
	return e.Background(ui.RGBA(255, 255, 255, .24)).Border(.5, ui.RGBA(255, 255, 255, .25))
}

func glassField(e ui.Element) ui.Element {
	if !liquidGlass() {
		return e
	}
	tint := ui.RGBA(255, 255, 255, .1)
	if isDarkThemeActive() {
		tint = ui.RGBA(24, 24, 30, .38)
	}
	return e.Background(ui.Transparent).
		Material(glass.Glass{Native: true, Style: glass.Clear, Tint: tint})
}

func glassLightBar(e ui.Element) ui.Element {
	if !liquidGlass() {
		return e
	}
	tint := ui.RGBA(255, 255, 255, .06)
	if isDarkThemeActive() {
		tint = ui.RGBA(18, 18, 22, .34)
	}
	return e.Background(ui.Transparent).Border(0, ui.Transparent).
		Material(glass.Glass{Native: true, Style: glass.Clear, Tint: tint})
}
