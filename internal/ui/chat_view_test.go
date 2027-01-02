package ui

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amu/gax/sdk"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
	"github.com/amu/gax/sdk/session"
	"github.com/amu/gax/sdk/tool"
	kui "github.com/amuluze/kite/ui"
)

type chatViewTestEnv struct {
	r      sdk.Runtime
	sess   session.Session
	app    *DesktopApp
	ctrl   *SessionController
	tester *kui.Tester
	cwd    string
}

func newChatViewTestEnv(t *testing.T, prov model.Provider, tools []tool.Registration) *chatViewTestEnv {
	t.Helper()
	r, dataDir := newUITestRuntime(t, prov, tools)
	cwd := t.TempDir()
	sess, err := r.Open(t.Context(), sdk.OpenOptions{CWD: cwd, Interactive: true, Model: "fake/m1"})
	if err != nil {
		t.Fatal(err)
	}

	var app *DesktopApp
	tester := kui.NewTester(func() {
		eng := kui.CurrentContext().Engine()
		app = NewDesktopApp(r, eng, AppOptions{DataDir: dataDir})
		app.attachSessionOnUI(sess, true)
		app.BuildRootView()
	}, 1180, 780)
	ctrl := app.ActiveCtrl()
	pumpTesterUntil(t, tester, "chat test session baseline", func() bool {
		return ctrl != nil && ctrl.SnapSig.Peek().Stamp.At.Instance != ""
	})
	return &chatViewTestEnv{r: r, sess: sess, app: app, ctrl: ctrl, tester: tester, cwd: cwd}
}

func (e *chatViewTestEnv) applyApprovalMode(t *testing.T, mode session.ApprovalMode) {
	t.Helper()
	if _, err := e.sess.Config().SetApprovalMode(context.Background(), mode); err != nil {
		t.Fatal(err)
	}
	e.ctrl.RetryLoadOnUI()
	pumpTesterUntil(t, e.tester, "approval mode applied", func() bool {
		return e.ctrl.SnapSig.Peek().ApprovalMode == mode
	})
}

func countVerificationEntries(hist []session.HistoryItem) int {
	n := 0
	for _, h := range hist {
		if h.Verification != nil {
			n++
		}
	}
	return n
}

func TestContextBarAndChatColumnGeometry(t *testing.T) {
	env := newChatViewTestEnv(t, &uiScriptProvider{}, nil)
	ctrl, app, tst := env.ctrl, env.app, env.tester

	// Baseline 1180: sidebar open (264), rail closed -> chat column width 840.
	if got := chatContentWidth(app); got != 840 {
		t.Fatalf("expected chatContentWidth 840 at 1180 baseline, got %.1f", got)
	}
	if cc := tst.FindKey("chat-column"); cc == nil {
		t.Fatal("chat-column missing")
	} else if w := cc.Bounds().W; math.Abs(w-840) > 1.5 {
		t.Fatalf("expected chat-column width 840, got %.1f", w)
	}

	// Unknown context: integrated top-edge track remains, no fill and no label dash.
	s := ctrl.SnapSig.Peek()
	s.Context = session.ContextUsage{}
	ctrl.SnapSig.Set(s)
	tst.Pump()
	if tst.FindKey("ctx-fill") != nil {
		t.Fatal("ctx-fill must not render when context is unknown")
	}
	track := tst.FindKey("ctx-track")
	if track == nil {
		t.Fatal("context progress track missing for unknown context")
	}
	card := tst.FindKey("composer-card")
	if card == nil {
		t.Fatal("composer-card missing")
	}
	if math.Abs(track.Bounds().Y-card.Bounds().Y) > 0.5 {
		t.Fatalf("context progress track y = %.1f, want top edge of composer card y = %.1f", track.Bounds().Y, card.Bounds().Y)
	}
	expectedTrackW := card.Bounds().W - 2*RadiusSurface
	if math.Abs(track.Bounds().W-expectedTrackW) > 1.0 {
		t.Fatalf("context progress track width = %.1f, want ≈ %.1f", track.Bounds().W, expectedTrackW)
	}
	if tst.HasText("—") {
		t.Fatalf("integrated context bar must not render placeholder label; texts=%v", tst.Texts())
	}

	// Known 8% context: fill exists with width ≈ 8% of the full top-edge track.
	s = ctrl.SnapSig.Peek()
	s.Context = session.ContextUsage{Known: true, WindowTokens: 100000, InputTokens: 8000}
	ctrl.SnapSig.Set(s)
	tst.Pump()
	fill := tst.FindKey("ctx-fill")
	if fill == nil {
		t.Fatal("ctx-fill missing for 8% known context")
	}
	expectedFill := math.Round((840.0 - 2*RadiusSurface) * 8.0 / 100.0)
	gotW := fill.Bounds().W
	if math.Abs(gotW-expectedFill) > 1.5 || gotW <= 0 || gotW >= 100 {
		t.Fatalf("ctx-fill width = %.1f, want ≈ %.1f", gotW, expectedFill)
	}
	if tst.HasText("8%") {
		t.Fatalf("composer context bar must not render inline percentage label; texts=%v", tst.Texts())
	}
	ctrl.ShowContextPopSig.Set(true)
	tst.Pump()
	if !tst.HasText("上下文 8% 已用") {
		t.Fatalf("expected context popover percentage, texts=%v", tst.Texts())
	}
	ctrl.ShowContextPopSig.Set(false)
	tst.Pump()

	// Known 0%: no fill node.
	s = ctrl.SnapSig.Peek()
	s.Context = session.ContextUsage{Known: true, WindowTokens: 100000, InputTokens: 0}
	ctrl.SnapSig.Set(s)
	tst.Pump()
	if tst.FindKey("ctx-fill") != nil {
		t.Fatal("ctx-fill must not render for 0% context")
	}

	// Rail 400 open at 1180 -> chat width 444 (formula: 492 main - 48).
	app.RailOpenSig.Set(true)
	app.RailWidthSig.Set(400)
	tst.Pump()
	if got := chatContentWidth(app); math.Abs(got-444) > 0.01 {
		t.Fatalf("expected chatContentWidth 444 with rail 400, got %.1f", got)
	}
	if cc := tst.FindKey("chat-column"); cc == nil || math.Abs(cc.Bounds().W-444) > 1.5 {
		t.Fatalf("expected chat-column width ≈444 with rail open, node=%v", cc)
	}

	// 800×600 rail 300 sidebar closed -> chat width 428.
	app.ViewportWSig.Set(800)
	app.SidebarOpenSig.Set(false)
	app.RailWidthSig.Set(300)
	tst.Pump()
	if got := chatContentWidth(app); math.Abs(got-428) > 0.01 {
		t.Fatalf("expected chatContentWidth 428 at 800 rail 300, got %.1f", got)
	}
	if cc := tst.FindKey("chat-column"); cc == nil || math.Abs(cc.Bounds().W-428) > 1.5 {
		t.Fatalf("expected chat-column width ≈428 at 800 rail 300, node=%v", cc)
	}
}

func TestChatInterleavedTimelineAndBubbleLayout(t *testing.T) {
	prov := &uiScriptProvider{}
	// First model reply mixes assistant text + tool call in the same message.
	prov.push(func(ctx context.Context, req model.Request, emit func(model.Delta) error) (model.Final, error) {
		return model.Final{
			Assistant: message.Message{Role: "assistant", Parts: []message.Part{
				message.Text("先查看目标文件内容，然后再决定如何修改。"),
				message.Call{ID: "chat-read-1", Name: "read", Arguments: `{"path":"note.txt"}`},
			}},
			Stop: model.StopToolCalls, Attempts: 1,
		}, nil
	})
	prov.push(func(ctx context.Context, req model.Request, emit func(model.Delta) error) (model.Final, error) {
		return uiTextFinal("最终答复：已完成读取并核对文件内容。"), nil
	})

	env := newChatViewTestEnv(t, prov, nil)
	env.applyApprovalMode(t, session.ApprovalWrite)
	if err := os.WriteFile(filepath.Join(env.cwd, "note.txt"), []byte("hello world"), 0o644); err != nil {
		t.Fatal(err)
	}

	longUser := ""
	for i := 0; i < 30; i++ {
		longUser += "请帮我检查这个工作区里的文件并说明问题所在，"
	}
	env.ctrl.OnDraftEdited(longUser)
	env.tester.Pump()
	if !env.tester.ClickKey("btn-primary-send") {
		t.Fatal("btn-primary-send not clickable")
	}
	pumpTesterUntil(t, env.tester, "interleaved run completed", func() bool {
		s := env.ctrl.SnapSig.Peek()
		return s.State == session.StateIdle && s.LastRun != nil && s.LastRun.Outcome == session.RunCompleted &&
			env.tester.FindKey("tool-card-chat-read-1") != nil
	})

	// History refresh runs asynchronously after run completion; pump until all four
	// entries are present in the synced branch history (never assert on a partial page).
	pumpTesterUntil(t, env.tester, "history synced with user + assistant + tool entries", func() bool {
		u, a1, tl, a2 := findTimelineIndices(orderedTimelineItems(env.ctrl.HistSig.Peek(), env.ctrl.CardsSig.Peek()))
		return u >= 0 && u < a1 && a1 < tl && tl < a2
	})

	items := orderedTimelineItems(env.ctrl.HistSig.Peek(), env.ctrl.CardsSig.Peek())
	userIdx, a1Idx, toolIdx, a2Idx := findTimelineIndices(items)
	if !(userIdx >= 0 && userIdx < a1Idx && a1Idx < toolIdx && toolIdx < a2Idx) {
		t.Fatalf("unexpected interleaved order: user=%d a1=%d tool=%d a2=%d items=%+v", userIdx, a1Idx, toolIdx, a2Idx, items)
	}

	env.tester.Pump()
	cc := env.tester.FindKey("chat-column")
	bubble := env.tester.FindKey("user-bubble-" + items[userIdx].Key)
	toolNode := env.tester.FindKey("tool-card-chat-read-1")
	a1Node := env.tester.FindKey("chat-text-" + items[a1Idx].Key)
	a2Node := env.tester.FindKey("chat-text-" + items[a2Idx].Key)
	if cc == nil || bubble == nil || toolNode == nil || a1Node == nil || a2Node == nil {
		t.Fatalf("missing layout nodes: cc=%v bubble=%v tool=%v a1=%v a2=%v", cc != nil, bubble != nil, toolNode != nil, a1Node != nil, a2Node != nil)
	}

	cw := cc.Bounds().W
	bb := bubble.Bounds()
	if bb.W > cw*0.8+1.5 || bb.W < cw*0.5 {
		t.Fatalf("bubble width %.1f outside expected <=80%% (=%.1f) of chat width %.1f", bb.W, cw*0.8, cw)
	}
	bRight, chatRight := bb.X+bb.W, cc.Bounds().X+cw
	if math.Abs(bRight-chatRight) > 2.0 {
		t.Fatalf("user bubble not right-aligned: bubble right=%.1f chat right=%.1f", bRight, chatRight)
	}
	// Vertical chronological order: bubble < assistant1 < tool card < assistant2.
	by, y1, ty, y2 := bb.Y, a1Node.Bounds().Y, toolNode.Bounds().Y, a2Node.Bounds().Y
	if !(by < y1 && y1 < ty && ty < y2) {
		t.Fatalf("expected chronological Y order bubble<a1<tool<a2, got %.1f, %.1f, %.1f, %.1f", by, y1, ty, y2)
	}
}

type chatFlakyTool struct{}

func (chatFlakyTool) Execute(ctx context.Context, inv tool.Invocation, progress func(tool.Progress) error) (message.Result, error) {
	_ = progress(tool.Progress{SideEffectStarted: true, Summary: "partial write"})
	return message.Result{}, errors.New("simulated write failure with unknown result")
}

func TestVerificationTwoStepRecordsOnlyOnSaveK39(t *testing.T) {
	prov := &uiScriptProvider{}
	flakyReg := tool.Registration{
		Name: "chat_flaky_write", Version: "1", Description: "chat unknown write",
		Schema: `{"type":"object","properties":{}}`,
		Effect: tool.Write,
		New:    func(message.SessionID) (tool.Tool, error) { return chatFlakyTool{}, nil },
	}
	env := newChatViewTestEnv(t, prov, []tool.Registration{flakyReg})
	ctrl, tst := env.ctrl, env.tester

	if tst.HasTextContaining("工程操作未启用") || tst.FindKey("btn-open-enable-workspace") != nil {
		t.Fatalf("workspace authorization banner must not render; texts=%v", tst.Texts())
	}
	if _, err := env.sess.Config().SetApprovalMode(context.Background(), session.ApprovalWrite); err != nil {
		t.Fatal(err)
	}
	ctrl.RetryLoadOnUI()
	pumpTesterUntil(t, tst, "approval mode write applied", func() bool { return ctrl.SnapSig.Peek().ApprovalMode == session.ApprovalWrite })

	prov.push(func(ctx context.Context, req model.Request, emit func(model.Delta) error) (model.Final, error) {
		return uiToolFinal(message.Call{ID: "call-unk-1", Name: "chat_flaky_write", Arguments: `{}`}), nil
	})
	prov.push(func(ctx context.Context, req model.Request, emit func(model.Delta) error) (model.Final, error) {
		return uiTextFinal("工具结果未知，等待人工核实"), nil
	})

	ctrl.OnDraftEdited("尝试写入文件")
	tst.Pump()
	if !tst.ClickKey("btn-primary-send") {
		t.Fatal("btn-primary-send not clickable")
	}
	pumpTesterUntil(t, tst, "pg-tool-unknown card rendered", func() bool { return tst.FindKey("pg-tool-unknown") != nil })
	if !tst.HasText("单个工具结果待核实，不阻塞会话；记录后不会自动重试。") {
		t.Fatalf("non-blocking unknown hold notice missing; texts=%v", tst.Texts())
	}

	scrollBottom := func() {
		if ms := tst.FindKey("messages-scroll"); ms != nil {
			ms.ScrollToBottom()
		}
		tst.Pump()
	}
	scrollBottom()

	beforeVerif := countVerificationEntries(ctrl.HistSig.Peek())
	ctrl.VerificationNoteSig.Set("人工核对文件已写入")
	tst.Pump()

	// Scroll + click may race content expansion under full-suite load; retry until choice lands.
	pumpTesterUntil(t, tst, "choice click applied to verification signal", func() bool {
		if ctrl.VerifChoiceSig.Peek() == "applied" && ctrl.VerifChoiceKeySig.Peek() == "call-unk-1" {
			return true
		}
		scrollBottom()
		if !tst.ClickKey("verify-applied-call-unk-1") {
			return false
		}
		tst.Pump()
		return ctrl.VerifChoiceSig.Peek() == "applied" && ctrl.VerifChoiceKeySig.Peek() == "call-unk-1"
	})
	if got := ctrl.VerifChoiceSig.Peek(); got != "applied" || ctrl.VerifChoiceKeySig.Peek() != "call-unk-1" {
		t.Fatalf("choice click must only set choice signals, got choice=%q key=%q", got, ctrl.VerifChoiceKeySig.Peek())
	}
	if after := countVerificationEntries(ctrl.HistSig.Peek()); after != beforeVerif {
		t.Fatalf("choice click must NOT persist verification before save; before=%d after=%d", beforeVerif, after)
	}

	scrollBottom()
	if !tst.ClickKey("btn-save-verification-call-unk-1") {
		t.Fatal("btn-save-verification-call-unk-1 not clickable")
	}
	pumpTesterUntil(t, tst, "verification saved after explicit save click", func() bool {
		for _, h := range ctrl.HistSig.Peek() {
			if h.Verification != nil && h.Verification.Conclusion == "applied" {
				return true
			}
		}
		return false
	})

	foundOriginalUnknown := false
	for _, h := range ctrl.HistSig.Peek() {
		if h.Message != nil {
			for _, p := range h.Message.Parts {
				if res, ok := p.(message.Result); ok && string(res.For) == "call-unk-1" && res.Status == message.ResultUnknown {
					foundOriginalUnknown = true
				}
			}
		}
	}
	if !foundOriginalUnknown {
		t.Fatal("original unknown Result status must remain unknown after private verification")
	}
}

func TestComposerPrimaryCircleIconStates(t *testing.T) {
	prov := &uiScriptProvider{}
	started := make(chan struct{})
	prov.push(func(ctx context.Context, req model.Request, emit func(model.Delta) error) (model.Final, error) {
		close(started)
		<-ctx.Done()
		return model.Final{}, ctx.Err()
	})

	env := newChatViewTestEnv(t, prov, nil)
	env.applyApprovalMode(t, session.ApprovalWrite)
	ctrl, tst := env.ctrl, env.tester

	send := tst.FindKey("btn-primary-send")
	if send == nil {
		t.Fatal("btn-primary-send missing at idle")
	}
	if b := send.Bounds(); math.Abs(b.W-30) > 0.5 || math.Abs(b.H-30) > 0.5 {
		t.Fatalf("idle primary button bounds = %.1fx%.1f, want 30x30", b.W, b.H)
	}
	if tst.FindKey("icon-arrow-up") == nil {
		t.Fatal("idle circular button must render icon-arrow-up")
	}
	if tst.FindKey("icon-square") != nil {
		t.Fatal("idle circular button must not render icon-square")
	}

	ctrl.OnDraftEdited("开始一个长任务")
	tst.Pump()
	if !tst.ClickKey("btn-primary-send") {
		t.Fatal("btn-primary-send not clickable")
	}
	pumpTesterUntil(t, tst, "running shows square stop icon", func() bool {
		return ctrl.SnapSig.Peek().State == session.StateRunning && tst.FindKey("icon-square") != nil && tst.FindKey("icon-arrow-up") == nil
	})
	<-started
	if b := tst.FindKey("btn-primary-send").Bounds(); math.Abs(b.W-30) > 0.5 || math.Abs(b.H-30) > 0.5 {
		t.Fatalf("running primary button bounds = %.1fx%.1f, want 30x30", b.W, b.H)
	}

	// Stop via circular button -> back to idle arrow-up.
	if !tst.ClickKey("btn-primary-send") {
		t.Fatal("running primary stop button not clickable")
	}
	pumpTesterUntil(t, tst, "stopped returns to idle arrow-up", func() bool {
		s := ctrl.SnapSig.Peek()
		return s.State == session.StateIdle && s.LastRun != nil && tst.FindKey("icon-arrow-up") != nil
	})
}

func TestComposerEnterSendsShiftEnterInsertsNewline(t *testing.T) {
	prov := &uiScriptProvider{}
	env := newChatViewTestEnv(t, prov, nil)
	ctrl, tst := env.ctrl, env.tester
	prov.push(func(ctx context.Context, req model.Request, emit func(model.Delta) error) (model.Final, error) {
		return uiTextFinal("已收到"), nil
	})
	ctrl.OnDraftEdited("第一行")
	tst.Pump()
	if !tst.ClickKey("composer-input") {
		t.Fatal("composer-input not clickable to focus")
	}
	if got := tst.FocusedKey(); got != "composer-input" {
		t.Fatalf("composer-input focus = %q", got)
	}
	tst.Engine().HandleKey(kui.KeyEvent{Key: "Enter", Mods: kui.ModShift})
	tst.Pump()
	if got := ctrl.DraftSig.Peek(); got != "第一行\n" {
		t.Fatalf("Shift+Enter draft = %q, want newline inserted", got)
	}
	if histHasText(ctrl, "第一行") || ctrl.SnapSig.Peek().State == session.StateRunning {
		t.Fatal("Shift+Enter must not submit the draft")
	}
	tst.Engine().HandleKey(kui.KeyEvent{Key: "Enter"})
	pumpTesterUntil(t, tst, "plain Enter submits and completes", func() bool {
		s := ctrl.SnapSig.Peek()
		return s.State == session.StateIdle && s.LastRun != nil && s.LastRun.Outcome == session.RunCompleted &&
			histHasText(ctrl, "第一行")
	})
}

func TestGeneralSettingsDefaultsFourteenPxAndStatusBarOff(t *testing.T) {
	r, dataDir := newUITestRuntime(t, &uiScriptProvider{}, nil)
	var app *DesktopApp
	tester := kui.NewTester(func() {
		eng := kui.CurrentContext().Engine()
		app = NewDesktopApp(r, eng, AppOptions{DataDir: dataDir})
		app.BuildRootView()
	}, 1180, 780)
	tester.Pump()
	if got := app.FontScalePctSig.Peek(); got != 108 || fontPxForPct(got) != 14 {
		t.Fatalf("default font scale pct=%d (px=%d), want 108 / 14px", got, fontPxForPct(got))
	}
	if app.ShowStatusBarSig.Peek() || tester.HasText("gax 0.1.0") {
		t.Fatal("status bar must default to off")
	}
	app.SettingsOpenSig.Set(true)
	tester.Pump()
	if !tester.HasText("14px") {
		t.Fatalf("general settings font dropdown should show 14px: %v", tester.Texts())
	}
	if !tester.ClickKey("switch-status-bar") {
		t.Fatal("switch-status-bar not clickable")
	}
	tester.Pump()
	if !app.ShowStatusBarSig.Peek() {
		t.Fatal("toggle should turn status bar on")
	}
	app.SettingsOpenSig.Set(false)
	tester.Pump()
	if !tester.HasText("gax 0.1.0") {
		t.Fatal("enabled status bar should render version")
	}
}

func TestSubmitDraftNeedsNoTargetConfirmation(t *testing.T) {
	prov := &uiScriptProvider{}
	env := newChatViewTestEnv(t, prov, nil)
	ctrl, tst := env.ctrl, env.tester
	if tst.HasTextContaining("发送目标待确认") || tst.FindKey("btn-confirm-target") != nil {
		t.Fatalf("target confirmation banner must not render; texts=%v", tst.Texts())
	}
	prov.push(func(ctx context.Context, req model.Request, emit func(model.Delta) error) (model.Final, error) {
		return uiTextFinal("已回复"), nil
	})
	ctrl.OnDraftEdited("直接发送")
	ctrl.SubmitDraft(false)
	pumpTesterUntil(t, tst, "submit runs without target confirmation", func() bool {
		s := ctrl.SnapSig.Peek()
		return s.State == session.StateIdle && s.LastRun != nil && s.LastRun.Outcome == session.RunCompleted
	})
	if got := ctrl.ActionErrSig.Peek(); got != "" {
		t.Fatalf("unexpected action error: %q", got)
	}
	// The completed snapshot and the history event arrive on separate posts;
	// keep pumping until the transcript projection carries the submitted text.
	pumpTesterUntil(t, tst, "submitted text projected into history", func() bool {
		return histHasText(ctrl, "直接发送")
	})
}

func TestAutoSubmitAfterBaselineNeedsNoTargetConfirmation(t *testing.T) {
	prov := &uiScriptProvider{}
	env := newChatViewTestEnv(t, prov, nil)
	ctrl, tst := env.ctrl, env.tester
	if ctrl.SnapSig.Peek().Stamp.At.Instance == "" {
		t.Fatal("baseline snapshot missing")
	}
	prov.push(func(ctx context.Context, req model.Request, emit func(model.Delta) error) (model.Final, error) {
		return uiTextFinal("自动发送回复"), nil
	})
	ctrl.OnDraftEdited("待自动发送")
	ctrl.AutoSubmitWhenReadyOnUI(nil)
	pumpTesterUntil(t, tst, "auto submit runs without target confirmation", func() bool {
		s := ctrl.SnapSig.Peek()
		return s.State == session.StateIdle && s.LastRun != nil && s.LastRun.Outcome == session.RunCompleted
	})
	if got := ctrl.ActionErrSig.Peek(); got != "" {
		t.Fatalf("unexpected action error after auto-submit: %q", got)
	}
}

func TestComposerNewChatDraftBinding(t *testing.T) {
	prov := &uiScriptProvider{}
	r, dataDir := newUITestRuntime(t, prov, nil)

	var app *DesktopApp
	tester := kui.NewTester(func() {
		eng := kui.CurrentContext().Engine()
		app = NewDesktopApp(r, eng, AppOptions{DataDir: dataDir})
		app.BuildRootView()
	}, 1180, 780)
	tester.Pump()

	root := tester.FindKey("new-chat-composer")
	if root == nil {
		t.Fatal("expected buildNewChatComposer mounted on empty new-chat page (Key new-chat-composer)")
	}
	if root.Bounds().W <= 0 || root.Bounds().W > 840 {
		t.Fatalf("new-chat-composer root width = %.1f, want >0 and <=840", root.Bounds().W)
	}
	if tester.FindKey("composer-input") == nil || tester.FindKey("btn-primary-send") == nil {
		t.Fatal("new-chat composer must render composer-input and btn-primary-send")
	}
	if app.NewChatDraftSig.Peek() != "" && tester.FindKey("icon-arrow-up") == nil {
		t.Fatal("expected arrow-up icon on idle new-chat circle button")
	}
	if tester.FindKey("context-edge-bar") == nil || tester.FindKey("ctx-track") == nil {
		t.Fatal("new-chat composer must keep context progress bar integrated with card top edge")
	}
	if tester.FindKey("ctx-fill") != nil {
		t.Fatal("new-chat context progress bar must not render fill without session usage")
	}
	if tester.FindKey("btn-context-popover") != nil || tester.FindKey("icon-text-cursor-input") != nil {
		t.Fatal("new-chat composer must not render interactive context popover or leftmost cursor icon")
	}
	for _, starter := range []string{"试试这样问", "说明当前仓库的模块结构", "修复当前失败的测试", "检查没有测试覆盖的改动"} {
		if tester.HasText(starter) {
			t.Fatalf("new-chat starter %q should be removed; texts=%v", starter, tester.Texts())
		}
	}
	app.NewChatDraftSig.Set("说明当前仓库的模块结构")
	tester.Pump()
	// Draft is in bound TextArea signal and preserved until submit.
	if app.NewChatDraftSig.Peek() != "说明当前仓库的模块结构" {
		t.Fatalf("NewChatDraftSig binding broken: %q", app.NewChatDraftSig.Peek())
	}
}

func TestChatOrderedTimelinePure(t *testing.T) {
	hist := []session.HistoryItem{
		{ID: "u1", Type: "message", Source: "user", Message: &message.Message{Role: "user", Parts: []message.Part{message.Text("改一下文件")}}},
		{ID: "a1", Type: "message", Message: &message.Message{Role: "assistant", Parts: []message.Part{
			message.Text("先改"),
			message.Call{ID: "call-a", Name: "edit", Arguments: `{"path":"a.go"}`},
			message.Call{ID: "call-b", Name: "bash", Arguments: `{"command":"go test ./..."}`},
		}}},
	}
	cards := []session.Card{
		{Key: "call-b", Kind: "tool", Status: "ok", Preview: "bash"},
		{Key: "call-a", Kind: "tool", Status: "ok", Preview: "edit"},
		{Key: "call-extra", Kind: "tool", Status: "running", Preview: "grep"},
	}
	items := orderedTimelineItems(hist, cards)
	wantKinds := []string{"user", "assistant", "tool", "tool", "tool"}
	if len(items) != len(wantKinds) {
		t.Fatalf("len(items)=%d want %d: %+v", len(items), len(wantKinds), items)
	}
	for i, k := range wantKinds {
		if items[i].Kind != k {
			t.Fatalf("items[%d].Kind=%q want %q", i, items[i].Kind, k)
		}
	}
	// History order call-a then call-b preserved regardless of CardsSig slice order.
	if cardStableKey(items[2].Card) != "call-a" || cardStableKey(items[3].Card) != "call-b" || cardStableKey(items[4].Card) != "call-extra" {
		t.Fatalf("tool order mismatch: %s, %s, %s", cardStableKey(items[2].Card), cardStableKey(items[3].Card), cardStableKey(items[4].Card))
	}
	if items[2].Args != "a.go" || items[3].Args != "go test ./..." {
		t.Fatalf("expected tool args summaries, got %q and %q", items[2].Args, items[3].Args)
	}

	if got := toolIconName("read"); got != "file-search" {
		t.Fatalf("read icon = %s", got)
	}
	if got := toolIconName("grep"); got != "text-search" {
		t.Fatalf("grep icon = %s", got)
	}
	if add, del := diffLineCounts("--- a/x\n+++ b/x\n+added\n-removed\n context\n"); add != 1 || del != 1 {
		t.Fatalf("diffLineCounts = (%d,%d), want (1,1)", add, del)
	}
}

func findTimelineIndices(items []chatItem) (userIdx, a1Idx, toolIdx, a2Idx int) {
	userIdx, a1Idx, toolIdx, a2Idx = -1, -1, -1, -1
	for i, it := range items {
		switch {
		case it.Kind == "user" && userIdx < 0:
			userIdx = i
		case it.Kind == "assistant" && it.Text == "先查看目标文件内容，然后再决定如何修改。":
			a1Idx = i
		case it.Kind == "tool" && cardStableKey(it.Card) == "chat-read-1":
			toolIdx = i
		case it.Kind == "assistant" && it.Text == "最终答复：已完成读取并核对文件内容。":
			a2Idx = i
		}
	}
	return
}

func TestSessionMessagesScrollFollowsBottom(t *testing.T) {
	env := newChatViewTestEnv(t, &uiScriptProvider{}, nil)
	mkItems := func(from, to int) []session.HistoryItem {
		out := make([]session.HistoryItem, 0, to-from)
		for i := from; i < to; i++ {
			out = append(out, session.HistoryItem{
				ID:     message.EntryID("hist-" + itoa(i)),
				Type:   "message",
				OnPath: true,
				Message: &message.Message{Role: "assistant", Parts: []message.Part{
					message.Text("段落 " + itoa(i) + "\n第二行内容\n第三行内容"),
				}},
			})
		}
		return out
	}
	items := mkItems(0, 30)
	env.ctrl.HistSig.Set(items)
	env.tester.Pump()
	ms := env.tester.FindKey("messages-scroll")
	if ms == nil {
		t.Fatal("messages-scroll missing")
	}
	firstBottom := ms.ScrollOffset()
	if firstBottom <= 0 {
		t.Fatalf("messages-scroll must stick to newest content, offset=%v", firstBottom)
	}
	items = append(items, mkItems(30, 32)...)
	env.ctrl.HistSig.Set(items)
	env.tester.Pump()
	grown := ms.ScrollOffset()
	if grown <= firstBottom {
		t.Fatalf("sticky bottom did not advance on new content: %v -> %v", firstBottom, grown)
	}

	// User scrolls up: new content must not yank the viewport back to bottom.
	if !env.tester.ScrollKey("messages-scroll", -120) {
		t.Fatal("ScrollKey(messages-scroll) failed")
	}
	scrolledUp := ms.ScrollOffset()
	if scrolledUp >= grown {
		t.Fatalf("wheel up did not move viewport: %v", scrolledUp)
	}
	items = append(items, mkItems(32, 34)...)
	env.ctrl.HistSig.Set(items)
	env.tester.Pump()
	if got := ms.ScrollOffset(); got != scrolledUp {
		t.Fatalf("scroll position moved while follow disabled: %v -> %v", scrolledUp, got)
	}

	// Scrolling back to the bottom re-arms follow for subsequent content.
	env.tester.ScrollKey("messages-scroll", 4000)
	atBottom := ms.ScrollOffset()
	items = append(items, mkItems(34, 36)...)
	env.ctrl.HistSig.Set(items)
	env.tester.Pump()
	if got := ms.ScrollOffset(); got <= atBottom {
		t.Fatalf("follow was not re-armed after returning to bottom: %v -> %v", atBottom, got)
	}
}

func TestBackgroundCloseKeepsSessionReattachable(t *testing.T) {
	env := newChatViewTestEnv(t, &uiScriptProvider{}, nil)
	app, sid := env.app, env.ctrl.Session().ID()
	app.CloseTab(string(sid), true)
	env.tester.Pump()
	if _, ok := app.sessions[string(sid)]; !ok {
		t.Fatal("background close dropped the live session controller")
	}
	if app.ActiveIDSig.Peek() != "" {
		t.Fatalf("background close left active id = %q", app.ActiveIDSig.Peek())
	}
	for _, tab := range app.TabsSig.Peek() {
		if tab.ID == string(sid) {
			t.Fatal("background close left the title-bar tab mounted")
		}
	}
	handles := 0
	for _, h := range env.r.OpenSessions() {
		if h.ID() == sid {
			handles++
		}
	}
	if handles != 1 {
		t.Fatalf("background close must keep exactly one live handle, got %d", handles)
	}

	// Sidebar click path: activateTabOnUI re-adds the tab and reuses the handle.
	app.activateTabOnUI(string(sid))
	env.tester.Pump()
	if app.ActiveIDSig.Peek() != string(sid) || app.ActiveCtrl() != env.ctrl {
		t.Fatal("reattaching background session did not restore active controller")
	}
	foundTab := false
	for _, tab := range app.TabsSig.Peek() {
		if tab.ID == string(sid) {
			foundTab = true
		}
	}
	if !foundTab {
		t.Fatal("reattached background session tab missing from title bar")
	}
	handles = 0
	for _, h := range env.r.OpenSessions() {
		if h.ID() == sid {
			handles++
		}
	}
	if handles != 1 {
		t.Fatalf("reattach must not open a second handle, got %d", handles)
	}
	if env.tester.FindKey("session-view") == nil {
		t.Fatal("reattached session view not mounted")
	}
	app.CloseTab(string(sid), false)
}

func TestQueuedInputsRenderInTranscript(t *testing.T) {
	hist := []session.HistoryItem{{ID: "u1", InputID: "in-delivered", Type: "message", OnPath: true}}
	snap := session.Snapshot{Pending: []session.PendingInput{
		{Receipt: session.Receipt{ID: "p1", InputID: "in-delivered"}, Text: "已投递"},
		{Receipt: session.Receipt{ID: "p2", InputID: "in-2"}, Text: "调整方向二", Files: []message.Blob{{ID: "b1"}}},
		{Receipt: session.Receipt{ID: "p3", InputID: "in-3"}, Text: "调整方向三", Claimed: true},
	}}
	got := queuedTranscriptItems(hist, snap)
	if len(got) != 2 {
		t.Fatalf("delivered input must not render as queued: %+v", got)
	}
	if got[0].Key != "queued-p2" || got[0].Order != 1 || got[0].Files != 1 || got[0].Claimed {
		t.Fatalf("unexpected first queued item: %+v", got[0])
	}
	if got[1].Key != "queued-p3" || got[1].Order != 2 || !got[1].Claimed {
		t.Fatalf("unexpected second queued item: %+v", got[1])
	}

	env := newChatViewTestEnv(t, &uiScriptProvider{}, nil)
	env.ctrl.HistSig.Set(hist)
	s := env.ctrl.SnapSig.Peek()
	s.Pending = snap.Pending
	env.ctrl.SnapSig.Set(s)
	env.tester.Pump()
	if env.tester.FindKey("queued-bubble-queued-p2") == nil {
		t.Fatal("queued input bubble missing from transcript")
	}
	if env.tester.FindKey("queued-bubble-queued-p1") != nil {
		t.Fatal("delivered input must not render as queued")
	}
	if !env.tester.HasText("待投递 · 顺序 1") || !env.tester.HasText("正在投递") {
		t.Fatalf("queued status labels missing; texts=%v", env.tester.Texts())
	}
	if env.tester.FindKey("withdraw-queued-p2") == nil || env.tester.FindKey("withdraw-queued-p3") != nil {
		t.Fatal("withdraw must be offered only for unclaimed queued inputs")
	}

	// Delivery removes the pending record and appends the history entry.
	s.Pending = nil
	env.ctrl.SnapSig.Set(s)
	env.ctrl.HistSig.Set(append(env.ctrl.HistSig.Peek(), session.HistoryItem{
		ID: "u2", InputID: "in-2", Type: "message", OnPath: true,
		Message: &message.Message{Role: "user", Parts: []message.Part{message.Text("调整方向二")}},
	}))
	env.tester.Pump()
	if env.tester.FindKey("queued-bubble-queued-p2") != nil {
		t.Fatal("delivered input still rendered as queued")
	}
}

func TestReasoningBlockLabelFollowsAnswerStart(t *testing.T) {
	reasoning := session.StreamPreview{Run: "r1", Turn: 1, Attempt: 1, Block: 0, Kind: "reasoning", Text: "plan"}
	if !reasoningStillLive([]session.StreamPreview{reasoning}, reasoning) {
		t.Fatal("reasoning-only attempt must count as live thinking")
	}
	answer := session.StreamPreview{Run: "r1", Turn: 1, Attempt: 1, Block: 0, Kind: "text", Text: "answer"}
	if reasoningStillLive([]session.StreamPreview{reasoning, answer}, reasoning) {
		t.Fatal("reasoning must stop counting as live once answer text exists")
	}
	other := session.StreamPreview{Run: "r1", Turn: 2, Attempt: 1, Block: 0, Kind: "text", Text: "next turn"}
	if !reasoningStillLive([]session.StreamPreview{reasoning, other}, reasoning) {
		t.Fatal("answer text from another turn must not finish this reasoning block")
	}

	env := newChatViewTestEnv(t, &uiScriptProvider{}, nil)
	env.ctrl.StreamsSig.Set([]session.StreamPreview{reasoning})
	env.tester.Pump()
	if !env.tester.HasText("思考中…") {
		t.Fatalf("live reasoning label missing; texts=%v", env.tester.Texts())
	}
	env.ctrl.StreamsSig.Set([]session.StreamPreview{reasoning, answer})
	env.tester.Pump()
	if env.tester.HasText("思考中…") || !env.tester.HasText("思考过程") {
		t.Fatalf("finished reasoning label not switched; texts=%v", env.tester.Texts())
	}
}

func TestLiveReasoningStreamWrapsWithinChatColumn(t *testing.T) {
	env := newChatViewTestEnv(t, &uiScriptProvider{}, nil)
	defer env.ctrl.CloseOnUI()
	long := strings.Repeat("long reasoning output ", 60)
	sp := session.StreamPreview{Run: "r1", Turn: 1, Attempt: 1, Block: 0, Kind: "reasoning", Text: long}
	env.ctrl.StreamsSig.Set([]session.StreamPreview{sp})
	env.tester.Pump()
	col := env.tester.FindKey("chat-column")
	body := env.tester.FindKey("stream-reasoning-body-" + streamKey("r1", 1, 1, 0, "reasoning"))
	if col == nil || body == nil {
		t.Fatalf("live reasoning nodes missing: column=%v body=%v", col, body)
	}
	cb, bb := col.Bounds(), body.Bounds()
	if bb.X < cb.X-0.5 || bb.X+bb.W > cb.X+cb.W+0.5 {
		t.Fatalf("live reasoning overflows chat column: body=[%.1f..%.1f] column=[%.1f..%.1f]", bb.X, bb.X+bb.W, cb.X, cb.X+cb.W)
	}
	if bb.H < 2*18 {
		t.Fatalf("live reasoning did not wrap to multiple lines: height=%.1f", bb.H)
	}
}
func TestTimelineReasoningRowOrder(t *testing.T) {
	hist := []session.HistoryItem{
		{ID: "u1", Type: "message", Message: &message.Message{Role: "user", Parts: []message.Part{message.Text("问题")}}},
		{ID: "a1", Type: "message", Message: &message.Message{Role: "assistant", Parts: []message.Part{
			message.Text("答案"),
			message.Call{ID: "c1", Name: "read", Arguments: `{"path":"a"}`},
		}}},
	}
	cards := []session.Card{{Key: "c1", Kind: "tool", Status: "ok", Preview: "read"}}
	items := orderedTimelineItemsWithReasoning(hist, cards, map[message.EntryID]string{"a1": "思考", "u1": "不该出现"})

	pos := func(kind, meta string) int {
		for i, it := range items {
			if it.Kind == kind && (meta == "" || it.Meta == meta) {
				return i
			}
		}
		return -1
	}
	reasoning := 0
	for _, it := range items {
		if it.Kind == "reasoning" {
			reasoning++
			if it.Meta == "u1" {
				t.Fatal("user entry must never get a reasoning row")
			}
		}
	}
	if reasoning != 1 {
		t.Fatalf("expected exactly one reasoning row, got %d (%+v)", reasoning, items)
	}
	rIdx, aIdx, tIdx := pos("reasoning", "a1"), pos("assistant", ""), pos("tool", "")
	if rIdx < 0 || aIdx < 0 || tIdx < 0 {
		t.Fatalf("missing timeline rows: reasoning=%d assistant=%d tool=%d", rIdx, aIdx, tIdx)
	}
	if !(rIdx < aIdx && rIdx < tIdx) {
		t.Fatalf("reasoning row must precede its entry's text and tool card: %d/%d/%d", rIdx, aIdx, tIdx)
	}

	for _, it := range orderedTimelineItems(hist, cards) {
		if it.Kind == "reasoning" {
			t.Fatal("timeline without retained reasoning must not emit reasoning rows")
		}
	}
}

func TestRetainedReasoningRowCollapsible(t *testing.T) {
	env := newChatViewTestEnv(t, &uiScriptProvider{}, nil)
	env.ctrl.HistSig.Set([]session.HistoryItem{{ID: "a1", Type: "message", OnPath: true,
		Message: &message.Message{Role: "assistant", Parts: []message.Part{message.Text("最终答案")}}}})
	env.ctrl.ReasoningSig.Set(map[message.EntryID]string{"a1": "先读文件\n再改代码"})
	env.tester.Pump()
	if env.tester.FindKey("reasoning-row-a1") == nil || env.tester.FindKey("reasoning-toggle-a1") == nil {
		t.Fatal("retained reasoning row missing")
	}
	if env.tester.HasTextContaining("再改代码") {
		t.Fatal("collapsed reasoning must not render its body")
	}
	if !env.tester.HasTextContaining("先读文件") {
		t.Fatal("collapsed reasoning must preview its first line")
	}
	if !env.tester.ClickKey("reasoning-toggle-a1") {
		t.Fatal("click on reasoning toggle failed")
	}
	env.tester.Pump()
	if !env.tester.HasTextContaining("再改代码") {
		t.Fatal("expanded reasoning body missing")
	}
	if !env.tester.ClickKey("reasoning-toggle-a1") {
		t.Fatal("click on reasoning toggle (collapse) failed")
	}
	env.tester.Pump()
	if env.tester.HasTextContaining("再改代码") {
		t.Fatal("reasoning body still visible after collapse")
	}
}

func TestTimelineGroupsConsecutiveReads(t *testing.T) {
	readCall := func(id, path string) message.Call {
		return message.Call{ID: message.CallID(id), Name: "read", Arguments: `{"path":"` + path + `"}`}
	}
	hist := []session.HistoryItem{
		{ID: "a1", Type: "message", Message: &message.Message{Role: "assistant", Parts: []message.Part{
			message.Text("先读三处"),
			readCall("r1", "a.go"), readCall("r2", "b.go"), readCall("r3", "c.go"),
		}}},
		{ID: "a2", Type: "message", Message: &message.Message{Role: "assistant", Parts: []message.Part{
			message.Text("再看一处"),
			readCall("r4", "d.go"),
			message.Call{ID: "g1", Name: "grep", Arguments: `{"pattern":"x"}`},
			readCall("r5", "e.go"),
		}}},
	}
	cards := []session.Card{
		{Key: "r1", Kind: "tool", Status: "ok", Preview: "read"},
		{Key: "r2", Kind: "tool", Status: "error", Preview: "read"},
		{Key: "r3", Kind: "tool", Status: "ok", Preview: "read"},
		{Key: "r4", Kind: "tool", Status: "ok", Preview: "read"},
		{Key: "g1", Kind: "tool", Status: "ok", Preview: "grep"},
		{Key: "r5", Kind: "tool", Status: "ok", Preview: "read"},
	}
	items := orderedTimelineItems(hist, cards)

	var kinds []string
	for _, it := range items {
		kinds = append(kinds, it.Kind)
	}
	want := []string{"assistant", "toolgroup", "assistant", "tool", "tool", "tool"}
	if len(kinds) != len(want) {
		t.Fatalf("kinds = %v, want %v (%+v)", kinds, want, items)
	}
	for i := range want {
		if kinds[i] != want[i] {
			t.Fatalf("kinds[%d] = %q, want %q (%+v)", i, kinds[i], want[i], items)
		}
	}

	group := items[1]
	if group.Text != "读取 3 个文件" || group.Key != "toolgroup:r1" {
		t.Fatalf("group row = %+v", group)
	}
	members := decodeToolGroupMembers(group.Extra)
	if len(members) != 3 {
		t.Fatalf("group members = %+v", members)
	}
	for i, want := range []toolGroupMember{
		{Key: "r1", Name: "read", Args: "a.go", Status: "ok", Preview: "read"},
		{Key: "r2", Name: "read", Args: "b.go", Status: "error", Preview: "read"},
		{Key: "r3", Name: "read", Args: "c.go", Status: "ok", Preview: "read"},
	} {
		if members[i] != want {
			t.Fatalf("member[%d] = %+v, want %+v", i, members[i], want)
		}
	}
	if got := toolGroupStatus(members); got != "error" {
		t.Fatalf("aggregate status = %q, want error", got)
	}
	if got := toolGroupStatus(members[:1]); got != "ok" {
		t.Fatalf("all-ok aggregate = %q", got)
	}
	if got := toolGroupStatus([]toolGroupMember{{Key: "x", Status: ""}}); got != "running" {
		t.Fatalf("empty-status aggregate = %q, want running", got)
	}

	// Fields carrying arbitrary bytes survive the length-prefixed packing.
	tricky := []toolGroupMember{{Key: "k:1", Name: "read", Args: `{"path":"a:b"}`, Status: "ok", Preview: "3:4\x1f\x1e tail"}}
	if got := decodeToolGroupMembers(encodeToolGroupMembers(tricky)); len(got) != 1 || got[0] != tricky[0] {
		t.Fatalf("member round-trip = %+v", got)
	}
	if got := decodeToolGroupMembers("9:broken"); got != nil {
		t.Fatalf("truncated payload must decode to nil, got %+v", got)
	}
}

func TestReadGroupRowCollapsible(t *testing.T) {
	env := newChatViewTestEnv(t, &uiScriptProvider{}, nil)
	env.ctrl.HistSig.Set([]session.HistoryItem{{ID: "a1", Type: "message", OnPath: true,
		Message: &message.Message{Role: "assistant", Parts: []message.Part{
			message.Text("先读三处"),
			message.Call{ID: "r1", Name: "read", Arguments: `{"path":"a.go"}`},
			message.Call{ID: "r2", Name: "read", Arguments: `{"path":"b.go"}`},
			message.Call{ID: "r3", Name: "read", Arguments: `{"path":"c.go"}`},
		}}}})
	env.ctrl.CardsSig.Set([]session.Card{
		{Key: "r1", Kind: "tool", Status: "ok", Preview: "read"},
		{Key: "r2", Kind: "tool", Status: "ok", Preview: "read"},
		{Key: "r3", Kind: "tool", Status: "ok", Preview: "read"},
	})
	env.tester.Pump()

	if env.tester.FindKey("tool-group-r1") == nil || env.tester.FindKey("tool-group-toggle-r1") == nil {
		t.Fatal("read group row missing")
	}
	if !env.tester.HasTextContaining("读取 3 个文件") {
		t.Fatal("group title missing")
	}
	for _, k := range []string{"r1", "r2", "r3"} {
		if env.tester.FindKey("tool-card-"+k) != nil {
			t.Fatalf("collapsed group must not render member card %s", k)
		}
	}
	if !env.tester.ClickKey("tool-group-toggle-r1") {
		t.Fatal("click on group toggle failed")
	}
	env.tester.Pump()
	for _, k := range []string{"r1", "r2", "r3"} {
		if env.tester.FindKey("tool-card-"+k) == nil {
			t.Fatalf("expanded group must render member card %s", k)
		}
	}
	if !env.tester.ClickKey("tool-group-toggle-r1") {
		t.Fatal("click on group toggle (collapse) failed")
	}
	env.tester.Pump()
	for _, k := range []string{"r1", "r2", "r3"} {
		if env.tester.FindKey("tool-card-"+k) != nil {
			t.Fatalf("member card %s still rendered after collapse", k)
		}
	}
}

type testClipboard struct {
	text   string
	writes int
}

func (c *testClipboard) ReadText() string { return c.text }

func (c *testClipboard) WriteText(s string) {
	c.text = s
	c.writes++
}

func TestAssistantCopyActionWritesClipboard(t *testing.T) {
	env := newChatViewTestEnv(t, &uiScriptProvider{}, nil)
	clip := &testClipboard{}
	env.app.eng.SetClipboard(clip)
	env.ctrl.HistSig.Set([]session.HistoryItem{
		{ID: "u1", Type: "message", Source: "user", OnPath: true,
			Message: &message.Message{Role: "user", Parts: []message.Part{message.Text("问题")}}},
		{ID: "a1", Type: "message", OnPath: true,
			Message: &message.Message{Role: "assistant", Parts: []message.Part{message.Text("答案正文")}}},
	})
	env.tester.Pump()

	if env.tester.FindKey("copy-a1") == nil {
		t.Fatal("assistant copy action missing")
	}
	if env.tester.FindKey("copy-u1") != nil {
		t.Fatal("user bubble must not expose a copy action")
	}
	if !env.tester.ClickKey("copy-a1") {
		t.Fatal("click on copy action failed")
	}
	env.tester.Pump()
	if clip.text != "答案正文" || clip.writes != 1 {
		t.Fatalf("clipboard = %q after %d writes", clip.text, clip.writes)
	}
	if !env.tester.HasTextContaining("已复制") {
		t.Fatal("copy feedback missing")
	}

	// No clipboard backend: the action reports failure and writes nothing.
	env.app.eng.SetClipboard(nil)
	if !env.tester.ClickKey("copy-a1") {
		t.Fatal("second click on copy action failed")
	}
	env.tester.Pump()
	if !env.tester.HasTextContaining("复制失败") {
		t.Fatal("missing clipboard backend must report failure")
	}
	if clip.writes != 1 {
		t.Fatalf("failed copy must not write, writes = %d", clip.writes)
	}
}

func TestRunHintShowsActivityPhase(t *testing.T) {
	prov := &uiScriptProvider{}
	release := make(chan struct{})
	prov.push(func(ctx context.Context, req model.Request, emit func(model.Delta) error) (model.Final, error) {
		select {
		case <-release:
		case <-ctx.Done():
			return model.Final{}, ctx.Err()
		}
		return uiTextFinal("完成"), nil
	})
	env := newChatViewTestEnv(t, prov, nil)
	env.applyApprovalMode(t, session.ApprovalWrite)
	env.ctrl.OnDraftEdited("跑一下")
	env.tester.Pump()
	if !env.tester.ClickKey("btn-primary-send") {
		t.Fatal("btn-primary-send not clickable")
	}
	// The provider blocks before the first delta: the hint must report the
	// waiting phase instead of a bare "正在生成…".
	pumpTesterUntil(t, env.tester, "run hint shows the waiting phase", func() bool {
		return env.tester.HasTextContaining("正在等待模型响应")
	})
	close(release)
	pumpTesterUntil(t, env.tester, "run settled", func() bool {
		return env.ctrl.SnapSig.Peek().State == session.StateIdle
	})
}

func TestMessagesScrollKeysAndSubmitRearmFollow(t *testing.T) {
	env := newChatViewTestEnv(t, &uiScriptProvider{}, nil)
	mkItems := func(from, to int) []session.HistoryItem {
		out := make([]session.HistoryItem, 0, to-from)
		for i := from; i < to; i++ {
			out = append(out, session.HistoryItem{
				ID:     message.EntryID("hist-" + itoa(i)),
				Type:   "message",
				OnPath: true,
				Message: &message.Message{Role: "assistant", Parts: []message.Part{
					message.Text("段落 " + itoa(i) + "\n第二行内容\n第三行内容"),
				}},
			})
		}
		return out
	}
	items := mkItems(0, 30)
	env.ctrl.HistSig.Set(items)
	env.tester.Pump()
	ms := env.tester.FindKey("messages-scroll")
	maxOff := ms.ScrollOffset()
	if maxOff <= 0 {
		t.Fatalf("expected scrollable transcript, offset=%v", maxOff)
	}

	// Keyboard focus inside the transcript: keys bubble from the focused node
	// up to the message scroll, never from the composer.
	if !env.tester.FindKey("copy-hist-29").Focus().IsFocused() {
		t.Fatal("could not focus a control inside the transcript")
	}
	if !env.tester.ScrollKey("messages-scroll", -120) {
		t.Fatal("ScrollKey(messages-scroll) failed")
	}
	if up := ms.ScrollOffset(); up >= maxOff {
		t.Fatalf("wheel up did not move viewport: %v", up)
	}

	env.tester.Press("Home")
	if got := ms.ScrollOffset(); got != 0 {
		t.Fatalf("Home offset = %v, want 0", got)
	}
	env.tester.Press("PageDown")
	paged := ms.ScrollOffset()
	if paged <= 0 || paged >= maxOff {
		t.Fatalf("PageDown offset = %v, want (0, %v)", paged, maxOff)
	}
	env.tester.Press("Down")
	down := ms.ScrollOffset()
	if down <= paged {
		t.Fatalf("Down did not scroll further: %v -> %v", paged, down)
	}
	env.tester.Press("Up")
	if got := ms.ScrollOffset(); got >= down {
		t.Fatalf("Up did not scroll back: %v -> %v", down, got)
	}

	// End re-arms follow: it reaches the current measured end (virtual rows
	// above the viewport are estimated until measured) and later content growth
	// keeps the newest entry in view.
	env.tester.Press("End")
	atEnd := ms.ScrollOffset()
	if atEnd <= 0 || !env.tester.HasTextContaining("段落 29") {
		t.Fatalf("End did not jump to newest content: offset=%v", atEnd)
	}
	items = append(items, mkItems(30, 32)...)
	env.ctrl.HistSig.Set(items)
	env.tester.Pump()
	grown := ms.ScrollOffset()
	if grown <= atEnd {
		t.Fatalf("End did not re-arm follow: %v -> %v", atEnd, grown)
	}

	// A submission re-arms follow even when the user had scrolled up.
	if !env.tester.ScrollKey("messages-scroll", -120) {
		t.Fatal("ScrollKey(messages-scroll) failed")
	}
	if up := ms.ScrollOffset(); up >= grown {
		t.Fatalf("wheel up did not move viewport: %v", up)
	}
	env.ctrl.SubmitInFlightSig.Set(true)
	env.tester.Pump()
	if got := ms.ScrollOffset(); got != grown {
		t.Fatalf("submit must re-arm follow: offset %v, want %v", got, grown)
	}
	env.ctrl.SubmitInFlightSig.Set(false)
}

func TestTimelineUserAttachments(t *testing.T) {
	png := message.Blob{ID: "b1", MediaType: "image/png", Size: 1_200_000}
	pdf := message.Blob{ID: "b2", MediaType: "application/pdf", Size: 20_000}
	jpg := message.Blob{ID: "b3", MediaType: "image/jpeg", Size: 512}
	hist := []session.HistoryItem{
		{ID: "u1", Type: "message", Source: "user", Message: &message.Message{Role: "user", Parts: []message.Part{
			message.Attachment{Ref: png}, message.Text("看看这两份"), message.Attachment{Ref: pdf},
		}}},
		{ID: "u2", Type: "message", Source: "user", Message: &message.Message{Role: "user", Parts: []message.Part{message.Attachment{Ref: jpg}}}},
		{ID: "n1", Type: "note", Source: "job_result", Message: &message.Message{Role: "user", Parts: []message.Part{message.Attachment{Ref: png}, message.Text("后台作业")}}},
		{ID: "a1", Type: "message", Message: &message.Message{Role: "assistant", Parts: []message.Part{message.Attachment{Ref: pdf}, message.Text("答复")}}},
	}
	items := orderedTimelineItems(hist, nil)
	want := []struct{ kind, key string }{{"user", "u1"}, {"user", "u2"}, {"note-info", "n1"}, {"assistant", "a1"}}
	if len(items) != len(want) {
		t.Fatalf("items = %+v", items)
	}
	for i, w := range want {
		if items[i].Kind != w.kind || items[i].Key != w.key {
			t.Fatalf("items[%d] = %s/%s, want %s/%s", i, items[i].Kind, items[i].Key, w.kind, w.key)
		}
	}

	// Text + attachments: chips ride on the bubble in submission order.
	if items[0].Text != "看看这两份" {
		t.Fatalf("u1 text = %q", items[0].Text)
	}
	atts := decodeAttachments(items[0].Extra)
	if len(atts) != 2 || atts[0] != (attachmentInfo{ID: "b1", MediaType: "image/png", Size: 1_200_000}) ||
		atts[1] != (attachmentInfo{ID: "b2", MediaType: "application/pdf", Size: 20_000}) {
		t.Fatalf("u1 attachments = %+v", atts)
	}
	if got := atts[0].label(); got != "图片 · PNG · 1.1 MB" {
		t.Fatalf("png label = %q", got)
	}
	if got := atts[1].label(); got != "文件 · PDF · 19.5 KB" {
		t.Fatalf("pdf label = %q", got)
	}

	// Attachment-only submission still gets a (text-less) bubble.
	if items[1].Text != "" {
		t.Fatalf("u2 text = %q, want empty", items[1].Text)
	}
	if atts := decodeAttachments(items[1].Extra); len(atts) != 1 || atts[0].label() != "图片 · JPG · 512 B" {
		t.Fatalf("u2 attachments = %+v", atts)
	}
	// Notes and assistant messages never carry attachment chips.
	if items[2].Extra != "" || items[3].Extra != "" {
		t.Fatalf("note/assistant must not carry attachments: %q / %q", items[2].Extra, items[3].Extra)
	}
	if decodeAttachments("9:broken") != nil || decodeAttachments("") != nil || decodeAttachments("1:a1:b") != nil {
		t.Fatal("malformed attachment payloads must decode to nil")
	}
}

func TestUserBubbleRendersAttachmentChips(t *testing.T) {
	env := newChatViewTestEnv(t, &uiScriptProvider{}, nil)
	env.ctrl.HistSig.Set([]session.HistoryItem{
		{ID: "u1", Type: "message", Source: "user", OnPath: true, Message: &message.Message{Role: "user", Parts: []message.Part{
			message.Attachment{Ref: message.Blob{ID: "b1", MediaType: "image/png", Size: 1_200_000}},
			message.Text("看看这张图"),
		}}},
		{ID: "u2", Type: "message", Source: "user", OnPath: true, Message: &message.Message{Role: "user", Parts: []message.Part{
			message.Attachment{Ref: message.Blob{ID: "b2", MediaType: "application/pdf", Size: 20_000}},
		}}},
	})
	env.tester.Pump()
	if env.tester.FindKey("attach-u1-0") == nil || env.tester.FindKey("attach-u2-0") == nil {
		t.Fatal("attachment chips missing")
	}
	if !env.tester.HasTextContaining("图片 · PNG") || !env.tester.HasTextContaining("文件 · PDF") {
		t.Fatal("attachment chip labels missing")
	}
	if env.tester.FindKey("user-bubble-u2") == nil {
		t.Fatal("attachment-only submission must still render a bubble")
	}
}

func TestTimelineRendersCommandAndContinueNotes(t *testing.T) {
	hist := []session.HistoryItem{
		{ID: "u1", Type: "message", Source: "user", Message: &message.Message{Role: "user", Parts: []message.Part{message.Text("/status")}}},
		{ID: "n1", ParentID: "u1", Type: "note", Source: "command", Command: "/status", Summary: "模型：fake/m1\n审批：write"},
		{ID: "n2", ParentID: "n1", Type: "note", Summary: "continue"},
		{ID: "a1", ParentID: "n2", Type: "message", Message: &message.Message{Role: "assistant", Parts: []message.Part{message.Text("答复")}}},
	}
	if got := len(selectBranchItems(hist, "a1")); got != 4 {
		t.Fatalf("branch selection must keep command/continue notes, got %d items", got)
	}
	items := orderedTimelineItems(hist, nil)
	want := []struct{ kind, text, meta string }{
		{"user", "/status", ""},
		{"command", "模型：fake/m1\n审批：write", "本地命令"},
		{"note-info", "继续请求", "续跑"},
		{"assistant", "答复", ""},
	}
	if len(items) != len(want) {
		t.Fatalf("items = %+v", items)
	}
	for i, w := range want {
		if items[i].Kind != w.kind || items[i].Text != w.text || items[i].Meta != w.meta {
			t.Fatalf("items[%d] = %s/%q/%q, want %s/%q/%q", i, items[i].Kind, items[i].Text, items[i].Meta, w.kind, w.text, w.meta)
		}
	}
	if items[1].Command != "/status" {
		t.Fatalf("command echo not projected into timeline: %q", items[1].Command)
	}
	if items[1].Key != "n1" || items[2].Key != "n2" {
		t.Fatalf("note keys must stay stable entry IDs: %q, %q", items[1].Key, items[2].Key)
	}
}

func TestCommandNoteRendersInTranscript(t *testing.T) {
	env := newChatViewTestEnv(t, &uiScriptProvider{}, nil)
	env.ctrl.HistSig.Set([]session.HistoryItem{
		{ID: "n1", Type: "note", Source: "command", Command: "/model fake/m1", Summary: "已切换模型", OnPath: true},
	})
	env.tester.Pump()
	if env.tester.FindKey("cmd-n1") == nil {
		t.Fatal("local command note missing from the transcript")
	}
	if !env.tester.HasTextContaining("本地命令") || !env.tester.HasTextContaining("已切换模型") {
		t.Fatal("command note label or output missing")
	}
	if !env.tester.HasText("/model fake/m1") {
		t.Fatalf("local command echo missing; texts=%v", env.tester.Texts())
	}
}

func TestComposerAttachmentChipsRenderRemoveAndFailure(t *testing.T) {
	env := newChatViewTestEnv(t, &uiScriptProvider{}, nil)
	defer env.ctrl.CloseOnUI()
	path := filepath.Join(t.TempDir(), "photo.png")
	if err := os.WriteFile(path, []byte("png-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	env.ctrl.AttachImages([]string{path})
	pumpTesterUntil(t, env.tester, "saved attachment chip rendered", func() bool {
		items := env.ctrl.AttachmentsSig.Peek()
		return len(items) == 1 && items[0].Status == AttachmentSaved &&
			env.tester.FindKey("attach-chip-att-1") != nil
	})
	if env.tester.HasText("本地图片 1 张（发送时上传）") {
		t.Fatal("legacy count-only hint still rendered")
	}
	if !env.tester.HasText("photo.png") || !env.tester.HasText("已存入本地") {
		t.Fatalf("attachment chip name/status missing; texts=%v", env.tester.Texts())
	}
	if !env.tester.ClickKey("attach-remove-att-1") {
		t.Fatal("remove attachment button not clickable")
	}
	pumpTesterUntil(t, env.tester, "removed attachment chip gone", func() bool {
		return len(env.ctrl.AttachmentsSig.Peek()) == 0 && len(env.ctrl.PendingFilesSig.Peek()) == 0 &&
			env.tester.FindKey("attach-chip-att-1") == nil
	})

	// Failed save stays as a chip with retry/remove affordances.
	missing := filepath.Join(t.TempDir(), "missing.png")
	env.ctrl.AttachImages([]string{missing})
	pumpTesterUntil(t, env.tester, "failed attachment chip rendered", func() bool {
		items := env.ctrl.AttachmentsSig.Peek()
		return len(items) == 1 && items[0].Status == AttachmentFailed &&
			env.tester.FindKey("attach-chip-att-2") != nil &&
			env.tester.FindKey("attach-retry-att-2") != nil
	})
	if !env.tester.HasText("missing.png") || !env.tester.HasText("保存失败") {
		t.Fatalf("failed attachment chip text missing; texts=%v", env.tester.Texts())
	}
	if len(env.ctrl.PendingFilesSig.Peek()) != 0 {
		t.Fatal("failed attachment leaked into pending files")
	}
	if !env.tester.ClickKey("attach-remove-att-2") {
		t.Fatal("failed attachment remove button not clickable")
	}
	pumpTesterUntil(t, env.tester, "failed attachment removed", func() bool {
		return len(env.ctrl.AttachmentsSig.Peek()) == 0 &&
			env.tester.FindKey("attach-chip-att-2") == nil
	})
}

func TestAttachmentPreviewOpensFromComposerAndBubble(t *testing.T) {
	env := newChatViewTestEnv(t, &uiScriptProvider{}, nil)
	defer env.ctrl.CloseOnUI()
	png, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "photo.png")
	if err := os.WriteFile(path, png, 0o644); err != nil {
		t.Fatal(err)
	}
	env.ctrl.AttachImages([]string{path})
	pumpTesterUntil(t, env.tester, "saved attachment preview button ready", func() bool {
		items := env.ctrl.AttachmentsSig.Peek()
		return len(items) == 1 && items[0].Status == AttachmentSaved &&
			env.tester.FindKey("attach-preview-att-1") != nil
	})
	if !env.tester.ClickKey("attach-preview-att-1") {
		t.Fatal("composer attachment preview target not clickable")
	}
	pumpTesterUntil(t, env.tester, "composer attachment preview shown", func() bool {
		return env.ctrl.PreviewOpenSig.Peek() && env.ctrl.PreviewImgSig.Peek() != nil &&
			env.tester.FindKey("attachment-preview-image") != nil
	})
	if !env.tester.HasText("photo.png") {
		t.Fatal("preview title missing")
	}
	if !env.tester.ClickKey("btn-close-attachment-preview") {
		t.Fatal("preview close button not clickable")
	}
	pumpTesterUntil(t, env.tester, "preview dismissed", func() bool {
		return !env.ctrl.PreviewOpenSig.Peek() && env.ctrl.PreviewImgSig.Peek() == nil &&
			env.tester.FindKey("attachment-preview-image") == nil
	})

	// User-bubble attachment chips open the same preview from session-visible blobs.
	blob, err := env.sess.PutAttachment(context.Background(), "image/png", bytes.NewReader(png))
	if err != nil {
		t.Fatal(err)
	}
	env.ctrl.HistSig.Set([]session.HistoryItem{{ID: "u1", Type: "message", Source: "user", OnPath: true,
		Message: &message.Message{Role: "user", Parts: []message.Part{
			message.Attachment{Ref: blob},
			message.Text("看看这张图"),
		}}}})
	env.tester.Pump()
	if !env.tester.ClickKey("attach-u1-0") {
		t.Fatal("bubble attachment preview target not clickable")
	}
	pumpTesterUntil(t, env.tester, "bubble attachment preview shown", func() bool {
		return env.ctrl.PreviewOpenSig.Peek() && env.ctrl.PreviewImgSig.Peek() != nil &&
			env.tester.FindKey("attachment-preview-image") != nil
	})
	if !env.tester.ClickKey("btn-close-attachment-preview") {
		t.Fatal("bubble preview close button not clickable")
	}
	pumpTesterUntil(t, env.tester, "bubble preview dismissed", func() bool {
		return !env.ctrl.PreviewOpenSig.Peek() && env.ctrl.PreviewImgSig.Peek() == nil
	})
}

func TestNewChatAttachmentOpensSessionAndCarriesDraft(t *testing.T) {
	r, dataDir := newUITestRuntime(t, &uiScriptProvider{}, nil)
	png, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "photo.png")
	if err := os.WriteFile(path, png, 0o644); err != nil {
		t.Fatal(err)
	}
	wsDir := t.TempDir()
	var app *DesktopApp
	tester := kui.NewTester(func() {
		eng := kui.CurrentContext().Engine()
		app = NewDesktopApp(r, eng, AppOptions{DataDir: dataDir, InitialCWD: wsDir})
		app.BuildRootView()
	}, 1180, 780)
	pumpTesterUntil(t, tester, "new chat page ready", func() bool {
		return app != nil && app.WorkspacesLoadedSig.Peek() && len(app.WorkspacesSig.Peek()) > 0 &&
			tester.FindKey("btn-new-chat-attach-image") != nil
	})
	app.opts.OpenFiles = func() []string { return []string{path} }
	app.NewChatDraftSig.Set("看看这张图")
	if !tester.ClickKey("btn-new-chat-attach-image") {
		t.Fatal("new chat attach button not clickable")
	}
	pumpTesterUntil(t, tester, "new session opened with attachment chips", func() bool {
		ctrl := app.ActiveCtrl()
		if ctrl == nil {
			return false
		}
		items := ctrl.AttachmentsSig.Peek()
		return ctrl.DraftSig.Peek() == "看看这张图" && len(items) == 1 &&
			items[0].Status == AttachmentSaved && tester.FindKey("attach-chip-att-1") != nil
	})
	if got := app.NewChatDraftSig.Peek(); got != "" {
		t.Fatalf("new-chat draft stayed behind after opening session: %q", got)
	}
	ctrl := app.ActiveCtrl()
	if len(ctrl.PendingFilesSig.Peek()) != 1 {
		t.Fatalf("attachment blob not pending in opened session: %+v", ctrl.PendingFilesSig.Peek())
	}
	app.CloseTab(string(ctrl.Session().ID()), false)
}

func TestComposerPasteClipboardImage(t *testing.T) {
	env := newChatViewTestEnv(t, &uiScriptProvider{}, nil)
	defer env.ctrl.CloseOnUI()
	png, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==")
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	env.app.opts.ReadClipboardImage = func() ([]byte, string, bool) {
		calls++
		return png, "image/png", true
	}
	if !env.tester.ClickKey("composer-input") {
		t.Fatal("composer input not clickable")
	}
	env.tester.PressWithMods("v", kui.ModCmd)
	pumpTesterUntil(t, env.tester, "clipboard image attached", func() bool {
		items := env.ctrl.AttachmentsSig.Peek()
		return len(items) == 1 && items[0].Status == AttachmentSaved && len(env.ctrl.PendingFilesSig.Peek()) == 1
	})
	item := env.ctrl.AttachmentsSig.Peek()[0]
	if item.Name != "剪贴板图片.png" || !isClipboardTempAttachment(item.Path) {
		t.Fatalf("pasted attachment = %+v", item)
	}
	if _, err := os.Stat(item.Path); !os.IsNotExist(err) {
		t.Fatalf("clipboard temp file retained after PutAttachment: %v", err)
	}
	if calls != 1 {
		t.Fatalf("clipboard image hook calls = %d, want 1", calls)
	}

	// Plain text clipboard takes precedence over image paste.
	env.app.eng.SetClipboard(&testClipboard{text: "你好"})
	env.ctrl.OnDraftEdited("")
	env.tester.Pump()
	if !env.tester.ClickKey("composer-input") {
		t.Fatal("composer input not clickable after reset")
	}
	env.tester.PressWithMods("v", kui.ModCmd)
	pumpTesterUntil(t, env.tester, "clipboard text pasted", func() bool {
		return env.ctrl.DraftSig.Peek() == "你好"
	})
	if calls != 1 {
		t.Fatalf("image hook called on text clipboard: %d", calls)
	}
	if got := len(env.ctrl.AttachmentsSig.Peek()); got != 1 {
		t.Fatalf("attachments changed after text paste: %d", got)
	}
	env.app.eng.SetClipboard(nil)
}

func TestNewChatComposerPasteClipboardImage(t *testing.T) {
	r, dataDir := newUITestRuntime(t, &uiScriptProvider{}, nil)
	ctx := context.Background()
	v, err := r.Providers().Reload(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rev, err := r.Providers().SaveProvider(ctx, model.ProviderSpec{ID: "fake", Name: "Fake", APIType: "demo"}, v.Revision)
	if err != nil {
		t.Fatal(err)
	}
	rev, err = r.Providers().SaveModel(ctx, "fake", model.ModelSpec{ModelID: "m1", Name: "m1", ContextWindow: 128000, MaxOutput: 4096}, rev)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Providers().SetDefaultModel(ctx, model.ModelRef{Provider: "fake", Model: "m1"}, rev); err != nil {
		t.Fatal(err)
	}
	png, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==")
	if err != nil {
		t.Fatal(err)
	}
	wsDir := t.TempDir()
	var app *DesktopApp
	tester := kui.NewTester(func() {
		eng := kui.CurrentContext().Engine()
		app = NewDesktopApp(r, eng, AppOptions{DataDir: dataDir, InitialCWD: wsDir})
		app.BuildRootView()
	}, 1180, 780)
	pumpTesterUntil(t, tester, "new chat page ready with usable model", func() bool {
		return app != nil && app.WorkspacesLoadedSig.Peek() && len(app.WorkspacesSig.Peek()) > 0 &&
			catalogHasUsableModel(app.catState.ViewSig.Peek()) && tester.FindKey("composer-input") != nil
	})
	app.opts.ReadClipboardImage = func() ([]byte, string, bool) {
		return png, "image/png", true
	}
	if !tester.ClickKey("composer-input") {
		t.Fatal("new chat composer input not clickable")
	}
	tester.PressWithMods("v", kui.ModCmd)
	pumpTesterUntil(t, tester, "new chat pasted image opened session", func() bool {
		ctrl := app.ActiveCtrl()
		if ctrl == nil {
			return false
		}
		items := ctrl.AttachmentsSig.Peek()
		return len(items) == 1 && items[0].Status == AttachmentSaved &&
			items[0].Name == "剪贴板图片.png" && len(ctrl.PendingFilesSig.Peek()) == 1
	})
	ctrl := app.ActiveCtrl()
	if _, err := os.Stat(ctrl.AttachmentsSig.Peek()[0].Path); !os.IsNotExist(err) {
		t.Fatalf("new-chat clipboard temp retained: %v", err)
	}
	app.CloseTab(string(ctrl.Session().ID()), false)
}

func TestStreamRowsRepairReactiveTextWithoutRebuild(t *testing.T) {
	env := newChatViewTestEnv(t, &uiScriptProvider{}, nil)
	defer env.ctrl.CloseOnUI()
	text := session.StreamPreview{Run: "r1", Turn: 1, Attempt: 1, Block: 0, Kind: "text", Text: "初始内容"}
	reasoning := session.StreamPreview{Run: "r1", Turn: 1, Attempt: 1, Block: 1, Kind: "reasoning", Text: "先思考"}
	env.ctrl.StreamsSig.Set([]session.StreamPreview{reasoning, text})
	env.tester.Pump()
	textKey := "stream-" + streamKey("r1", 1, 1, 0, "text")
	reasonKey := "stream-" + streamKey("r1", 1, 1, 1, "reasoning")
	textNode := env.tester.FindKey(textKey)
	reasonNode := env.tester.FindKey(reasonKey)
	if textNode == nil || reasonNode == nil {
		t.Fatalf("stream rows missing: text=%v reason=%v", textNode, reasonNode)
	}
	if !env.tester.HasTextContaining("初始内容") || !env.tester.HasTextContaining("先思考") {
		t.Fatalf("stream text missing: %v", env.tester.Texts())
	}
	text2 := text
	text2.Text = "初始内容\n\n第二段追加"
	reason2 := reasoning
	reason2.Text = "先思考，再确认"
	env.ctrl.StreamsSig.Set([]session.StreamPreview{reason2, text2})
	env.tester.Pump()
	if got := env.tester.FindKey(textKey); got != textNode {
		t.Fatal("stream text row rebuilt per fragment; Markdown blocks should repair in place")
	}
	if got := env.tester.FindKey(reasonKey); got != reasonNode {
		t.Fatal("reasoning stream row rebuilt per fragment")
	}
	if !env.tester.HasTextContaining("第二段追加") || !env.tester.HasTextContaining("先思考，再确认") {
		t.Fatalf("reactive stream text did not update: %v", env.tester.Texts())
	}
}

func TestFailedStreamPreviewGroupsReasoningAndText(t *testing.T) {
	env := newChatViewTestEnv(t, &uiScriptProvider{}, nil)
	defer env.ctrl.CloseOnUI()
	env.ctrl.FailedSig.Set([]session.StreamPreview{
		{Run: "r1", Turn: 1, Attempt: 1, Block: 0, Kind: "reasoning", Text: "想到一半", Version: 1},
		{Run: "r1", Turn: 1, Attempt: 1, Block: 0, Kind: "text", Text: "回答一半", Version: 2},
	})
	env.tester.Pump()
	if env.tester.FindKey("failed-stream-preview") == nil {
		t.Fatal("grouped failed preview card missing")
	}
	if env.tester.FindKey("failed-stream-block-"+streamKey("r1", 1, 1, 0, "reasoning")) == nil ||
		env.tester.FindKey("failed-stream-block-"+streamKey("r1", 1, 1, 0, "text")) == nil {
		t.Fatal("failed preview blocks missing")
	}
	labels := 0
	for _, txt := range env.tester.Texts() {
		if txt == "未完成预览" {
			labels++
		}
	}
	if labels != 1 {
		t.Fatalf("failed preview labels = %d, want 1 (texts=%v)", labels, env.tester.Texts())
	}
	if !env.tester.HasText("思考过程（未完成）") || !env.tester.HasTextContaining("想到一半") || !env.tester.HasTextContaining("回答一半") {
		t.Fatalf("failed preview content missing: %v", env.tester.Texts())
	}
}

func TestNewChatDeferredAttachmentSurvivesWorkspaceSetup(t *testing.T) {
	r, dataDir := newUITestRuntime(t, &uiScriptProvider{}, nil)
	wsDir := t.TempDir()
	png, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "photo.png")
	if err := os.WriteFile(path, png, 0o644); err != nil {
		t.Fatal(err)
	}
	var app *DesktopApp
	tester := kui.NewTester(func() {
		eng := kui.CurrentContext().Engine()
		app = NewDesktopApp(r, eng, AppOptions{DataDir: dataDir, InitialCWD: wsDir})
		app.BuildRootView()
	}, 1180, 780)
	pumpTesterUntil(t, tester, "new chat ready for deferred attachment", func() bool {
		return app != nil && app.WorkspacesLoadedSig.Peek() && len(app.WorkspacesSig.Peek()) > 0 &&
			tester.FindKey("new-chat-composer") != nil
	})
	// Simulate the no-workspace state after initial load.
	app.WorkspacesSig.Set([]WorkspaceEntry{})
	app.NewChatDraftSig.Set("带图任务")
	app.attachNewChatImages([]string{path})
	if len(app.deferredAttachPaths) != 1 || len(app.pendingAttachPaths) != 0 || !app.AddWDSig.Peek() {
		t.Fatalf("deferred paths=%v pending=%v addDialog=%v", app.deferredAttachPaths, app.pendingAttachPaths, app.AddWDSig.Peek())
	}
	if app.NewChatDraftSig.Peek() != "带图任务" {
		t.Fatalf("draft lost while waiting for workspace: %q", app.NewChatDraftSig.Peek())
	}
	// Cancelling the workspace dialog leaves a removable deferred chip.
	app.AddWDSig.Set(false)
	tester.Pump()
	chipKey := "deferred-attach-" + path
	removeKey := "btn-remove-deferred-" + path
	pumpTesterUntil(t, tester, "deferred attachment chip rendered", func() bool {
		return tester.FindKey(chipKey) != nil && tester.FindKey(removeKey) != nil &&
			tester.HasText("待附加") && tester.HasText("photo.png")
	})
	if !tester.ClickKey(removeKey) {
		t.Fatal("deferred attachment remove button not clickable")
	}
	pumpTesterUntil(t, tester, "deferred attachment removed", func() bool {
		return len(app.deferredAttachPaths) == 0 && len(app.NewChatDeferredSig.Peek()) == 0 &&
			tester.FindKey(chipKey) == nil
	})
	if app.NewChatDraftSig.Peek() != "带图任务" {
		t.Fatalf("draft lost after removing deferred attachment: %q", app.NewChatDraftSig.Peek())
	}
	// Re-adding opens the workspace dialog again and continues after confirm.
	app.attachNewChatImages([]string{path})
	tester.Pump()
	if len(app.deferredAttachPaths) != 1 || !app.AddWDSig.Peek() {
		t.Fatal("re-added deferred attachment did not reopen workspace dialog")
	}
	app.AddWDPathSig.Set(wsDir)
	if !tester.ClickKey("btn-confirm-add-ws") {
		t.Fatal("add workspace confirm not clickable")
	}
	pumpTesterUntil(t, tester, "deferred attachment opened session with chips", func() bool {
		ctrl := app.ActiveCtrl()
		if ctrl == nil {
			return false
		}
		items := ctrl.AttachmentsSig.Peek()
		return len(items) == 1 && items[0].Status == AttachmentSaved &&
			ctrl.DraftSig.Peek() == "带图任务" && tester.FindKey("attach-chip-att-1") != nil
	})
	if len(app.deferredAttachPaths) != 0 || len(app.pendingAttachPaths) != 0 {
		t.Fatalf("deferred paths not consumed: deferred=%v pending=%v", app.deferredAttachPaths, app.pendingAttachPaths)
	}
	ctrl := app.ActiveCtrl()
	app.CloseTab(string(ctrl.Session().ID()), false)
}
