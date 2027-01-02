package ui

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/amu/gax/internal/termhost"
	"github.com/amu/gax/sdk"
	"github.com/amu/gax/sdk/extension"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
	kui "github.com/amuluze/kite/ui"
)

// WorkspaceEntry is one user-registered workspace directory in workspaces.json.
type WorkspaceEntry struct {
	Path      string `json:"path"`
	Name      string `json:"name"`
	Collapsed bool   `json:"collapsed,omitempty"`
}

// TabItem is one open session tab in the title bar.
type TabItem struct {
	ID     string
	Title  string
	Chip   string
	Active bool
}

// AppOptions carries host-supplied configuration into internal/ui.
type AppOptions struct {
	DataDir      string
	InitialCWD   string
	Commands     []extension.Command
	SkillSources []extension.SkillSource
	SkillMetas   []extension.SkillMeta
	Pool         *termhost.Pool
	// CloseWindow is invoked on UI/main thread after close cleanup completes.
	// When quit is false only the window closes (background sessions stay alive).
	CloseWindow func(quit bool)
	// SetThemeMode applies window theme ("system" | "light" | "dark").
	SetThemeMode func(mode string)
	// OpenFiles opens a native file picker on main thread and returns chosen paths.
	OpenFiles func() []string
	// ReadClipboardImage returns a bitmap image from the host clipboard when it
	// contains no text (text paste keeps the normal TextArea path). nil unsupported.
	ReadClipboardImage func() (data []byte, mediaType string, ok bool)
	// PickDirectory opens a native folder picker on main thread starting at
	// initialDir (empty = system default) and returns the chosen directory path.
	// An empty path with nil error means the user cancelled.
	PickDirectory func(initialDir string) (string, error)
	// OpenURL optionally overrides opening validated http/https links on UI thread
	// (used by tests to record URLs without launching a real browser).
	OpenURL func(url string)
	// SystemDark reports whether the OS effective appearance is dark (used by "system" mode).
	SystemDark func() bool
}

// DesktopApp is the window-level state owner. BuildRootView runs once and binds
// signals; all blocking Runtime / Session / Catalog calls run on workers.
type DesktopApp struct {
	rt   sdk.Runtime
	eng  *kui.Engine
	d    *UIDelivery
	opts AppOptions
	pool *termhost.Pool

	// Read/written on UI thread only.
	mu       sync.Mutex // guards sessionsMap (accessed by onNew callbacks posted on UI, plus tests)
	sessions map[string]*SessionController
	dels     map[string]*UIDelivery
	rails    map[string]*TerminalRail
	tabIDs   []string
	ctrl     *SessionController // active session controller

	// Window signals.
	SummariesSig                   *kui.Signal[[]sdk.SessionSummary]
	ArchivedSig                    *kui.Signal[[]sdk.SessionSummary]
	WorkspacesSig                  *kui.Signal[[]WorkspaceEntry]
	WorkspacesLoadedSig            *kui.Signal[bool]
	TabsSig                        *kui.Signal[[]TabItem]
	ActiveIDSig                    *kui.Signal[string]
	RailOpenSig                    *kui.Signal[bool]
	RailWidthSig                   *kui.Signal[float64]
	ViewportWSig                   *kui.Signal[float64]
	ViewportHSig                   *kui.Signal[float64]
	RailNodeSig                    *kui.Signal[*kui.Node] // reserved; rails cached via rails map and Show per workspace
	SidebarOpenSig                 *kui.Signal[bool]
	SidebarWidthSig                *kui.Signal[float64]
	ShowStatusBarSig               *kui.Signal[bool]
	ThemeModeSig                   *kui.Signal[string]
	SystemDarkSig                  *kui.Signal[bool]
	FontScalePctSig                *kui.Signal[int]
	LoadStateSig                   *kui.Signal[string] // "": idle, "loading": resuming, "failed": failed
	LoadErrorSig                   *kui.Signal[string]
	sidebarAutoCollapsed           bool
	viewportBand                   int
	railSizeBand                   int
	lastResumeID                   message.SessionID
	SettingsOpenSig                *kui.Signal[bool]
	SettingsTabSig                 *kui.Signal[string]
	PaletteOpenSig                 *kui.Signal[bool]
	PaletteQuerySig                *kui.Signal[string]
	RemoveWDSig                    *kui.Signal[bool]
	RemoveWDTargetSig              *kui.Signal[string]
	RemoveWDDetailSig              *kui.Signal[string]
	RebindOpenSig                  *kui.Signal[bool]
	RebindIDSig                    *kui.Signal[string]
	RebindOldCWD                   *kui.Signal[string]
	RebindNewCWD                   *kui.Signal[string]
	RebindErrSig                   *kui.Signal[string]
	CloseConfirmSig                *kui.Signal[bool]
	AppNoticeSig                   *kui.Signal[string]
	AppErrSig                      *kui.Signal[string]
	CopyStateSig                   *kui.Signal[string] // "" | "<nodeKey>" | "<nodeKey>|fail"
	copySeq                        int                 // UI thread only; guards the delayed feedback clear
	AboutKiteVer                   string
	PaletteIndexSig                *kui.Signal[int]
	DeleteConfirmIDSig             *kui.Signal[string]
	DeleteConfirmTitleSig          *kui.Signal[string]
	AddWDSig                       *kui.Signal[bool]
	AddWDPathSig                   *kui.Signal[string]
	AddWDErrSig                    *kui.Signal[string]
	AddWDCancelKeepOpen            bool
	TabCloseTargetSig              *kui.Signal[string]
	ModelPickerOpenSig             *kui.Signal[bool]
	NewChatDraftSig                *kui.Signal[string]
	NewChatDeferredSig             *kui.Signal[[]string]
	NewChatCompletionIndexSig      *kui.Signal[int]
	NewChatCompletionSuppressedSig *kui.Signal[string]
	DocsOpenSig                    *kui.Signal[bool]
	DocsLoadedSig                  *kui.Signal[bool]
	DocsContentSig                 *kui.Signal[string]
	DocsPathSig                    *kui.Signal[string]
	DocsErrSig                     *kui.Signal[string]
	docsReq                        int
	pendingStarter                 string
	pendingAttachPaths             []string
	deferredAttachPaths            []string
	pendingPrompt                  string
	branchTracker                  *branchTracker
	fileIndex                      *fileIndexer

	SkillMetas       []extension.SkillMeta
	cmds             []extension.Command
	catState         *CatalogState
	workspacesFile   string
	listRefreshTimer *time.Timer
	rebindSuggestDir string
	wsWriteMu        sync.Mutex
	wsWriteLatest    []WorkspaceEntry
	wsWriteDirty     bool
	wsWriteRunning   bool
}

// NewDesktopApp creates window-level state on the UI thread. It does not call blocking SDK APIs.
func NewDesktopApp(rt sdk.Runtime, eng *kui.Engine, opts AppOptions) *DesktopApp {
	d := NewUIDelivery(eng.Post, "catalog", "list", "workspaces", "active")
	pool := opts.Pool
	if pool == nil {
		pool = termhost.NewPool(nil)
	}
	dataDir := opts.DataDir
	if dataDir == "" {
		home, _ := os.UserHomeDir()
		dataDir = filepath.Join(home, ".gax")
	}
	a := &DesktopApp{
		rt:                             rt,
		eng:                            eng,
		d:                              d,
		opts:                           opts,
		pool:                           pool,
		sessions:                       map[string]*SessionController{},
		dels:                           map[string]*UIDelivery{},
		rails:                          map[string]*TerminalRail{},
		SummariesSig:                   newSignal([]sdk.SessionSummary{}),
		ArchivedSig:                    newSignal([]sdk.SessionSummary{}),
		WorkspacesSig:                  newSignal([]WorkspaceEntry{}),
		WorkspacesLoadedSig:            newSignal(false),
		TabsSig:                        newSignal([]TabItem{}),
		ActiveIDSig:                    newSignal(""),
		RailOpenSig:                    newSignal(false),
		RailWidthSig:                   newSignal(400.0),
		ViewportWSig:                   newSignal(1180.0),
		ViewportHSig:                   newSignal(780.0),
		SidebarOpenSig:                 newSignal(true),
		SidebarWidthSig:                newSignal(264.0),
		ShowStatusBarSig:               newSignal(false),
		ThemeModeSig:                   newSignal("system"),
		FontScalePctSig:                newSignal(108),
		LoadStateSig:                   newSignal(""),
		LoadErrorSig:                   newSignal(""),
		viewportBand:                   3,
		SettingsOpenSig:                newSignal(false),
		SettingsTabSig:                 newSignal("general"),
		PaletteOpenSig:                 newSignal(false),
		PaletteQuerySig:                newSignal(""),
		RemoveWDSig:                    newSignal(false),
		RemoveWDTargetSig:              newSignal(""),
		RemoveWDDetailSig:              newSignal(""),
		RebindOpenSig:                  newSignal(false),
		RebindIDSig:                    newSignal(""),
		RebindOldCWD:                   newSignal(""),
		RebindNewCWD:                   newSignal(""),
		RebindErrSig:                   newSignal(""),
		CloseConfirmSig:                newSignal(false),
		AppNoticeSig:                   newSignal(""),
		AppErrSig:                      newSignal(""),
		CopyStateSig:                   newSignal(""),
		PaletteIndexSig:                newSignal(0),
		DeleteConfirmIDSig:             newSignal(""),
		DeleteConfirmTitleSig:          newSignal(""),
		AddWDSig:                       newSignal(false),
		AddWDPathSig:                   newSignal(""),
		AddWDErrSig:                    newSignal(""),
		TabCloseTargetSig:              newSignal(""),
		ModelPickerOpenSig:             newSignal(false),
		NewChatDraftSig:                newSignal(""),
		NewChatDeferredSig:             newSignal([]string{}),
		NewChatCompletionIndexSig:      newSignal(0),
		NewChatCompletionSuppressedSig: newSignal(""),
		DocsOpenSig:                    newSignal(false),
		DocsLoadedSig:                  newSignal(false),
		DocsContentSig:                 newSignal(""),
		DocsPathSig:                    newSignal(""),
		DocsErrSig:                     newSignal(""),
		AboutKiteVer:                   "v1.5.2",
		SkillMetas:                     append([]extension.SkillMeta(nil), opts.SkillMetas...),
		cmds:                           append([]extension.Command(nil), opts.Commands...),
		catState:                       NewCatalogState(rt.Providers(), d),
	}
	a.branchTracker = newBranchTracker()
	a.fileIndex = newFileIndexer(a.postUI)
	if opts.SystemDark != nil {
		a.SystemDarkSig = newSignal(opts.SystemDark())
	} else {
		a.SystemDarkSig = newSignal(false)
	}
	if eng != nil {
		eng.SetURLOpener(a.openLinkOnUI)
	}
	a.catState.LoadOnUI()
	a.workspacesFile = filepath.Join(dataDir, "workspaces.json")
	go a.loadInitialWorker(a.workspacesFile)
	return a
}

func (a *DesktopApp) postUI(fn func()) { _ = a.d.Post(fn) }

func isPasteImageChord(ev kui.KeyEvent) bool {
	if ev.Mods&(kui.ModCmd|kui.ModCtrl) == 0 || ev.Mods&kui.ModAlt != 0 {
		return false
	}
	ch := strings.TrimSpace(ev.Text)
	if ch == "" {
		ch = ev.Key
	}
	return strings.EqualFold(ch, "v")
}

func clipboardImageExt(mediaType string) string {
	switch strings.ToLower(strings.TrimSpace(mediaType)) {
	case "image/jpeg", "image/jpg":
		return ".jpg"
	case "image/gif":
		return ".gif"
	case "image/webp":
		return ".webp"
	default:
		return ".png"
	}
}

func isClipboardTempAttachment(path string) bool {
	return path != "" && strings.HasPrefix(filepath.Base(filepath.Dir(path)), "gax-clip-")
}

func cleanupClipboardTempAttachment(path string) {
	if isClipboardTempAttachment(path) {
		_ = os.RemoveAll(filepath.Dir(path))
	}
}

// sweepStaleClipboardTempDirs removes gax-clip-* directories older than maxAge
// from baseDir; recently modified directories may belong to another live gax
// process and are kept.
func sweepStaleClipboardTempDirs(baseDir string, now time.Time, maxAge time.Duration) int {
	entries, err := os.ReadDir(baseDir)
	if err != nil {
		return 0
	}
	removed := 0
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), "gax-clip-") {
			continue
		}
		info, err := e.Info()
		if err != nil || now.Sub(info.ModTime()) <= maxAge {
			continue
		}
		if os.RemoveAll(filepath.Join(baseDir, e.Name())) == nil {
			removed++
		}
	}
	return removed
}

// cleanupClipboardTempsOnUI drops clipboard temp directories owned by deferred
// new-chat attachments and pending session attachments during window close.
func (a *DesktopApp) cleanupClipboardTempsOnUI() {
	for _, p := range a.deferredAttachPaths {
		cleanupClipboardTempAttachment(p)
	}
	for _, p := range a.pendingAttachPaths {
		cleanupClipboardTempAttachment(p)
	}
	for _, c := range a.sessions {
		for _, it := range c.AttachmentsSig.Peek() {
			cleanupClipboardTempAttachment(it.Path)
		}
	}
}

// clipboardImageTempOnUI writes a host clipboard image to a uniquely named temp
// file so the normal AttachImages/PutAttachment path owns validation and status.
// Text clipboard content takes precedence so normal Cmd+V text paste is intact.
func (a *DesktopApp) clipboardImageTempOnUI() (string, bool) {
	if a.opts.ReadClipboardImage == nil {
		return "", false
	}
	if a.eng != nil && strings.TrimSpace(a.eng.ReadClipboardText()) != "" {
		return "", false
	}
	data, mediaType, ok := a.opts.ReadClipboardImage()
	if !ok || len(data) == 0 {
		return "", false
	}
	dir, err := os.MkdirTemp("", "gax-clip-")
	if err != nil {
		a.AppErrSig.Set("粘贴图片失败：" + safeErrText(err))
		return "", false
	}
	path := filepath.Join(dir, "剪贴板图片"+clipboardImageExt(mediaType))
	if err := os.WriteFile(path, data, 0o600); err != nil {
		_ = os.RemoveAll(dir)
		a.AppErrSig.Set("粘贴图片失败：" + safeErrText(err))
		return "", false
	}
	return path, true
}

func (a *DesktopApp) loadInitialWorker(wsFile string) {
	sweepStaleClipboardTempDirs(os.TempDir(), time.Now(), 24*time.Hour)
	_, statErr := os.Stat(wsFile)
	firstRun := os.IsNotExist(statErr)
	ws := readWorkspacesFile(wsFile)
	kept := make([]WorkspaceEntry, 0, len(ws))
	for _, e := range ws {
		if st, err := os.Stat(e.Path); err == nil && st.IsDir() {
			kept = append(kept, e)
		}
	}
	if len(kept) != len(ws) {
		ws = kept
		_ = writeWorkspacesFile(wsFile, ws)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	sums, err := a.rt.List(ctx, sdk.SessionFilter{})
	arch, _ := a.rt.List(ctx, sdk.SessionFilter{IncludeArchived: true})
	cwd := a.opts.InitialCWD
	if len(ws) == 0 {
		if cwd == "" || cwd == "/" {
			cwd, _ = os.Getwd()
		}
	}
	a.postUI(func() {
		a.WorkspacesSig.Set(ws)
		if err != nil {
			a.AppErrSig.Set("读取会话列表失败：" + safeErrText(err))
		} else {
			ready := make([]sdk.SessionSummary, 0, len(sums))
			var archived []sdk.SessionSummary
			for _, s := range sums {
				if s.Archived {
					archived = append(archived, s)
				} else {
					ready = append(ready, s)
				}
			}
			for _, s := range arch {
				if s.Archived {
					archived = append(archived, s)
				}
			}
			a.SummariesSig.Set(ready)
			a.ArchivedSig.Set(dedupeSummaries(archived))
		}
		if firstRun && len(ws) == 0 && cwd != "" {
			// First launch only: register current directory so the user can start immediately.
			// Once workspaces.json exists (even as []), user removals are respected (pg-no-workspace reachable).
			a.WorkspacesSig.Set([]WorkspaceEntry{{Path: cwd, Name: filepath.Base(cwd)}})
			_ = writeWorkspacesFile(a.workspacesFile, a.WorkspacesSig.Peek())
		}
		a.WorkspacesLoadedSig.Set(true)
	})
}

func dedupeSummaries(in []sdk.SessionSummary) []sdk.SessionSummary {
	seen := map[message.SessionID]bool{}
	out := make([]sdk.SessionSummary, 0, len(in))
	for _, s := range in {
		if !seen[s.ID] {
			seen[s.ID] = true
			out = append(out, s)
		}
	}
	return out
}

func readWorkspacesFile(path string) []WorkspaceEntry {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var out []WorkspaceEntry
	if err := json.Unmarshal(b, &out); err != nil {
		return nil
	}
	for i := range out {
		if strings.TrimSpace(out[i].Name) == "" && out[i].Path != "" {
			base := filepath.Base(out[i].Path)
			if base == "/" || base == "." || base == "" {
				base = out[i].Path
			}
			out[i].Name = base
		}
	}
	return out
}

func writeWorkspacesFile(path string, list []WorkspaceEntry) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (a *DesktopApp) saveWorkspacesOnUI(list []WorkspaceEntry) {
	a.WorkspacesSig.Set(list)
	a.wsWriteMu.Lock()
	a.wsWriteLatest = list
	a.wsWriteDirty = true
	start := !a.wsWriteRunning
	a.wsWriteRunning = true
	a.wsWriteMu.Unlock()
	if start {
		go a.writeWorkspacesWorker()
	}
}

// writeWorkspacesWorker coalesces rapid workspace updates so the last state
// always wins (collapse toggles, add/remove) without concurrent renames.
// workspaceWriterBusy reports whether a workspaces.json write is running or
// pending. Tests use it to wait for the writer to go quiet before TempDir
// cleanup; production never needs it.
func (a *DesktopApp) workspaceWriterBusy() bool {
	a.wsWriteMu.Lock()
	defer a.wsWriteMu.Unlock()
	return a.wsWriteRunning || a.wsWriteDirty
}

func (a *DesktopApp) writeWorkspacesWorker() {
	for {
		a.wsWriteMu.Lock()
		if !a.wsWriteDirty {
			a.wsWriteRunning = false
			a.wsWriteMu.Unlock()
			return
		}
		list := a.wsWriteLatest
		a.wsWriteDirty = false
		a.wsWriteMu.Unlock()
		_ = writeWorkspacesFile(a.workspacesFile, list)
	}
}

// workspaceCollapsed reports whether the workspace's session list is collapsed.
func (a *DesktopApp) workspaceCollapsed(path string) bool {
	for _, w := range a.WorkspacesSig.Get() {
		if w.Path == path {
			return w.Collapsed
		}
	}
	return false
}

// ToggleWorkspaceCollapsed collapses or expands the workspace's session list
// and persists the choice in workspaces.json.
func (a *DesktopApp) ToggleWorkspaceCollapsed(path string) {
	list := append([]WorkspaceEntry(nil), a.WorkspacesSig.Peek()...)
	for i := range list {
		if list[i].Path == path {
			list[i].Collapsed = !list[i].Collapsed
			a.saveWorkspacesOnUI(list)
			return
		}
	}
}

// expandWorkspaceOnUI expands the workspace containing an activated session
// so the selected session stays visible in the sidebar.
func (a *DesktopApp) expandWorkspaceOnUI(path string) {
	for _, w := range a.WorkspacesSig.Peek() {
		if w.Path == path && w.Collapsed {
			a.ToggleWorkspaceCollapsed(path)
			return
		}
	}
}

// openAddWorkspaceDialog resets the add-workspace picker state and opens the dialog.
func (a *DesktopApp) openAddWorkspaceDialog() {
	a.AddWDPathSig.Set("")
	a.AddWDErrSig.Set("")
	a.AddWDSig.Set(true)
}

// pickDirInto opens the native folder picker starting at the first existing
// directory among candidates and writes the validated chosen directory into
// target. Only existing directories are accepted; cancel leaves target as is.
// It returns the chosen directory and true only when a valid directory was picked.
func (a *DesktopApp) pickDirInto(candidates []string, target, errSig *kui.Signal[string]) (string, bool) {
	if a.opts.PickDirectory == nil {
		errSig.Set("当前环境不支持系统文件夹选择器")
		return "", false
	}
	initial := ""
	for _, p := range candidates {
		if p == "" {
			continue
		}
		if st, err := os.Stat(p); err == nil && st.IsDir() {
			initial = p
			break
		}
		parent := filepath.Dir(p)
		if st, err := os.Stat(parent); err == nil && st.IsDir() {
			initial = parent
			break
		}
	}
	picked, err := a.opts.PickDirectory(initial)
	if err != nil {
		errSig.Set("打开文件夹选择器失败：" + safeErrText(err))
		return "", false
	}
	picked = strings.TrimSpace(picked)
	if picked == "" {
		return "", false
	}
	clean, err := filepath.Abs(picked)
	if err != nil || clean == "" {
		errSig.Set("所选路径无效，请重新选择")
		return "", false
	}
	st, err := os.Stat(clean)
	if err != nil || !st.IsDir() {
		errSig.Set("所选路径不是文件夹，请重新选择")
		return "", false
	}
	target.Set(clean)
	errSig.Set("")
	return clean, true
}

// pickWorkspaceFolder picks a directory for the add-workspace dialog.
func (a *DesktopApp) pickWorkspaceFolder() {
	var candidates []string
	for _, w := range a.WorkspacesSig.Peek() {
		candidates = append(candidates, w.Path)
	}
	a.pickDirInto(candidates, a.AddWDPathSig, a.AddWDErrSig)
}

// pickRebindFolder picks the new directory and rebinds immediately once a
// valid folder is chosen. On cancel the dialog closes when auto is true
// (initial picker opened with the dialog); picker errors stay in the dialog.
func (a *DesktopApp) pickRebindFolder(auto bool) {
	picked, ok := a.pickDirInto([]string{a.rebindSuggestDir, a.RebindOldCWD.Peek()}, a.RebindNewCWD, a.RebindErrSig)
	if ok {
		a.ConfirmRebind(picked)
		return
	}
	if auto && a.RebindErrSig.Peek() == "" {
		a.RebindOpenSig.Set(false)
	}
}

// AddWorkspace registers a directory path into workspaces.json (does not touch files in it).
func (a *DesktopApp) AddWorkspace(path string) {
	clean, err := filepath.Abs(strings.TrimSpace(path))
	if err != nil || clean == "" {
		return
	}
	list := append([]WorkspaceEntry(nil), a.WorkspacesSig.Peek()...)
	for _, w := range list {
		if w.Path == clean {
			return
		}
	}
	a.saveWorkspacesOnUI(append(list, WorkspaceEntry{Path: clean, Name: filepath.Base(clean)}))
}

// RequestRemoveWorkspace gathers related sessions via Runtime.List(CWD) and user PTY state before confirm.
func (a *DesktopApp) RequestRemoveWorkspace(cwd string) {
	a.RemoveWDTargetSig.Set(cwd)
	a.RemoveWDDetailSig.Set("正在统计关联会话…")
	a.RemoveWDSig.Set(true)
	go a.removeWDDetailWorker(cwd)
}

func (a *DesktopApp) removeWDDetailWorker(cwd string) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	sums, err := a.rt.List(ctx, sdk.SessionFilter{CWD: cwd, IncludeArchived: true})
	hasTerm := a.pool.Peek(cwd) != nil
	count := len(sums)
	a.postUI(func() {
		if a.RemoveWDTargetSig.Peek() != cwd {
			return
		}
		termNote := "该工作区无活动用户终端。"
		if hasTerm {
			termNote = "该工作区有用户终端，移除时会终止该终端（不影响 Agent 会话）。"
		}
		errNote := ""
		if err != nil {
			errNote = "（读取会话列表出错：" + safeErrText(err) + "）"
		}
		detail := "关联会话 " + itoa(count) + " 个（含已归档）。移除只移出侧栏列表，不删除仓库文件与历史会话。" + termNote + errNote
		a.RemoveWDDetailSig.Set(detail)
	})
}

func (a *DesktopApp) ConfirmRemoveWorkspace() {
	cwd := a.RemoveWDTargetSig.Peek()
	a.RemoveWDSig.Set(false)
	var next []WorkspaceEntry
	for _, w := range a.WorkspacesSig.Peek() {
		if w.Path != cwd {
			next = append(next, w)
		}
	}
	a.saveWorkspacesOnUI(next)
	go a.removeWDCleanupWorker(cwd)
}

func (a *DesktopApp) removeWDCleanupWorker(cwd string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = a.pool.RemoveWorkspace(ctx, cwd)
}

// NewSession opens a new session handle for cwd (workspace remains not enabled until confirmed).
func (a *DesktopApp) NewSession(cwd string) {
	a.CloseDocs()
	if cwd == "" {
		if w := a.WorkspacesSig.Peek(); len(w) > 0 {
			cwd = w[0].Path
		}
	}
	if cwd != "" {
		clean, err := filepath.Abs(cwd)
		if err == nil {
			found := false
			for _, w := range a.WorkspacesSig.Peek() {
				if w.Path == clean {
					found = true
					break
				}
			}
			if !found {
				a.AddWorkspace(clean)
			}
		}
	}
	a.AppNoticeSig.Set("正在新建会话…")
	go a.openSessionWorker(sdk.OpenOptions{CWD: cwd, Interactive: true}, false)
}

// ResumeSession opens an existing session by ID. ReadOnly allows missing original CWD.
func (a *DesktopApp) ResumeSession(id message.SessionID, readOnly bool) {
	a.CloseDocs()
	a.lastResumeID = id
	a.LoadStateSig.Set("loading")
	a.LoadErrorSig.Set("")
	a.AppErrSig.Set("")
	a.AppNoticeSig.Set("正在载入会话…")
	go a.openSessionWorker(sdk.OpenOptions{Resume: id, ReadOnly: readOnly, Interactive: !readOnly}, true)
}

// RetryLoadSessionOnUI retries the last failed resume (or resyncs the active controller).
func (a *DesktopApp) RetryLoadSessionOnUI() {
	if a.lastResumeID != "" && a.LoadStateSig.Peek() == "failed" {
		a.ResumeSession(a.lastResumeID, false)
		return
	}
	if ctrl := a.ActiveCtrl(); ctrl != nil {
		ctrl.RetryLoadOnUI()
	}
}

// SetSystemDark updates the OS dark appearance signal and reapplies system theme.
func (a *DesktopApp) SetSystemDark(dark bool) {
	a.SystemDarkSig.Set(dark)
	if a.ThemeModeSig.Peek() == "system" {
		a.applyThemeOnUI("system")
	}
}

func (a *DesktopApp) openSessionWorker(opts sdk.OpenOptions, resume bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var sess session.Session
	var err error
	for attempt := 0; attempt < 20; attempt++ {
		sess, err = a.rt.Open(ctx, opts)
		if !errors.Is(err, session.ErrBusy) {
			break
		}
		// Previous handle may still be releasing its lease asynchronously after close.
		select {
		case <-time.After(150 * time.Millisecond):
		case <-ctx.Done():
			err = ctx.Err()
			attempt = 20
		}
	}
	if err != nil && resume && !opts.ReadOnly {
		// Original directory missing / changed: try read-only view so history stays inspectable.
		if errors.Is(err, session.ErrWorkspaceChanged) || errors.Is(err, os.ErrNotExist) || strings.Contains(err.Error(), "no such file") || strings.Contains(err.Error(), "workspace") {
			s2, e2 := a.rt.Open(ctx, sdk.OpenOptions{Resume: opts.Resume, ReadOnly: true, Interactive: false})
			if e2 == nil {
				a.postUI(func() {
					a.LoadStateSig.Set("")
					a.LoadErrorSig.Set("")
					a.AppNoticeSig.Set("原目录不可用，已按只读打开，可重新绑定")
					a.attachSessionOnUI(s2, true)
				})
				return
			}
		}
	}
	a.postUI(func() {
		if err != nil {
			if resume {
				a.LoadStateSig.Set("failed")
				a.LoadErrorSig.Set(safeErrText(err))
			} else {
				a.LoadStateSig.Set("")
			}
			msg := "打开会话失败：" + safeErrText(err)
			if !resume && (a.pendingPrompt != "" || a.pendingStarter != "" || len(a.pendingAttachPaths) > 0) {
				restoreText := a.pendingPrompt
				if restoreText == "" {
					restoreText = a.pendingStarter
				}
				if strings.TrimSpace(a.NewChatDraftSig.Peek()) == "" && strings.TrimSpace(restoreText) != "" {
					a.NewChatDraftSig.Set(restoreText)
				}
				a.pendingPrompt = ""
				a.pendingStarter = ""
				if len(a.pendingAttachPaths) > 0 {
					next := append(append([]string(nil), a.deferredAttachPaths...), a.pendingAttachPaths...)
					a.setDeferredAttachPathsOnUI(next)
					a.pendingAttachPaths = nil
					msg += "（已选图片已保留，可重新添加图片或提交时一并重试）"
				}
			}
			a.AppErrSig.Set(msg)
			a.AppNoticeSig.Set("")
			return
		}
		a.LoadStateSig.Set("")
		a.LoadErrorSig.Set("")
		a.AppNoticeSig.Set("")
		a.attachSessionOnUI(sess, true)
	})
}

// attachSessionOnUI registers a session handle into open tabs and optionally activates it.
func (a *DesktopApp) attachSessionOnUI(sess session.Session, selectTab bool) {
	id := string(sess.ID())
	if existing, ok := a.sessions[id]; ok {
		// Already attached in this process: reuse controller, never double-subscribe.
		if selectTab {
			a.activateTabOnUI(id)
		} else if a.SessionsCount() == 1 && a.ActiveIDSig.Peek() == "" {
			a.activateTabOnUI(id)
		}
		_ = existing
		return
	}
	d := NewUIDelivery(a.eng.Post, "snapshot", "history")
	ctrl := NewSessionController(sess, d, func(s2 session.Session, bg bool) {
		a.attachSessionOnUI(s2, !bg)
	})
	ctrl.onRunChanged = func() { a.refreshListsOnUI() }
	ctrl.SaveDefaultApproval = a.rt.SetDefaultApprovalMode
	a.sessions[id] = ctrl
	a.dels[id] = d
	a.tabIDs = append(a.tabIDs, id)
	a.syncTabsOnUI()
	ctrl.StartOnUI()
	if selectTab || len(a.tabIDs) == 1 {
		a.activateTabOnUI(id)
	}
	if a.pendingPrompt != "" {
		text := a.pendingPrompt
		paths := a.pendingAttachPaths
		a.pendingPrompt = ""
		a.pendingAttachPaths = nil
		a.NewChatDraftSig.Set("")
		ctrl.OnDraftEdited(text)
		ctrl.AutoSubmitWhenReadyOnUI(paths)
	} else if selectTab && (a.pendingStarter != "" || len(a.pendingAttachPaths) > 0) {
		text := a.pendingStarter
		if cur := a.NewChatDraftSig.Peek(); strings.TrimSpace(cur) != "" {
			text = cur
		}
		paths := a.pendingAttachPaths
		a.pendingStarter = ""
		a.pendingAttachPaths = nil
		a.NewChatDraftSig.Set("")
		if strings.TrimSpace(text) != "" {
			ctrl.OnDraftEdited(text)
		}
		if len(paths) > 0 {
			ctrl.AttachImages(paths)
		}
	}
	a.setDeferredAttachPathsOnUI(nil)
}

// setDeferredAttachPathsOnUI replaces the deferred new-chat image paths and
// their visible chip projection.
func (a *DesktopApp) setDeferredAttachPathsOnUI(paths []string) {
	a.deferredAttachPaths = append([]string(nil), paths...)
	a.NewChatDeferredSig.Set(append([]string{}, paths...))
}

// RemoveDeferredAttachPathOnUI removes one retained image chip from the
// new-chat page before a workspace/session attaches.
func (a *DesktopApp) RemoveDeferredAttachPathOnUI(path string) {
	out := make([]string, 0, len(a.deferredAttachPaths))
	removed := false
	for _, p := range a.deferredAttachPaths {
		if p != path {
			out = append(out, p)
		} else {
			removed = true
		}
	}
	if len(out) != len(a.deferredAttachPaths) {
		a.setDeferredAttachPathsOnUI(out)
		if removed {
			cleanupClipboardTempAttachment(path)
		}
	}
}

// SessionsCount returns number of attached controllers.
func (a *DesktopApp) SessionsCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.sessions)
}

func (a *DesktopApp) syncTabsOnUI() {
	byID := map[string]sdk.SessionSummary{}
	for _, s := range a.SummariesSig.Peek() {
		byID[string(s.ID)] = s
	}
	tabs := make([]TabItem, 0, len(a.tabIDs))
	for _, id := range a.tabIDs {
		ctrl := a.sessions[id]
		title := id
		chip := ""
		if ctrl != nil {
			snap := ctrl.SnapSig.Peek()
			chip = RunChipLabel(snap)
			if m := ctrl.HistSig.Peek(); len(m) > 0 {
				for _, h := range m {
					if h.Message != nil && h.Message.Role == "user" {
						for _, p := range h.Message.Parts {
							if tx, ok := p.(message.Text); ok && strings.TrimSpace(string(tx)) != "" {
								title = firstLine(string(tx))
								break
							}
						}
					}
					if title != id {
						break
					}
				}
			}
			if chip == "空闲" && snap.State == session.StateIdle {
				chip = ""
			}
		}
		if s, ok := byID[id]; ok && s.Title != "" && title == id {
			title = s.Title
		}
		if len([]rune(title)) > 24 {
			title = string([]rune(title)[:24]) + "…"
		}
		tabs = append(tabs, TabItem{ID: id, Title: title, Chip: chip, Active: id == a.ActiveIDSig.Peek()})
	}
	a.TabsSig.Set(tabs)
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return s
}

func (a *DesktopApp) activateTabOnUI(id string) {
	ctrl, ok := a.sessions[id]
	if !ok {
		return
	}
	// Reopening a background-retained session re-adds its title-bar tab
	// without opening a second handle (the live handle still owns the lease).
	present := false
	for _, t := range a.tabIDs {
		if t == id {
			present = true
			break
		}
	}
	if !present {
		a.tabIDs = append(a.tabIDs, id)
	}
	if a.DocsOpenSig.Peek() {
		a.CloseDocs()
	}
	if old := a.ctrl; old != nil && old != ctrl {
		old.DismissAttachmentPreviewOnUI()
	}
	a.ctrl = ctrl
	a.ActiveIDSig.Set(id)
	a.syncTabsOnUI()
	// Ensure a TerminalRail exists for active workspace (keeps PTY reading when collapsed).
	snap := ctrl.SnapSig.Peek()
	cwd := snap.CWD
	if cwd != "" {
		a.ensureRailOnUI(cwd)
		a.expandWorkspaceOnUI(cwd)
	}
}

// ensureRailOnUI returns (and caches) the TerminalRail for cwd without showing rail.
func (a *DesktopApp) ensureRailOnUI(cwd string) *TerminalRail {
	if r, ok := a.rails[cwd]; ok {
		return r
	}
	pal := a.activePaletteOnUI()
	r := NewTerminalRail(a.eng.Post, a.pool, cwd, pal)
	r.ThemeModeSig = a.ThemeModeSig
	r.FontScalePctSig = a.FontScalePctSig
	r.IsDarkFn = func() bool { return a.activePaletteOnUI().Dark }
	r.fontSize = FontXS * (float64(a.FontScalePctSig.Peek()) / 100.0)
	r.OnExit = func() { a.terminalRailExitedOnUI(cwd, r) }
	a.rails[cwd] = r
	return r
}

// terminalRailExitedOnUI closes the terminal rail when its user shell exits
// (typing exit, crash, or explicit terminate). The workspace PTY is dropped so
// the next terminal open starts a fresh login shell instead of showing a dead
// screen with a restart button.
func (a *DesktopApp) terminalRailExitedOnUI(cwd string, r *TerminalRail) {
	if cur, ok := a.rails[cwd]; ok && cur == r {
		delete(a.rails, cwd)
	}
	if ctrl := a.ActiveCtrl(); ctrl != nil && ctrl.SnapSig.Peek().CWD == cwd && a.RailOpenSig.Peek() {
		a.RailOpenSig.Set(false)
	}
	r.CloseOnUI()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = a.pool.RemoveWorkspace(ctx, cwd)
}

// ActiveRail returns active workspace's TerminalRail (nil when no active session).
func (a *DesktopApp) ActiveRail() *TerminalRail {
	ctrl := a.ActiveCtrl()
	if ctrl == nil {
		return nil
	}
	cwd := ctrl.SnapSig.Peek().CWD
	if cwd == "" {
		return nil
	}
	return a.ensureRailOnUI(cwd)
}

func (a *DesktopApp) ActiveCtrl() *SessionController { return a.ctrl }

// ToggleRail opens or collapses rail. Collapse never closes the PTY.
func (a *DesktopApp) ToggleRail() {
	if !a.RailOpenSig.Peek() {
		if r := a.ActiveRail(); r != nil {
			r.OpenOnUI()
		}
		a.RailOpenSig.Set(true)
	} else {
		a.RailOpenSig.Set(false)
	}
}

// CloseTab background=true ("后台保留") only detaches the view and keeps Runtime session running.
// background=false ("停止并释放") closes the session handle after cleanup on a worker.
func (a *DesktopApp) CloseTab(id string, background bool) {
	ctrl, ok := a.sessions[id]
	if !ok {
		return
	}
	if ctrl.PreviewOpenSig.Peek() {
		ctrl.DismissAttachmentPreviewOnUI()
	}
	if !background {
		ctrl.CloseOnUI()
		delete(a.sessions, id)
		delete(a.dels, id)
		a.cleanupClipboardTempsOnUI()
	}
	next := make([]string, 0, len(a.tabIDs))
	for _, t := range a.tabIDs {
		if t != id {
			next = append(next, t)
		}
	}
	a.tabIDs = next
	if a.ActiveIDSig.Peek() == id {
		a.ActiveIDSig.Set("")
		a.ctrl = nil
		if len(next) > 0 {
			a.activateTabOnUI(next[len(next)-1])
		} else {
			a.syncTabsOnUI()
		}
	} else {
		a.syncTabsOnUI()
	}
	if !background {
		sess := ctrl.Session()
		go a.closeHandleWorker(sess)
	}
}

func (a *DesktopApp) closeHandleWorker(sess session.Session) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = sess.Close(ctx)
}

func (a *DesktopApp) ArchiveSession(id message.SessionID, archived bool) {
	go a.archiveWorker(id, archived)
}

func (a *DesktopApp) archiveWorker(id message.SessionID, archived bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	err := a.rt.Archive(ctx, id, archived)
	a.postUI(func() {
		if err != nil {
			a.AppErrSig.Set("归档状态更新失败：" + safeErrText(err))
		}
		a.refreshListsOnUI()
	})
}

// DeleteSession permanently deletes a session after closing its open handle.
// Non-archived sessions are archived first because Runtime.Delete only removes
// archived, idle sessions.
func (a *DesktopApp) DeleteSession(id message.SessionID) {
	if _, open := a.sessions[string(id)]; open {
		a.CloseTab(string(id), false)
	}
	go a.deleteSessionWorker(id)
}

func (a *DesktopApp) deleteSessionWorker(id message.SessionID) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	retryBusy := func(fn func() error) error {
		var err error
		for {
			err = fn()
			if err == nil || !errors.Is(err, session.ErrBusy) {
				return err
			}
			select {
			case <-ctx.Done():
				return err
			case <-time.After(100 * time.Millisecond):
			}
		}
	}
	err := retryBusy(func() error { return a.rt.Archive(ctx, id, true) })
	if err == nil {
		err = retryBusy(func() error { return a.rt.Delete(ctx, id) })
	}
	a.postUI(func() {
		if err != nil {
			if errors.Is(err, session.ErrBusy) {
				a.AppErrSig.Set("删除会话失败：会话仍在使用或未空闲，请先停止后重试")
			} else {
				a.AppErrSig.Set("删除会话失败：" + safeErrText(err))
			}
		} else {
			a.AppNoticeSig.Set("已彻底删除会话")
		}
		a.refreshListsOnUI()
	})
}

// isArchivedSession reports whether id is currently listed in the archive.
func (a *DesktopApp) isArchivedSession(id string) bool {
	for _, s := range a.ArchivedSig.Peek() {
		if string(s.ID) == id {
			return true
		}
	}
	return false
}

func (a *DesktopApp) refreshListsOnUI() {
	// Debounce bursts of session list refreshes on UI thread (300ms).
	if a.listRefreshTimer != nil {
		a.listRefreshTimer.Stop()
	}
	a.listRefreshTimer = time.AfterFunc(250*time.Millisecond, func() {
		_ = a.d.Post(func() { go a.listWorker() })
	})
}

func (a *DesktopApp) listWorker() {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	sums, err := a.rt.List(ctx, sdk.SessionFilter{IncludeArchived: true})
	if err != nil {
		return
	}
	a.postUI(func() {
		var ready, archived []sdk.SessionSummary
		for _, s := range sums {
			if s.Archived {
				archived = append(archived, s)
			} else {
				ready = append(ready, s)
			}
		}
		a.SummariesSig.Set(ready)
		a.ArchivedSig.Set(archived)
	})
}

// RequestRebind opens confirmation showing old and new paths explicitly.
// The new path must be chosen via the folder picker (suggestedNew is only the
// picker's starting directory).
func (a *DesktopApp) RequestRebind(id message.SessionID, oldCWD, suggestedNew string) {
	a.RebindIDSig.Set(string(id))
	a.RebindOldCWD.Set(oldCWD)
	a.RebindNewCWD.Set("")
	a.RebindErrSig.Set("")
	a.rebindSuggestDir = suggestedNew
	a.RebindOpenSig.Set(true)
}

// ConfirmRebind releases open handles for that session, calls Runtime.Rebind on a worker, then
// reopens with workspace disabled so authorization & target confirmation must be granted again.
func (a *DesktopApp) ConfirmRebind(newCWD string) {
	sid := message.SessionID(a.RebindIDSig.Peek())
	oldCWD := a.RebindOldCWD.Peek()
	a.RebindOpenSig.Set(false)
	if sid == "" || strings.TrimSpace(newCWD) == "" {
		return
	}
	// Release open handle for sid in this process first (Rebind refuses open handles).
	if _, ok := a.sessions[string(sid)]; ok {
		a.CloseTab(string(sid), false) // async close; rebind worker also retries on ErrBusy
	}
	go a.rebindWorker(sid, oldCWD, newCWD)
}

func (a *DesktopApp) rebindWorker(sid message.SessionID, oldCWD, newCWD string) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var err error
	for i := 0; i < 10; i++ {
		err = a.rt.Rebind(ctx, sid, oldCWD, newCWD)
		if !errors.Is(err, session.ErrBusy) {
			break
		}
		select {
		case <-time.After(150 * time.Millisecond):
		case <-ctx.Done():
			err = ctx.Err()
			break
		}
	}
	a.postUI(func() {
		if err != nil {
			a.AppErrSig.Set("重新绑定失败：" + safeErrText(err))
			return
		}
		// Reopen without auto-continue and without workspace authorization.
		a.AppNoticeSig.Set("已重新绑定，请核对工作区授权与发送目标")
		a.ResumeSession(sid, false)
	})
}

// RequestCloseWindow is invoked by OnShouldClose (on main/UI thread).
// It NEVER blocks main thread: shows confirmation modal and returns false to caller.
func (a *DesktopApp) RequestCloseWindow() { a.CloseConfirmSig.Set(true) }

// ResolveCloseWindow handles user choice in close confirmation.
// choice: "background" (keep background sessions, close window only) or "quit" (clean up all, then quit).
func (a *DesktopApp) ResolveCloseWindow(choice string) {
	a.CloseConfirmSig.Set(false)
	if choice == "background" {
		// Detach view subscriptions so window can close cleanly while sessions stay open in Runtime.
		for id, c := range a.sessions {
			c.CloseOnUI()
			_ = id
		}
		a.cleanupClipboardTempsOnUI()
		a.d.Release()
		if a.opts.CloseWindow != nil {
			a.opts.CloseWindow(false)
		}
		return
	}
	// Full quit: clean up all sessions (flush & close) and user PTYs before w.Close()/a.Quit().
	for _, c := range a.sessions {
		c.CloseOnUI()
	}
	a.cleanupClipboardTempsOnUI()
	a.d.Release()
	go a.quitCleanupWorker()
}

func (a *DesktopApp) quitCleanupWorker() {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	// Snapshot open sessions from Runtime (including background-retained ones from earlier windows).
	handles := a.rt.OpenSessions()
	var wg sync.WaitGroup
	for _, s := range handles {
		wg.Add(1)
		go func(sess session.Session) {
			defer wg.Done()
			_ = sess.Close(ctx)
		}(s)
	}
	wg.Wait()
	a.pool.CloseAll(ctx)
	// All cleanup complete; close window then quit on UI/main thread.
	if a.opts.CloseWindow != nil {
		if !a.eng.Post(func() { a.opts.CloseWindow(true) }) {
			return
		}
	}
}

// CloseTheme mode setter.
func (a *DesktopApp) SetThemeMode(mode string) {
	// applyThemeOnUI (watched on ThemeModeSig) applies both native mode and palette once.
	a.ThemeModeSig.Set(mode)
	if a.ThemeModeSig.Peek() == mode {
		a.applyThemeOnUI(mode)
	}
}

func (a *DesktopApp) completionRoot() string {
	if ctrl := a.ActiveCtrl(); ctrl != nil {
		if cwd := ctrl.SnapSig.Peek().CWD; cwd != "" {
			return cwd
		}
	}
	return a.firstWorkspacePath()
}

func (a *DesktopApp) completionItemsForDraft(draft string) []completionItem {
	root := a.completionRoot()
	return completionItemsForDraft(draft, a.cmds, a.SkillMetas, func(query string) []string {
		if a.fileIndex == nil || root == "" {
			return nil
		}
		return a.fileIndex.Match(root, query)
	})
}

// Palette returns filtered command palette items for current query.
func (a *DesktopApp) PaletteItems() []PaletteItem {
	out := BuildPaletteItems(a.PaletteQuerySig.Get(), a.cmds, a.SkillMetas)
	q := strings.ToLower(strings.TrimSpace(a.PaletteQuerySig.Get()))
	for _, s := range a.SummariesSig.Get() {
		title := s.Title
		if title == "" {
			title = "会话 " + shortIDForPalette(string(s.ID))
		}
		detail := filepath.Base(s.CWD)
		if q != "" && !strings.Contains(strings.ToLower(title), q) && !strings.Contains(strings.ToLower(detail), q) {
			continue
		}
		out = append(out, PaletteItem{Key: "session:" + string(s.ID), Label: title, Detail: detail, Action: "session:" + string(s.ID)})
	}
	return out
}

func shortIDForPalette(s string) string {
	if len(s) > 8 {
		return s[:8]
	}
	return s
}

// RunPaletteItem executes a window action immediately or fills draft for extension/Skill items.
func (a *DesktopApp) RunPaletteItem(item PaletteItem) {
	a.PaletteOpenSig.Set(false)
	a.PaletteQuerySig.Set("")
	ctrl := a.ctrl
	switch {
	case strings.HasPrefix(item.Action, "session:"):
		id := strings.TrimPrefix(item.Action, "session:")
		if _, open := a.sessions[id]; open {
			a.activateTabOnUI(id)
		} else {
			a.ResumeSession(message.SessionID(id), false)
		}
	case strings.HasPrefix(item.Action, "win:"):
		a.runWindowAction(strings.TrimPrefix(item.Action, "win:"), ctrl)
	case strings.HasPrefix(item.Action, "cmd:"):
		name := strings.TrimPrefix(item.Action, "cmd:")
		if ctrl != nil {
			ctrl.OnDraftEdited("/" + name + " ")
		} else {
			a.NewChatDraftSig.Set("/" + name + " ")
		}
	case strings.HasPrefix(item.Action, "skill:"):
		name := strings.TrimPrefix(item.Action, "skill:")
		// Skill selection fills draft with /skill:<name>; never sends directly.
		cur := a.NewChatDraftSig.Peek()
		if ctrl != nil {
			cur = ctrl.DraftSig.Peek()
		}
		prefix := cur
		if prefix != "" && !strings.HasSuffix(prefix, " ") {
			prefix += " "
		}
		if ctrl != nil {
			ctrl.OnDraftEdited(prefix + "/skill:" + name)
		} else {
			a.NewChatDraftSig.Set(prefix + "/skill:" + name)
		}
	}
}

func (a *DesktopApp) runWindowAction(action string, ctrl *SessionController) {
	switch action {
	case "new-session":
		cwd := ""
		if ctrl != nil {
			cwd = ctrl.SnapSig.Peek().CWD
		}
		a.NewSession(cwd)
	case "toggle-rail":
		a.ToggleRail()
	case "toggle-sidebar":
		a.sidebarAutoCollapsed = false
		a.SidebarOpenSig.Set(!a.SidebarOpenSig.Peek())
	case "settings":
		a.SettingsOpenSig.Set(true)
	case "open-model-picker":
		a.ModelPickerOpenSig.Set(true)
	case "session-menu":
		if ctrl != nil {
			ctrl.ShowSessionMenuSig.Set(true)
		}
	case "rebind":
		if ctrl != nil {
			cwd := ctrl.SnapSig.Peek().CWD
			a.RequestRebind(ctrl.Session().ID(), cwd, cwd)
		}
	case "toggle-theme":
		if a.ThemeModeSig.Peek() == "dark" {
			a.SetThemeMode("light")
		} else {
			a.SetThemeMode("dark")
		}
	case "save":
		if ctrl != nil {
			ctrl.FlushNow()
		}
	case "compact":
		if ctrl != nil {
			ctrl.StartCompact()
		}
	case "cancel-compact":
		if ctrl != nil {
			ctrl.CancelCompact()
		}
	case "tree-navigate", "tree-branch", "tree-fork", "tree-fork-all":
		if ctrl != nil {
			ctrl.OpenTreePickerMode(action)
		}
	case "export-share", "export-backup", "export-rescue":
		if ctrl != nil {
			dir, err := os.MkdirTemp("", "gax-export-")
			if err != nil {
				a.AppErrSig.Set("创建导出目录失败：" + safeErrText(err))
				return
			}
			target := filepath.Join(dir, string(ctrl.Session().ID()))
			mode := "share"
			blobs := false
			if action == "export-backup" {
				mode, blobs = "backup", true
			} else if action == "export-rescue" {
				mode = "rescue"
			}
			ctrl.ExportNow(mode, blobs, target)
		}
	case "nav-refresh":
		a.refreshListsOnUI()
	case "open-docs":
		a.OpenDocs()
	}
}

// OpenDocs shows the workspace documentation page (README.md / docs) in the
// main card without touching the active session.
func (a *DesktopApp) OpenDocs() {
	a.docsReq++
	req := a.docsReq
	a.DocsOpenSig.Set(true)
	a.DocsLoadedSig.Set(false)
	a.DocsContentSig.Set("")
	a.DocsPathSig.Set("")
	a.DocsErrSig.Set("")
	ws := a.activeWorkspacePath()
	if ws == "" {
		a.DocsErrSig.Set("尚未选择工作区，无法打开文档。")
		return
	}
	go a.docsWorker(req, ws)
}

// CloseDocs hides the documentation page; callers may reopen a session instead.
func (a *DesktopApp) CloseDocs() {
	a.docsReq++
	if a.DocsOpenSig != nil && a.DocsOpenSig.Peek() {
		a.DocsOpenSig.Set(false)
	}
}

func (a *DesktopApp) docsWorker(req int, ws string) {
	const maxDocSize = 1 << 20
	candidates := []string{"README.md", "readme.md", "docs/README.md", "docs/index.md"}
	var content, rel, errMsg string
	for _, c := range candidates {
		p := filepath.Join(ws, c)
		st, err := os.Stat(p)
		if err != nil || st.IsDir() {
			continue
		}
		if st.Size() > maxDocSize {
			errMsg = "文档文件过大（超过 1 MB）：" + c
			break
		}
		b, rerr := os.ReadFile(p)
		if rerr != nil {
			errMsg = "读取文档失败：" + safeErrText(rerr)
			break
		}
		content, rel = string(b), c
		break
	}
	if content == "" && errMsg == "" {
		errMsg = "当前工作区未找到文档（README.md / docs/README.md）。"
	}
	a.postUI(func() {
		if a.docsReq != req || !a.DocsOpenSig.Peek() {
			return
		}
		if errMsg != "" {
			a.DocsErrSig.Set(errMsg)
			return
		}
		a.DocsPathSig.Set(homeShorten(filepath.Join(ws, rel)))
		a.DocsContentSig.Set(content)
		a.DocsLoadedSig.Set(true)
	})
}

// PaletteItem is one command palette entry.
type PaletteItem struct {
	Key    string
	Label  string
	Detail string
	Action string
}

// BuildPaletteItems aggregates window actions, extension.Command entries and Skill index items.
func BuildPaletteItems(query string, commands []extension.Command, skills []extension.SkillMeta) []PaletteItem {
	q := strings.ToLower(strings.TrimSpace(query))
	var out []PaletteItem
	add := func(p PaletteItem) {
		if q == "" || strings.Contains(strings.ToLower(p.Label), q) || strings.Contains(strings.ToLower(p.Detail), q) {
			out = append(out, p)
		}
	}
	winActions := []struct{ id, label, detail string }{
		{"new-session", "新会话", "⌘⇧N"},
		{"toggle-rail", "打开终端", "⌘T"},
		{"open-model-picker", "选择下一条消息的模型", "切换从下一次请求生效"},
		{"toggle-sidebar", "切换侧栏", "展开或收起左侧会话列表"},
		{"session-menu", "会话菜单", "分支、导出与重新绑定入口"},
		{"rebind", "重新绑定工作区", "核对新旧路径后重新绑定"},
		{"settings", "打开设置", "常规、模型、终端、快捷键、会话与关于"},
		{"toggle-theme", "切换深色 / 浅色主题", "切换窗口配色主题"},
		{"save", "立即保存", "Flush 当前会话并同步落盘"},
		{"compact", "立即压缩", "手动启动最小上下文压缩"},
		{"cancel-compact", "取消压缩", "取消当前 CompactID 的压缩"},
		{"tree-navigate", "从历史节点继续", "选择历史节点执行 Navigate"},
		{"tree-branch", "在新会话分支", "选择历史节点执行 Branch"},
		{"tree-fork", "复制分叉所选节点", "对所选节点执行 Fork"},
		{"tree-fork-all", "整树复制分叉", "不带切点复制整个会话树（Fork 整树）"},
		{"export-share", "分享脱敏副本", "导出脱敏分享副本（不含 Opaque 密钥信息）"},
		{"export-backup", "私有备份", "导出私有备份副本（含 Blob）"},
		{"export-rescue", "导出救援副本", "导出故障救援副本"},
		{"nav-refresh", "刷新会话列表", "重新读取 Runtime.List 就绪摘要"},
		{"open-docs", "打开文档", "查看当前工作区的 README / docs"},
	}
	for _, w := range winActions {
		add(PaletteItem{Key: "win:" + w.id, Label: w.label, Detail: w.detail, Action: "win:" + w.id})
	}
	for _, c := range commands {
		if c.Name == "" {
			continue
		}
		add(PaletteItem{Key: "cmd:" + c.Name, Label: "/" + c.Name, Detail: "扩展命令 · " + c.Description, Action: "cmd:" + c.Name})
	}
	for _, s := range skills {
		if s.Name == "" {
			continue
		}
		detail := "Skill · " + s.Source + " · 填入草稿不直接发送"
		if s.Description != "" {
			detail = s.Description + "（填入草稿不直接发送）"
		}
		add(PaletteItem{Key: "skill:" + s.Name, Label: "Skill: " + s.Name, Detail: detail, Action: "skill:" + s.Name})
	}
	return out
}

// copyTextOnUI writes text to the system clipboard on the UI thread and shows
// transient per-node feedback. copySeq guards the delayed clear so an older
// timer can never wipe feedback for a newer copy.
func (a *DesktopApp) copyTextOnUI(key, text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	state := key
	if !a.eng.WriteClipboardText(text) {
		state = key + "|fail"
	}
	a.copySeq++
	seq := a.copySeq
	a.CopyStateSig.Set(state)
	time.AfterFunc(1500*time.Millisecond, func() {
		_ = a.d.Post(func() { a.clearCopyFeedbackOnUI(seq) })
	})
}

// clearCopyFeedbackOnUI clears one copy token's feedback on the UI thread.
func (a *DesktopApp) clearCopyFeedbackOnUI(seq int) {
	if a.copySeq == seq {
		a.CopyStateSig.Set("")
	}
}
