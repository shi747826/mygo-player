package main

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func colorLuma(c ui.Color) float64 {
	return 0.2126*float64(c.R) + 0.7152*float64(c.G) + 0.0722*float64(c.B)
}

func TestThemeNormalizeMode(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", themeModeSystem},
		{"system", themeModeSystem},
		{"SYSTEM", themeModeSystem},
		{"  light ", themeModeLight},
		{"Light", themeModeLight},
		{"dark", themeModeDark},
		{" DARK\t", themeModeDark},
		{"auto", themeModeSystem},
		{"sepia", themeModeSystem},
	}
	for _, tc := range cases {
		if got := normalizeThemeMode(tc.in); got != tc.want {
			t.Errorf("normalizeThemeMode(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestThemeResolveDark(t *testing.T) {
	cases := []struct {
		mode       string
		systemDark bool
		want       bool
	}{
		{themeModeSystem, false, false},
		{themeModeSystem, true, true},
		{"", true, true},
		{"unknown", false, false},
		{themeModeLight, false, false},
		{themeModeLight, true, false},
		{themeModeDark, false, true},
		{themeModeDark, true, true},
	}
	for _, tc := range cases {
		if got := resolveDarkTheme(tc.mode, tc.systemDark); got != tc.want {
			t.Errorf("resolveDarkTheme(%q, %v) = %v, want %v", tc.mode, tc.systemDark, got, tc.want)
		}
	}
}

func TestThemeApplyTokensContrast(t *testing.T) {
	t.Cleanup(func() { applyThemeTokens(false) })

	applyThemeTokens(false)
	if isDarkThemeActive() {
		t.Fatal("expected light theme active")
	}
	if palette != lightPalette {
		t.Fatal("expected palette == lightPalette")
	}
	lightInk := appleInk
	lightSurface := appleSurface
	if colorLuma(lightInk) >= 80 {
		t.Fatalf("light theme ink should be dark, got %+v", lightInk)
	}
	if colorLuma(lightSurface) <= 220 {
		t.Fatalf("light theme surface should be light, got %+v", lightSurface)
	}
	if colorLuma(lightSurface)-colorLuma(lightInk) < 180 {
		t.Fatalf("insufficient light theme contrast: ink=%+v surface=%+v", lightInk, lightSurface)
	}

	applyThemeTokens(true)
	if !isDarkThemeActive() {
		t.Fatal("expected dark theme active")
	}
	if palette != darkPalette {
		t.Fatal("expected palette == darkPalette")
	}
	if colorLuma(appleInk) <= 200 {
		t.Fatalf("dark theme ink should be light, got %+v", appleInk)
	}
	if colorLuma(appleSurface) >= 60 {
		t.Fatalf("dark theme surface should be dark, got %+v", appleSurface)
	}
	if colorLuma(palette.Background) >= 40 {
		t.Fatalf("dark palette background should be dark, got %+v", palette.Background)
	}
	if colorLuma(appleInk)-colorLuma(appleSurface) < 180 {
		t.Fatalf("insufficient dark theme contrast: ink=%+v surface=%+v", appleInk, appleSurface)
	}
	if appleInk == lightInk || appleSurface == lightSurface {
		t.Fatal("dark tokens should differ from light tokens")
	}
}

func TestThemePreferencesRoundTrip(t *testing.T) {
	t.Cleanup(func() { applyThemeTokens(false) })

	for _, mode := range []string{themeModeSystem, themeModeLight, themeModeDark} {
		dir := t.TempDir()
		want := defaultPreferences()
		want.Theme = mode
		if err := savePreferences(dir, want); err != nil {
			t.Fatalf("savePreferences(%q): %v", mode, err)
		}
		got := loadPreferences(dir)
		if got.Theme != mode {
			t.Fatalf("loadPreferences(%q).Theme = %q, want %q", mode, got.Theme, mode)
		}
		if !got.equal(want) {
			t.Fatalf("round-trip mismatch for %q: got %+v want %+v", mode, got, want)
		}
	}

	// Unknown theme values sanitize back to system.
	sanitized := (preferences{Theme: "invalid"}).sanitized()
	if sanitized.Theme != themeModeSystem {
		t.Fatalf("invalid theme sanitized to %q, want %q", sanitized.Theme, themeModeSystem)
	}

	// App preferences integration + syncTheme.
	a := testApp(t)
	p := defaultPreferences()
	p.Theme = themeModeDark
	a.applyPreferences(p)
	if got := a.getThemeMode(); got != themeModeDark {
		t.Fatalf("app theme mode = %q, want %q", got, themeModeDark)
	}
	if got := a.currentPreferences().Theme; got != themeModeDark {
		t.Fatalf("currentPreferences().Theme = %q, want %q", got, themeModeDark)
	}
	if !a.syncTheme() || !isDarkThemeActive() {
		t.Fatal("syncTheme() should activate dark theme when mode is dark")
	}

	a.setThemeMode(themeModeLight)
	if a.syncTheme() || isDarkThemeActive() {
		t.Fatal("syncTheme() should activate light theme when mode is light")
	}
}
