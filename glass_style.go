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
		Material(glass.Glass{Style: glass.Clear, Clarity: clarity, Tint: ui.RGBA(255, 255, 255, .06)})
}

// glassControl is a small interactive pane: buttons, fields and the source
// switcher, where AppKit would use glass. accent tints it with the app colour.
func glassControl(e ui.Element, accent bool) ui.Element {
	if !liquidGlass() {
		return e
	}
	tint := ui.RGBA(17, 27, 44, .07)
	if accent {
		tint = appleBlue.Alpha(.22)
	}
	return e.Background(ui.Transparent).Border(.5, ui.RGBA(255, 255, 255, .52)).
		Material(glass.Glass{Style: glass.Clear, Tint: tint, Interactive: true}).
		Shadow(0, 2, 7, -3, ui.RGBA(30, 48, 70, .22))
}

// glassCard is a content card: clearer than a control, with a lit hairline
// instead of the opaque white sheet that reads as a hole in the glass.
func glassCard(e ui.Element) ui.Element {
	if !liquidGlass() {
		return e
	}
	return e.Background(ui.Transparent).Border(.5, ui.RGBA(255, 255, 255, .46)).
		Material(glass.Glass{Style: glass.Clear, Tint: ui.RGBA(255, 255, 255, .1), Clarity: .55}).
		Shadow(0, 10, 28, -14, ui.RGBA(40, 58, 82, .2))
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
		Material(glass.Glass{Style: glass.Clear, Tint: ui.RGBA(255, 255, 255, .13), Interactive: true})
}

// glassField is the glass behind a text field; the field itself stays clear.
func glassField(e ui.Element) ui.Element {
	if !liquidGlass() {
		return e
	}
	return e.Background(ui.Transparent).
		Material(glass.Glass{Style: glass.Clear, Tint: ui.RGBA(255, 255, 255, .04), Interactive: true})
}

// glassLightBar is a floating light strip, as above the video.
func glassLightBar(e ui.Element) ui.Element {
	if !liquidGlass() {
		return e
	}
	return e.Background(ui.Transparent).Border(0, ui.Transparent).
		Material(glass.Glass{Style: glass.Clear, Tint: ui.RGBA(255, 255, 255, .06), Clarity: .7})
}

// glassBackdrop paints the quiet colour the glass samples. Keep it behind every
// pane: the material bends and blurs this, not the text above it.
func glassBackdrop(c *ui.Context) {
	if !liquidGlass() {
		return
	}
	ui.Box(c).Absolute().Top(0).Bottom(0).Left(0).Right(0).PassThrough().
		Gradient(ui.Hex("#c6dcf7"), ui.Hex("#f7d9e5"), 135)
	ui.Box(c).Absolute().Top(-160).Left(-120).Size(720, 620).PassThrough().
		RadialGradient(ui.RadialGradient{
			Center: ui.Point{X: .5, Y: .5},
			Radius: 380,
			Stops: []ui.GradientStop{
				{Color: ui.RGBA(92, 146, 232, .56), At: 0},
				{Color: ui.RGBA(122, 166, 235, 0), At: 1},
			},
		})
	ui.Box(c).Absolute().Bottom(-220).Right(-100).Size(680, 620).PassThrough().
		RadialGradient(ui.RadialGradient{
			Center: ui.Point{X: .5, Y: .5},
			Radius: 340,
			Stops: []ui.GradientStop{
				{Color: ui.RGBA(238, 132, 166, .4), At: 0},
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
