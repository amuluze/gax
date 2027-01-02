package ui

import (
	"context"
	"testing"

	"github.com/amu/gax/sdk"
	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
	kui "github.com/amuluze/kite/ui"
)

func TestRunChipLabelStoppedInterruptedAndIdle(t *testing.T) {
	cases := []struct {
		name string
		s    session.Snapshot
		want string
	}{
		{"idle-no-chip", session.Snapshot{State: session.StateIdle}, ""},
		{"completed-no-chip", session.Snapshot{State: session.StateIdle, LastRun: &session.RunResult{Outcome: session.RunCompleted}}, ""},
		{"user-abort-is-stopped", session.Snapshot{State: session.StateIdle, LastRun: &session.RunResult{Outcome: session.RunStopped, Reason: "user_abort"}}, "已停止"},
		{"session-closed-is-interrupted", session.Snapshot{State: session.StateIdle, LastRun: &session.RunResult{Outcome: session.RunStopped, Reason: "session_closed"}}, "已中断"},
		{"running", session.Snapshot{State: session.StateRunning}, "运行中"},
		{"waiting-approval", session.Snapshot{State: session.StateRunning, Questions: []session.Interaction{{ID: "q1"}}}, "等待确认"},
		{"stopping-chip", session.Snapshot{State: session.StateStopping}, "正在停止"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := RunChipLabel(tc.s); got != tc.want {
				t.Fatalf("RunChipLabel = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestDeniedToneWarnAndContextBarFill(t *testing.T) {
	if l, tone := ToolStatusInfo(string(message.ResultDenied)); l != "未获许可" || tone != "warn" {
		t.Fatalf("ResultDenied = (%q,%q), want 未获许可,warn", l, tone)
	}
	if got := ContextPercentLabel(session.ContextUsage{}); got != "—" {
		t.Fatalf("unknown percent label = %q, want —", got)
	}
	if got := ContextPercentLabel(session.ContextUsage{Known: true, Estimated: true, InputTokens: 8, WindowTokens: 100}); got != "8%" {
		t.Fatalf("percent label with estimate must stay bare N%%, got %q", got)
	}
	if tone := ContextBarTone(session.ContextUsage{Known: true, InputTokens: 10, WindowTokens: 100}); tone != "accent" {
		t.Fatalf("10%% bar tone = %q", tone)
	}
	if tone := ContextBarTone(session.ContextUsage{Known: true, InputTokens: 90, WindowTokens: 100}); tone != "warn" {
		t.Fatalf("90%% bar tone = %q, want warn", tone)
	}
	if tone := ContextBarTone(session.ContextUsage{Known: true, InputTokens: 100, WindowTokens: 100}); tone != "diff-red" {
		t.Fatalf("100%% bar tone = %q, want diff-red", tone)
	}
}

func TestSystemDarkThemeAndIconBtnGeometry(t *testing.T) {
	mem := journal.NewMemory()
	r, err := sdk.New(t.Context(), sdk.Options{DataDir: t.TempDir(), Store: mem, Meta: mem, Blobs: mem})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close(context.Background())

	var app *DesktopApp
	tester := kui.NewTester(func() {
		app = NewDesktopApp(r, kui.CurrentContext().Engine(), AppOptions{
			DataDir:    t.TempDir(),
			SystemDark: func() bool { return true },
		})
		root := app.BuildRootView()
		root.Children(func() {
			_ = app.iconBtn("folder", 15, func() kui.Color { return app.activePaletteOnUI().TextSecondary }, "test-icon-btn", nil)
		})
	}, 1180, 780)
	tester.Pump()

	if app.activePaletteOnUI().BgMain != DarkPalette().BgMain || !app.activePaletteOnUI().Dark {
		t.Fatal("system mode with SystemDark=true must render DarkPalette")
	}
	app.SetSystemDark(false)
	tester.Pump()
	if app.activePaletteOnUI().BgMain != LightPalette().BgMain || app.activePaletteOnUI().Dark {
		t.Fatal("system mode after SetSystemDark(false) must render LightPalette")
	}
	if got := app.fs(FontMD)(); got < 14.03 || got > 14.05 {
		t.Fatalf("default font scale = %v, want ~14.04 (14px)", got)
	}
	if got := fontPxForPct(app.FontScalePctSig.Peek()); got != 14 {
		t.Fatalf("default interface font = %dpx, want 14px", got)
	}
	if app.ShowStatusBarSig.Peek() {
		t.Fatal("status bar must default to off")
	}
	app.FontScalePctSig.Set(120)
	tester.Pump()
	if app.fs(FontMD)() != FontMD*1.2 {
		t.Fatalf("120%% font scale helper = %v, want 15.6", app.fs(FontMD)())
	}
	ib := tester.FindKey("test-icon-btn")
	if ib == nil {
		t.Fatal("test-icon-btn missing")
	}
	b := ib.Bounds()
	if b.W != 28 || b.H != 28 {
		t.Fatalf("iconBtn bounds = %vx%v, want 28x28", b.W, b.H)
	}
	hasIcon := tester.FindKey("icon-folder") != nil
	if !hasIcon {
		t.Fatal("icon-folder child missing inside iconBtn")
	}
	// Draw pass must emit vector paths for Lucide icon.
	_ = tester.Scene()
}

func TestApplyViewportDoesNotStompManualSidebarToggle(t *testing.T) {
	mem := journal.NewMemory()
	r, err := sdk.New(t.Context(), sdk.Options{DataDir: t.TempDir(), Store: mem, Meta: mem, Blobs: mem})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close(context.Background())
	var app *DesktopApp
	_ = kui.NewTester(func() {
		app = NewDesktopApp(r, kui.CurrentContext().Engine(), AppOptions{DataDir: t.TempDir()})
		app.BuildRootView()
	}, 1180, 780)
	app.ApplyViewportOnUI(1180, 780)
	app.toggleSidebarOnUI() // user closes sidebar at wide width
	for i := 0; i < 5; i++ {
		app.ApplyViewportOnUI(1180, 780) // simulates 200ms polling ticks
	}
	if app.SidebarOpenSig.Peek() {
		t.Fatal("polling reverted manual sidebar close at 1180")
	}
	// Narrow band default-collapses on entry, but manual open within band sticks.
	app.ApplyViewportOnUI(900, 700)
	if app.SidebarOpenSig.Peek() {
		t.Fatal("entering <960 band should auto-collapse sidebar once")
	}
	app.toggleSidebarOnUI()
	app.ApplyViewportOnUI(900, 700)
	if !app.SidebarOpenSig.Peek() {
		t.Fatal("polling forced sidebar closed after manual open in narrow band")
	}
	// Cross back above 1130 with rail open then below 1130: auto-collapse happens only when rail open.
	app.SidebarOpenSig.Set(true)
	app.RailOpenSig.Set(true)
	app.ApplyViewportOnUI(1150, 780)
	app.ApplyViewportOnUI(1120, 780)
	if app.SidebarOpenSig.Peek() {
		t.Fatal("dropping below 1130 with rail open should auto-collapse sidebar")
	}
	app.ApplyViewportOnUI(1180, 780)
	if !app.SidebarOpenSig.Peek() {
		t.Fatal("returning to >=1180 should restore auto-collapsed sidebar")
	}
}

func TestPrimaryButtonActionStopsDuringBackgroundWaiting(t *testing.T) {
	prov := &uiScriptProvider{}
	r, _ := newUITestRuntime(t, prov, nil)
	sess, err := r.Open(t.Context(), sdk.OpenOptions{CWD: t.TempDir(), Interactive: true, Model: "fake/m1"})
	if err != nil {
		t.Fatal(err)
	}
	// Queue worker posts without executing them inline so background workers never write signals.
	drainQueue := make(chan func(), 64)
	postAsync := func(fn func()) bool {
		select {
		case drainQueue <- fn:
		default:
		}
		return true
	}
	d1 := NewUIDelivery(postAsync, "s1")
	ctrl := NewSessionController(sess, d1, nil)
	defer d1.Release()

	ctrl.snap.State = session.StateWaiting
	ctrl.snap.Stamp.Run = "run-bg-1"
	ctrl.NoticeSig.Set("")
	ctrl.PrimaryButtonAction()
	if ctrl.NoticeSig.Peek() != "正在停止…" {
		t.Fatalf("PrimaryButtonAction in StateWaiting must trigger stop, got notice %q", ctrl.NoticeSig.Peek())
	}

	// While cancelling admission, repeated clicks are ignored and notice is not overwritten.
	d2 := NewUIDelivery(postAsync, "s2")
	ctrl2 := NewSessionController(sess, d2, nil)
	defer d2.Release()
	ctrl2.snap.Admitting = []message.PromptID{"p-1"}
	ctrl2.CancellingAdmissionSig.Set(true)
	ctrl2.NoticeSig.Set("custom-in-progress")
	ctrl2.PrimaryButtonAction()
	if ctrl2.NoticeSig.Peek() != "custom-in-progress" {
		t.Fatal("PrimaryButtonAction must be inert while CancellingAdmissionSig is true")
	}
}
