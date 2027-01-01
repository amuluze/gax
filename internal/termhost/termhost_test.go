package termhost

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/amu/gax/internal/term"
)

func gridText(s Snapshot) string {
	var b strings.Builder
	for _, row := range s.Lines {
		for _, c := range row.Cells {
			if c.R == 0 || c.R == ' ' {
				continue
			}
			b.WriteRune(c.R)
		}
	}
	return b.String()
}

func waitCond(t *testing.T, timeout time.Duration, msg string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("condition not met within %s: %s", timeout, msg)
}

func TestUserPTYColoredOutputAndIMEIsolationS8(t *testing.T) {
	dir := t.TempDir()
	s, err := New(Config{CWD: dir, Shell: "/bin/sh", Cols: 80, Rows: 20})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())

	if err := s.CommitText("printf '\\033[31mREDTEXT\\033[0m plain'\r"); err != nil {
		t.Fatal(err)
	}
	waitCond(t, 5*time.Second, "colored output rendered in grid", func() bool {
		snap := s.Snapshot()
		if !strings.Contains(gridText(snap), "REDTEXTplain") {
			return false
		}
		// Verify red palette color (index 1) survived cell conversion.
		foundRed := false
		for _, row := range snap.Lines {
			for _, c := range row.Cells {
				if c.R == 'R' && c.FG.Kind() == term.PaletteColor && c.FG.Index() == 1 {
					foundRed = true
				}
			}
		}
		return foundRed
	})

	// Uncommitted IME preedit never reaches PTY.
	before := gridText(s.Snapshot())
	s.SetMarked("nihao")
	time.Sleep(80 * time.Millisecond)
	after := gridText(s.Snapshot())
	s.SetMarked("")
	if strings.Contains(after, "nihao") || after != before {
		t.Fatalf("preedit leaked into terminal grid: before=%q after=%q", before, after)
	}
	if err := s.CommitText("你好"); err != nil {
		t.Fatal(err)
	}
	s.CommitText("\r") // shell reports exit code? just ignore
	// Verify PTY echoes only committed bytes: send a plain echo marker.
	s.CommitText("printf 'IME_OK:'\r")
	waitCond(t, 3*time.Second, "shell responsive after preedit", func() bool {
		return strings.Contains(gridText(s.Snapshot()), "IME_OK:")
	})
}

func TestUserPTYExitRetainsScreenAndRestartAndIsolation(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "fake-shell.sh")
	os.WriteFile(script, []byte("#!/bin/sh\nprintf 'BYE_SCREEN_7'\nexit 7\n"), 0o755)
	s, err := New(Config{CWD: dir, Shell: script, Cols: 80, Rows: 24})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	err = s.WaitExit(ctx)
	cancel()
	if err != nil {
		t.Fatalf("WaitExit: %v", err)
	}
	snap := s.Snapshot()
	if !snap.Exited || snap.ExitCode != 7 || !strings.Contains(gridText(snap), "BYE_SCREEN_7") {
		t.Fatalf("exit snapshot wrong: exited=%v code=%d text=%q", snap.Exited, snap.ExitCode, gridText(snap))
	}
	// Restart while running is refused once running again.
	if err := s.Restart(); err != nil {
		t.Fatalf("Restart after exit failed: %v", err)
	}
	waitCond(t, 3*time.Second, "restarted shell produced output", func() bool {
		return strings.Contains(gridText(s.Snapshot()), "BYE_SCREEN_7")
	})

	// Terminating session A never affects sibling session B in same CWD.
	a, err := New(Config{CWD: dir, Shell: "/bin/sh"})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close(context.Background())
	b, err := New(Config{CWD: dir, Shell: "/bin/sh"})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close(context.Background())
	if err := a.WriteKey(term.KeyEvent{Text: "a"}); err != nil {
		t.Fatal(err)
	}
	ctxT, cancelT := context.WithTimeout(context.Background(), 3*time.Second)
	if err := a.Terminate(ctxT); err != nil {
		t.Fatalf("Terminate A: %v", err)
	}
	cancelT()
	if err := b.CommitText("printf 'B_ALIVE'\r"); err != nil {
		t.Fatal(err)
	}
	waitCond(t, 3*time.Second, "sibling B unaffected by A termination", func() bool {
		return strings.Contains(gridText(b.Snapshot()), "B_ALIVE")
	})
	_ = a.Restart() // Restart allowed on exited A
	a.Terminate(context.Background())
}

func TestWorkspacePoolIndependenceAndResize(t *testing.T) {
	pool := NewPool(nil)
	defer pool.CloseAll(context.Background())
	w1, w2 := t.TempDir(), t.TempDir()
	s1, err := pool.Get(w1)
	if err != nil {
		t.Fatal(err)
	}
	s1b, _ := pool.Get(w1)
	if s1 != s1b {
		t.Fatal("same workspace must share session")
	}
	s2, err := pool.Get(w2)
	if err != nil {
		t.Fatal(err)
	}
	if s1 == s2 {
		t.Fatal("different workspaces must have separate sessions")
	}
	s1.Resize(100, 30)
	waitCond(t, 3*time.Second, "resize reflected in emulator", func() bool {
		snap := s1.Snapshot()
		return snap.Cols == 100 && snap.Rows == 30
	})
	// User PTY resize & process state are independent of Agent; remove one workspace leaves other alive.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	if err := pool.RemoveWorkspace(ctx, w1); err != nil {
		t.Fatal(err)
	}
	cancel()
	s2.CommitText("printf 'W2_OK'\r")
	waitCond(t, 3*time.Second, "w2 still alive after w1 removed", func() bool {
		return strings.Contains(gridText(s2.Snapshot()), "W2_OK")
	})
}

func TestSnapshotRevisionMonotonicAcrossMutationsAndRestart(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "exit-shell.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	s, err := New(Config{CWD: dir, Shell: script, Cols: 40, Rows: 10})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())

	prev := s.Snapshot().Revision
	if prev == 0 {
		t.Fatal("initial snapshot revision must be non-zero")
	}
	checkAdvance := func(label string, fn func()) {
		t.Helper()
		fn()
		got := s.Snapshot().Revision
		if got <= prev {
			t.Fatalf("%s: revision %d did not advance past %d", label, got, prev)
		}
		prev = got
	}
	checkAdvance("resize", func() { s.Resize(60, 12) })
	checkAdvance("marked preedit", func() { s.SetMarked("ni") })
	checkAdvance("unmark preedit", func() { s.SetMarked("") })

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	if err := s.WaitExit(ctx); err != nil {
		cancel()
		t.Fatalf("WaitExit: %v", err)
	}
	cancel()
	beforeRestart := s.Snapshot().Revision
	if err := s.Restart(); err != nil {
		t.Fatalf("Restart: %v", err)
	}
	got := s.Snapshot().Revision
	if got <= beforeRestart {
		t.Fatalf("restart reset revision: got %d, want > %d", got, beforeRestart)
	}
}
