//go:build desktop

package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/amu/gax/internal/skills"
	uiapp "github.com/amu/gax/internal/ui"
	"github.com/amu/gax/sdk"
	"github.com/amu/gax/sdk/message"
	"github.com/amuluze/kite/app"
	kui "github.com/amuluze/kite/ui"
)

func init() { runtime.LockOSThread() }

func entry() { os.Exit(desktopEntryPoint(os.Args[1:], os.Stdin, os.Stdout, os.Stderr)) }

// desktopEntryPoint routes explicit print/chat/sessions subcommands or --headless
// to pure Headless runHeadless; otherwise starts the Kite desktop window.
func desktopEntryPoint(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if headless, rest := wantsHeadless(args); headless {
		return runHeadless(rest, stdin, stdout, stderr)
	}
	return runDesktop(args, stdout, stderr)
}

func wantsHeadless(args []string) (bool, []string) {
	headlessFlag := false
	rest := make([]string, 0, len(args))
	for _, a := range args {
		if a == "--headless" || a == "-headless" {
			headlessFlag = true
			continue
		}
		rest = append(rest, a)
	}
	skipNext := false
	subCmd := false
	for _, a := range rest {
		if skipNext {
			skipNext = false
			continue
		}
		if a == "--data-dir" || a == "--cwd" || a == "-data-dir" || a == "-cwd" {
			skipNext = true
			continue
		}
		if strings.HasPrefix(a, "-") {
			continue
		}
		subCmd = a == "print" || a == "chat" || a == "sessions"
		break // first positional argument decides
	}
	return headlessFlag || subCmd, rest
}

func runDesktop(args []string, stdout, stderr io.Writer) int {
	dataDir := ""
	cwd, _ := os.Getwd()
	resumeID := ""
	for i := 0; i < len(args); i++ {
		a := args[i]
		next := func() string {
			if i+1 < len(args) {
				i++
				return args[i]
			}
			return ""
		}
		switch a {
		case "--data-dir", "-data-dir":
			dataDir = next()
		case "--cwd", "-cwd":
			cwd = next()
		case "--resume", "-resume":
			resumeID = next()
		case "-h", "--help":
			fmt.Fprintln(stdout, "gax desktop: run without print/chat/sessions (or pass --headless for CLI mode). Flags: --data-dir <dir> --cwd <dir> --resume <sessionID>")
			return 0
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	rt, err := sdk.New(ctx, sdk.Options{DataDir: dataDir})
	cancel()
	if err != nil {
		fmt.Fprintf(stderr, "gax: 初始化运行时失败：%v\n", err)
		return 1
	}
	if cwd == "" || cwd == "/" {
		if home, herr := os.UserHomeDir(); herr == nil && home != "" {
			cwd = home
		}
	}

	// Skill metadata for command palette index (read-only index).
	skCtx, skCancel := context.WithTimeout(context.Background(), 3*time.Second)
	ix, _ := skills.Build(skCtx, skills.Options{WorkspaceCWD: cwd})
	skCancel()

	var closeRTOnce sync.Once
	var darkWatchOnce sync.Once
	darkWatchStop := make(chan struct{})
	stopDarkWatch := func() {
		darkWatchOnce.Do(func() { close(darkWatchStop) })
	}
	closeRT := func() {
		closeRTOnce.Do(func() {
			stopDarkWatch()
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			_ = rt.Close(ctx)
			cancel()
		})
	}
	a := app.NewApp()
	keepRunning := false
	var w *app.Window
	var desktop *uiapp.DesktopApp

	cfg := app.Config{
		Title:                          "gax",
		Width:                          1180,
		Height:                         780,
		MinWidth:                       800,
		MinHeight:                      600,
		Resizable:                      true,
		TitleBarStyle:                  app.TitleBarHidden,
		TerminateAfterLastWindowClosed: &keepRunning,
	}
	cfg.OnShouldClose = func() bool {
		// Intercept window close and Cmd+Q (applicationShouldTerminate -> OnShouldClose).
		// Never block main thread here: present confirmation and cancel default close.
		if desktop != nil {
			desktop.RequestCloseWindow()
		}
		return false
	}

	view := func() {
		// Runs exactly once on the main UI thread: Engine.Build right after
		// NewWindow forces the first (and only) build before resume and viewport
		// polling below.
		eng := kui.CurrentContext().Engine()
		if eng == nil {
			return
		}
		desktop = uiapp.NewDesktopApp(rt, eng, uiapp.AppOptions{
			DataDir:    dataDir,
			InitialCWD: cwd,
			SkillMetas: ix.Metas(),
			SystemDark: systemDarkEffective,
			CloseWindow: func(quit bool) {
				// Runs on main/UI thread after cleanup has completed. AppKit terminate: may
				// exit process without returning from Run, so close runtime BEFORE Quit.
				stopDarkWatch()
				if quit {
					closeRT()
				}
				if w != nil {
					w.Close()
				}
				if quit {
					a.Quit()
				}
			},
			SetThemeMode: func(mode string) {
				if w == nil {
					return
				}
				switch mode {
				case "light":
					w.SetThemeMode(app.ThemeLight)
				case "dark":
					w.SetThemeMode(app.ThemeDark)
				default:
					w.SetThemeMode(app.ThemeSystem)
				}
			},
			ReadClipboardImage: readClipboardImage,
			OpenFiles: func() []string {
				if w == nil {
					return nil
				}
				paths, err := w.OpenFile(app.FileDialogOptions{
					Title:         "添加图片",
					Extensions:    []string{"png", "jpg", "jpeg", "webp", "gif"},
					AllowMultiple: true,
				})
				if err != nil {
					return nil
				}
				return paths
			},
			PickDirectory: func(initialDir string) (string, error) {
				if w == nil {
					return "", nil
				}
				paths, err := w.OpenFile(app.FileDialogOptions{
					Title:            "选择工作区文件夹",
					Prompt:           "选择",
					Directory:        initialDir,
					AllowDirectories: true,
				})
				if err != nil {
					return "", err
				}
				if len(paths) == 0 {
					return "", nil
				}
				return paths[0], nil
			},
		})
		_ = desktop.BuildRootView()
	}

	w, err = a.NewWindow(cfg, view)
	if err != nil {
		closeCtx, cc := context.WithTimeout(context.Background(), 5*time.Second)
		_ = rt.Close(closeCtx)
		cc()
		fmt.Fprintf(stderr, "gax: 创建桌面窗口失败：%v\n", err)
		return 1
	}
	// Kite builds the view closure lazily on the first scene; run it now so
	// desktop is non-nil before starting viewport polling, resume and the
	// system appearance watcher below.
	if eng := w.Engine(); eng != nil {
		eng.Build()
	}
	// Align native traffic lights with the custom 44pt header row; re-apply on
	// the first main-thread UI tick after the run loop starts.
	alignWindowTrafficLights(cfg.Title, uiapp.TitleBarHeight)
	if eng := w.Engine(); eng != nil {
		title := cfg.Title
		_ = eng.Post(func() { alignWindowTrafficLights(title, uiapp.TitleBarHeight) })
	}
	if resumeID != "" && desktop != nil {
		eng := w.Engine()
		if eng != nil && !eng.Post(func() {
			desktop.ResumeSession(message.SessionID(resumeID), false)
		}) {
			// Engine closed immediately — fall through to Run/cleanup.
		}
	}
	if desktop != nil && w != nil {
		eng := w.Engine()
		// Window size changes are sampled on main thread inside engine.Post; callback
		// only posts tick back and never touches Signal or AppKit off-main-thread.
		var tick func()
		tick = func() {
			ww, hh := w.Size()
			if ww > 0 && hh > 0 {
				desktop.ApplyViewportOnUI(float64(ww), float64(hh))
			}
			time.AfterFunc(200*time.Millisecond, func() {
				if eng != nil {
					_ = eng.Post(tick)
				}
			})
		}
		time.AfterFunc(100*time.Millisecond, func() {
			if eng != nil {
				_ = eng.Post(tick)
			}
		})
		go func() {
			last := systemDarkEffective()
			tk := time.NewTicker(2 * time.Second)
			defer tk.Stop()
			for {
				select {
				case <-darkWatchStop:
					return
				case <-tk.C:
					d := systemDarkEffective()
					if d != last {
						last = d
						if !eng.Post(func() { desktop.SetSystemDark(d) }) {
							return
						}
					}
				}
			}
		}()
	}
	if err := a.Run(); err != nil {
		closeCtx, cc := context.WithTimeout(context.Background(), 5*time.Second)
		_ = rt.Close(closeCtx)
		cc()
		fmt.Fprintf(stderr, "gax: 桌面运行错误：%v\n", err)
		return 1
	}
	stopDarkWatch()
	closeCtx, cc := context.WithTimeout(context.Background(), 5*time.Second)
	_ = rt.Close(closeCtx)
	cc()
	return 0
}

// systemDarkEffective reads macOS global appearance without blocking UI on failure.
func systemDarkEffective() bool {
	if runtime.GOOS != "darwin" {
		return false
	}
	out, err := exec.Command("/usr/bin/defaults", "read", "-g", "AppleInterfaceStyle").Output()
	return err == nil && strings.Contains(string(out), "Dark")
}
