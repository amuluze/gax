package ui

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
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

func (e *chatViewTestEnv) enableWorkspaceAndMode(t *testing.T, mode session.ApprovalMode) {
	t.Helper()
	if e.ctrl.SnapSig.Peek().State != session.StateRunning {
		if _, err := e.sess.Config().SetWorkspaceEnabled(context.Background(), e.ctrl.SnapSig.Peek().WorkspaceID, true); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.sess.Config().SetApprovalMode(context.Background(), mode); err != nil {
		t.Fatal(err)
	}
	e.ctrl.RetryLoadOnUI()
	pumpTesterUntil(t, e.tester, "workspace enabled and approval mode applied", func() bool {
		s := e.ctrl.SnapSig.Peek()
		return s.WorkspaceEnabled && s.ApprovalMode == mode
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

	// Unknown context: percentage — and no fill node.
	s := ctrl.SnapSig.Peek()
	s.Context = session.ContextUsage{}
	ctrl.SnapSig.Set(s)
	tst.Pump()
	if tst.FindKey("ctx-fill") != nil {
		t.Fatal("ctx-fill must not render when context is unknown")
	}
	if !tst.HasText("—") {
		t.Fatalf("expected — percentage for unknown context; texts=%v", tst.Texts())
	}

	// Known 8% context: fill exists with width ≈ 8% of track.
	s = ctrl.SnapSig.Peek()
	s.Context = session.ContextUsage{Known: true, WindowTokens: 100000, InputTokens: 8000}
	ctrl.SnapSig.Set(s)
	tst.Pump()
	fill := tst.FindKey("ctx-fill")
	if fill == nil {
		t.Fatal("ctx-fill missing for 8% known context")
	}
	expectedFill := math.Round((840.0 - 32.0 - 28.0 - 6.0) * 8.0 / 100.0)
	gotW := fill.Bounds().W
	if math.Abs(gotW-expectedFill) > 2.0 || gotW <= 0 || gotW >= 100 {
		t.Fatalf("ctx-fill width = %.1f, want ≈ %.1f", gotW, expectedFill)
	}
	if !tst.HasText("8%") {
		t.Fatalf("expected 8%% percentage label, texts=%v", tst.Texts())
	}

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
	env.enableWorkspaceAndMode(t, session.ApprovalWrite)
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

func TestVerificationTwoStepRecordsOnlyOnSave(t *testing.T) {
	prov := &uiScriptProvider{}
	flakyReg := tool.Registration{
		Name: "chat_flaky_write", Version: "1", Description: "chat unknown write",
		Schema: `{"type":"object","properties":{}}`,
		Effect: tool.Write,
		New:    func(message.SessionID) (tool.Tool, error) { return chatFlakyTool{}, nil },
	}
	env := newChatViewTestEnv(t, prov, []tool.Registration{flakyReg})
	ctrl, tst := env.ctrl, env.tester

	// Banner button opens first-run modal via EnableDialogSig (not inline form).
	if !tst.ClickKey("btn-open-enable-workspace") {
		t.Fatal("btn-open-enable-workspace not clickable")
	}
	tst.Pump()
	if !ctrl.EnableDialogSig.Peek() {
		t.Fatal("btn-open-enable-workspace must set EnableDialogSig=true")
	}
	pumpTesterUntil(t, tst, "enable modal button visible", func() bool { return tst.FindKey("btn-enable-workspace") != nil })
	if !tst.ClickKey("btn-enable-workspace") {
		t.Fatal("btn-enable-workspace not clickable in modal")
	}
	pumpTesterUntil(t, tst, "workspace enabled via modal", func() bool { return ctrl.SnapSig.Peek().WorkspaceEnabled && ctrl.EnableDialogSig.Peek() == false })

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
	env.enableWorkspaceAndMode(t, session.ApprovalWrite)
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
