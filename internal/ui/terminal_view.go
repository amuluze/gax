package ui

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/amu/gax/internal/termhost"
	kui "github.com/amuluze/kite/ui"
	"github.com/amuluze/kite/ui/terminal"
)

// TerminalRail is the per-workspace user terminal controller. It owns the PTY
// session, pumps snapshots to the UI thread and feeds them to a
// kite/ui/terminal view, which paints the grid, hosts the IME surface and
// routes keys, paste and input-method commits back into the session through
// ptyDriver. Terminal updates repaint only that view and never touch chat
// signals, chat relayout or the chat conversion cursor.
type TerminalRail struct {
	post     func(func()) bool // target window Engine().Post (return value checked)
	delivery *UIDelivery       // coalesces full-grid snapshots: at most one in-flight UI apply
	pool     *termhost.Pool
	cwd      string
	pal      Palette

	sess      *termhost.Session
	snap      termhost.Snapshot
	view      *terminal.View // built by BuildNode; nil until the rail is mounted
	fontSize  float64
	closed    atomic.Bool
	done      chan struct{}
	closeOnce sync.Once

	// OnExit runs on the UI thread once when the shell snapshot first reports
	// exited. DesktopApp wires it to collapse the rail and drop the workspace
	// PTY so the next terminal open starts a fresh login shell.
	OnExit func()

	// Optional theme/scale signals wired by DesktopApp so style closures subscribe
	// to changes (applyStyleOnUI pushes the resolved values into the view).
	ThemeModeSig    *kui.Signal[string]
	FontScalePctSig *kui.Signal[int]
	IsDarkFn        func() bool

	FooterSig          *kui.Signal[string]
	ExitedSig          *kui.Signal[bool]
	StatusChip         *kui.Signal[string]
	ShowConfirmTermSig *kui.Signal[bool]
}

// NewTerminalRail builds a rail for workspace cwd. post must be the target
// window's Engine().Post method value.
func NewTerminalRail(post func(func()) bool, pool *termhost.Pool, cwd string, pal Palette) *TerminalRail {
	return &TerminalRail{
		post:               post,
		delivery:           NewUIDelivery(post, "terminal-snapshot"),
		pool:               pool,
		cwd:                cwd,
		pal:                pal,
		fontSize:           FontXS,
		done:               make(chan struct{}),
		FooterSig:          kui.NewSignal("login shell"),
		ExitedSig:          kui.NewSignal(false),
		StatusChip:         kui.NewSignal("login shell"),
		ShowConfirmTermSig: kui.NewSignal(false),
	}
}

// reactivePaletteOnUI returns the current theme palette and subscribes the
// caller's style binding to theme signals. Only call in reactive closures, never in Draw.
func (t *TerminalRail) reactivePaletteOnUI() Palette {
	if t.IsDarkFn != nil {
		if t.IsDarkFn() {
			return DarkPalette()
		}
		return LightPalette()
	}
	if t.ThemeModeSig != nil {
		if t.ThemeModeSig.Get() == "dark" {
			return DarkPalette()
		}
		return LightPalette()
	}
	return t.pal
}

func termFooterText(cwd string, cols, rows int, exited bool) string {
	if exited {
		return "bash · 已退出"
	}
	p := homeShorten(cwd)
	base := p
	if idx := strings.LastIndexByte(p, '/'); idx >= 0 {
		base = p[idx+1:]
	}
	br := []rune(base)
	if len(br) > 14 {
		base = string(br[:12]) + "…"
	}
	if len([]rune(p)) > 22 {
		p = "~/…/" + base
	}
	return fmt.Sprintf("bash · %d×%d · cwd %s", cols, rows, p)
}

// Session returns the underlying user PTY session (nil before OpenOnUI).
func (t *TerminalRail) Session() *termhost.Session { return t.sess }

// View returns the kite/ui/terminal view (nil until BuildNode mounted it).
func (t *TerminalRail) View() *terminal.View { return t.view }

// OpenOnUI obtains or reuses the workspace's pooled PTY session and starts refresh.
func (t *TerminalRail) OpenOnUI() {
	if t.closed.Load() || t.sess != nil {
		return
	}
	s, err := t.pool.Get(t.cwd)
	if err != nil {
		t.FooterSig.Set("启动终端失败：" + safeErrText(err))
		return
	}
	t.sess = s
	t.snap = s.Snapshot()
	t.ExitedSig.Set(t.snap.Exited)
	t.StatusChip.Set("login shell")
	t.FooterSig.Set(termFooterText(t.cwd, t.snap.Cols, t.snap.Rows, t.snap.Exited))
	if t.snap.Exited {
		if t.OnExit != nil {
			t.OnExit()
			if t.closed.Load() {
				return
			}
		}
	}
	go t.refreshWorker(t.sess, t.snap.Revision)
}

// postSnapshotOnUI schedules the latest full-grid snapshot for the UI thread.
// UIDelivery.PostLatest keeps at most one closure in flight, so a burst of PTY
// output coalesces into one apply/repaint instead of queueing every frame.
func (t *TerminalRail) postSnapshotOnUI(snap termhost.Snapshot) bool {
	if t.delivery != nil {
		return t.delivery.PostLatest("terminal-snapshot", snap, func(v any) {
			t.applyTermSnapshotOnUI(v.(termhost.Snapshot))
		})
	}
	if t.post == nil {
		return false
	}
	return t.post(func() { t.applyTermSnapshotOnUI(snap) })
}

func (t *TerminalRail) refreshWorker(s *termhost.Session, startRev uint64) {
	lastRev := startRev
	for {
		select {
		case <-t.done:
			return
		case <-s.Notify():
		}
		if t.closed.Load() {
			return
		}
		snap := s.Snapshot()
		if snap.Revision == lastRev {
			continue
		}
		lastRev = snap.Revision
		if !t.postSnapshotOnUI(snap) {
			return // engine closed -> exit pump
		}
	}
}

// CloseOnUI stops this view's refresh loop. It does not terminate the pooled PTY
// unless TerminateUserShellOnUI is called explicitly (collapse keeps reading bytes).
func (t *TerminalRail) CloseOnUI() {
	t.closed.Store(true)
	t.closeOnce.Do(func() {
		if t.done != nil {
			close(t.done)
		}
	})
	if t.delivery != nil {
		t.delivery.Release()
	}
}

func (t *TerminalRail) applyTermSnapshotOnUI(snap termhost.Snapshot) {
	if t.closed.Load() {
		return
	}
	// Reject a snapshot captured before an already-applied Resize/Restart/exit.
	// Without this an older queued closure can overwrite a newer grid and make
	// the next Draw request another resize (visible flicker).
	if snap.Revision != 0 && t.snap.Revision != 0 && snap.Revision < t.snap.Revision {
		return
	}
	t.snap = snap
	if snap.Exited != t.ExitedSig.Peek() {
		t.ExitedSig.Set(snap.Exited)
		if snap.Exited && t.OnExit != nil {
			t.OnExit()
			if t.closed.Load() {
				return
			}
		}
	}
	if t.StatusChip.Peek() != "login shell" {
		t.StatusChip.Set("login shell")
	}
	if t.IsDarkFn != nil {
		if t.IsDarkFn() {
			t.pal = DarkPalette()
		} else {
			t.pal = LightPalette()
		}
	}
	foot := termFooterText(t.cwd, snap.Cols, snap.Rows, snap.Exited)
	if foot != t.FooterSig.Peek() {
		t.FooterSig.Set(foot)
	}
	if t.view != nil {
		t.view.SetPalette(t.viewPalette())
		t.view.SetScreen(railScreen{snap: snap}) // display list only; zero chat relayout
	}
}

// TerminateUserShellOnUI kills only the user shell process group on a worker.
func (t *TerminalRail) TerminateUserShellOnUI() {
	t.ShowConfirmTermSig.Set(false)
	s := t.sess
	if s == nil {
		return
	}
	go t.terminateWorker(s)
}

func (t *TerminalRail) terminateWorker(s *termhost.Session) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = s.Terminate(ctx)
	t.postSnapshotOnUI(s.Snapshot())
}

// viewPalette converts the gax term-* tokens into the view's content colors.
func (t *TerminalRail) viewPalette() terminal.Palette {
	p := t.pal
	var ansi [16]kui.Color
	for i, rgb := range p.TermANSI {
		ansi[i] = kui.RGB(rgb[0], rgb[1], rgb[2])
	}
	return terminal.Palette{ANSI: ansi, Foreground: p.TermText, Background: p.TermBg, Cursor: p.TermGreen}
}

// newViewOnUI builds the kite/ui/terminal view over the current session state.
// Call it inside the parent's Children closure. Without a session the view is
// read-only: keys bubble and no resize is requested.
func (t *TerminalRail) newViewOnUI() *terminal.View {
	var drv terminal.Driver
	if t.sess != nil {
		drv = ptyDriver{rail: t}
	}
	return terminal.New(terminal.Options{
		Screen:  railScreen{snap: t.snap},
		Driver:  drv,
		Palette: t.viewPalette(),
		Metrics: terminal.Metrics{FontSize: t.fontSize},
	})
}

// applyStyleOnUI pushes the current palette and font size into the view; a
// grid that no longer fits is requested from the session on the next paint.
func (t *TerminalRail) applyStyleOnUI() {
	if t.view == nil {
		return
	}
	t.view.SetPalette(t.viewPalette())
	t.view.SetMetrics(terminal.Metrics{FontSize: t.fontSize})
}

// BuildNode constructs the Kite rail card once.
func (t *TerminalRail) BuildNode(onToggleClose func()) *kui.Node {
	t.OpenOnUI()

	// Keep only the inner terminal operation card; no outer surface, header or footer.
	container := kui.Column().FillWidth().FillHeight().Gap(6)
	container.Children(func() {
		// Confirm-terminate banner (never affects Agent)
		kui.Show(t.ShowConfirmTermSig, func() {
			box := kui.Column().FillWidth().Background(func() kui.Color { return t.reactivePaletteOnUI().WarnSoft }).Radius(RadiusItem).Pad(8).Gap(6)
			box.Children(func() {
				kui.Text("终止用户终端？只结束该终端的 shell，不影响 Agent 任务。").FontSize(FontSM).Foreground(func() kui.Color { return t.reactivePaletteOnUI().TextPrimary })
				row := kui.Row().Gap(8)
				row.Children(func() {
					kui.Button("确认终止").FontSize(FontSM).Background(func() kui.Color { return t.reactivePaletteOnUI().DiffRed }).Foreground(func() kui.Color { return t.reactivePaletteOnUI().TextInverse }).
						Key("term-confirm-kill").OnClick(func() { t.TerminateUserShellOnUI() })
					kui.Button("取消").FontSize(FontSM).OnClick(func() { t.ShowConfirmTermSig.Set(false) })
				})
			})
		})
		t.view = t.newViewOnUI()
		g := t.view.Node()
		g.Grow(1).
			Key("term-canvas").
			Background(func() kui.Color { return t.reactivePaletteOnUI().TermBg }).
			Radius(RadiusSurface).
			Style(kui.PaddingLTRB(16, 12, 16, 12))
		// Header actions remain reachable from the terminal card's context menu.
		g.ContextMenu(
			kui.MenuItem{Title: "终止用户终端", OnClick: func() { t.ShowConfirmTermSig.Set(true) }},
			kui.MenuItem{Title: "收起终端", Shortcut: "⌘T", OnClick: func() {
				if onToggleClose != nil {
					onToggleClose()
				}
			}},
		)
	})
	return container
}
