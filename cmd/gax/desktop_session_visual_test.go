//go:build darwin && desktop

package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	uiapp "github.com/amu/gax/internal/ui"
	"github.com/amu/gax/sdk"
	"github.com/amu/gax/sdk/extension"
	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
	"github.com/amu/gax/sdk/session"
	"github.com/amuluze/kite/app"
	kui "github.com/amuluze/kite/ui"
)

var sessionVisualShots = []string{
	"s1a-waiting-model.png",
	"s1b-reasoning-stream.png",
	"s2a-read-group-queued.png",
	"s2b-read-group-expanded.png",
	"s3a-reasoning-retained.png",
	"s3b-reasoning-expanded.png",
	"s3c-copy-feedback.png",
	"s3d-user-attachment-labels.png",
	"s4a-attachment-chip-saved.png",
	"s4b-image-preview-png.png",
	"s4c-image-preview-webp.png",
	"s4d-clipboard-paste.png",
	"s5a-local-command.png",
	"s5b-slash-skill-completion.png",
	"s5c-keyboard-scroll.png",
	"s5d-completion-accepted.png",
	"s6-stopped-failed-preview.png",
	"s6b-continue-note.png",
	"s6c-tool-running.png",
	"s6d-quiet-20s.png",
	"s6e-quiet-30s.png",
	"s7-dark-session.png",
}

func TestNativeWindowSessionVisualCapture(t *testing.T) {
	outDir := os.Getenv("GAX_VISUAL_OUT")
	if outDir == "" {
		outDir = t.TempDir()
	} else if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	resPath := filepath.Join(outDir, "session-visual-result.txt")
	_ = os.Remove(resPath)
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(),
		"GAX_DESKTOP_VISUAL_SESSION=1",
		"GAX_VISUAL_OUT="+outDir,
		"GAX_VISUAL_SESSION_RESULT="+resPath,
	)
	out, err := runCmdWithTimeout(cmd, 150*time.Second)
	t.Logf("session visual child output:\n%s", out)
	if err != nil {
		t.Fatalf("session visual child failed: %v", err)
	}
	rb, rerr := os.ReadFile(resPath)
	if rerr != nil || strings.TrimSpace(string(rb)) != "ok" {
		t.Fatalf("session visual result = %q err=%v", strings.TrimSpace(string(rb)), rerr)
	}
	for _, name := range sessionVisualShots {
		p := filepath.Join(outDir, name)
		f, err := os.Open(p)
		if err != nil {
			t.Fatalf("missing session screenshot %s: %v", name, err)
		}
		cfg, decErr := png.DecodeConfig(f)
		f.Close()
		if decErr != nil || cfg.Width < 400 || cfg.Height < 300 {
			t.Fatalf("invalid screenshot %s: cfg=%+v err=%v", name, cfg, decErr)
		}
	}
	t.Logf("verified %d native session window screenshots in %s", len(sessionVisualShots), outDir)
}

type visMemClipboard struct {
	mu   sync.Mutex
	text string
}

func (c *visMemClipboard) ReadText() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.text
}

func (c *visMemClipboard) WriteText(s string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.text = s
}

func (c *visMemClipboard) get() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.text
}

type visStep func(context.Context, model.Request, func(model.Delta) error) (model.Final, error)

type visScriptProvider struct {
	mu       sync.Mutex
	steps    []visStep
	fallback visStep
}

func (p *visScriptProvider) set(steps []visStep, fallback visStep) {
	p.mu.Lock()
	p.steps = append([]visStep(nil), steps...)
	p.fallback = fallback
	p.mu.Unlock()
}

func (p *visScriptProvider) Generate(ctx context.Context, req model.Request, emit func(model.Delta) error) (model.Final, error) {
	p.mu.Lock()
	var s visStep
	if len(p.steps) > 0 {
		s = p.steps[0]
		p.steps = p.steps[1:]
	}
	if s == nil {
		s = p.fallback
	}
	p.mu.Unlock()
	if s != nil {
		return s(ctx, req, emit)
	}
	return visTextFinal("默认补充回复已完成。"), nil
}

func visTextFinal(text string) model.Final {
	return model.Final{
		Assistant: message.Message{Role: "assistant", Parts: []message.Part{message.Text(text)}},
		Stop:      model.StopEnd,
		Attempts:  1,
	}
}

func visWaitGate(ctx context.Context, ch <-chan struct{}) error {
	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func visTextWithReasoning(reasoning, answer string) visStep {
	return func(ctx context.Context, _ model.Request, emit func(model.Delta) error) (model.Final, error) {
		if err := emit(model.Delta{Block: 0, Kind: "reasoning", Fragment: reasoning}); err != nil {
			return model.Final{}, err
		}
		if err := emit(model.Delta{Block: 0, Kind: "text", Fragment: answer}); err != nil {
			return model.Final{}, err
		}
		return visTextFinal(answer), nil
	}
}

func visWritePNGToPB(pb uintptr, pngBytes []byte) error {
	var err error
	macOnLockedThread(func() {
		macSend(pb, "clearContents")
		if !macSendBool(pb, "setData:forType:", macNSDataFromBytes(pngBytes), macNSString("public.png")) {
			err = fmt.Errorf("setData public.png failed")
		}
	})
	return err
}

func makeVisPNG(w, h int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetRGBA(x, y, color.RGBA{R: uint8(20 + (x*80)/w), G: uint8(70 + (y*120)/h), B: 210, A: 255})
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func runSessionVisualCaptureChild() error {
	outDir := os.Getenv("GAX_VISUAL_OUT")
	resFile := os.Getenv("GAX_VISUAL_SESSION_RESULT")
	if outDir == "" || resFile == "" {
		return fmt.Errorf("GAX_VISUAL_OUT and GAX_VISUAL_SESSION_RESULT are required")
	}

	homeDir, err := os.MkdirTemp("", "gax-svis-home-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(homeDir)
	oldHome := os.Getenv("HOME")
	_ = os.Setenv("HOME", homeDir)
	defer func() { _ = os.Setenv("HOME", oldHome) }()

	dataDir, err := os.MkdirTemp("", "gax-svis-data-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dataDir)
	cwd, err := os.MkdirTemp("", "gax-svis-repo-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(cwd)

	for _, name := range []string{"a.go", "ab.go", "b.go", "c.go", "read-target-one.go", "read-target-two.go", "read-target-three.go"} {
		if err := os.WriteFile(filepath.Join(cwd, name), []byte("package demo\n// "+name+" content\n"), 0o644); err != nil {
			return err
		}
	}
	png320 := makeVisPNG(320, 180)
	if err := os.WriteFile(filepath.Join(cwd, "sample-view.png"), png320, 0o600); err != nil {
		return err
	}
	webpBytes, err := base64.StdEncoding.DecodeString("UklGRrIBAABXRUJQVlA4TKUBAAAvSsAYAA8w//M///MfeJAkbXvaSG7m8Q3GfYSBJekwQztm/IcZlgwnmWImn2BK7aFmBtnVir6q//8VOkFE/xm4baTIu8c48ArEo6+B3zFKYln3pqClSCKX0begFTAXFOLXHSyF8cCNcZEG4OywuA4KVVfJCiArU7GAgJI8+lJP/OKMT/fBAjevg1cYB7YVkFuWga2lyPi5I0HFy5YTpWIHg0RZpkniRVW9odHAKOwosWuOGdxIyn2OvaCDvhg/we6TwadPBPbqBV58MsLmMJ8yZnOWk8SRz4N+QoyPL+MnamzMvcE1rHNEr91F9GKZPVUcS9w7PhhH36suB9qPeYb/oLk6cuTiJ0wOK3m5h1cKjW6EVZCYMK7dxcKCBdgP9HkKr9gkAO2P8GKZGWVdIAatQa+1IDpt6qyorVwdy01xdW8Jkfk6xjEXmVQQ+HQdFr6OKhIN34dXWq0+0qr6EJSCeeVLH9+gvGTLyqM65PQ44ihzlTXxQKjKbAvshXgir7Lil9w4L2bvMycmjQcqXaMCO6BlY28i+FOLzbfI1vEqxAhotocAAA==")
	if err != nil {
		return err
	}

	var isolatedPB uintptr
	macOnLockedThread(func() {
		isolatedPB = macSend(macSend(macClass("NSPasteboard"), "pasteboardWithUniqueName"), "retain")
	})
	if isolatedPB == 0 {
		return fmt.Errorf("isolated pasteboard creation failed")
	}
	defer macOnLockedThread(func() {
		macSend(isolatedPB, "releaseGlobally")
		macSend(isolatedPB, "release")
	})
	if err := visWritePNGToPB(isolatedPB, png320); err != nil {
		return err
	}

	visCmds := []extension.Command{{
		Name: "vis-status", Description: "查看视觉会话状态",
		Run: func(context.Context, extension.CommandContext, string) (extension.CommandResult, error) {
			return extension.CommandResult{Text: "本地状态检查通过 · 索引正常"}, nil
		},
	}}

	prov := &visScriptProvider{}
	mem := journal.NewMemory()
	rt, err := sdk.New(context.Background(), sdk.Options{
		DataDir: dataDir, ModelsFile: filepath.Join(dataDir, "models.yml"),
		Store: mem, Meta: mem, Blobs: mem, Commands: visCmds,
		Protocols: []model.ProtocolFactory{{
			Info: model.ProtocolInfo{APIType: "vis-script", DisplayName: "VisScript"},
			New: func(_ context.Context, _ model.ProviderSpec, ts []model.TargetDescriptor, _ model.AuthResolver) (model.ProviderBinding, error) {
				return model.ProviderBinding{Provider: prov, Targets: ts}, nil
			},
		}},
	})
	if err != nil {
		return err
	}
	rtClosed := false
	defer func() {
		if !rtClosed {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = rt.Close(ctx)
			cancel()
		}
	}()

	cat := rt.Providers()
	v, err := cat.View(context.Background())
	if err != nil {
		return err
	}
	rev, err := cat.SaveProvider(context.Background(), model.ProviderSpec{
		ID: "visdemo", Name: "Vis Demo", APIType: "vis-script", Endpoint: "http://127.0.0.1:9/v1",
	}, v.Revision)
	if err != nil {
		return err
	}
	rev, err = cat.SaveModel(context.Background(), "visdemo", model.ModelSpec{ModelID: "m1", ContextWindow: 32768, MaxOutput: 2048}, rev)
	if err != nil {
		return err
	}
	if _, err := cat.SetDefaultModel(context.Background(), model.ModelRef{Provider: "visdemo", Model: "m1"}, rev); err != nil {
		return err
	}

	mc := &visMemClipboard{}
	a := app.NewApp()
	keepRunning := false
	var w *app.Window
	var desktop *uiapp.DesktopApp
	cfg := app.Config{
		Title: "gax", Width: 1180, Height: 780, MinWidth: 800, MinHeight: 600,
		Resizable: true, TitleBarStyle: app.TitleBarHidden, TerminateAfterLastWindowClosed: &keepRunning,
	}
	cfg.OnShouldClose = func() bool {
		if desktop != nil {
			desktop.RequestCloseWindow()
		}
		return false
	}
	view := func() {
		eng := kui.CurrentContext().Engine()
		eng.SetClipboard(mc)
		desktop = uiapp.NewDesktopApp(rt, eng, uiapp.AppOptions{
			DataDir:            dataDir,
			Commands:           visCmds,
			SkillMetas:         []extension.SkillMeta{{Name: "vis-review", Description: "视觉审查技能", Source: "project", URI: "skill://vis-review"}},
			ReadClipboardImage: func() ([]byte, string, bool) { return readClipboardImageFromPasteboard(isolatedPB) },
			CloseWindow: func(quit bool) {
				if quit {
					ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
					_ = rt.Close(ctx)
					cancel()
					rtClosed = true
					_ = os.WriteFile(resFile, []byte("ok"), 0o600)
				}
				if w != nil {
					w.Close()
				}
				if quit {
					a.Quit()
				}
			},
		})
		_ = desktop.BuildRootView()
	}
	w, err = a.NewWindow(cfg, view)
	if err != nil {
		return err
	}
	eng := w.Engine()

	driverErr := make(chan error, 1)
	go func() {
		driverErr <- runSessionVisualScenario(eng, w, func() *uiapp.DesktopApp { return desktop }, rt, prov, mc, a, outDir, cwd, webpBytes)
	}()
	runErr := a.Run()
	derr := <-driverErr
	if derr != nil {
		return derr
	}
	return runErr
}

func runSessionVisualScenario(
	eng *kui.Engine,
	w *app.Window,
	getDesktop func() *uiapp.DesktopApp,
	rt sdk.Runtime,
	prov *visScriptProvider,
	mc *visMemClipboard,
	a *app.App,
	outDir, cwd string,
	webpBytes []byte,
) (retErr error) {
	defer func() {
		if r := recover(); r != nil {
			retErr = fmt.Errorf("panic in session visual scenario: %v", r)
		}
	}()
	var desktop *uiapp.DesktopApp

	uiStep := func(fn func()) error {
		ch := make(chan struct{})
		if !eng.Post(func() { fn(); close(ch) }) {
			return fmt.Errorf("engine closed")
		}
		select {
		case <-ch:
			return nil
		case <-time.After(10 * time.Second):
			return fmt.Errorf("uiStep timed out after 10s")
		}
	}
	scene := func() kui.Scene { return eng.Scene(0, 0, 1) }
	mustText := func(sub string) error {
		sc := scene()
		for _, op := range sc.Ops {
			if (op.Kind == kui.OpText || op.Kind == kui.OpTextMono) && strings.Contains(op.Text, sub) {
				return nil
			}
		}
		return fmt.Errorf("native scene missing text %q", sub)
	}
	hasTextUI := func(sub string) bool { return mustText(sub) == nil }
	hasMainTextOnUI := func(sub string) bool {
		for _, op := range scene().Ops {
			if (op.Kind == kui.OpText || op.Kind == kui.OpTextMono) && op.X > 280 && strings.Contains(op.Text, sub) {
				return true
			}
		}
		return false
	}
	waitUntil := func(label string, timeout time.Duration, pred func() bool) error {
		deadline := time.Now().Add(timeout)
		for time.Now().Before(deadline) {
			ready := false
			if err := uiStep(func() { ready = pred() }); err != nil {
				return err
			}
			if ready {
				return nil
			}
			time.Sleep(25 * time.Millisecond)
		}
		return fmt.Errorf("condition timed out: %s", label)
	}
	waitText := func(label, sub string) error {
		return waitUntil(label, 12*time.Second, func() bool { return hasTextUI(sub) })
	}
	clickText := func(label, text string, last bool) error {
		var x, y float64
		found := false
		err := uiStep(func() {
			sc := scene()
			for _, op := range sc.Ops {
				if (op.Kind != kui.OpText && op.Kind != kui.OpTextMono) || !strings.Contains(op.Text, text) {
					continue
				}
				if op.X < 230 || op.Y < 48 || op.Y > 665 {
					continue
				}
				x, y, found = op.X+12, op.Y-4, true
				if !last {
					break
				}
			}
		})
		if err != nil {
			return err
		}
		if !found {
			return fmt.Errorf("%s: clickable visible text %q not found", label, text)
		}
		return uiStep(func() {
			eng.HandleMouseDown(x, y, 0)
			eng.HandleMouseUp(x, y, 0)
		})
	}
	capture := func(name string) error {
		time.Sleep(160 * time.Millisecond)
		if err := uiStep(func() { _ = scene() }); err != nil {
			return err
		}
		return captureWindowPNG(w, filepath.Join(outDir, name))
	}
	shotText := func(name, label string, subs ...string) error {
		for _, s := range subs {
			if err := waitText(label+" / "+s, s); err != nil {
				return err
			}
		}
		return capture(name)
	}
	focusComposer := func() error {
		if err := uiStep(func() {
			var target *kui.Node
			maxY := -1.0
			for _, ax := range eng.AccessibilitySnapshot() {
				if ax.Role == kui.AXRoleTextArea && ax.Target() != nil && ax.Bounds.Y > maxY {
					maxY = ax.Bounds.Y
					target = ax.Target()
				}
			}
			if target != nil {
				target.Focus()
			}
		}); err != nil {
			return err
		}
		return waitUntil("composer focused", 3*time.Second, func() bool {
			_, _, _, _, ok := eng.FocusedTextState()
			return ok
		})
	}
	submitText := func(text string) error {
		if err := uiStep(func() {
			ctrl := desktop.ActiveCtrl()
			ctrl.OnDraftEdited(text)
			ctrl.SubmitDraft(false)
		}); err != nil {
			return err
		}
		return waitUntil("submit receipt "+text, 10*time.Second, func() bool {
			return !desktop.ActiveCtrl().SubmitInFlightSig.Peek()
		})
	}
	expandedOnUI := func() map[string]bool {
		out := map[string]bool{}
		for k, v := range desktop.ActiveCtrl().ExpandedCardsSig.Peek() {
			out[k] = v
		}
		return out
	}
	expandedSnapshot := func() map[string]bool {
		out := map[string]bool{}
		_ = uiStep(func() { out = expandedOnUI() })
		return out
	}
	sameExpanded := func(a, b map[string]bool) bool {
		if len(a) != len(b) {
			return false
		}
		for k, v := range a {
			if bv, ok := b[k]; !ok || bv != v {
				return false
			}
		}
		return true
	}
	markerOnUI := func() map[string]float64 {
		counts := map[string]int{}
		for _, op := range scene().Ops {
			if (op.Kind == kui.OpText || op.Kind == kui.OpTextMono) && op.X > 280 && strings.TrimSpace(op.Text) != "" {
				counts[op.Text]++
			}
		}
		out := map[string]float64{}
		for _, op := range scene().Ops {
			if (op.Kind == kui.OpText || op.Kind == kui.OpTextMono) && op.X > 280 && counts[op.Text] == 1 {
				out[op.Text] = op.Y
			}
		}
		return out
	}
	markerMap := func() map[string]float64 {
		out := map[string]float64{}
		_ = uiStep(func() { out = markerOnUI() })
		return out
	}
	commonMovedUp := func(before, after map[string]float64, minDelta float64) int {
		moved := 0
		for k, y0 := range before {
			if y1, ok := after[k]; ok && y0-y1 > minDelta {
				moved++
			}
		}
		return moved
	}
	commonNear := func(before, after map[string]float64, tol float64) int {
		n := 0
		for k, y0 := range before {
			if y1, ok := after[k]; ok {
				d := y0 - y1
				if d < 0 {
					d = -d
				}
				if d <= tol {
					n++
				}
			}
		}
		return n
	}
	pressKey := func(k string) error {
		return uiStep(func() { eng.HandleKey(kui.KeyEvent{Key: k}) })
	}

	defer func() {
		if retErr != nil {
			fmt.Fprintln(os.Stderr, "session visual scenario failed:", retErr)
			_ = os.WriteFile(os.Getenv("GAX_VISUAL_SESSION_RESULT"), []byte("fail: "+retErr.Error()), 0o600)
			_ = uiStep(func() {
				w.Close()
				a.Quit()
			})
		}
	}()

	if err := waitUntil("desktop view built", 10*time.Second, func() bool { return getDesktop() != nil }); err != nil {
		return err
	}
	desktop = getDesktop()
	if err := uiStep(func() { desktop.NewSession(cwd) }); err != nil {
		return err
	}
	if err := waitUntil("active session attached", 10*time.Second, func() bool {
		c := desktop.ActiveCtrl()
		return c != nil && c.SnapSig.Peek().Model.Model != "" && !c.SnapSig.Peek().ReadOnly
	}); err != nil {
		return err
	}
	if err := uiStep(func() {
		ctrl := desktop.ActiveCtrl()
		ctrl.EnableWorkspace(true)
		ctrl.ConfirmTarget(false)
	}); err != nil {
		return err
	}
	if err := waitUntil("workspace and target enabled/confirmed", 10*time.Second, func() bool {
		s := desktop.ActiveCtrl().SnapSig.Peek()
		return s.WorkspaceEnabled && s.TargetConfirmed
	}); err != nil {
		return err
	}

	// 1-2. Waiting for first token, then live reasoning stream.
	g1a := make(chan struct{})
	g1b := make(chan struct{})
	g2 := make(chan struct{})
	turn2Started := make(chan struct{})
	prov.set([]visStep{
		func(ctx context.Context, _ model.Request, emit func(model.Delta) error) (model.Final, error) {
			if err := visWaitGate(ctx, g1a); err != nil {
				return model.Final{}, err
			}
			if err := emit(model.Delta{Block: 0, Kind: "reasoning", Fragment: "首轮推理流：正在规划读取顺序"}); err != nil {
				return model.Final{}, err
			}
			if err := visWaitGate(ctx, g1b); err != nil {
				return model.Final{}, err
			}
			return model.Final{
				Assistant: message.Message{Role: "assistant", Parts: []message.Part{
					message.Call{ID: "read-1", Name: "read", Arguments: `{"path":"read-target-one.go"}`},
					message.Call{ID: "read-2", Name: "read", Arguments: `{"path":"read-target-two.go"}`},
					message.Call{ID: "read-3", Name: "read", Arguments: `{"path":"read-target-three.go"}`},
				}},
				Stop: model.StopToolCalls, Attempts: 1,
			}, nil
		},
		func(ctx context.Context, _ model.Request, _ func(model.Delta) error) (model.Final, error) {
			close(turn2Started)
			if err := visWaitGate(ctx, g2); err != nil {
				return model.Final{}, err
			}
			return visTextFinal("中间过渡回复：继续整合补充方向。"), nil
		},
	}, visTextWithReasoning("汇总最终结论\n第一行分析推理依据与取舍细节", "最终结论：读取与补充方向均已整合完成。"))

	if err := submitText("读取项目文件并整理结论"); err != nil {
		return err
	}
	if err := shotText(sessionVisualShots[0], "waiting first token", "正在等待模型响应"); err != nil {
		return err
	}
	close(g1a)
	if err := shotText(sessionVisualShots[1], "live reasoning", "首轮推理流", "思考中…"); err != nil {
		return err
	}

	// 3-4. Read group and pending Steer bubbles.
	close(g1b)
	select {
	case <-turn2Started:
	case <-time.After(10 * time.Second):
		return fmt.Errorf("Turn 2 did not start after read batch")
	}
	if err := submitText("补充并发视角的核对"); err != nil {
		return err
	}
	if err := submitText("补充错误边界的核对"); err != nil {
		return err
	}
	if err := waitUntil("two Steers pending", 8*time.Second, func() bool {
		return len(desktop.ActiveCtrl().SnapSig.Peek().Pending) >= 2
	}); err != nil {
		return err
	}
	if err := shotText(sessionVisualShots[2], "read group + queued Steer", "读取 3 个文件", "待投递", "补充并发视角"); err != nil {
		return err
	}
	beforeExpand := expandedSnapshot()
	if err := clickText("expand read group", "读取 3 个文件", false); err != nil {
		return err
	}
	if err := waitUntil("read group expanded", 5*time.Second, func() bool {
		return !sameExpanded(beforeExpand, expandedOnUI())
	}); err != nil {
		return err
	}
	if err := shotText(sessionVisualShots[3], "read group expanded", "读取 3 个文件"); err != nil {
		return err
	}
	beforeCollapse := expandedSnapshot()
	if err := clickText("collapse read group", "读取 3 个文件", false); err != nil {
		return err
	}
	if err := waitUntil("read group collapsed", 5*time.Second, func() bool {
		return !sameExpanded(beforeCollapse, expandedOnUI())
	}); err != nil {
		return err
	}

	// 5-7. Retained reasoning row (collapsed/expanded) and native Copy click.
	close(g2)
	if err := waitUntil("Run 1 settled with retained reasoning", 15*time.Second, func() bool {
		c := desktop.ActiveCtrl()
		return c.SnapSig.Peek().State == session.StateIdle && len(c.ReasoningSig.Peek()) > 0
	}); err != nil {
		return err
	}
	if err := shotText(sessionVisualShots[4], "retained reasoning row", "思考过程", "复制"); err != nil {
		return err
	}
	expandedBefore := expandedSnapshot()
	if err := clickText("expand reasoning", "思考过程", true); err != nil {
		return err
	}
	if err := waitUntil("reasoning detail expanded", 5*time.Second, func() bool {
		return !sameExpanded(expandedBefore, expandedOnUI()) && (hasTextUI("第一行分析推理依据") || hasTextUI("第二组保留推理细节"))
	}); err != nil {
		return err
	}
	if err := capture(sessionVisualShots[5]); err != nil {
		return err
	}
	// Ensure bottom-most Copy button is on screen before native click.
	_ = clickText("focus copy for End", "复制", true)
	_ = pressKey("End")
	if err := clickText("native click copy", "复制", true); err != nil {
		return err
	}
	if err := waitUntil("memory clipboard written and feedback shown", 5*time.Second, func() bool {
		return mc.get() != "" && hasTextUI("已复制")
	}); err != nil {
		return err
	}
	if err := capture(sessionVisualShots[6]); err != nil {
		return err
	}

	// 8. Real SDK submission with PNG + PDF attachments renders bubble labels.
	ctrl := desktop.ActiveCtrl()
	sess := ctrl.Session()
	ctxPng, cancelPng := context.WithTimeout(context.Background(), 10*time.Second)
	pngBytes := makeVisPNG(320, 180)
	pngBlob, err := sess.PutAttachment(ctxPng, "image/png", bytes.NewReader(pngBytes))
	cancelPng()
	if err != nil {
		return err
	}
	pdfBytes := []byte("%PDF-1.4\n1 0 obj\n<<>>\nendobj\ntrailer\n<<>>\n%%EOF\n")
	ctxPDF, cancelPDF := context.WithTimeout(context.Background(), 10*time.Second)
	pdfBlob, err := sess.PutAttachment(ctxPDF, "application/pdf", bytes.NewReader(pdfBytes))
	cancelPDF()
	if err != nil {
		return err
	}
	prov.set([]visStep{func(context.Context, model.Request, func(model.Delta) error) (model.Final, error) {
		return visTextFinal("已收到图片与 PDF 附件，开始核对。"), nil
	}}, nil)
	subCtx, cancelSub := context.WithTimeout(context.Background(), 10*time.Second)
	_, err = sess.Control().Submit(subCtx, session.Input{
		ID:    message.PromptID(fmt.Sprintf("vis-att-%d", time.Now().UnixNano())),
		Route: session.Prompt, Text: "核对图片与 PDF 附件说明", Files: []message.Blob{pngBlob, pdfBlob},
	})
	cancelSub()
	if err != nil {
		return err
	}
	if err := waitUntil("attachment prompt completed", 15*time.Second, func() bool {
		return desktop.ActiveCtrl().SnapSig.Peek().State == session.StateIdle
	}); err != nil {
		return err
	}
	if err := shotText(sessionVisualShots[7], "user bubble attachment labels", "图片 · PNG", "文件 · PDF"); err != nil {
		return err
	}

	// 9-12. Composer attachment chip, PNG preview, WebP preview, and Cmd+V paste.
	if err := uiStep(func() { desktop.ActiveCtrl().AttachImages([]string{filepath.Join(cwd, "sample-view.png")}) }); err != nil {
		return err
	}
	if err := waitUntil("composer PNG chip saved", 10*time.Second, func() bool {
		its := desktop.ActiveCtrl().AttachmentsSig.Peek()
		return len(its) == 1 && its[0].Status == uiapp.AttachmentSaved
	}); err != nil {
		return err
	}
	if err := shotText(sessionVisualShots[8], "composer attachment chip", "sample-view.png", "已存入本地"); err != nil {
		return err
	}
	if err := uiStep(func() {
		ctrl := desktop.ActiveCtrl()
		it := ctrl.AttachmentsSig.Peek()[0]
		ctrl.OpenAttachmentPreview(it.Blob, it.Name)
	}); err != nil {
		return err
	}
	if err := waitUntil("PNG preview image decoded", 8*time.Second, func() bool {
		c := desktop.ActiveCtrl()
		return c.PreviewOpenSig.Peek() && c.PreviewImgSig.Peek() != nil && !c.PreviewLoadingSig.Peek()
	}); err != nil {
		return err
	}
	if err := shotText(sessionVisualShots[9], "PNG preview modal", "sample-view.png"); err != nil {
		return err
	}
	if err := uiStep(func() { desktop.ActiveCtrl().DismissAttachmentPreviewOnUI() }); err != nil {
		return err
	}
	if err := waitUntil("PNG preview closed", 5*time.Second, func() bool { return !desktop.ActiveCtrl().PreviewOpenSig.Peek() }); err != nil {
		return err
	}

	ctxW, cancelW := context.WithTimeout(context.Background(), 10*time.Second)
	webpBlob, err := sess.PutAttachment(ctxW, "image/webp", bytes.NewReader(webpBytes))
	cancelW()
	if err != nil {
		return err
	}
	if err := uiStep(func() { desktop.ActiveCtrl().OpenAttachmentPreview(webpBlob, "vision.webp") }); err != nil {
		return err
	}
	if err := waitUntil("WebP preview image decoded", 8*time.Second, func() bool {
		c := desktop.ActiveCtrl()
		return c.PreviewOpenSig.Peek() && c.PreviewImgSig.Peek() != nil && !c.PreviewLoadingSig.Peek() && c.PreviewErrSig.Peek() == ""
	}); err != nil {
		return err
	}
	if err := shotText(sessionVisualShots[10], "WebP preview modal", "vision.webp"); err != nil {
		return err
	}
	_ = uiStep(func() { desktop.ActiveCtrl().DismissAttachmentPreviewOnUI() })

	_ = uiStep(func() {
		ctrl := desktop.ActiveCtrl()
		for _, it := range ctrl.AttachmentsSig.Peek() {
			ctrl.RemoveAttachment(it.Key)
		}
		mc.WriteText("")
	})
	if err := focusComposer(); err != nil {
		return err
	}
	if err := uiStep(func() { eng.HandleKey(kui.KeyEvent{Key: "v", Text: "v", Mods: kui.ModCmd}) }); err != nil {
		return err
	}
	if err := waitUntil("clipboard image chip saved", 10*time.Second, func() bool {
		its := desktop.ActiveCtrl().AttachmentsSig.Peek()
		return len(its) == 1 && its[0].Name == "剪贴板图片.png" && its[0].Status == uiapp.AttachmentSaved
	}); err != nil {
		return err
	}
	if err := shotText(sessionVisualShots[11], "Cmd+V clipboard image chip", "剪贴板图片.png", "已存入本地"); err != nil {
		return err
	}
	_ = uiStep(func() {
		ctrl := desktop.ActiveCtrl()
		for _, it := range ctrl.AttachmentsSig.Peek() {
			ctrl.RemoveAttachment(it.Key)
		}
	})

	// 13-14. Local command card and slash/Skill inline completion.
	prov.set(nil, func(context.Context, model.Request, func(model.Delta) error) (model.Final, error) {
		return visTextFinal("普通提示回复。"), nil
	})
	if err := submitText("/vis-status"); err != nil {
		return err
	}
	if err := shotText(sessionVisualShots[12], "local command card", "本地命令", "/vis-status", "本地状态检查通过"); err != nil {
		return err
	}
	_ = uiStep(func() { desktop.ActiveCtrl().OnDraftEdited("") })
	if err := focusComposer(); err != nil {
		return err
	}
	if err := uiStep(func() { desktop.ActiveCtrl().OnDraftEdited("/") }); err != nil {
		return err
	}
	if err := shotText(sessionVisualShots[13], "slash and Skill completion", "/vis-status", "/skill:vis-review"); err != nil {
		return err
	}
	_ = uiStep(func() { desktop.ActiveCtrl().OnDraftEdited("") })

	// 15. Long transcript keyboard scrolling from a focused message child.
	longLines := []string{"滚动首行标记 START"}
	for i := range 40 {
		longLines = append(longLines, fmt.Sprintf("滚动标记%02d 段落内容", i))
	}
	longLines = append(longLines, "滚动尾行标记 END")
	prov.set([]visStep{func(context.Context, model.Request, func(model.Delta) error) (model.Final, error) {
		return visTextFinal(strings.Join(longLines, "\n\n")), nil
	}}, nil)
	if err := submitText("输出长文本滚动样本"); err != nil {
		return err
	}
	if err := waitUntil("long transcript completed", 15*time.Second, func() bool {
		return desktop.ActiveCtrl().SnapSig.Peek().State == session.StateIdle && hasTextUI("滚动尾行标记")
	}); err != nil {
		return err
	}
	if err := uiStep(func() {
		var target *kui.Node
		for _, ax := range eng.AccessibilitySnapshot() {
			if strings.Contains(ax.Label, "复制") && ax.Target() != nil {
				target = ax.Target()
			}
		}
		if target != nil {
			target.Focus()
		}
	}); err != nil {
		return err
	}
	if err := waitUntil("transcript control focused", 3*time.Second, func() bool { return eng.Focused() != nil }); err != nil {
		return err
	}
	var tailY0 float64
	_ = uiStep(func() {
		for _, op := range scene().Ops {
			if strings.Contains(op.Text, "滚动尾行标记") {
				tailY0 = op.Y
			}
		}
	})
	if err := pressKey("Home"); err != nil {
		return err
	}
	if err := waitUntil("Home reaches first user message", 3*time.Second, func() bool { return hasMainTextOnUI("读取项目文件并整理结论") }); err != nil {
		return err
	}
	homeMap := markerMap()
	if err := pressKey("PageDown"); err != nil {
		return err
	}
	if err := waitUntil("PageDown moves Scene Y", 3*time.Second, func() bool { return commonMovedUp(homeMap, markerOnUI(), 30) > 0 }); err != nil {
		return err
	}
	if err := capture(sessionVisualShots[14]); err != nil {
		return err
	}
	if err := pressKey("PageUp"); err != nil {
		return err
	}
	if err := waitUntil("PageUp returns near Home", 3*time.Second, func() bool {
		m := markerOnUI()
		return commonNear(homeMap, m, 4) >= 2
	}); err != nil {
		return err
	}
	homeBeforeDown := markerMap()
	if err := pressKey("Down"); err != nil {
		return err
	}
	if err := waitUntil("Down moves Scene Y", 3*time.Second, func() bool { return commonMovedUp(homeBeforeDown, markerOnUI(), 10) > 0 }); err != nil {
		return err
	}
	if err := pressKey("Up"); err != nil {
		return err
	}
	if err := waitUntil("Up returns near position", 3*time.Second, func() bool { return commonNear(homeBeforeDown, markerOnUI(), 4) >= 2 }); err != nil {
		return err
	}
	if err := pressKey("End"); err != nil {
		return err
	}
	if err := waitUntil("End reaches bottom marker", 3*time.Second, func() bool {
		return hasTextUI("滚动尾行标记")
	}); err != nil {
		return err
	}
	_ = uiStep(func() {
		for _, op := range scene().Ops {
			if strings.Contains(op.Text, "滚动尾行标记") && (op.Y-tailY0 > 3 || tailY0-op.Y > 3) {
				retErr = fmt.Errorf("End did not restore tail Y: got %.1f, want %.1f", op.Y, tailY0)
			}
		}
	})
	if retErr != nil {
		return retErr
	}

	// 16. @file Down+Enter, candidate click, and Esc suppression.
	_ = uiStep(func() { desktop.ActiveCtrl().OnDraftEdited("") })
	if err := focusComposer(); err != nil {
		return err
	}
	if err := uiStep(func() { desktop.ActiveCtrl().OnDraftEdited("@a") }); err != nil {
		return err
	}
	if err := waitText("@file candidates", "工作区文件"); err != nil {
		return err
	}
	if err := uiStep(func() {
		eng.HandleKey(kui.KeyEvent{Key: "Down"})
		eng.HandleKey(kui.KeyEvent{Key: "Enter"})
	}); err != nil {
		return err
	}
	if err := waitUntil("@file Down+Enter insert", 5*time.Second, func() bool {
		c := desktop.ActiveCtrl()
		_, _, _, _, focused := eng.FocusedTextState()
		return c.DraftSig.Peek() == "ab.go " && focused && !hasTextUI("工作区文件")
	}); err != nil {
		return err
	}
	if err := capture(sessionVisualShots[15]); err != nil {
		return err
	}
	// Candidate click inserts first candidate and returns focus to the input.
	_ = uiStep(func() { desktop.ActiveCtrl().OnDraftEdited("@a") })
	if err := waitText("candidate click reopen", "工作区文件"); err != nil {
		return err
	}
	if err := uiStep(func() {
		for _, op := range scene().Ops {
			if (op.Kind == kui.OpText || op.Kind == kui.OpTextMono) && strings.TrimSpace(op.Text) == "a.go" && op.Y > 420 {
				eng.HandleMouseDown(op.X+8, op.Y-4, 0)
				eng.HandleMouseUp(op.X+8, op.Y-4, 0)
				return
			}
		}
	}); err != nil {
		return err
	}
	if err := waitUntil("candidate click inserts a.go", 5*time.Second, func() bool {
		return desktop.ActiveCtrl().DraftSig.Peek() == "a.go " && !hasTextUI("工作区文件")
	}); err != nil {
		return err
	}
	// Esc closes and suppresses the current prefix until draft changes.
	_ = uiStep(func() { desktop.ActiveCtrl().OnDraftEdited("@a") })
	if err := waitText("Esc precondition candidates", "工作区文件"); err != nil {
		return err
	}
	if err := uiStep(func() { eng.HandleKey(kui.KeyEvent{Key: "Escape"}) }); err != nil {
		return err
	}
	if err := waitUntil("Esc suppresses candidates", 5*time.Second, func() bool { return !hasTextUI("工作区文件") }); err != nil {
		return err
	}
	_ = uiStep(func() { desktop.ActiveCtrl().OnDraftEdited("") })

	// 17-18. Real Interrupt preserves merged incomplete previews, Continue appends note.
	prov.set([]visStep{func(ctx context.Context, _ model.Request, emit func(model.Delta) error) (model.Final, error) {
		if err := emit(model.Delta{Block: 0, Kind: "reasoning", Fragment: "停止前保留的推理片段"}); err != nil {
			return model.Final{}, err
		}
		if err := emit(model.Delta{Block: 0, Kind: "text", Fragment: "被打断的正文片段，合并到未完成预览卡。"}); err != nil {
			return model.Final{}, err
		}
		<-ctx.Done()
		return model.Final{}, ctx.Err()
	}}, nil)
	if err := submitText("测试停止与未完成预览保留"); err != nil {
		return err
	}
	if err := waitText("partial stream before stop", "被打断的正文片段"); err != nil {
		return err
	}
	if err := uiStep(func() { desktop.ActiveCtrl().PrimaryButtonAction() }); err != nil {
		return err
	}
	if err := waitUntil("run stopped with FailedStreams", 12*time.Second, func() bool {
		s := desktop.ActiveCtrl().SnapSig.Peek()
		return s.State == session.StateIdle && s.LastRun != nil && s.LastRun.Outcome == session.RunStopped
	}); err != nil {
		return err
	}
	if err := shotText(sessionVisualShots[16], "stopped merged incomplete preview", "已停止", "未完成预览", "被打断的正文片段"); err != nil {
		return err
	}

	prov.set([]visStep{func(context.Context, model.Request, func(model.Delta) error) (model.Final, error) {
		return visTextFinal("续跑已完成：从已提交历史继续输出结论。"), nil
	}}, nil)
	if err := uiStep(func() { desktop.ActiveCtrl().SubmitDraft(true) }); err != nil {
		return err
	}
	if err := waitUntil("Continue run completed", 15*time.Second, func() bool {
		s := desktop.ActiveCtrl().SnapSig.Peek()
		return s.State == session.StateIdle && s.LastRun != nil && s.LastRun.Outcome == session.RunCompleted
	}); err != nil {
		return err
	}
	if err := shotText(sessionVisualShots[17], "continue note", "继续请求", "续跑"); err != nil {
		return err
	}

	// 19. Bash tool running state (approval yolo so the command starts immediately).
	if err := uiStep(func() { desktop.ActiveCtrl().SetApprovalMode(session.ApprovalYolo) }); err != nil {
		return err
	}
	if err := waitUntil("approval mode yolo", 5*time.Second, func() bool {
		return desktop.ActiveCtrl().SnapSig.Peek().ApprovalMode == session.ApprovalYolo
	}); err != nil {
		return err
	}
	prov.set([]visStep{
		func(context.Context, model.Request, func(model.Delta) error) (model.Final, error) {
			return model.Final{
				Assistant: message.Message{Role: "assistant", Parts: []message.Part{
					message.Call{ID: "bash-vis-1", Name: "bash", Arguments: `{"command":"/bin/sleep 5; echo vis-bash-finished","mode":"foreground"}`},
				}},
				Stop: model.StopToolCalls, Attempts: 1,
			}, nil
		},
		func(context.Context, model.Request, func(model.Delta) error) (model.Final, error) {
			return visTextFinal("短命令执行完毕。"), nil
		},
	}, nil)
	tBash := time.Now()
	if err := submitText("执行一个短暂 bash 检查"); err != nil {
		return err
	}
	sawCard, sawLabel := false, false
	if err := waitUntil("tool card running", 10*time.Second, func() bool {
		found := false
		for _, cd := range desktop.ActiveCtrl().CardsSig.Peek() {
			if label, _ := uiapp.ToolStatusInfo(cd.Status); label == "运行中" {
				found = true
			}
		}
		if found {
			sawCard = true
		}
		if hasTextUI("运行中") {
			sawLabel = true
		}
		return found && hasTextUI("运行中")
	}); err != nil {
		var diag string
		_ = uiStep(func() {
			c := desktop.ActiveCtrl()
			s := c.SnapSig.Peek()
			statuses := make([]string, 0, len(c.CardsSig.Peek()))
			for _, cd := range c.CardsSig.Peek() {
				statuses = append(statuses, cd.Key+":"+cd.Status)
			}
			diag = fmt.Sprintf("elapsed=%.2fs sawCard=%v sawLabel=%v state=%s cards=%v actionErr=%s notice=%s", time.Since(tBash).Seconds(), sawCard, sawLabel, s.State, statuses, c.ActionErrSig.Peek(), c.NoticeSig.Peek())
		})
		return fmt.Errorf("%w | %s", err, diag)
	}
	if err := capture(sessionVisualShots[18]); err != nil {
		return err
	}
	if err := waitUntil("bash run completed", 15*time.Second, func() bool {
		return desktop.ActiveCtrl().SnapSig.Peek().State == session.StateIdle
	}); err != nil {
		return err
	}

	// 20-21. Real wall-clock silence phases: >=20s and >=30s warning.
	gateQuiet := make(chan struct{})
	prov.set([]visStep{func(ctx context.Context, _ model.Request, emit func(model.Delta) error) (model.Final, error) {
		if err := emit(model.Delta{Block: 0, Kind: "text", Fragment: "静默计时起点输出"}); err != nil {
			return model.Final{}, err
		}
		if err := visWaitGate(ctx, gateQuiet); err != nil {
			return model.Final{}, err
		}
		return visTextFinal("静默测试完成回复。"), nil
	}}, nil)
	if err := submitText("开始静默计时测试"); err != nil {
		return err
	}
	if err := waitText("quiet baseline output", "静默计时起点输出"); err != nil {
		return err
	}
	t0 := time.Now()
	if d := 20*time.Second + 600*time.Millisecond - time.Since(t0); d > 0 {
		time.Sleep(d)
	}
	if err := waitText("20s silence hint", "无新数据"); err != nil {
		return err
	}
	if err := capture(sessionVisualShots[19]); err != nil {
		return err
	}
	if d := 30*time.Second + 600*time.Millisecond - time.Since(t0); d > 0 {
		time.Sleep(d)
	}
	if time.Since(t0) < 30*time.Second {
		return fmt.Errorf("silence timer under 30s")
	}
	if err := shotText(sessionVisualShots[20], "30s silence warn hint", "无新数据"); err != nil {
		return err
	}
	close(gateQuiet)
	if err := waitUntil("quiet run finished", 10*time.Second, func() bool {
		return desktop.ActiveCtrl().SnapSig.Peek().State == session.StateIdle
	}); err != nil {
		return err
	}

	// 22. Dark theme final session view, then clean quit through the real close path.
	if err := uiStep(func() { desktop.SetThemeMode("dark") }); err != nil {
		return err
	}
	time.Sleep(250 * time.Millisecond)
	if err := capture(sessionVisualShots[21]); err != nil {
		return err
	}
	if err := uiStep(func() { desktop.ResolveCloseWindow("quit") }); err != nil {
		return err
	}
	return nil
}
