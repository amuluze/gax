package ui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/amu/gax/sdk"
	kui "github.com/amuluze/kite/ui"
)

// v113 pickerStub records the initialDir handed to the host folder picker and
// replays a scripted outcome (chosen path, cancel, or error).
type v113PickerStub struct {
	calls   []string
	chosen  string
	err     error
	initial string
}

func (p *v113PickerStub) pick(initialDir string) (string, error) {
	p.calls = append(p.calls, initialDir)
	p.initial = initialDir
	return p.chosen, p.err
}

// v113WaitWorkspacesFile pumps until workspaces.json satisfies pred AND the
// coalescing writer has gone quiet, then returns the last list. Reading the
// right content is not enough: the file is written as .tmp + rename by a
// background worker, and a later save (e.g. the auto-expand that follows an
// activation) may already have re-armed the writer while the previous write's
// content is still on disk. Returning then leaves the writer racing the
// TempDir cleanup ("directory not empty"). Callers that only need the
// content may pass a nil app to skip the writer wait.
func v113WaitWorkspacesFile(t *testing.T, tester *kui.Tester, app *DesktopApp, path string, desc string, pred func([]WorkspaceEntry) bool) []WorkspaceEntry {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var last []WorkspaceEntry
	satisfied := false
	for time.Now().Before(deadline) {
		tester.Pump()
		if !satisfied {
			if b, err := os.ReadFile(path); err == nil {
				var list []WorkspaceEntry
				if json.Unmarshal(b, &list) == nil {
					last = list
					satisfied = pred(list)
				}
			}
		}
		if satisfied {
			if app == nil || !app.workspaceWriterBusy() {
				return last
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("workspaces.json never satisfied %s (writer quiet=%v); last=%+v", desc, app == nil || !app.workspaceWriterBusy(), last)
	return nil
}

// v113WriteWorkspaces pre-seeds workspaces.json so loadInitialWorker keeps an
// exact, deterministic workspace list instead of registering os.Getwd().
func v113WriteWorkspaces(t *testing.T, dataDir string, entries []WorkspaceEntry) {
	t.Helper()
	b, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "workspaces.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestV113SidebarDragResizeClampsAtBothEnds drags the real sidebar-resize
// handle with pointer events and proves the published width is clamped to the
// documented 200–420 range and consumed by layout.
func TestV113SidebarDragResizeClampsAtBothEnds(t *testing.T) {
	r, dataDir := newUITestRuntime(t, &uiScriptProvider{}, nil)
	var app *DesktopApp
	tester := kui.NewTester(func() {
		app = NewDesktopApp(r, kui.CurrentContext().Engine(), AppOptions{DataDir: dataDir})
		app.BuildRootView()
	}, 1180, 780)
	app.ApplyViewportOnUI(1180, 780)
	tester.Pump()

	handle := tester.FindKey("sidebar-resize")
	if handle == nil {
		t.Fatal("sidebar-resize handle missing from sidebar layout")
	}
	if got := app.SidebarWidthSig.Peek(); got != 264.0 {
		t.Fatalf("default sidebar width = %v, want 264", got)
	}
	// Documented bounds (batches.md v1.13): sidebar 200–420, default 264.
	const wantMin, wantMax = 200.0, 420.0

	// dragBy presses the live handle (re-found after each width change) and
	// moves the pointer by dx; the handle publishes clamp(start+dx).
	dragBy := func(dx float64) float64 {
		t.Helper()
		h := tester.FindKey("sidebar-resize")
		if h == nil {
			t.Fatal("sidebar-resize handle disappeared mid-drag")
		}
		b := h.Bounds()
		x, y := b.X+b.W/2, b.Y+b.H/2
		tester.Drag(x, y, x+dx, y)
		tester.Pump()
		return app.SidebarWidthSig.Peek()
	}

	// In-range drag publishes exactly start+dx.
	if got := dragBy(40); got != 304.0 {
		t.Fatalf("drag +40 published width %v, want 304", got)
	}
	// Rightward overshoot clamps at the documented maximum.
	if got := dragBy(4000); got != wantMax {
		t.Fatalf("drag +4000 published width %v, want clamp at %v", got, wantMax)
	}
	if b := tester.FindKey("sidebar-resize").Bounds(); b.X != wantMax {
		t.Fatalf("sidebar layout width = %v (handle X), want %v", b.X, wantMax)
	}
	// Leftward overshoot clamps at the documented minimum.
	if got := dragBy(-4000); got != wantMin {
		t.Fatalf("drag -4000 published width %v, want clamp at %v", got, wantMin)
	}
	if b := tester.FindKey("sidebar-resize").Bounds(); b.X != wantMin {
		t.Fatalf("sidebar layout width = %v (handle X), want %v", b.X, wantMin)
	}
	// Dragging back up from the floor is not stuck at the clamp.
	if got := dragBy(30); got != wantMin+30 {
		t.Fatalf("drag +30 from floor published width %v, want %v", got, wantMin+30)
	}
}

// TestV113RailDragResizeClampsToViewportReserve proves the rail-resize handle
// grows the rail on leftward drag (sign -1) and that its ceiling is the
// viewport-derived reserve that keeps the main card at 320, which is tighter
// than the documented 640 maximum at this viewport.
func TestV113RailDragResizeClampsToViewportReserve(t *testing.T) {
	r, dataDir := newUITestRuntime(t, &uiScriptProvider{}, nil)
	var app *DesktopApp
	tester := kui.NewTester(func() {
		app = NewDesktopApp(r, kui.CurrentContext().Engine(), AppOptions{DataDir: dataDir})
		app.BuildRootView()
	}, 1180, 780)
	const vw, vh = 1180.0, 780.0
	app.ApplyViewportOnUI(vw, vh)
	// The rail handle mounts only while the rail is open for an active session.
	app.ActiveIDSig.Set("v113-rail-probe")
	app.RailOpenSig.Set(true)
	tester.Pump()

	if tester.FindKey("rail-resize") == nil {
		t.Fatal("rail-resize handle missing while rail open")
	}
	if got := app.RailWidthSig.Peek(); got != 400.0 {
		t.Fatalf("band default rail width = %v, want 400", got)
	}

	dragBy := func(dx float64) float64 {
		t.Helper()
		h := tester.FindKey("rail-resize")
		if h == nil {
			t.Fatal("rail-resize handle disappeared mid-drag")
		}
		b := h.Bounds()
		x, y := b.X+b.W/2, b.Y+b.H/2
		tester.Drag(x, y, x+dx, y)
		tester.Pump()
		return app.RailWidthSig.Peek()
	}

	// Documented bounds (batches.md v1.13): rail 260–640, main card min 320.
	const wantMin, documentedMax = 260.0, 640.0
	// Rightward drag shrinks the rail (sign -1) and clamps at the documented min.
	if got := dragBy(4000); got != wantMin {
		t.Fatalf("drag +4000 published rail width %v, want clamp at %v", got, wantMin)
	}
	// Leftward drag grows the rail only up to the viewport reserve that keeps
	// the main card at 320, which is tighter than the documented 640 here.
	wantMax := vw - (8.0 + 8.0 + 320.0 + app.SidebarWidthSig.Peek() + 8.0)
	if wantMax >= documentedMax {
		t.Fatalf("test viewport does not exercise the reserve ceiling: reserve=%v documentedMax=%v", wantMax, documentedMax)
	}
	if got := dragBy(-4000); got != wantMax {
		t.Fatalf("drag -4000 published rail width %v, want viewport reserve %v", got, wantMax)
	}
	// In-range rightward drag from the ceiling publishes exactly start-dx.
	if got := dragBy(40); got != wantMax-40 {
		t.Fatalf("drag +40 from ceiling published rail width %v, want %v", got, wantMax-40)
	}
}

// TestV113WorkspaceCollapseHidesSessionsAndPersists drives the sidebar
// workspace row: click collapses, the session list unmounts, the choice is
// persisted to workspaces.json, Enter re-expands, and activating a session in
// a collapsed workspace auto-expands it.
func TestV113WorkspaceCollapseHidesSessionsAndPersists(t *testing.T) {
	r, dataDir := newUITestRuntime(t, &uiScriptProvider{}, nil)
	cwd := t.TempDir()
	sess, err := r.Open(t.Context(), sdk.OpenOptions{CWD: cwd, Interactive: true, Model: "fake/m1"})
	if err != nil {
		t.Fatal(err)
	}
	id := string(sess.ID())
	var app *DesktopApp
	tester := kui.NewTester(func() {
		app = NewDesktopApp(r, kui.CurrentContext().Engine(), AppOptions{DataDir: dataDir, InitialCWD: cwd})
		app.attachSessionOnUI(sess, true)
		app.BuildRootView()
	}, 1180, 780)
	rowKey := "session-row-" + id
	wsRowKey := "ws-row-" + cwd
	pumpTesterUntil(t, tester, "workspace session row rendered", func() bool {
		return tester.FindKey(rowKey) != nil && tester.FindKey(wsRowKey) != nil
	})
	if app.workspaceCollapsed(cwd) {
		t.Fatal("workspace must start expanded")
	}

	// Click collapses and unmounts the indented session list.
	if !tester.ClickKey(wsRowKey) {
		t.Fatal("workspace row not clickable")
	}
	tester.Pump()
	if !app.workspaceCollapsed(cwd) {
		t.Fatal("clicking the workspace row must collapse it")
	}
	if tester.FindKey(rowKey) != nil {
		t.Fatal("collapsed workspace must hide its session rows")
	}
	wsFile := filepath.Join(dataDir, "workspaces.json")
	v113WaitWorkspacesFile(t, tester, app, wsFile, "collapsed=true persisted", func(list []WorkspaceEntry) bool {
		return len(list) == 1 && list[0].Path == cwd && list[0].Collapsed
	})

	// Enter on the focused row expands again and re-mounts the session list.
	if got := tester.FocusedKey(); got != wsRowKey {
		t.Fatalf("focused key = %q, want %q", got, wsRowKey)
	}
	tester.Engine().HandleKey(kui.KeyEvent{Key: "Enter"})
	tester.Pump()
	if app.workspaceCollapsed(cwd) {
		t.Fatal("Enter on the workspace row must expand it")
	}
	if tester.FindKey(rowKey) == nil {
		t.Fatal("expanded workspace must re-mount its session rows")
	}
	v113WaitWorkspacesFile(t, tester, app, wsFile, "collapsed=false persisted", func(list []WorkspaceEntry) bool {
		return len(list) == 1 && list[0].Path == cwd && !list[0].Collapsed
	})

	// Activating a session inside a collapsed workspace expands it again.
	app.ToggleWorkspaceCollapsed(cwd)
	tester.Pump()
	if !app.workspaceCollapsed(cwd) || tester.FindKey(rowKey) != nil {
		t.Fatal("setup: workspace should be collapsed with rows hidden")
	}
	app.activateTabOnUI(id)
	tester.Pump()
	if app.workspaceCollapsed(cwd) {
		t.Fatal("activating a session must auto-expand its workspace")
	}
	if tester.FindKey(rowKey) == nil {
		t.Fatal("auto-expanded workspace must re-mount its session rows")
	}
	// Wait for the final collapsed=false write so no workspaces.json writer is
	// still running when TempDir cleanup removes the data directory.
	v113WaitWorkspacesFile(t, tester, app, wsFile, "auto-expanded persisted", func(list []WorkspaceEntry) bool {
		return len(list) == 1 && list[0].Path == cwd && !list[0].Collapsed
	})
}

// TestV113DocsViewOpensOverSessionAndRestoresChat opens the document view from
// the sidebar nav row, proves it overlays the main card while the chat view
// stays mounted, and that closing it (button, and tab activation) restores the
// prior session view untouched.
func TestV113DocsViewOpensOverSessionAndRestoresChat(t *testing.T) {
	r, dataDir := newUITestRuntime(t, &uiScriptProvider{}, nil)
	cwd := t.TempDir()
	const marker = "V113_DOCS_MARKER"
	if err := os.WriteFile(filepath.Join(cwd, "README.md"), []byte("# "+marker+"\n\nbody paragraph\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sess, err := r.Open(t.Context(), sdk.OpenOptions{CWD: cwd, Interactive: true, Model: "fake/m1"})
	if err != nil {
		t.Fatal(err)
	}
	id := string(sess.ID())
	var app *DesktopApp
	tester := kui.NewTester(func() {
		app = NewDesktopApp(r, kui.CurrentContext().Engine(), AppOptions{DataDir: dataDir, InitialCWD: cwd})
		app.attachSessionOnUI(sess, true)
		app.BuildRootView()
	}, 1180, 780)
	pumpTesterUntil(t, tester, "session view mounted", func() bool {
		return tester.FindKey("composer-input") != nil && tester.FindKey("messages-scroll") != nil
	})
	ctrl := app.ActiveCtrl()
	if ctrl == nil {
		t.Fatal("no active controller before opening docs")
	}
	if tester.FindKey("docs-page") != nil {
		t.Fatal("docs-page must be absent before opening")
	}
	// OpenDocs resolves the target through activeWorkspacePath, which needs the
	// first session snapshot and the loaded workspace list; both arrive through
	// posted work that a single-P pump has not run yet when the session view is
	// already mounted. Clicking before they land is the pg-no-workspace path
	// (no worker, no retry), so wait for the same readiness the sibling docs
	// tests wait for.
	pumpTesterUntil(t, tester, "workspace ready for docs", func() bool {
		return app.WorkspacesLoadedSig.Peek() && ctrl.SnapSig.Peek().CWD == cwd
	})

	if !tester.ClickKey("sb-docs") {
		t.Fatal("sidebar 文档 nav row not clickable")
	}
	pumpTesterUntil(t, tester, "docs content loaded", func() bool { return app.DocsLoadedSig.Peek() })
	if !app.DocsOpenSig.Peek() {
		t.Fatal("clicking 文档 must open the docs view")
	}
	if tester.FindKey("docs-page") == nil {
		t.Fatal("docs-page must be mounted while open")
	}
	if got := app.DocsErrSig.Peek(); got != "" {
		t.Fatalf("DocsErrSig = %q, want empty for a readable README.md", got)
	}
	if !strings.HasSuffix(app.DocsPathSig.Peek(), "README.md") {
		t.Fatalf("DocsPathSig = %q, want suffix README.md", app.DocsPathSig.Peek())
	}
	if !strings.Contains(app.DocsContentSig.Peek(), marker) {
		t.Fatalf("DocsContentSig = %q, want it to contain %q", app.DocsContentSig.Peek(), marker)
	}
	if !tester.HasTextContaining(marker) {
		t.Fatalf("docs markdown not rendered; texts=%v", tester.Texts())
	}
	// The docs page overlays the main card: the chat view stays mounted.
	if tester.FindKey("composer-input") == nil || tester.FindKey("messages-scroll") == nil {
		t.Fatal("docs view must keep the session view mounted underneath")
	}

	if !tester.ClickKey("btn-close-docs") {
		t.Fatal("btn-close-docs not clickable")
	}
	tester.Pump()
	if app.DocsOpenSig.Peek() {
		t.Fatal("close button must close the docs view")
	}
	if tester.FindKey("docs-page") != nil {
		t.Fatal("docs-page must unmount after closing")
	}
	if tester.FindKey("composer-input") == nil || tester.FindKey("messages-scroll") == nil {
		t.Fatal("closing docs must restore the session view")
	}
	if app.ActiveIDSig.Peek() != id || app.ActiveCtrl() != ctrl {
		t.Fatalf("closing docs must not switch sessions: active=%q", app.ActiveIDSig.Peek())
	}

	// Switching tabs also closes the docs view automatically.
	app.OpenDocs()
	pumpTesterUntil(t, tester, "docs reopened", func() bool { return app.DocsLoadedSig.Peek() })
	if tester.FindKey("docs-page") == nil {
		t.Fatal("docs-page must be mounted after reopen")
	}
	app.activateTabOnUI(id)
	tester.Pump()
	if app.DocsOpenSig.Peek() || tester.FindKey("docs-page") != nil {
		t.Fatal("activating a tab must close the docs view")
	}
}

// TestV113DocsViewErrorStates covers the three documented failure states:
// no workspace selected, no document found, and an oversized document.
func TestV113DocsViewErrorStates(t *testing.T) {
	cases := []struct {
		name    string
		seed    func(t *testing.T, dataDir, ws string)
		wantErr string
	}{
		{
			name: "no workspace",
			seed: func(t *testing.T, dataDir, _ string) {
				v113WriteWorkspaces(t, dataDir, []WorkspaceEntry{})
			},
			wantErr: "尚未选择工作区，无法打开文档。",
		},
		{
			name: "not found",
			seed: func(t *testing.T, dataDir, ws string) {
				v113WriteWorkspaces(t, dataDir, []WorkspaceEntry{{Path: ws, Name: filepath.Base(ws)}})
			},
			wantErr: "当前工作区未找到文档（README.md / docs/README.md）。",
		},
		{
			name: "oversized",
			seed: func(t *testing.T, dataDir, ws string) {
				v113WriteWorkspaces(t, dataDir, []WorkspaceEntry{{Path: ws, Name: filepath.Base(ws)}})
				big := make([]byte, (1<<20)+1)
				for i := range big {
					big[i] = 'a'
				}
				if err := os.WriteFile(filepath.Join(ws, "README.md"), big, 0o600); err != nil {
					t.Fatal(err)
				}
			},
			wantErr: "文档文件过大（超过 1 MB）：README.md",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, dataDir := newUITestRuntime(t, &uiScriptProvider{}, nil)
			ws := t.TempDir()
			tc.seed(t, dataDir, ws)
			var app *DesktopApp
			tester := kui.NewTester(func() {
				app = NewDesktopApp(r, kui.CurrentContext().Engine(), AppOptions{DataDir: dataDir})
				app.BuildRootView()
			}, 1180, 780)
			pumpTesterUntil(t, tester, "workspaces loaded", func() bool { return app.WorkspacesLoadedSig.Peek() })
			if !tester.ClickKey("sb-docs") {
				t.Fatal("sidebar 文档 nav row not clickable")
			}
			pumpTesterUntil(t, tester, "docs error surfaced", func() bool { return app.DocsErrSig.Peek() != "" })
			if got := app.DocsErrSig.Peek(); got != tc.wantErr {
				t.Fatalf("DocsErrSig = %q, want %q", got, tc.wantErr)
			}
			if !app.DocsOpenSig.Peek() || tester.FindKey("docs-page") == nil {
				t.Fatal("error state must still render the docs page")
			}
			if app.DocsLoadedSig.Peek() || app.DocsContentSig.Peek() != "" {
				t.Fatalf("error state must not publish content: loaded=%v content=%q", app.DocsLoadedSig.Peek(), app.DocsContentSig.Peek())
			}
			if !tester.HasTextContaining(tc.wantErr) {
				t.Fatalf("error copy not rendered; texts=%v", tester.Texts())
			}
		})
	}
}

// TestV113FolderPickerAcceptsCancelsAndRejects covers the host folder picker
// contract of the add-workspace dialog: auto-open on mount, absolute-path
// normalization, existing-directory validation, cancel leaving state untouched,
// picker errors, and the unsupported-host fallback.
func TestV113FolderPickerAcceptsCancelsAndRejects(t *testing.T) {
	r, dataDir := newUITestRuntime(t, &uiScriptProvider{}, nil)
	ws := t.TempDir()
	other := t.TempDir()
	v113WriteWorkspaces(t, dataDir, []WorkspaceEntry{{Path: ws, Name: filepath.Base(ws)}})
	stub := &v113PickerStub{}
	var app *DesktopApp
	tester := kui.NewTester(func() {
		app = NewDesktopApp(r, kui.CurrentContext().Engine(), AppOptions{DataDir: dataDir, PickDirectory: stub.pick})
		app.BuildRootView()
	}, 1180, 780)
	pumpTesterUntil(t, tester, "workspaces loaded", func() bool { return app.WorkspacesLoadedSig.Peek() })

	// Mounting the dialog must not open the native picker; the 选择文件夹…
	// button opens it, starting at the first existing workspace directory.
	app.openAddWorkspaceDialog()
	tester.Pump()
	tester.Pump()
	if len(stub.calls) != 0 {
		t.Fatalf("picker calls after dialog mount = %d (%v), want 0", len(stub.calls), stub.calls)
	}
	stub.chosen = other
	if !tester.ClickKey("btn-pick-add-ws") {
		t.Fatal("btn-pick-add-ws not clickable")
	}
	tester.Pump()
	if len(stub.calls) != 1 {
		t.Fatalf("picker calls after 选择文件夹… = %d (%v), want 1", len(stub.calls), stub.calls)
	}
	if stub.initial != ws {
		t.Fatalf("picker initialDir = %q, want first workspace %q", stub.initial, ws)
	}
	if got := app.AddWDPathSig.Peek(); got != other {
		t.Fatalf("AddWDPathSig = %q, want picked dir %q", got, other)
	}
	if got := app.AddWDErrSig.Peek(); got != "" {
		t.Fatalf("AddWDErrSig = %q, want empty after a valid pick", got)
	}
	if tester.FindKey("add-workspace-dialog") == nil {
		t.Fatal("add-workspace dialog must stay mounted after a valid pick")
	}

	// A picked path is trimmed and made absolute.
	app.AddWDPathSig.Set("")
	stub.chosen = "  " + other + string(os.PathSeparator) + "  "
	app.pickWorkspaceFolder()
	if got := app.AddWDPathSig.Peek(); got != other {
		t.Fatalf("AddWDPathSig = %q, want cleaned absolute %q", got, other)
	}

	// Cancel (empty path, nil error) leaves the target and error untouched.
	app.AddWDPathSig.Set("")
	app.AddWDErrSig.Set("")
	stub.chosen, stub.err = "", nil
	app.pickWorkspaceFolder()
	if got := app.AddWDPathSig.Peek(); got != "" {
		t.Fatalf("cancel must leave AddWDPathSig empty, got %q", got)
	}
	if got := app.AddWDErrSig.Peek(); got != "" {
		t.Fatalf("cancel must not set an error, got %q", got)
	}

	// A non-directory pick is rejected and never written into the target.
	file := filepath.Join(other, "not-a-dir")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	stub.chosen = file
	app.pickWorkspaceFolder()
	if got := app.AddWDPathSig.Peek(); got != "" {
		t.Fatalf("non-directory pick must not populate AddWDPathSig, got %q", got)
	}
	if got := app.AddWDErrSig.Peek(); got != "所选路径不是文件夹，请重新选择" {
		t.Fatalf("AddWDErrSig = %q, want non-directory error", got)
	}

	// A missing directory is rejected the same way.
	stub.chosen = filepath.Join(other, "does-not-exist")
	app.pickWorkspaceFolder()
	if got := app.AddWDPathSig.Peek(); got != "" {
		t.Fatalf("missing directory must not populate AddWDPathSig, got %q", got)
	}
	if got := app.AddWDErrSig.Peek(); got != "所选路径不是文件夹，请重新选择" {
		t.Fatalf("AddWDErrSig = %q, want non-directory error", got)
	}

	// A host picker failure surfaces as an error line.
	stub.chosen, stub.err = "", os.ErrPermission
	app.pickWorkspaceFolder()
	if got := app.AddWDErrSig.Peek(); !strings.HasPrefix(got, "打开文件夹选择器失败：") {
		t.Fatalf("AddWDErrSig = %q, want picker-failure prefix", got)
	}

	// Without a host picker the dialog reports the environment as unsupported.
	app.AddWDErrSig.Set("")
	app.opts.PickDirectory = nil
	app.pickWorkspaceFolder()
	if got := app.AddWDErrSig.Peek(); got != "当前环境不支持系统文件夹选择器" {
		t.Fatalf("AddWDErrSig = %q, want unsupported-environment error", got)
	}
}

// TestV113FolderPickerAddDialogConfirmGatedOnPick proves the 添加 button is
// inert until the picker produced a directory, and that a picked directory is
// registered into the workspace list exactly once.
func TestV113FolderPickerAddDialogConfirmGatedOnPick(t *testing.T) {
	r, dataDir := newUITestRuntime(t, &uiScriptProvider{}, nil)
	ws := t.TempDir()
	picked := t.TempDir()
	v113WriteWorkspaces(t, dataDir, []WorkspaceEntry{{Path: ws, Name: filepath.Base(ws)}})
	stub := &v113PickerStub{chosen: ""} // user cancels the picker
	var app *DesktopApp
	tester := kui.NewTester(func() {
		app = NewDesktopApp(r, kui.CurrentContext().Engine(), AppOptions{DataDir: dataDir, PickDirectory: stub.pick})
		app.BuildRootView()
	}, 1180, 780)
	pumpTesterUntil(t, tester, "workspaces loaded", func() bool { return app.WorkspacesLoadedSig.Peek() })

	app.openAddWorkspaceDialog()
	tester.Pump()
	tester.Pump()
	if len(stub.calls) != 0 {
		t.Fatalf("picker calls on dialog mount = %d, want 0 before 选择文件夹…", len(stub.calls))
	}
	if app.AddWDPathSig.Peek() != "" {
		t.Fatalf("opening the dialog must leave AddWDPathSig empty, got %q", app.AddWDPathSig.Peek())
	}
	if !tester.ClickKey("btn-pick-add-ws") {
		t.Fatal("btn-pick-add-ws not clickable")
	}
	tester.Pump()
	if len(stub.calls) != 1 {
		t.Fatalf("picker calls after 选择文件夹… = %d, want 1", len(stub.calls))
	}
	if app.AddWDPathSig.Peek() != "" {
		t.Fatalf("cancelled picker must leave AddWDPathSig empty, got %q", app.AddWDPathSig.Peek())
	}
	// Empty path: the disabled 添加 button must not close the dialog or register.
	if !tester.ClickKey("btn-confirm-add-ws") {
		t.Fatal("btn-confirm-add-ws not laid out")
	}
	tester.Pump()
	if !app.AddWDSig.Peek() || tester.FindKey("add-workspace-dialog") == nil {
		t.Fatal("添加 must stay disabled while no folder is picked")
	}
	if got := len(app.WorkspacesSig.Peek()); got != 1 {
		t.Fatalf("workspace count = %d, want 1 (nothing added)", got)
	}

	// Pick through the dialog button, then confirm.
	stub.chosen = picked
	if !tester.ClickKey("btn-pick-add-ws") {
		t.Fatal("btn-pick-add-ws not clickable")
	}
	tester.Pump()
	if got := app.AddWDPathSig.Peek(); got != picked {
		t.Fatalf("AddWDPathSig = %q, want %q", got, picked)
	}
	if !tester.ClickKey("btn-confirm-add-ws") {
		t.Fatal("btn-confirm-add-ws not clickable after a pick")
	}
	tester.Pump()
	if app.AddWDSig.Peek() || tester.FindKey("add-workspace-dialog") != nil {
		t.Fatal("添加 must close the dialog once a folder is picked")
	}
	list := app.WorkspacesSig.Peek()
	if len(list) != 2 {
		t.Fatalf("workspace count = %d, want 2 (%+v)", len(list), list)
	}
	found := false
	for _, w := range list {
		if w.Path == picked && w.Name == filepath.Base(picked) {
			found = true
		}
	}
	if !found {
		t.Fatalf("picked folder not registered with base name: %+v", list)
	}
	v113WaitWorkspacesFile(t, tester, app, filepath.Join(dataDir, "workspaces.json"), "picked folder persisted", func(l []WorkspaceEntry) bool {
		return len(l) == 2
	})
}

// TestV113RebindFolderPickerConfirmsOnPickAndClosesOnCancel covers the
// rebind dialog: mounting auto-opens the picker, a valid pick rebinds
// immediately (dialog closes, new path published) and a cancel closes the
// dialog without touching the session binding.
func TestV113RebindFolderPickerConfirmsOnPickAndClosesOnCancel(t *testing.T) {
	r, dataDir := newUITestRuntime(t, &uiScriptProvider{}, nil)
	oldCWD := t.TempDir()
	newCWD := t.TempDir()
	stub := &v113PickerStub{chosen: newCWD}
	var app *DesktopApp
	tester := kui.NewTester(func() {
		app = NewDesktopApp(r, kui.CurrentContext().Engine(), AppOptions{DataDir: dataDir, PickDirectory: stub.pick})
		app.BuildRootView()
	}, 1180, 780)
	tester.Pump()

	// Valid pick on mount: ConfirmRebind closes the dialog and publishes newCWD.
	app.RequestRebind("", oldCWD, oldCWD)
	tester.Pump()
	tester.Pump()
	if len(stub.calls) != 1 {
		t.Fatalf("picker calls = %d, want 1 auto-open on mount", len(stub.calls))
	}
	if stub.initial != oldCWD {
		t.Fatalf("picker initialDir = %q, want suggested dir %q", stub.initial, oldCWD)
	}
	if got := app.RebindNewCWD.Peek(); got != newCWD {
		t.Fatalf("RebindNewCWD = %q, want %q", got, newCWD)
	}
	if app.RebindOpenSig.Peek() || tester.FindKey("rebind-dialog") != nil {
		t.Fatal("a valid pick must rebind immediately and close the dialog")
	}
	if got := app.RebindErrSig.Peek(); got != "" {
		t.Fatalf("RebindErrSig = %q, want empty", got)
	}

	// Cancel on mount closes the dialog and leaves the binding untouched.
	app.RebindNewCWD.Set("")
	stub.chosen = ""
	app.RequestRebind("", oldCWD, oldCWD)
	tester.Pump()
	tester.Pump()
	if app.RebindOpenSig.Peek() || tester.FindKey("rebind-dialog") != nil {
		t.Fatal("cancelling the auto-opened picker must close the rebind dialog")
	}
	if got := app.RebindNewCWD.Peek(); got != "" {
		t.Fatalf("cancel must leave RebindNewCWD empty, got %q", got)
	}
	if got := app.RebindErrSig.Peek(); got != "" {
		t.Fatalf("cancel must not set an error, got %q", got)
	}

	// A picker failure keeps the dialog open with the error line.
	stub.chosen, stub.err = "", os.ErrPermission
	app.RequestRebind("", oldCWD, oldCWD)
	tester.Pump()
	tester.Pump()
	if !app.RebindOpenSig.Peek() || tester.FindKey("rebind-dialog") == nil {
		t.Fatal("picker failure must keep the rebind dialog open")
	}
	if got := app.RebindErrSig.Peek(); !strings.HasPrefix(got, "打开文件夹选择器失败：") {
		t.Fatalf("RebindErrSig = %q, want picker-failure prefix", got)
	}
}
