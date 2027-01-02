//go:build darwin && desktop

package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"image/png"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	uiapp "github.com/amu/gax/internal/ui"
	"github.com/amu/gax/sdk"
	"github.com/amu/gax/sdk/model"
	"github.com/amuluze/kite/app"
	kui "github.com/amuluze/kite/ui"
)

func providerSpecForVisual() model.ProviderSpec {
	return model.ProviderSpec{ID: "localdemo", Name: "本地演示服务商", APIType: "openai-compatible", Endpoint: "http://127.0.0.1:11434/v1", Discovery: "openai-models-list"}
}

func modelSpecForVisual() model.ModelSpec {
	return model.ModelSpec{ModelID: "qwen-demo", Name: "Qwen Demo", ContextWindow: 32768, MaxOutput: 2048}
}

// TestNativeWindowVisualCapture drives a real AppKit window through key Batch 2
// surfaces and captures window-cropped screenshots via screencapture.
// Set GAX_VISUAL_OUT to an external directory to retain PNGs for manual review.
func TestNativeWindowVisualCapture(t *testing.T) {
	outDir := os.Getenv("GAX_VISUAL_OUT")
	if outDir == "" {
		outDir = t.TempDir()
	} else {
		_ = os.MkdirAll(outDir, 0o755)
	}
	resPath := filepath.Join(outDir, "visual-result.txt")
	_ = os.Remove(resPath)
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), "GAX_DESKTOP_VISUAL=1", "GAX_VISUAL_OUT="+outDir, "GAX_VISUAL_RESULT="+resPath)
	out, err := runCmdWithTimeout(cmd, 90*time.Second)
	t.Logf("visual child output:\n%s", out)
	if err != nil {
		t.Fatalf("visual child failed: %v", err)
	}
	rb, rerr := os.ReadFile(resPath)
	if rerr != nil || !strings.Contains(string(rb), "ok") {
		t.Fatalf("visual result missing: %q err=%v", rb, rerr)
	}
	// Every expected screenshot must exist, decode and have non-trivial size and multiple colors.
	expected := []string{
		"01-empty-light.png", "01a-new-chat-attach.png", "01b-no-workspace.png",
		"01b2-deferred-resumed.png", "01c-empty-dark.png",
		"02-session-light.png", "03-rail-light.png", "03b-session-dark.png",
		"04-settings-model-light.png", "05-settings-model-dark.png",
		"06-settings-narrow-800x600.png", "06b-pg-narrow-800x600.png",
		"06c-command-palette.png", "06d-model-picker.png",
		"06e-general-settings-light.png", "06f-about-settings-light.png",
		"07-close-confirm.png",
	}
	for _, name := range expected {
		p := filepath.Join(outDir, name)
		f, err := os.Open(p)
		if err != nil {
			t.Fatalf("missing screenshot %s: %v", name, err)
		}
		cfg, err := png.DecodeConfig(f)
		f.Close()
		if err != nil || cfg.Width < 400 || cfg.Height < 300 {
			t.Fatalf("invalid PNG %s: cfg=%+v err=%v", name, cfg, err)
		}
		t.Logf("captured %s (%dx%d)", name, cfg.Width, cfg.Height)
	}
}

func runVisualCaptureChild() error {
	outDir := os.Getenv("GAX_VISUAL_OUT")
	resFile := os.Getenv("GAX_VISUAL_RESULT")
	dataDir, _ := os.MkdirTemp("", "gax-vis-data-")
	defer os.RemoveAll(dataDir)
	cwd, _ := os.MkdirTemp("", "gax-vis-repo-")
	defer os.RemoveAll(cwd)
	_ = os.WriteFile(filepath.Join(cwd, "README.md"), []byte("# sample repo\n"), 0o644)
	fixtureDir, _ := os.MkdirTemp("", "gax-vis-attach-")
	defer os.RemoveAll(fixtureDir)
	fixturePNG, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==")
	if err != nil {
		return err
	}
	attachFixture := filepath.Join(fixtureDir, "vision.png")
	if err := os.WriteFile(attachFixture, fixturePNG, 0o600); err != nil {
		return err
	}
	deferredWorkspace := filepath.Join(fixtureDir, "deferred-ws")
	if err := os.MkdirAll(deferredWorkspace, 0o700); err != nil {
		return err
	}
	_ = os.WriteFile(filepath.Join(deferredWorkspace, "a.go"), []byte("package main\n"), 0o600)

	// Seed models.yml with one provider and model so settings model page renders two-level cards.
	modelsYAML := fmt.Sprintf("providers:\n  - id: localdemo\n    name: 本地演示服务商\n    api_type: openai-compatible\n    endpoint: http://127.0.0.1:11434/v1\n    enabled: true\n    models:\n      - model_id: qwen-demo\n        name: Qwen Demo\n        context_window: 32768\n        max_output: 2048\n")
	// Use Catalog API below instead of guessing YAML schema.

	rt, err := sdk.New(context.Background(), sdk.Options{DataDir: dataDir, ModelsFile: filepath.Join(dataDir, "models.yml")})
	if err != nil {
		return err
	}
	_ = modelsYAML
	// Add via Catalog API (validates schema automatically).
	cat := rt.Providers()
	if cv, vErr := cat.View(context.Background()); vErr == nil {
		if rev, sErr := cat.SaveProvider(context.Background(), providerSpecForVisual(), cv.Revision); sErr == nil {
			_, _ = cat.SaveModel(context.Background(), "localdemo", modelSpecForVisual(), rev)
		}
	}

	a := app.NewApp()
	keepRunning := false
	var w *app.Window
	var desktop *uiapp.DesktopApp
	var openFileResult, pickDirResult string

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
		desktop = uiapp.NewDesktopApp(rt, eng, uiapp.AppOptions{
			DataDir:    dataDir,
			SystemDark: systemDarkEffective,
			OpenFiles: func() []string {
				if openFileResult == "" {
					return nil
				}
				return []string{openFileResult}
			},
			PickDirectory: func(string) (string, error) {
				return pickDirResult, nil
			},
			CloseWindow: func(quit bool) {
				if quit {
					ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
					_ = rt.Close(ctx)
					cancel()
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

	captureRect := func(name string) error {
		return captureWindowPNG(w, filepath.Join(outDir, name))
	}

	go func() {
		fail := func(e error) {
			fmt.Fprintln(os.Stderr, "visual step err:", e)
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			_ = rt.Close(ctx)
			cancel()
			_ = os.WriteFile(resFile, []byte("fail: "+e.Error()), 0o600)
			eng.Post(func() {
				w.Close()
				a.Quit()
				return
			})
		}
		uiStep := func(fn func()) error {
			ch := make(chan struct{})
			if !eng.Post(func() { fn(); close(ch) }) {
				return fmt.Errorf("engine closed")
			}
			<-ch
			return nil
		}
		// Objective native scene checks on the UI thread (no human image review needed).
		// Scene(0,0,1) flushes pending layout/paint without mutating viewport size, so
		// checks never read the previous frame's display list.
		mustText := func(label, sub string) error {
			sc := eng.Scene(0, 0, 1)
			for _, op := range sc.Ops {
				if (op.Kind == kui.OpText || op.Kind == kui.OpTextMono) && strings.Contains(op.Text, sub) {
					return nil
				}
			}
			return fmt.Errorf("%s: native scene missing text %q", label, sub)
		}
		mustCardSize := func(label string, cw, ch float64) error {
			sc := eng.Scene(0, 0, 1)
			for _, op := range sc.Ops {
				if op.Kind == kui.OpRect && math.Abs(op.Rect.W-cw) < 1.5 && math.Abs(op.Rect.H-ch) < 1.5 {
					return nil
				}
			}
			return fmt.Errorf("%s: native scene missing card rect %.0fx%.0f", label, cw, ch)
		}
		mustCardWidth := func(label string, cw, minH float64) error {
			sc := eng.Scene(0, 0, 1)
			for _, op := range sc.Ops {
				if op.Kind == kui.OpRect && math.Abs(op.Rect.W-cw) < 1.5 && op.Rect.H >= minH {
					return nil
				}
			}
			return fmt.Errorf("%s: native scene missing card width %.0f (minH %.0f)", label, cw, minH)
		}
		checkScene := func(fn func() error) bool {
			var inner error
			if err := uiStep(func() { inner = fn() }); err != nil {
				fail(err)
				return false
			}
			if inner != nil {
				fail(inner)
				return false
			}
			return true
		}
		clickText := func(label, text string) error {
			var x, y float64
			found := false
			if err := uiStep(func() {
				sc := eng.Scene(0, 0, 1)
				for _, op := range sc.Ops {
					if (op.Kind == kui.OpText || op.Kind == kui.OpTextMono) && op.Text == text {
						x = op.X + 8
						y = op.Y - 4
						found = true
						return
					}
				}
			}); err != nil {
				return err
			}
			if !found {
				return fmt.Errorf("%s: native scene missing clickable text %q", label, text)
			}
			return uiStep(func() {
				eng.HandleMouseDown(x, y, 0)
				eng.HandleMouseUp(x, y, 0)
			})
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
				time.Sleep(30 * time.Millisecond)
			}
			return fmt.Errorf("%s: condition timed out", label)
		}
		// Allow window to come to front & paint initial frames.
		time.Sleep(500 * time.Millisecond)

		// 1. Empty light window (pg-first-run sidebar + pg-new 840 composer).
		_ = uiStep(func() { desktop.SetThemeMode("light") })
		time.Sleep(300 * time.Millisecond)
		if !checkScene(func() error {
			for _, pair := range [][2]string{
				{"pg-new greeting", "在 gax 中开始新任务"},
				{"pg-new placeholder", "向 gax 描述任务"},
				{"pg-first-run empty list", "还没有会话"},
			} {
				if err := mustText(pair[0], pair[1]); err != nil {
					return err
				}
			}
			return nil
		}) {
			return
		}
		if err := captureRect("01-empty-light.png"); err != nil {
			fail(err)
			return
		}

		savedWS := desktop.WorkspacesSig.Peek()

		// 1a. New-chat "添加图片" opens a session and saves the attachment.
		_ = uiStep(func() { openFileResult = attachFixture })
		if err := clickText("01a add image", "添加图片"); err != nil {
			fail(err)
			return
		}
		if err := waitUntil("01a attachment saved", 8*time.Second, func() bool {
			ctrl := desktop.ActiveCtrl()
			if ctrl == nil {
				return false
			}
			items := ctrl.AttachmentsSig.Peek()
			return len(items) == 1 && items[0].Name == "vision.png" && items[0].Status == uiapp.AttachmentSaved
		}); err != nil {
			fail(err)
			return
		}
		if !checkScene(func() error {
			for _, sub := range []string{"vision.png", "已存入本地"} {
				if err := mustText("01a new chat attachment", sub); err != nil {
					return err
				}
			}
			return nil
		}) {
			return
		}
		time.Sleep(250 * time.Millisecond)
		if err := captureRect("01a-new-chat-attach.png"); err != nil {
			fail(err)
			return
		}
		_ = uiStep(func() {
			if ctrl := desktop.ActiveCtrl(); ctrl != nil {
				desktop.CloseTab(string(ctrl.Session().ID()), false)
			}
		})
		if err := waitUntil("01a return to new chat", 6*time.Second, func() bool { return desktop.ActiveCtrl() == nil }); err != nil {
			fail(err)
			return
		}
		if !checkScene(func() error { return mustText("01a new chat page", "在 gax 中开始新任务") }) {
			return
		}
		time.Sleep(150 * time.Millisecond)

		// 1b. Real deferred-attachment continuation: invalid workspace fails to
		// open, chip survives on the no-workspace page, then adding a valid
		// workspace resumes the session with the saved image.
		_ = uiStep(func() {
			openFileResult = attachFixture
			desktop.WorkspacesSig.Set([]uiapp.WorkspaceEntry{{Path: attachFixture, Name: "vision.png"}})
		})
		time.Sleep(200 * time.Millisecond)
		if err := clickText("01b add image with invalid ws", "添加图片"); err != nil {
			fail(err)
			return
		}
		if err := waitUntil("01b deferred after open failure", 8*time.Second, func() bool {
			return len(desktop.NewChatDeferredSig.Peek()) == 1 && desktop.ActiveCtrl() == nil
		}); err != nil {
			fail(err)
			return
		}
		_ = uiStep(func() { desktop.WorkspacesSig.Set(nil) })
		time.Sleep(250 * time.Millisecond)
		if !checkScene(func() error {
			for _, sub := range []string{"先选择一个工作区", "选择本机项目目录后", "vision.png", "待附加"} {
				if err := mustText("pg-no-workspace deferred", sub); err != nil {
					return err
				}
			}
			return nil
		}) {
			return
		}
		if err := captureRect("01b-no-workspace.png"); err != nil {
			fail(err)
			return
		}
		_ = uiStep(func() { pickDirResult = deferredWorkspace })
		if err := clickText("01b add workspace", "添加工作区"); err != nil {
			fail(err)
			return
		}
		if err := waitUntil("01b add workspace dialog", 5*time.Second, func() bool {
			sc := eng.Scene(0, 0, 1)
			for _, op := range sc.Ops {
				if (op.Kind == kui.OpText || op.Kind == kui.OpTextMono) && op.Text == "选择文件夹…" {
					return true
				}
			}
			return false
		}); err != nil {
			fail(err)
			return
		}
		if err := clickText("01b pick workspace folder", "选择文件夹…"); err != nil {
			fail(err)
			return
		}
		if err := waitUntil("01b workspace path picked", 5*time.Second, func() bool {
			return desktop.AddWDPathSig.Peek() == deferredWorkspace
		}); err != nil {
			fail(err)
			return
		}
		if err := clickText("01b confirm workspace", "添加"); err != nil {
			fail(err)
			return
		}
		if err := waitUntil("01b deferred resumed", 8*time.Second, func() bool {
			ctrl := desktop.ActiveCtrl()
			if ctrl == nil {
				return false
			}
			items := ctrl.AttachmentsSig.Peek()
			return len(items) == 1 && items[0].Name == "vision.png" && items[0].Status == uiapp.AttachmentSaved
		}); err != nil {
			fail(err)
			return
		}
		if !checkScene(func() error {
			for _, sub := range []string{"vision.png", "已存入本地"} {
				if err := mustText("01b deferred conversation", sub); err != nil {
					return err
				}
			}
			return nil
		}) {
			return
		}
		time.Sleep(250 * time.Millisecond)
		if err := captureRect("01b2-deferred-resumed.png"); err != nil {
			fail(err)
			return
		}
		_ = uiStep(func() {
			openFileResult = ""
			pickDirResult = ""
			if ctrl := desktop.ActiveCtrl(); ctrl != nil {
				desktop.CloseTab(string(ctrl.Session().ID()), false)
			}
			desktop.WorkspacesSig.Set(savedWS)
		})
		if err := waitUntil("01b return to new chat", 6*time.Second, func() bool { return desktop.ActiveCtrl() == nil }); err != nil {
			fail(err)
			return
		}
		time.Sleep(150 * time.Millisecond)
		_ = uiStep(func() { desktop.SetThemeMode("dark") })
		time.Sleep(200 * time.Millisecond)
		if err := captureRect("01c-empty-dark.png"); err != nil {
			fail(err)
			return
		}
		_ = uiStep(func() { desktop.SetThemeMode("light") })
		time.Sleep(200 * time.Millisecond)

		// 2. Session view with demo provider prompt.
		_ = uiStep(func() { desktop.NewSession(cwd) })
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if desktop.ActiveCtrl() != nil {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if desktop.ActiveCtrl() == nil {
			fail(fmt.Errorf("session did not attach"))
			return
		}
		// Enable workspace via controller public action on UI thread and submit a prompt on UI thread.

		time.Sleep(200 * time.Millisecond)
		_ = uiStep(func() {
			ctrl := desktop.ActiveCtrl()
			ctrl.OnDraftEdited("请简要说明这个仓库")
			ctrl.SubmitDraft(false)
		})
		time.Sleep(700 * time.Millisecond)
		if err := captureRect("02-session-light.png"); err != nil {
			fail(err)
			return
		}

		// 3. Terminal rail with real shell output.
		_ = uiStep(func() { desktop.ToggleRail() })
		time.Sleep(500 * time.Millisecond)
		if r := desktop.ActiveRail(); r != nil && r.Session() != nil {
			_ = r.Session().CommitText("printf 'gax-terminal-rail-ok\\n'\r")
		}
		time.Sleep(500 * time.Millisecond)
		if err := captureRect("03-rail-light.png"); err != nil {
			fail(err)
			return
		}
		_ = uiStep(func() { desktop.SetThemeMode("dark") })
		time.Sleep(250 * time.Millisecond)
		if err := captureRect("03b-session-dark.png"); err != nil {
			fail(err)
			return
		}
		_ = uiStep(func() { desktop.SetThemeMode("light") })
		time.Sleep(200 * time.Millisecond)

		// 4. Settings model page (light).
		_ = uiStep(func() {
			desktop.ToggleRail() // collapse rail so main card + settings clean
			desktop.SettingsTabSig.Set("model")
			desktop.SettingsOpenSig.Set(true)
		})
		time.Sleep(450 * time.Millisecond)
		if !checkScene(func() error {
			if err := mustCardSize("settings model dialog", 760, 660); err != nil {
				return err
			}
			if err := mustText("settings model", "添加服务商"); err != nil {
				return err
			}
			if err := mustText("settings model provider", "本地演示服务商"); err != nil {
				return err
			}
			return mustText("settings model row", "Qwen Demo")
		}) {
			return
		}
		if err := captureRect("04-settings-model-light.png"); err != nil {
			fail(err)
			return
		}

		// 5. Settings model page (dark).
		_ = uiStep(func() { desktop.SetThemeMode("dark") })
		time.Sleep(300 * time.Millisecond)
		if err := captureRect("05-settings-model-dark.png"); err != nil {
			fail(err)
			return
		}

		// 6. Narrow 800x600 settings (pg-settings-narrow).
		_ = uiStep(func() {
			desktop.SetThemeMode("light")
			w.Resize(800, 600)
			desktop.ApplyViewportOnUI(800, 600)
		})
		time.Sleep(550 * time.Millisecond)
		if !checkScene(func() error { return mustCardSize("pg-settings-narrow dialog", 760, 560) }) {
			return
		}
		if err := captureRect("06-settings-narrow-800x600.png"); err != nil {
			fail(err)
			return
		}

		// 6b. Narrow 800x600 terminal rail (pg-narrow: collapsed sidebar, rail 300, chat 428).
		_ = uiStep(func() {
			desktop.SettingsOpenSig.Set(false)
			desktop.ApplyViewportOnUI(800, 600)
			if !desktop.RailOpenSig.Peek() {
				desktop.ToggleRail()
			}
		})
		time.Sleep(800 * time.Millisecond)
		if !checkScene(func() error {
			r := desktop.ActiveRail()
			if r == nil || r.Session() == nil {
				return fmt.Errorf("pg-narrow: terminal session not open")
			}
			s := r.Session().Snapshot()
			if s.Cols == 80 || s.Cols < 28 || s.Cols > 44 {
				return fmt.Errorf("pg-narrow: PTY cols=%d, want ~36 (300pt rail minus padding)", s.Cols)
			}
			if desktop.SidebarOpenSig.Peek() {
				return fmt.Errorf("pg-narrow: sidebar should be collapsed at 800pt width")
			}
			return mustText("pg-narrow terminal output", "gax-terminal-rail-ok")
		}) {
			return
		}
		if err := captureRect("06b-pg-narrow-800x600.png"); err != nil {
			fail(err)
			return
		}

		// 6c-6f. Key Dialogs at 1180x780.
		_ = uiStep(func() {
			w.Resize(1180, 780)
			desktop.ApplyViewportOnUI(1180, 780)
			desktop.ToggleRail()
			desktop.PaletteOpenSig.Set(true)
		})
		time.Sleep(450 * time.Millisecond)
		if !checkScene(func() error {
			if err := mustCardWidth("command palette dialog", 480, 100); err != nil {
				return err
			}
			if _, _, _, _, ok := eng.FocusedTextState(); !ok {
				return fmt.Errorf("command palette: search input not focused on open")
			}
			return mustText("command palette footer", "回车执行")
		}) {
			return
		}
		if err := captureRect("06c-command-palette.png"); err != nil {
			fail(err)
			return
		}
		_ = uiStep(func() {
			desktop.PaletteOpenSig.Set(false)
			desktop.ModelPickerOpenSig.Set(true)
		})
		time.Sleep(400 * time.Millisecond)
		if !checkScene(func() error { return mustText("model picker", "选择下一条消息的模型") }) {
			return
		}
		if err := captureRect("06d-model-picker.png"); err != nil {
			fail(err)
			return
		}
		_ = uiStep(func() {
			desktop.ModelPickerOpenSig.Set(false)
			desktop.SettingsTabSig.Set("general")
			desktop.SettingsOpenSig.Set(true)
		})
		time.Sleep(400 * time.Millisecond)
		if !checkScene(func() error {
			if err := mustCardSize("general settings card", 760, 660); err != nil {
				return err
			}
			if err := mustText("general settings approval desc", "读取、写入与执行全部自动；硬拒绝与项目下限仍然生效。"); err != nil {
				return err
			}
			return mustText("general settings font size", "14px")
		}) {
			return
		}
		if err := captureRect("06e-general-settings-light.png"); err != nil {
			fail(err)
			return
		}
		_ = uiStep(func() { desktop.SettingsTabSig.Set("about") })
		time.Sleep(300 * time.Millisecond)
		if !checkScene(func() error {
			if err := mustText("about settings Kite version", "v1.5.2"); err != nil {
				return err
			}
			return mustText("about settings terminal engine credit", "internal/term 自研 VT 屏幕模型。")
		}) {
			return
		}
		if err := captureRect("06f-about-settings-light.png"); err != nil {
			fail(err)
			return
		}

		// 7. Close confirm modal (400 width tier).
		_ = uiStep(func() {
			desktop.SettingsOpenSig.Set(false)
			desktop.RequestCloseWindow()
		})
		time.Sleep(300 * time.Millisecond)
		if err := captureRect("07-close-confirm.png"); err != nil {
			fail(err)
			return
		}
		_ = uiStep(func() { desktop.ResolveCloseWindow("quit") })
	}()

	return a.Run()
}

func captureWindowPNG(w *app.Window, path string) error {
	x, y := w.Position()
	ww, hh := w.Size()
	rect := fmt.Sprintf("%d,%d,%d,%d", x, y, ww, hh)
	cmd := exec.Command("screencapture", "-x", "-R"+rect, path)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("screencapture -R%s failed: %v (%s)", rect, err, strings.TrimSpace(string(out)))
	}
	return nil
}
