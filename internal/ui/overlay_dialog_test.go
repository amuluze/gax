package ui

import (
	"testing"

	"github.com/amu/gax/sdk"
	"github.com/amu/gax/sdk/model"
	kui "github.com/amuluze/kite/ui"
)

func TestOverlayDialogScrimBlocksBackgroundClick(t *testing.T) {
	r, dataDir := newUITestRuntime(t, &uiScriptProvider{}, nil)
	bgClicks := 0
	var app *DesktopApp
	tester := kui.NewTester(func() {
		eng := kui.CurrentContext().Engine()
		app = NewDesktopApp(r, eng, AppOptions{DataDir: dataDir})
		root := kui.Stack().Fill().Key("overlay-test-root")
		root.Children(func() {
			kui.Button("背景按钮").Width(120).Height(40).Key("overlay-bg-btn").OnClick(func() { bgClicks++ })
			ov := kui.Column().Fill()
			ov.Children(func() {
				app.buildConfirmOverlays()
			})
		})
	}, 1180, 780)

	bgNode := tester.FindKey("overlay-bg-btn")
	if bgNode == nil {
		t.Fatal("background button missing")
	}
	cx, cy := bgNode.Bounds().X+bgNode.Bounds().W/2, bgNode.Bounds().Y+bgNode.Bounds().H/2
	tester.Click(cx, cy)
	if bgClicks != 1 {
		t.Fatalf("sanity: expected background click without modal to land, got %d", bgClicks)
	}

	app.AddWDSig.Set(true)
	tester.Pump()
	if tester.FindKey("add-workspace-dialog") == nil {
		t.Fatal("add workspace Dialog not mounted")
	}
	tester.Click(cx, cy)
	if bgClicks != 1 {
		t.Fatalf("modal scrim leaked click to background button: bgClicks=%d", bgClicks)
	}
	if !app.AddWDSig.Peek() {
		t.Fatal("scrim click must not dismiss dialog (CloseOnScrim=false)")
	}
}

func TestOverlayDialogEscapeClosesTopmostOnly(t *testing.T) {
	r, dataDir := newUITestRuntime(t, &uiScriptProvider{}, nil)
	var app *DesktopApp
	tester := kui.NewTester(func() {
		eng := kui.CurrentContext().Engine()
		app = NewDesktopApp(r, eng, AppOptions{DataDir: dataDir})
		ov := kui.Column().Fill()
		ov.Children(func() {
			app.buildPaletteOverlay()
			app.buildModelPickerDialog()
		})
	}, 1180, 780)

	app.PaletteOpenSig.Set(true)
	tester.Pump()
	app.ModelPickerOpenSig.Set(true)
	tester.Pump()
	if tester.FindKey("pg-command-palette") == nil || tester.FindKey("pg-model-picker") == nil {
		t.Fatal("expected both dialogs mounted before Esc")
	}

	tester.Engine().HandleKey(kui.KeyEvent{Key: "Escape"})
	tester.Pump()
	if app.ModelPickerOpenSig.Peek() {
		t.Fatal("first Esc should close topmost model picker")
	}
	if !app.PaletteOpenSig.Peek() || tester.FindKey("pg-command-palette") == nil {
		t.Fatal("first Esc must leave underlying palette open")
	}

	tester.Engine().HandleKey(kui.KeyEvent{Key: "Escape"})
	tester.Pump()
	if app.PaletteOpenSig.Peek() || tester.FindKey("pg-command-palette") != nil {
		t.Fatal("second Esc should close palette")
	}
}

func TestModelPickerDialogLayoutAndSelectionError(t *testing.T) {
	r, dataDir := newUITestRuntime(t, &uiScriptProvider{}, nil)
	var app *DesktopApp
	tester := kui.NewTester(func() {
		eng := kui.CurrentContext().Engine()
		app = NewDesktopApp(r, eng, AppOptions{DataDir: dataDir})
		ov := kui.Column().Fill()
		ov.Children(func() { app.buildModelPickerDialog() })
	}, 1180, 780)
	app.ModelPickerOpenSig.Set(true)
	tester.Pump()

	if !tester.HasText("选择下一条消息的模型") {
		t.Fatal("model picker title text missing")
	}
	if !tester.HasText("已发出的请求不会改写；待发在投递时使用届时选择的模型。") {
		t.Fatal("model picker rule text missing")
	}
	card := tester.FindKey("ui-dialog-card")
	if card == nil {
		t.Fatal("dialog card not found")
	}
	b := card.Bounds()
	if b.W < 479 || b.W > 481 {
		t.Fatalf("model picker card width want 480, got %v", b.W)
	}
	if b.H == 480 || b.H <= 0 {
		t.Fatalf("model picker must have natural height (not fixed 480), got %v", b.H)
	}

	// Open a real session and try selecting an unavailable provider/model: modal must stay open with error.
	sess, err := r.Open(t.Context(), sdk.OpenOptions{CWD: t.TempDir(), Interactive: true, Model: "fake/m1"})
	if err != nil {
		t.Fatal(err)
	}
	app.attachSessionOnUI(sess, true)
	ctrl := app.ActiveCtrl()
	pumpTesterUntil(t, tester, "session snapshot baseline for model picker", func() bool {
		return ctrl != nil && ctrl.SnapSig.Peek().Stamp.At.Instance != ""
	})
	v := app.catState.ViewSig.Peek()
	v.Providers = append(v.Providers, model.CatalogProvider{
		Spec:   model.ProviderSpec{ID: "ghost-provider", Name: "Ghost", APIType: "openai-compatible"},
		Models: []model.ModelSpec{{ModelID: "ghost-model"}},
	})
	app.catState.ViewSig.Set(v)
	tester.Pump()
	if !tester.ClickKey("model-opt-ghost-provider-ghost-model") {
		t.Fatal("ghost model row not clickable")
	}
	pumpTesterUntil(t, tester, "model selection failure surfaces while modal stays open", func() bool {
		return app.ModelPickerOpenSig.Peek() && tester.HasTextContaining("切换模型失败")
	})
	if !app.ModelPickerOpenSig.Peek() {
		t.Fatal("model picker must stay open after failed switch")
	}
}

func TestPaletteDialogFocusAndKeyboardNavigation(t *testing.T) {
	r, dataDir := newUITestRuntime(t, &uiScriptProvider{}, nil)
	var app *DesktopApp
	tester := kui.NewTester(func() {
		eng := kui.CurrentContext().Engine()
		app = NewDesktopApp(r, eng, AppOptions{DataDir: dataDir})
		ov := kui.Column().Fill()
		ov.Children(func() { app.buildPaletteOverlay() })
	}, 1180, 780)
	app.PaletteOpenSig.Set(true)
	tester.Pump()

	if got := tester.FocusedKey(); got != "palette-input" {
		t.Fatalf("palette search input must be focused on open, focused key=%q", got)
	}
	tester.Type("设置")
	if app.PaletteQuerySig.Peek() != "设置" {
		t.Fatalf("typing without click should update PaletteQuerySig, got %q", app.PaletteQuerySig.Peek())
	}
	app.PaletteQuerySig.Set("")
	tester.Pump()
	if app.PaletteIndexSig.Peek() != 0 {
		t.Fatalf("query reset should clamp index to 0, got %d", app.PaletteIndexSig.Peek())
	}

	tester.Engine().HandleKey(kui.KeyEvent{Key: "Down"})
	tester.Pump()
	if app.PaletteIndexSig.Peek() != 1 {
		t.Fatalf("Down should move PaletteIndexSig to 1, got %d", app.PaletteIndexSig.Peek())
	}
	items := app.PaletteItems()
	tester.Engine().HandleKey(kui.KeyEvent{Key: "Up"})
	tester.Engine().HandleKey(kui.KeyEvent{Key: "Up"})
	tester.Pump()
	if app.PaletteIndexSig.Peek() != len(items)-1 {
		t.Fatalf("Up from 0 should wrap to last index %d, got %d", len(items)-1, app.PaletteIndexSig.Peek())
	}

	tester.Engine().HandleKey(kui.KeyEvent{Key: "Escape"})
	tester.Pump()
	if app.PaletteOpenSig.Peek() {
		t.Fatal("Esc from search input should close palette")
	}
}

func TestSessionDialogsFirstRunAndQueue(t *testing.T) {
	r, dataDir := newUITestRuntime(t, &uiScriptProvider{}, nil)
	var app *DesktopApp
	tester := kui.NewTester(func() {
		eng := kui.CurrentContext().Engine()
		app = NewDesktopApp(r, eng, AppOptions{DataDir: dataDir})
		ov := kui.Column().Fill()
		ov.Children(func() { app.buildSessionDialogs() })
	}, 1180, 780)
	sess, err := r.Open(t.Context(), sdk.OpenOptions{CWD: t.TempDir(), Interactive: true, Model: "fake/m1"})
	if err != nil {
		t.Fatal(err)
	}
	app.attachSessionOnUI(sess, true)
	pumpTesterUntil(t, tester, "active controller attached", func() bool { return app.ActiveCtrl() != nil })
	ctrl := app.ActiveCtrl()
	pumpTesterUntil(t, tester, "controller baseline snapshot", func() bool {
		return ctrl.SnapSig.Peek().Stamp.At.Instance != ""
	})

	ctrl.EnableDialogSig.Set(true)
	tester.Pump()
	if tester.FindKey("pg-first-run-mode") == nil || !tester.HasText("启用工程操作") {
		t.Fatal("first-run enable dialog should render")
	}
	if tester.FindKey("btn-enable-workspace") == nil {
		t.Fatal("enable confirm button missing")
	}
	tester.Engine().HandleKey(kui.KeyEvent{Key: "Escape"})
	tester.Pump()
	if ctrl.EnableDialogSig.Peek() {
		t.Fatal("Esc should sync EnableDialogSig back to false")
	}

	ctrl.ShowPendingPanelSig.Set(true)
	tester.Pump()
	if tester.FindKey("pg-queue-modal") == nil || tester.FindKey("btn-close-pending-modal") == nil {
		t.Fatal("pending management modal should render")
	}
	if !tester.ClickKey("btn-close-pending-modal") {
		t.Fatal("pending close button not clickable")
	}
	tester.Pump()
	if ctrl.ShowPendingPanelSig.Peek() {
		t.Fatal("closing pending modal must clear ShowPendingPanelSig")
	}
}
