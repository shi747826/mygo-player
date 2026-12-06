package main

import (
	"runtime"

	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/ui"
)

// Keep the macOS presentation separate from the other desktop platforms.
func liquidGlass() bool { return runtime.GOOS == "darwin" }

func glassPane(e ui.Element, clarity float32) ui.Element {
	if !liquidGlass() {
		return e
	}
	return e.Background(ui.Transparent).Border(0, ui.Transparent).
		Material(glass.Glass{Clarity: clarity})
}

// glassControl is a small interactive pane: buttons, fields and the source
// switcher, where AppKit would use glass. accent tints it with the app colour.
func glassControl(e ui.Element, accent bool) ui.Element {
	if !liquidGlass() {
		return e
	}
	tint := ui.Transparent
	if accent {
		tint = appleBlue.Alpha(.5)
	}
	return e.Background(ui.Transparent).Border(0, ui.Transparent).
		Material(glass.Glass{Tint: tint, Interactive: true})
}

// glassBar is a control strip laid over content, as a player's transport bar.
func glassBar(e ui.Element) ui.Element {
	if !liquidGlass() {
		return e
	}
	return e.Background(ui.Transparent).Border(0, ui.Transparent).
		Material(glass.Glass{Tint: ui.RGBA(18, 18, 24, .38)})
}

// glassSelection is a quiet white pane for the selected row or field.
func glassSelection(e ui.Element) ui.Element {
	if !liquidGlass() {
		return e
	}
	return e.Background(ui.Transparent).Border(0, ui.Transparent).
		Material(glass.Glass{Tint: ui.RGBA(255, 255, 255, .46), Interactive: true})
}

// glassField is the glass behind a text field; the field itself stays clear.
func glassField(e ui.Element) ui.Element {
	if !liquidGlass() {
		return e
	}
	return e.Background(ui.Transparent).
		Material(glass.Glass{Tint: ui.RGBA(255, 255, 255, .32), Interactive: true})
}

// glassLightBar is a floating light strip, as above the video.
func glassLightBar(e ui.Element) ui.Element {
	if !liquidGlass() {
		return e
	}
	return e.Background(ui.Transparent).Border(0, ui.Transparent).
		Material(glass.Glass{Tint: ui.RGBA(255, 255, 255, .28), Clarity: .2})
}

// glassBackdrop paints the quiet colour the glass samples. Keep it behind every
// pane: the material bends and blurs this, not the text above it.
func glassBackdrop(c *ui.Context) {
	if !liquidGlass() {
		return
	}
	ui.Box(c).Absolute().Top(0).Bottom(0).Left(0).Right(0).PassThrough().
		Gradient(ui.Hex("#dce8f7"), ui.Hex("#f8e9ee"), 135)
	ui.Box(c).Absolute().Top(-160).Left(-120).Size(720, 620).PassThrough().
		RadialGradient(ui.RadialGradient{
			Center: ui.Point{X: .5, Y: .5},
			Radius: 380,
			Stops: []ui.GradientStop{
				{Color: ui.RGBA(122, 166, 235, .34), At: 0},
				{Color: ui.RGBA(122, 166, 235, 0), At: 1},
			},
		})
	ui.Box(c).Absolute().Bottom(-220).Right(-100).Size(680, 620).PassThrough().
		RadialGradient(ui.RadialGradient{
			Center: ui.Point{X: .5, Y: .5},
			Radius: 340,
			Stops: []ui.GradientStop{
				{Color: ui.RGBA(235, 154, 176, .28), At: 0},
				{Color: ui.RGBA(235, 154, 176, 0), At: 1},
			},
		})
	ui.Box(c).Absolute().Top(120).Right(180).Size(460, 420).PassThrough().
		RadialGradient(ui.RadialGradient{
			Center: ui.Point{X: .5, Y: .5},
			Radius: 260,
			Stops: []ui.GradientStop{
				{Color: ui.RGBA(255, 255, 255, .5), At: 0},
				{Color: ui.RGBA(255, 255, 255, 0), At: 1},
			},
		})
}
