package webplayer

import (
	"regexp"
	"strings"
	"testing"
)

func TestControlsCSSDarkScrollbarRules(t *testing.T) {
	// Remove CSS comments before asserting rules so comments cannot mask or satisfy checks.
	noComments := regexp.MustCompile(`/\*[\s\S]*?\*/`).ReplaceAllString(controlsCSS, "")
	compact := regexp.MustCompile(`\s+`).ReplaceAllString(noComments, " ")

	for _, want := range []string{
		"color-scheme:dark",
		"overflow-y:auto;overflow-x:hidden",
		"max-height:min(380px,70vh)",
		".player-menu::-webkit-scrollbar",
		".player-menu::-webkit-scrollbar-track",
		".player-menu::-webkit-scrollbar-thumb",
		".player-menu::-webkit-scrollbar-thumb:hover",
		".player-menu::-webkit-scrollbar-button",
		".player-menu::-webkit-scrollbar-corner",
		"display:none",
		"border-radius:999px",
		"rgba(255,255,255,.22)",
		"rgba(255,255,255,.42)",
	} {
		if !strings.Contains(compact, want) {
			t.Fatalf("controls.css missing required rule fragment %q", want)
		}
	}

	if strings.Contains(compact, ".player-menu{") && strings.Contains(strings.Split(strings.Split(compact, ".player-menu{")[1], "}")[0], "overflow:auto") {
		t.Fatal(".player-menu must use overflow-y:auto;overflow-x:hidden instead of overflow:auto")
	}

	// Standard scrollbar-width / scrollbar-color must only appear inside
	// @supports not selector(::-webkit-scrollbar) so Chromium 121+ / WebView2
	// does not override ::-webkit-scrollbar pseudo-element styling.
	supportsBlockRe := regexp.MustCompile(`@supports\s+not\s+selector\(::-webkit-scrollbar\)\s*\{[^{}]*(?:\{[^{}]*\}[^{}]*)*\}`)
	withoutFirefoxFallback := supportsBlockRe.ReplaceAllString(noComments, "")
	for _, forbidden := range []string{"scrollbar-width", "scrollbar-color"} {
		if strings.Contains(withoutFirefoxFallback, forbidden) {
			t.Fatalf("controls.css must not use %q outside @supports not selector(::-webkit-scrollbar)", forbidden)
		}
	}

	html := playerHTML("https://example.invalid/video.mp4", "/state?token=fixture")
	if !strings.Contains(html, "color-scheme:dark") || !strings.Contains(html, "::-webkit-scrollbar") {
		t.Fatal("playerHTML must embed updated dark scrollbar CSS")
	}
}
