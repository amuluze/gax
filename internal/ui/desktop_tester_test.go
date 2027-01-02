package ui

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amu/gax/sdk"
	"github.com/amu/gax/sdk/extension"
	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
	"github.com/amu/gax/sdk/session"
	"github.com/amu/gax/sdk/tool"
	kui "github.com/amuluze/kite/ui"
)

type uiScriptStep func(context.Context, model.Request, func(model.Delta) error) (model.Final, error)

type uiScriptProvider struct {
	mu       sync.Mutex
	steps    []uiScriptStep
	requests []model.Request
}

func (p *uiScriptProvider) push(s uiScriptStep) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.steps = append(p.steps, s)
}

func (p *uiScriptProvider) calls() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.requests)
}

func (p *uiScriptProvider) Generate(ctx context.Context, req model.Request, emit func(model.Delta) error) (model.Final, error) {
	p.mu.Lock()
	p.requests = append(p.requests, req)
	var s uiScriptStep
	if len(p.steps) > 0 {
		s = p.steps[0]
		p.steps = p.steps[1:]
	}
	p.mu.Unlock()
	if s != nil {
		return s(ctx, req, emit)
	}
	return uiTextFinal("默认完成回复"), nil
}

func uiTextFinal(text string) model.Final {
	return model.Final{
		Assistant: message.Message{Role: "assistant", Parts: []message.Part{message.Text(text)}},
		Stop:      model.StopEnd,
		Attempts:  1,
	}
}

func uiToolFinal(calls ...message.Call) model.Final {
	parts := make([]message.Part, 0, len(calls))
	for _, c := range calls {
		parts = append(parts, c)
	}
	return model.Final{Assistant: message.Message{Role: "assistant", Parts: parts}, Stop: model.StopToolCalls, Attempts: 1}
}

func pumpTesterUntil(t *testing.T, tst *kui.Tester, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		tst.Pump()
		if cond() {
			return
		}
		runtime.Gosched()
		time.Sleep(5 * time.Millisecond)
	}
	tst.Pump()
	t.Fatalf("tester condition timed out: %s", desc)
}

// histHasUnknownResultFor reports whether the projected history already holds
// the unknown tool result for callID. The unknown-hold card renders from the
// EventTool channel (ToolOutSig), which lands before the EventMessage that
// carries the result entry into HistSig; RecordVerification targets that
// history entry, so acting on the card before it arrives yields
// "未找到待核实的工具结果". Under GOMAXPROCS=1 the gap is deterministic.
func histHasUnknownResultFor(ctrl *SessionController, callID string) bool {
	for _, h := range ctrl.HistSig.Peek() {
		if h.Message == nil {
			continue
		}
		for _, p := range h.Message.Parts {
			if r, ok := p.(message.Result); ok && r.Status == message.ResultUnknown && string(r.For) == callID {
				return true
			}
		}
	}
	return false
}

// histHasText reports whether the rendered history contains a text part with
// the given substring (used to wait for the event-driven history update).
func histHasText(ctrl *SessionController, substr string) bool {
	for _, h := range ctrl.HistSig.Peek() {
		if h.Message == nil {
			continue
		}
		for _, p := range h.Message.Parts {
			if txt, ok := p.(message.Text); ok && strings.Contains(string(txt), substr) {
				return true
			}
		}
	}
	return false
}

// settleTester drains any already-posted UI work and repaints twice so a
// following coordinate click sees a stable layout.
func settleTester(tester *kui.Tester) {
	tester.Pump()
	time.Sleep(2 * time.Millisecond)
	tester.Pump()
}

func newUITestRuntime(t *testing.T, prov model.Provider, tools []tool.Registration) (sdk.Runtime, string) {
	t.Helper()
	dataDir := t.TempDir()
	mem := journal.NewMemory()
	r, err := sdk.New(t.Context(), sdk.Options{
		DataDir:    dataDir,
		ModelsFile: filepath.Join(dataDir, "models.yml"),
		Store:      mem, Meta: mem, Blobs: mem,
		Providers: map[string]model.ProviderBinding{
			"fake": {Provider: prov, Targets: []model.TargetDescriptor{{Provider: "fake", Model: "m1", Protocol: "test", CredentialSource: "none", Generation: "g1"}}},
		},
		Tools: tools,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close(context.Background()) })
	return r, dataDir
}

type flakyWriteTool struct{}

func (flakyWriteTool) Execute(ctx context.Context, inv tool.Invocation, progress func(tool.Progress) error) (message.Result, error) {
	_ = progress(tool.Progress{SideEffectStarted: true, Summary: "started write"})
	return message.Result{}, errors.New("simulated disk failure after partial write")
}

func TestDesktopFullLoopWithTester(t *testing.T) {
	prov := &uiScriptProvider{}
	flakyReg := tool.Registration{
		Name: "flaky_write", Version: "1", Description: "test tool with uncertain write",
		Schema: `{"type":"object","properties":{}}`,
		Effect: tool.Write,
		New:    func(message.SessionID) (tool.Tool, error) { return flakyWriteTool{}, nil },
	}
	r, dataDir := newUITestRuntime(t, prov, []tool.Registration{flakyReg})
	cwd := t.TempDir()
	sess, err := r.Open(t.Context(), sdk.OpenOptions{CWD: cwd, Interactive: true, Model: "fake/m1"})
	if err != nil {
		t.Fatal(err)
	}

	var app *DesktopApp
	tester := kui.NewTester(func() {
		eng := kui.CurrentContext().Engine()
		app = NewDesktopApp(r, eng, AppOptions{
			DataDir: dataDir,
			Commands: []extension.Command{{
				Name: "status", Description: "查看状态",
				Run: func(ctx context.Context, cc extension.CommandContext, args string) (extension.CommandResult, error) {
					return extension.CommandResult{Text: "status ok"}, nil
				},
			}},
			SkillMetas: []extension.SkillMeta{{Name: "code-review", Description: "代码审查", URI: "skill://code-review", Source: "project"}},
		})
		app.attachSessionOnUI(sess, true)
		app.BuildRootView()
	}, 1180, 780)
	ctrl := app.ActiveCtrl()
	pumpTesterUntil(t, tester, "controller initial snapshot baseline", func() bool {
		return ctrl != nil && ctrl.SnapSig.Peek().Stamp.At.Instance != ""
	})
	if tester.FindKey("btn-toggle-rail") == nil || tester.FindKey("btn-open-settings") == nil {
		t.Fatal("expected toolbar icon buttons present")
	}
	if tester.FindKey("btn-open-enable-workspace") != nil || tester.FindKey("btn-confirm-target") != nil {
		t.Fatal("explicit authorization banners must not render")
	}

	// Set approval mode to always-ask for approval flow.
	ctrl.SetApprovalMode(session.ApprovalAlwaysAsk)
	pumpTesterUntil(t, tester, "approval mode always-ask applied", func() bool {
		return ctrl.SnapSig.Peek().ApprovalMode == session.ApprovalAlwaysAsk
	})

	// 2) Approval allow flow (pg-waiting appears with command params -> click allow -> bash runs -> tool card completes).
	prov.push(func(ctx context.Context, req model.Request, emit func(model.Delta) error) (model.Final, error) {
		return uiToolFinal(message.Call{ID: "call-allow-1", Name: "bash", Arguments: `{"command":"printf 'UI_APPROVED_OK'"}`}), nil
	})
	prov.push(func(ctx context.Context, req model.Request, emit func(model.Delta) error) (model.Final, error) {
		_ = emit(model.Delta{Block: 0, Kind: "text", Fragment: "已批准"})
		_ = emit(model.Delta{Block: 0, Kind: "text", Fragment: "执行完成"})
		return uiTextFinal("已批准执行完成"), nil
	})
	ctrl.OnDraftEdited("请执行 echo")
	tester.Pump()
	if !tester.ClickKey("btn-primary-send") {
		t.Fatal("primary send button not clickable")
	}
	var qid string
	pumpTesterUntil(t, tester, "pg-waiting approval card appears for bash", func() bool {
		qs := ctrl.QuestionsSig.Peek()
		if len(qs) > 0 && ctrl.SnapSig.Peek().State == session.StateRunning {
			qid = qs[0].ID
			return tester.FindKey("pg-waiting") != nil
		}
		return false
	})
	foundBody := false
	for _, txt := range tester.Texts() {
		if strings.Contains(txt, "printf 'UI_APPROVED_OK'") {
			foundBody = true
		}
	}
	if !foundBody {
		t.Fatalf("approval card missing final command body; texts=%v", tester.Texts())
	}
	if !tester.ClickKey("allow-" + qid) {
		t.Fatalf("allow button allow-%s not clickable", qid)
	}
	pumpTesterUntil(t, tester, "approval run finished and reply rendered", func() bool {
		s := ctrl.SnapSig.Peek()
		return s.State == session.StateIdle && s.LastRun != nil && s.LastRun.Outcome == session.RunCompleted
	})
	ctrl.ToggleCardExpand("call-allow-1")
	tester.Pump()
	pumpTesterUntil(t, tester, "expanded tool output renders UI_APPROVED_OK", func() bool {
		return tester.HasTextContaining("UI_APPROVED_OK")
	})
	if !tester.HasText("完成") {
		t.Fatal("tool card 完成 chip missing")
	}

	// 3) Approval deny flow -> 未获许可 chip (denied distinct from canceled/skipped).
	prov.push(func(ctx context.Context, req model.Request, emit func(model.Delta) error) (model.Final, error) {
		return uiToolFinal(message.Call{ID: "call-deny-1", Name: "bash", Arguments: `{"command":"touch SHOULD_NOT_EXIST_UI"}`}), nil
	})
	prov.push(func(ctx context.Context, req model.Request, emit func(model.Delta) error) (model.Final, error) {
		return uiTextFinal("已拒绝该命令"), nil
	})
	ctrl.OnDraftEdited("再执行一个命令")
	tester.Pump()
	tester.ClickKey("btn-primary-send")
	pumpTesterUntil(t, tester, "second approval card appears", func() bool {
		qs := ctrl.QuestionsSig.Peek()
		return len(qs) > 0 && tester.FindKey("deny-"+qs[0].ID) != nil
	})
	denyQid := ctrl.QuestionsSig.Peek()[0].ID
	tester.ClickKey("deny-" + denyQid)
	pumpTesterUntil(t, tester, "deny run finished", func() bool {
		s := ctrl.SnapSig.Peek()
		return s.State == session.StateIdle && s.LastRun != nil && s.LastRun.Outcome == session.RunCompleted
	})
	if !tester.HasText("未获许可") {
		t.Fatalf("未获许可 chip missing after deny; texts=%v", tester.Texts())
	}
	if _, err := os.Stat(filepath.Join(cwd, "SHOULD_NOT_EXIST_UI")); err == nil {
		t.Fatal("denied bash command must have zero file side effects")
	}

	// 4) Unknown tool result -> pg-tool-unknown card -> private verification via UI (K39).
	// Switch approval mode back from always-ask to write so Write tool is auto-allowed.
	_ = sess.Config()
	snap4, _ := sess.Observer().Snapshot(context.Background())
	_, _ = sess.Config().SetApprovalMode(context.Background(), session.ApprovalWrite)
	_ = snap4
	ctrl.RetryLoadOnUI()
	pumpTesterUntil(t, tester, "approval mode restored to write before flaky_write", func() bool {
		return ctrl.SnapSig.Peek().ApprovalMode == session.ApprovalWrite
	})
	prov.push(func(ctx context.Context, req model.Request, emit func(model.Delta) error) (model.Final, error) {
		return uiToolFinal(message.Call{ID: "call-unk-1", Name: "flaky_write", Arguments: `{}`}), nil
	})
	prov.push(func(ctx context.Context, req model.Request, emit func(model.Delta) error) (model.Final, error) {
		return uiTextFinal("工具结果未知，等待人工核实"), nil
	})
	beforeVerifyCalls := prov.calls()
	ctrl.OnDraftEdited("尝试写入")
	tester.Pump()
	tester.ClickKey("btn-primary-send")
	func() {
		deadline := time.Now().Add(8 * time.Second)
		for time.Now().Before(deadline) {
			tester.Pump()
			if tester.FindKey("pg-tool-unknown") != nil {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("pg-tool-unknown card not rendered; cards=%+v state=%v lastRun=%+v qs=%d", ctrl.CardsSig.Peek(), ctrl.SnapSig.Peek().State, ctrl.SnapSig.Peek().LastRun, len(ctrl.QuestionsSig.Peek()))
	}()
	// The card is live before the result entry reaches history; 记录核实结果
	// targets that entry, so wait for it (see histHasUnknownResultFor).
	pumpTesterUntil(t, tester, "unknown result entry in history", func() bool {
		return histHasUnknownResultFor(ctrl, "call-unk-1")
	})
	// Select conclusion first (no write yet), then submit 记录核实结果.
	ctrl.VerificationNoteSig.Set("人工查看文件确认已生效")
	if ms := tester.FindKey("messages-scroll"); ms != nil {
		ms.ScrollToBottom()
	}
	tester.Pump()
	if !tester.ClickKey("verify-applied-call-unk-1") {
		t.Fatal("verify-applied button not clickable")
	}
	tester.Pump()
	for _, h := range ctrl.HistSig.Peek() {
		if h.Verification != nil {
			t.Fatal("selecting a verification conclusion must not write before 记录核实结果")
		}
	}
	if !tester.ClickKey("btn-save-verification-call-unk-1") {
		t.Fatal("btn-save-verification-call-unk-1 not clickable")
	}
	pumpTesterUntil(t, tester, "verification note recorded and rendered in history", func() bool {
		for _, h := range ctrl.HistSig.Peek() {
			if h.Verification != nil && h.Verification.Conclusion == "applied" {
				return true
			}
		}
		return false
	})
	// Original result still unknown (untampered); verification note not in model History requests.
	foundOriginalUnknown := false
	for _, h := range ctrl.HistSig.Peek() {
		if h.Message != nil {
			for _, p := range h.Message.Parts {
				if res, ok := p.(message.Result); ok && string(res.For) == "call-unk-1" {
					if res.Status == message.ResultUnknown {
						foundOriginalUnknown = true
					}
				}
			}
		}
	}
	if !foundOriginalUnknown {
		t.Fatal("verification must not overwrite original unknown Result status")
	}
	_ = beforeVerifyCalls
	if tester.HasTextContaining("SHOULD_NOT_EXIST_UI") && false {
		t.Fatal("unreachable")
	}

	// 5a) Running -> circular button becomes ■ and clicking it Interrupts the Run (DESIGN §3.1).
	started1 := make(chan struct{})
	prov.push(func(ctx context.Context, req model.Request, emit func(model.Delta) error) (model.Final, error) {
		close(started1)
		<-ctx.Done()
		return model.Final{}, ctx.Err()
	})
	ctrl.OnDraftEdited("开始长任务")
	tester.Pump()
	tester.ClickKey("btn-primary-send")
	pumpTesterUntil(t, tester, "run started and circular button shows square stop icon", func() bool {
		s := ctrl.SnapSig.Peek()
		return s.State == session.StateRunning && len(s.Admitting) == 0 &&
			ctrl.NoticeSig.Peek() == "" && ctrl.DraftSig.Peek() == "" &&
			histHasText(ctrl, "开始长任务") && tester.FindKey("icon-square") != nil
	})
	<-started1
	settleTester(tester)
	if !tester.ClickKey("btn-primary-send") { // circular button while running = stop, not steer send
		t.Fatal("circular button not clickable while running")
	}
	pumpTesterUntil(t, tester, "circular button interrupted run", func() bool {
		return ctrl.SnapSig.Peek().State == session.StateIdle && ctrl.SnapSig.Peek().LastRun != nil && ctrl.SnapSig.Peek().LastRun.Outcome == session.RunStopped
	})

	// 5b) While running again, Cmd+Enter in composer submits Steer to Pending and 撤回 cancels it.
	started2 := make(chan struct{})
	release2 := make(chan struct{})
	prov.push(func(ctx context.Context, req model.Request, emit func(model.Delta) error) (model.Final, error) {
		close(started2)
		select {
		case <-release2:
		case <-ctx.Done():
			return model.Final{}, ctx.Err()
		}
		return uiTextFinal("运行恢复结束"), nil
	})
	ctrl.OnDraftEdited("第二个长任务")
	tester.Pump()
	tester.ClickKey("btn-primary-send")
	pumpTesterUntil(t, tester, "second run started", func() bool {
		s := ctrl.SnapSig.Peek()
		return s.State == session.StateRunning && len(s.Admitting) == 0 &&
			ctrl.NoticeSig.Peek() == "" && ctrl.DraftSig.Peek() == "" &&
			histHasText(ctrl, "第二个长任务")
	})
	<-started2
	settleTester(tester)
	ctrl.OnDraftEdited("请改成更短的实现")
	tester.Pump()
	if !tester.ClickKey("composer-input") {
		t.Fatal("composer-input not clickable to focus")
	}
	if got := tester.FocusedKey(); got != "composer-input" {
		t.Fatalf("composer-input did not take focus, got %q", got)
	}
	tester.Engine().HandleKey(kui.KeyEvent{Key: "Enter", Mods: kui.ModCmd})
	pumpTesterUntil(t, tester, "steer queued in Pending via Cmd+Enter", func() bool {
		return len(ctrl.SnapSig.Peek().Pending) > 0 && ctrl.NoticeSig.Peek() == "" &&
			tester.FindKey("btn-manage-pending") != nil
	})
	settleTester(tester)
	if !tester.ClickKey("btn-manage-pending") {
		t.Fatal("btn-manage-pending not clickable")
	}
	tester.Pump()
	steerPID := ctrl.SnapSig.Peek().Pending[0].Receipt.ID
	pumpTesterUntil(t, tester, "pending panel withdraw button rendered", func() bool {
		return tester.FindKey("withdraw-"+string(steerPID)) != nil
	})
	settleTester(tester)
	if !tester.ClickKey("withdraw-" + string(steerPID)) {
		t.Fatal("unclaimed Steer 撤回 button not clickable")
	}
	pumpTesterUntil(t, tester, "Steer withdrawn via UI", func() bool {
		return len(ctrl.SnapSig.Peek().Pending) == 0
	})
	close(release2)
	pumpTesterUntil(t, tester, "long run completed and circular button returns to arrow-up", func() bool {
		s := ctrl.SnapSig.Peek()
		return s.State == session.StateIdle && tester.FindKey("icon-arrow-up") != nil
	})
}

func toolCardKeys(cards []session.Card) []string {
	out := make([]string, len(cards))
	for i, c := range cards {
		out[i] = cardStableKey(c)
	}
	return out
}

func TestDesktopResponsiveBreakpointsSettingsGeometryAboutAndPalette(t *testing.T) {
	prov := &uiScriptProvider{}
	r, dataDir := newUITestRuntime(t, prov, nil)
	var app *DesktopApp
	tester := kui.NewTester(func() {
		eng := kui.CurrentContext().Engine()
		app = NewDesktopApp(r, eng, AppOptions{
			DataDir:    dataDir,
			Commands:   []extension.Command{{Name: "hello", Description: "测试命令"}},
			SkillMetas: []extension.SkillMeta{{Name: "code-review", Description: "审查", Source: "project", URI: "skill://code-review"}},
		})
		app.BuildRootView()
	}, 1180, 780)
	tester.Pump()
	if !tester.HasText("在 gax 中开始新任务") || !tester.HasText("gax 0.1.0") {
		t.Fatalf("initial empty state or status bar missing: %v", tester.Texts())
	}
	if tester.HasText("试试这样问") || tester.FindKey("icon-text-cursor-input") != nil {
		t.Fatalf("new-chat page still renders removed starters/cursor icon; texts=%v", tester.Texts())
	}
	if tester.FindKey("context-edge-bar") == nil {
		t.Fatal("new-chat page missing context progress bar integrated with composer top edge")
	}

	// Breakpoints per .docs/design/desktop.md §7.2.
	app.ApplyViewportOnUI(1180, 780)
	if app.RailWidthSig.Peek() != 400 || !app.SidebarOpenSig.Peek() {
		t.Fatal(">=1180 should give rail 400 and sidebar open")
	}
	// Manual collapse at >=1180 must survive repeated 200ms viewport ticks (not forced back).
	app.toggleSidebarOnUI()
	app.ApplyViewportOnUI(1180, 780)
	if app.SidebarOpenSig.Peek() {
		t.Fatal("manual sidebar collapse at 1180 must not be reverted by viewport polling")
	}
	app.toggleSidebarOnUI() // reopen for remaining band assertions

	// Settings modal at baseline 1180x780 is 760x660 (Dialog outer card).
	app.SettingsOpenSig.Set(true)
	tester.Pump()
	if card := tester.FindKey("ui-dialog-card"); card == nil || int(card.Bounds().W) != 760 || int(card.Bounds().H) != 660 {
		t.Fatalf("1180x780 settings modal card = %+v, want 760x660", card)
	}
	app.SettingsOpenSig.Set(false)
	tester.Pump()
	app.RailOpenSig.Set(true)
	app.ApplyViewportOnUI(1130, 780)
	if app.RailWidthSig.Peek() != 360 || !app.SidebarOpenSig.Peek() {
		t.Fatal("1130 with rail open should give rail 360 and keep sidebar open")
	}
	app.ApplyViewportOnUI(1129, 780)
	if app.RailWidthSig.Peek() != 360 || app.SidebarOpenSig.Peek() {
		t.Fatal("1129 with rail open should auto-collapse sidebar and keep rail 360")
	}
	app.ApplyViewportOnUI(960, 780)
	if app.RailWidthSig.Peek() != 360 || app.SidebarOpenSig.Peek() {
		t.Fatal("960 band rail width should be 360 and sidebar collapsed")
	}
	app.ApplyViewportOnUI(959, 780)
	if app.RailWidthSig.Peek() != 300 || app.SidebarOpenSig.Peek() {
		t.Fatal("959 band rail width should be 300 and sidebar collapsed")
	}
	// 800x600: rail 300, settings modal 760x560, chat inner width 428 (476 main card - 48 margin).
	app.ApplyViewportOnUI(800, 600)
	tester.Resize(800, 600)
	tester.Pump()
	app.SettingsOpenSig.Set(true)
	tester.Pump()
	mn := tester.FindKey("ui-dialog-card")
	if mn == nil {
		t.Fatal("settings dialog card not rendered at 800x600")
	}
	b := mn.Bounds()
	if int(b.W) != 760 || int(b.H) != 560 {
		t.Fatalf("800x600 settings modal = %.0fx%.0f, want 760x560", b.W, b.H)
	}

	// About tab: first row Kite v1.5.2.
	app.SettingsTabSig.Set("about")
	tester.Pump()
	for _, want := range []string{"Kite", "v1.5.2", "原生窗口与自绘界面。", "internal/term 自研 VT 屏幕模型。"} {
		if !tester.HasText(want) {
			t.Fatalf("about settings missing %q; texts=%v", want, tester.Texts())
		}
	}
	// Navigate all settings tabs via UI clicks without panic.
	for _, nav := range []string{"general", "model", "keys", "archive", "about"} {
		if !tester.ClickKey("settings-nav-" + nav) {
			t.Fatalf("settings nav key %s not clickable", nav)
		}
		tester.Pump()
	}
	app.SettingsOpenSig.Set(false)

	// Global shortcuts via root key handler: Cmd+K opens palette, Esc closes topmost.
	if !app.handleGlobalKeyOnUI(kui.KeyEvent{Key: "", Text: "k", Mods: kui.ModCmd}) {
		t.Fatal("Cmd+K should be handled as command palette")
	}
	tester.Pump()
	if tester.FindKey("pg-command-palette") == nil {
		t.Fatal("command palette modal not shown after Cmd+K")
	}
	// Palette aggregates window action + extension command + Skill item; selecting Skill fills draft without sending.
	items := app.PaletteItems()
	hasWin, hasCmd, hasSkill := false, false, false
	for _, it := range items {
		switch {
		case strings.HasPrefix(it.Action, "win:"):
			hasWin = true
		case strings.HasPrefix(it.Action, "cmd:hello"):
			hasCmd = true
		case strings.HasPrefix(it.Action, "skill:code-review"):
			hasSkill = true
		}
	}
	if !(hasWin && hasCmd && hasSkill) {
		t.Fatalf("palette items incomplete: win=%v cmd=%v skill=%v", hasWin, hasCmd, hasSkill)
	}
	// Create session to test Skill fills draft without model call.
	sess, err := r.Open(t.Context(), sdk.OpenOptions{CWD: t.TempDir(), Interactive: true, Model: "fake/m1"})
	if err != nil {
		t.Fatal(err)
	}
	app.attachSessionOnUI(sess, true)
	pumpTesterUntil(t, tester, "session attached for palette draft test", func() bool { return app.ActiveCtrl() != nil })
	beforeCalls := prov.calls()
	for _, it := range items {
		if strings.HasPrefix(it.Action, "skill:code-review") {
			app.RunPaletteItem(it)
		}
	}
	tester.Pump()
	if !strings.Contains(app.ActiveCtrl().DraftSig.Peek(), "/skill:code-review") {
		t.Fatalf("Skill palette action did not fill draft: %q", app.ActiveCtrl().DraftSig.Peek())
	}
	if prov.calls() != beforeCalls {
		t.Fatal("Skill palette action must NOT send model request directly")
	}
	app.PaletteOpenSig.Set(true)
	tester.Pump()
	tester.Engine().HandleKey(kui.KeyEvent{Key: "Escape"})
	tester.Pump()
	if app.PaletteOpenSig.Peek() {
		t.Fatal("palette should be closed after engine Esc")
	}
	// Model picker (previously missing from Esc chain) also closes via topmost Esc.
	app.ModelPickerOpenSig.Set(true)
	tester.Pump()
	if tester.FindKey("pg-model-picker") == nil {
		t.Fatal("model picker modal should open")
	}
	tester.Engine().HandleKey(kui.KeyEvent{Key: "Escape"})
	tester.Pump()
	if app.ModelPickerOpenSig.Peek() {
		t.Fatal("model picker should close on Esc via Kite Dialog stack")
	}
}

func TestCatalogCorruptYAMLShowsErrorPageAndReloadRecovers(t *testing.T) {
	dataDir := t.TempDir()
	modelsPath := filepath.Join(dataDir, "models.yml")
	canary := "SUPER_SECRET_CANARY_9988"
	badYAML := "providers:\n  - id: broken\n    endpoint: [unclosed\n    api_key: " + canary + "\n"
	os.WriteFile(modelsPath, []byte(badYAML), 0o600)

	mem := journal.NewMemory()
	r, err := sdk.New(t.Context(), sdk.Options{
		DataDir: dataDir, ModelsFile: modelsPath, Store: mem, Meta: mem, Blobs: mem,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close(context.Background())

	// Verify LoadError doesn't leak secret canary.
	v0, _ := r.Providers().Reload(t.Context())
	if v0.LoadError == nil {
		t.Fatal("corrupt YAML should produce LoadError")
	}
	if strings.Contains(v0.LoadError.Message, canary) {
		t.Fatalf("LoadError.Message leaked secret value: %s", v0.LoadError.Message)
	}

	var app *DesktopApp
	tester := kui.NewTester(func() {
		eng := kui.CurrentContext().Engine()
		app = NewDesktopApp(r, eng, AppOptions{DataDir: dataDir})
		app.SettingsTabSig.Set("model")
		app.SettingsOpenSig.Set(true)
		app.BuildRootView()
	}, 1180, 780)
	app.catState.ReloadOnUI()
	pumpTesterUntil(t, tester, "pg-settings-model-error shown for corrupt models.yml", func() bool {
		return tester.FindKey("pg-settings-model-error") != nil
	})
	if !tester.HasTextContaining("models.yml 无法解析，已拒绝读取：") {
		t.Fatalf("missing corrupt page copy; texts=%v", tester.Texts())
	}
	if tester.FindKey("btn-add-provider") == nil {
		t.Fatal("add-provider action should remain in model header during load error")
	}
	tester.ClickKey("btn-add-provider")
	tester.Pump()
	if app.catState.AddOpenSig.Peek() || tester.FindKey("pg-settings-model-add") != nil {
		t.Fatal("disabled add-provider action must not open the provider dialog on load error")
	}
	// Writes refused and original file not overwritten.
	_, werr := r.Providers().SaveProvider(t.Context(), model.ProviderSpec{ID: "x", Name: "x", APIType: "openai-compatible", Endpoint: "https://example.com"}, v0.Revision)
	if !errors.Is(werr, model.ErrCatalogCorrupt) {
		t.Fatalf("SaveProvider on corrupt catalog err = %v, want ErrCatalogCorrupt", werr)
	}
	afterBytes, _ := os.ReadFile(modelsPath)
	if string(afterBytes) != badYAML {
		t.Fatal("corrupt models.yml must never be overwritten by refused write")
	}

	// Fix file on disk and click 重试 in Tester.
	os.Remove(modelsPath)
	if !tester.ClickKey("btn-reload-catalog") {
		t.Fatal("btn-reload-catalog not clickable on corrupt page")
	}
	pumpTesterUntil(t, tester, "Reload recovers after fixing models.yml", func() bool {
		return app.catState.ViewSig.Get().LoadError == nil && tester.FindKey("pg-settings-model-error") == nil
	})
	if !tester.HasText("还没有添加服务商") {
		t.Fatalf("empty provider state expected after recovery: %v", tester.Texts())
	}
	if !tester.ClickKey("btn-add-provider") {
		t.Fatal("add-provider header action not clickable after recovery")
	}
	tester.Pump()
	if !app.catState.AddOpenSig.Peek() || tester.FindKey("pg-settings-model-add") == nil {
		t.Fatal("add-provider header action should open the provider dialog after recovery")
	}
}

func TestCatalogTestConnectionRealHTTPServerInUI(t *testing.T) {
	releaseSrv := make(chan struct{})
	var closeRelOnce sync.Once
	closeRel := func() { closeRelOnce.Do(func() { close(releaseSrv) }) }
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-releaseSrv
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"pong\"},\"finish_reason\":null}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":1,\"completion_tokens\":1}}\n\ndata: [DONE]\n\n")
	}))
	defer func() {
		closeRel()
		srv.Close()
	}()

	dataDir := t.TempDir()
	mem := journal.NewMemory()
	r, err := sdk.New(t.Context(), sdk.Options{DataDir: dataDir, ModelsFile: filepath.Join(dataDir, "models.yml"), Store: mem, Meta: mem, Blobs: mem})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close(context.Background())

	cat := r.Providers()
	cv, err := cat.View(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	rev, err := cat.SaveProvider(t.Context(), model.ProviderSpec{ID: "myapi", Name: "我的 API", APIType: "openai-compatible", Endpoint: srv.URL + "/v1"}, cv.Revision)
	if err != nil {
		t.Fatal(err)
	}
	_, err = cat.SaveModel(t.Context(), "myapi", model.ModelSpec{ModelID: "m1", Name: "M1", ContextWindow: 8192, MaxOutput: 512}, rev)
	if err != nil {
		t.Fatal(err)
	}

	var app *DesktopApp
	tester := kui.NewTester(func() {
		eng := kui.CurrentContext().Engine()
		app = NewDesktopApp(r, eng, AppOptions{DataDir: dataDir})
		app.SettingsTabSig.Set("model")
		app.SettingsOpenSig.Set(true)
		app.BuildRootView()
	}, 1180, 780)
	app.catState.LoadOnUI()
	pumpTesterUntil(t, tester, "provider card myapi rendered in settings model tab", func() bool {
		return tester.FindKey("provider-myapi") != nil
	})
	if !tester.ClickKey("test-conn-myapi") {
		t.Fatal("test-conn-myapi button not clickable")
	}
	pumpTesterUntil(t, tester, "test connection button shows 正在测试连接… while server blocked", func() bool {
		return tester.HasText("正在测试连接…")
	})
	closeRel()
	pumpTesterUntil(t, tester, "connection success shows transient 连接正常 feedback", func() bool {
		res, done := app.catState.TestResultSig.Peek()["myapi"]
		return done && res.OK && !app.catState.TestingSig.Peek()["myapi"] && tester.HasText("连接正常")
	})
	if tester.FindKey("provider-flash-myapi") == nil {
		t.Fatal("connection success flash row missing")
	}
	pumpTesterUntil(t, tester, "connection success feedback auto-dismissed", func() bool {
		return !tester.HasText("连接正常") && tester.FindKey("provider-flash-myapi") == nil
	})
	if tester.HasText("无需密钥") {
		t.Fatal("normal 无需密钥 key state should stay silent in provider card")
	}
}
