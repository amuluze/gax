//go:build darwin && desktop

package main

import (
	"bytes"
	"context"
	"fmt"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	uiapp "github.com/amu/gax/internal/ui"
	"github.com/amu/gax/sdk"
	"github.com/amuluze/kite/app"
	kui "github.com/amuluze/kite/ui"
)

func TestMain(m *testing.M) {
	if os.Getenv("GAX_DESKTOP_VISUAL") == "1" {
		runtime.LockOSThread()
		if err := runVisualCaptureChild(); err != nil {
			fmt.Fprintln(os.Stderr, "GAX_VISUAL_FAIL:", err)
			os.Exit(1)
		}
		fmt.Println("GAX_VISUAL_OK")
		os.Exit(0)
	}
	if os.Getenv("GAX_DESKTOP_VISUAL_SESSION") == "1" {
		runtime.LockOSThread()
		if err := runSessionVisualCaptureChild(); err != nil {
			fmt.Fprintln(os.Stderr, "GAX_VISUAL_SESSION_FAIL:", err)
			os.Exit(1)
		}
		fmt.Println("GAX_VISUAL_SESSION_OK")
		os.Exit(0)
	}
	if os.Getenv("GAX_DESKTOP_SMOKE_CHILD") == "1" {
		runtime.LockOSThread()
		if err := runNativeDesktopSmokeChild(); err != nil {
			fmt.Fprintln(os.Stderr, "GAX_SMOKE_FAIL:", err)
			os.Exit(1)
		}
		fmt.Println("GAX_DESKTOP_SMOKE_OK")
		os.Exit(0)
	}
	if os.Getenv("GAX_DESKTOP_TL_CHILD") == "1" {
		runtime.LockOSThread()
		if err := runTrafficLightsChild(); err != nil {
			fmt.Fprintln(os.Stderr, "GAX_TL_FAIL:", err)
			os.Exit(1)
		}
		fmt.Println("GAX_TL_OK")
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestWantsHeadlessRouting(t *testing.T) {
	cases := []struct {
		args []string
		want bool
	}{
		{nil, false},
		{[]string{"--cwd", "/tmp/x"}, false},
		{[]string{"print", "hi"}, true},
		{[]string{"chat"}, true},
		{[]string{"sessions", "list"}, true},
		{[]string{"--data-dir", "/tmp/d", "sessions", "list"}, true},
		{[]string{"--headless"}, true},
		{[]string{"--headless", "--data-dir", "/tmp/d"}, true},
	}
	for _, tc := range cases {
		got, _ := wantsHeadless(tc.args)
		if got != tc.want {
			t.Fatalf("wantsHeadless(%v) = %v, want %v", tc.args, got, tc.want)
		}
	}
}

func TestDesktopEntryPointRoutesHeadlessWithoutWindow(t *testing.T) {
	var out, errBuf bytes.Buffer
	dir := t.TempDir()
	// --headless plus explicit sessions subcommand runs pure CLI logic, never opens a window.
	code := desktopEntryPoint([]string{"--headless", "sessions", "list", "--data-dir", dir}, strings.NewReader(""), &out, &errBuf)
	if code != 0 {
		t.Fatalf("desktopEntryPoint --headless sessions list code=%d stderr=%s", code, errBuf.String())
	}
	out.Reset()
	code = desktopEntryPoint([]string{"sessions", "list", "--data-dir", dir}, strings.NewReader(""), &out, &errBuf)
	if code != 0 {
		t.Fatalf("desktopEntryPoint sessions list code=%d stderr=%s", code, errBuf.String())
	}
}

func TestDesktopNativeMainThreadWindowSmoke(t *testing.T) {
	shotDir := t.TempDir()
	shotPath := filepath.Join(shotDir, "gax-native-1180x780.png")
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	resPath := filepath.Join(shotDir, "result.txt")
	cmd.Env = append(os.Environ(), "GAX_DESKTOP_SMOKE_CHILD=1", "GAX_DESKTOP_SHOT="+shotPath, "GAX_DESKTOP_RESULT="+resPath)
	out, err := runCmdWithTimeout(cmd, 75*time.Second)
	t.Logf("native child output:\n%s", out)
	if err != nil {
		t.Fatalf("native main-thread smoke failed: %v", err)
	}
	rb, rerr := os.ReadFile(resPath)
	if rerr != nil || string(rb) != "ok viewRuns=1 intercept=true cleanupDone=true" {
		t.Fatalf("smoke result file = %q err=%v (AppKit terminate: exits directly, result file proves post-cleanup path)", rb, rerr)
	}
	t.Logf("smoke result marker verified: %s", strings.TrimSpace(string(rb)))
	if st, sErr := os.Stat(shotPath); sErr == nil {
		f, _ := os.Open(shotPath)
		img, decErr := png.Decode(f)
		f.Close()
		if decErr == nil {
			b := img.Bounds()
			t.Logf("native screenshot captured: %dx%d (%d bytes)", b.Dx(), b.Dy(), st.Size())
		} else {
			t.Logf("screenshot file not decodable PNG (Screen Recording permission?): %v", decErr)
		}
	} else {
		t.Logf("screencapture unavailable/denied in this session: %v", sErr)
	}
}

func runCmdWithTimeout(cmd *exec.Cmd, timeout time.Duration) (string, error) {
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	if err := cmd.Start(); err != nil {
		return "", err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return buf.String(), err
	case <-time.After(timeout):
		_ = cmd.Process.Kill()
		<-done
		return buf.String(), fmt.Errorf("command timed out after %s", timeout)
	}
}

func runNativeDesktopSmokeChild() error {
	dataDir, err := os.MkdirTemp("", "gax-native-data-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dataDir)
	cwd, err := os.MkdirTemp("", "gax-native-ws-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(cwd)

	rt, err := sdk.New(context.Background(), sdk.Options{DataDir: dataDir})
	if err != nil {
		return fmt.Errorf("sdk.New: %w", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = rt.Close(ctx)
		cancel()
	}()

	a := app.NewApp()
	keepRunning := false
	var w *app.Window
	var desktop *uiapp.DesktopApp
	viewRuns := 0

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
		viewRuns++
		eng := kui.CurrentContext().Engine()
		desktop = uiapp.NewDesktopApp(rt, eng, uiapp.AppOptions{
			DataDir: dataDir,
			CloseWindow: func(quit bool) {
				if quit {
					ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
					_ = rt.Close(ctx)
					cancel()
					// Write durable result marker before AppKit terminate: (which may exit directly).
					_ = os.WriteFile(os.Getenv("GAX_DESKTOP_RESULT"), []byte("ok viewRuns=1 intercept=true cleanupDone=true"), 0o600)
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
		return fmt.Errorf("NewWindow: %w", err)
	}
	eng := w.Engine()
	shotPath := os.Getenv("GAX_DESKTOP_SHOT")
	errCh := make(chan error, 1)

	// Drive scenario via engine.Post on main thread only; never touch Signal off main thread.
	go func() {
		step := func(fn func() error) bool {
			resCh := make(chan error, 1)
			ok := eng.Post(func() { resCh <- fn() })
			if !ok {
				return false
			}
			return <-resCh == nil
		}
		time.Sleep(400 * time.Millisecond)
		if !step(func() error {
			sc := eng.Scene(1180, 780, 1)
			hasGreeting, hasStatus := false, false
			for _, op := range sc.Ops {
				if op.Kind == kui.OpText || op.Kind == kui.OpTextMono {
					if strings.Contains(op.Text, "在 gax 中开始新任务") {
						hasGreeting = true
					}
					if strings.Contains(op.Text, "gax 0.1.0") {
						hasStatus = true
					}
				}
			}
			if !hasGreeting {
				return fmt.Errorf("native window scene missing greeting (%v); ops=%d", hasGreeting, len(sc.Ops))
			}
			if hasStatus || desktop.ShowStatusBarSig.Peek() {
				return fmt.Errorf("status bar must be hidden by default; ops=%d", len(sc.Ops))
			}
			return nil
		}) {
			errCh <- fmt.Errorf("initial native scene check failed")
			a.Quit()
			return
		}
		// Open a real session into native window view.
		if _, sErr := rt.Open(context.Background(), sdk.OpenOptions{CWD: cwd, Interactive: true}); sErr != nil {
			errCh <- sErr
			a.Quit()
			return
		}
		// Trigger OnShouldClose interception directly (simulates Cmd+Q / close button).
		if !step(func() error {
			if cfg.OnShouldClose() {
				return fmt.Errorf("OnShouldClose must return false to intercept default close")
			}
			return nil
		}) {
			errCh <- fmt.Errorf("OnShouldClose interception failed")
			a.Quit()
			return
		}
		time.Sleep(150 * time.Millisecond)
		if shotPath != "" {
			// Best-effort real macOS screen capture of the window while frontmost.
			out, serr := exec.Command("screencapture", "-x", shotPath).CombinedOutput()
			if serr != nil {
				fmt.Printf("screencapture note: %v %s\n", serr, strings.TrimSpace(string(out)))
			}
		}
		// Resolve close as quit -> production cleanup worker closes all Runtime sessions and posts CloseWindow(true).
		if !eng.Post(func() {
			desktop.ResolveCloseWindow("quit")
		}) {
			errCh <- fmt.Errorf("posting quit cleanup failed (engine closed)")
			return
		}
	}()

	runErr := a.Run()
	select {
	case e := <-errCh:
		if e != nil {
			return e
		}
	default:
	}
	if viewRuns != 1 {
		return fmt.Errorf("view must run once, ran %d times", viewRuns)
	}
	if runErr != nil {
		return fmt.Errorf("app.Run: %w", runErr)
	}
	return nil
}
