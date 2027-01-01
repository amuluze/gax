package ui

import (
	"context"
	"testing"

	"github.com/amu/gax/internal/termhost"
	"github.com/amu/gax/sdk"
	kui "github.com/amuluze/kite/ui"
)

// TestTerminalExitClosesRailAndNextOpenStartsFreshShell drives the real PTY:
// typing exit ends the shell, the rail closes, the workspace session is dropped,
// and reopening the terminal starts a fresh login shell instead of showing the
// old exited screen.
func TestTerminalExitClosesRailAndNextOpenStartsFreshShell(t *testing.T) {
	r, dataDir := newUITestRuntime(t, &uiScriptProvider{}, nil)
	cwd := t.TempDir()
	sess, err := r.Open(t.Context(), sdk.OpenOptions{CWD: cwd, Interactive: true, Model: "fake/m1"})
	if err != nil {
		t.Fatal(err)
	}
	pool := termhost.NewPool(func(cwd string) termhost.Config {
		return termhost.Config{Shell: "/bin/sh"}
	})
	defer pool.CloseAll(context.Background())

	var app *DesktopApp
	tester := kui.NewTester(func() {
		eng := kui.CurrentContext().Engine()
		app = NewDesktopApp(r, eng, AppOptions{DataDir: dataDir, Pool: pool})
		app.attachSessionOnUI(sess, true)
		app.BuildRootView()
	}, 1180, 780)
	ctrl := app.ActiveCtrl()
	pumpTesterUntil(t, tester, "session baseline", func() bool {
		return ctrl != nil && ctrl.SnapSig.Peek().Stamp.At.Instance != ""
	})

	app.ToggleRail()
	pumpTesterUntil(t, tester, "terminal rail opened with PTY", func() bool {
		return app.RailOpenSig.Peek() && app.rails[cwd] != nil && app.rails[cwd].Session() != nil
	})
	firstRail := app.rails[cwd]
	firstSession := firstRail.Session()
	if tester.FindKey("term-canvas") == nil {
		t.Fatal("terminal canvas missing after opening rail")
	}

	if err := firstSession.CommitText("exit\r"); err != nil {
		t.Fatalf("write exit to PTY: %v", err)
	}
	pumpTesterUntil(t, tester, "exit closes terminal rail and drops session", func() bool {
		return !app.RailOpenSig.Peek() && app.rails[cwd] == nil && pool.Peek(cwd) == nil
	})
	if tester.FindKey("term-canvas") != nil {
		t.Fatal("terminal canvas still mounted after shell exit")
	}
	if firstSession.Snapshot().Exited == false {
		t.Fatal("first shell did not exit")
	}

	app.ToggleRail()
	pumpTesterUntil(t, tester, "reopening terminal starts a fresh shell", func() bool {
		r := app.rails[cwd]
		return app.RailOpenSig.Peek() && r != nil && r != firstRail && r.Session() != nil && r.Session() != firstSession && !r.ExitedSig.Peek()
	})
	second := app.rails[cwd]
	if pool.Peek(cwd) != second.Session() {
		t.Fatal("fresh rail session is not the pooled workspace terminal")
	}
	if tester.FindKey("term-canvas") == nil {
		t.Fatal("terminal canvas missing after reopening rail")
	}

	// Collapsing the rail keeps the PTY alive, but an exit while collapsed
	// still drops the workspace session without reopening the rail.
	app.ToggleRail()
	if app.RailOpenSig.Peek() {
		t.Fatal("rail still open after collapse")
	}
	if err := second.Session().CommitText("false\rexit\r"); err != nil {
		t.Fatalf("write failed-then-exit to PTY: %v", err)
	}
	pumpTesterUntil(t, tester, "collapsed terminal exit drops session", func() bool {
		return !app.RailOpenSig.Peek() && app.rails[cwd] == nil && pool.Peek(cwd) == nil
	})
}
