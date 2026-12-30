package ui

import (
	"strings"
	"testing"

	kui "github.com/amuluze/kite/ui"
)

func TestMarkdownLinkAllowlistAndClickThroughTester(t *testing.T) {
	var opened []string
	a := &DesktopApp{
		AppNoticeSig: kui.NewSignal(""),
		AppErrSig:    kui.NewSignal(""),
	}
	a.opts.OpenURL = func(u string) { opened = append(opened, u) }

	// 1) Real pointer click on a Markdown link activates OnLink (not raw engine opener).
	tt := kui.NewTester(func() {
		a.markdownNode("[docs](https://example.com/docs)")
	}, 400, 100)
	bypassOpened := 0
	tt.Engine().SetURLOpener(func(raw string) { bypassOpened++ })
	tt.Click(5, 6)
	if len(opened) != 1 || opened[0] != "https://example.com/docs" {
		t.Fatalf("expected link click to open https URL once via injected opener, got %v", opened)
	}
	if bypassOpened != 0 {
		t.Fatalf("Markdown link bypassed OnLink into raw engine opener (%d times)", bypassOpened)
	}
	tt.Click(350, 90) // non-link empty area
	if len(opened) != 1 {
		t.Fatalf("non-link click opened URL: %v", opened)
	}

	// 2) Non-web and malformed URLs are blocked before reaching OpenURL.
	blocked := []string{
		"file:///etc/passwd",
		"file:///Applications/Safari.app",
		"javascript:alert(1)",
		"data:text/html,<script>alert(1)</script>",
		"mailto:evil@example.com",
		"ssh://example.com",
		"myapp://open",
		"http://",
		"not a url with spaces",
		"https://example.com/\npath",
		"",
	}
	for _, raw := range blocked {
		a.openLinkOnUI(raw)
	}
	if len(opened) != 1 {
		t.Fatalf("blocked URLs reached opener: want still 1, got %d (%v)", len(opened), opened)
	}
	if a.AppNoticeSig.Peek() == "" {
		t.Fatal("expected notice signal to record blocked link feedback")
	}

	// 3) Uppercase scheme and whitespace-padded HTTPS URLs still pass.
	a.AppNoticeSig.Set("")
	a.openLinkOnUI("  HTTPS://Example.com/ok  ")
	if len(opened) != 2 {
		t.Fatalf("expected uppercase HTTPS URL to pass allowlist, got %v", opened)
	}
	if got := strings.ToLower(opened[1]); got != "https://example.com/ok" {
		t.Fatalf("unexpected normalized URL: %q", opened[1])
	}
}

func TestEngineURLOpenerFallbackAllowlistByClick(t *testing.T) {
	var opened []string
	a := &DesktopApp{AppNoticeSig: kui.NewSignal("")}
	a.opts.OpenURL = func(u string) { opened = append(opened, u) }

	// Any non-Markdown component using URLLinkSpan (no Span.OnClick) goes through
	// Engine.urlOpener, which NewDesktopApp wires to a.openLinkOnUI.
	okTT := kui.NewTester(func() {
		kui.RichText(kui.URLLinkSpan("site", "https://example.com/eng"))
	}, 300, 80)
	okTT.Engine().SetURLOpener(a.openLinkOnUI)
	okTT.Click(5, 6)
	if len(opened) != 1 || opened[0] != "https://example.com/eng" {
		t.Fatalf("expected URLLinkSpan engine opener click to open https URL, got %v", opened)
	}

	fileTT := kui.NewTester(func() {
		kui.RichText(kui.URLLinkSpan("secret", "file:///tmp/secret"))
	}, 300, 80)
	fileTT.Engine().SetURLOpener(a.openLinkOnUI)
	fileTT.Click(5, 6)
	if len(opened) != 1 {
		t.Fatalf("URLLinkSpan file:// click leaked to opener: %v", opened)
	}
	if a.AppNoticeSig.Peek() == "" {
		t.Fatal("expected blocked file:// link to set notice")
	}
}

func TestTerminalRailReactiveThemeColorsAndFontScale(t *testing.T) {
	themeSig := kui.NewSignal("light")
	scaleSig := kui.NewSignal(100)
	// closed=true prevents OpenOnUI from spawning a real login shell for this pure view test.
	rail := NewTerminalRail(func(fn func()) bool { return true }, nil, nil, "", LightPalette())
	rail.closed.Store(true)
	rail.ThemeModeSig = themeSig
	rail.FontScalePctSig = scaleSig

	tt := kui.NewTester(func() {
		rail.BuildNode(nil)
	}, 420, 460)

	colorOpCount := func(c kui.Color) int {
		n := 0
		sc := tt.Scene()
		for i := 0; i < len(sc.Ops); i++ {
			if sc.Ops[i].Color == c {
				n++
			}
		}
		return n
	}

	light, dark := LightPalette(), DarkPalette()
	tt.Pump()
	if colorOpCount(light.BgMain) == 0 {
		t.Fatal("expected light BgMain background in initial scene")
	}

	scaleSig.Set(150)
	themeSig.Set("dark")
	d := &DesktopApp{
		eng:             tt.Engine(),
		rails:           map[string]*TerminalRail{"/test": rail},
		FontScalePctSig: scaleSig,
		ThemeModeSig:    themeSig,
	}
	d.applyThemeOnUI("dark")
	tt.Pump()

	if colorOpCount(dark.BgMain) == 0 {
		t.Fatal("expected dark BgMain background after switching theme to dark")
	}
	if colorOpCount(dark.TextPrimary) == 0 {
		t.Fatal("expected dark TextPrimary text color in scene after theme switch")
	}
	if colorOpCount(light.BgMain) != 0 {
		t.Fatalf("stale light BgMain background still present in dark scene (%d ops)", colorOpCount(light.BgMain))
	}
	if got, want := rail.fontSize, FontXS*1.5; got != want {
		t.Fatalf("expected scaled rail fontSize %v, got %v", want, got)
	}
	if rail.pal != dark {
		t.Fatal("expected rail.pal updated to dark palette by applyThemeOnUI")
	}

	// Switch back to light to prove binding is live in both directions.
	themeSig.Set("light")
	d.applyThemeOnUI("light")
	tt.Pump()
	if colorOpCount(light.BgMain) == 0 || colorOpCount(dark.BgMain) != 0 {
		t.Fatalf("theme binding did not switch back to light cleanly (light=%d dark=%d)", colorOpCount(light.BgMain), colorOpCount(dark.BgMain))
	}
}
