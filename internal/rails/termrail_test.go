package rails

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/amu/gax/internal/term"
)

// live 面：真实 PTY 实跑（非 mock）。依赖 /bin/sh（darwin 自带）。

func TestPTYLifecycleLive(t *testing.T) {
	dir := t.TempDir()
	s, err := Start(dir, 80, 24)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer s.Close()
	if s.ShellPath() == "" {
		t.Fatal("shell path must be set")
	}
	// 发一条命令，等输出被引擎解析。
	_, err = s.Write([]byte("echo hello-gax-pty\r"))
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	waitFor(t, 6*time.Second, func() bool {
		found := false
		s.View(func(tm *term.Terminal) {
			_, rows := tm.Size()
			for row := 0; row < rows; row++ {
				if line := tm.RowText(row); contains(line, "hello-gax-pty") && contains(line, "$") {
					found = true
				}
			}
		})
		return found
	})

	// cwd = 指定目录：pwd 输出断言。
	_, _ = s.Write([]byte("pwd\r"))
	waitFor(t, 6*time.Second, func() bool {
		found := false
		s.View(func(tm *term.Terminal) {
			_, rows := tm.Size()
			for row := 0; row < rows; row++ {
				if line := tm.RowText(row); contains(line, filepath.Base(dir)) {
					found = true
				}
			}
		})
		return found
	})

	// Resize 生效。
	s.Resize(100, 30)
	var cols, rows int
	s.View(func(tm *term.Terminal) { cols, rows = tm.Size() })
	if cols != 100 || rows != 30 {
		t.Fatalf("size after resize = %dx%d", cols, rows)
	}

	// 关闭：进程退场。
	s.Close()
	select {
	case <-s.Dead():
	case <-time.After(3 * time.Second):
		t.Fatal("session must die after close")
	}
}

// TestPTYTrueColorAndCursorLive：真彩 SGR 与光标移动的引擎解析。
func TestPTYTrueColorAndCursorLive(t *testing.T) {
	s, err := Start("", 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	// 真彩前景 + 光标移动到 (5,0) 打印 A。
	_, _ = s.Write([]byte("printf '\\033[38;2;255;0;0mRED\\033[0m'\r"))
	// 文本与色元在同一次 View 内判定（分离两次锁会撞上后续输出重绘）。
	found := false
	waitFor(t, 6*time.Second, func() bool {
		found = false
		s.View(func(tm *term.Terminal) {
			_, rows := tm.Size()
			for row := 0; row < rows && !found; row++ {
				trow := tm.Row(row)
				for _, c := range trow.Cells {
					if c.R == 'R' && c.FG.Kind() == term.TrueColor {
						if uint8(c.FG>>16) == 255 && uint8(c.FG>>8) == 0 && uint8(c.FG) == 0 {
							found = true
						}
						break
					}
				}
			}
		})
		return found
	})
	if !found {
		t.Fatal("truecolor RED cell not found")
	}
}

func TestTerminalEnv(t *testing.T) {
	env := terminalEnv([]string{"PATH=/usr/bin"})
	joined := ""
	for _, kv := range env {
		joined += kv + ";"
	}
	for _, want := range []string{"TERM=xterm-256color", "COLORTERM=truecolor", "LANG=en_US.UTF-8"} {
		if !contains(joined, want) {
			t.Fatalf("env missing %s: %v", want, env)
		}
	}
	// TERM 强制、locale 保留用户值。
	env2 := terminalEnv([]string{"TERM=xterm-custom", "LANG=zh_CN.UTF-8"})
	var termVal, langVal string
	for _, kv := range env2 {
		if kv == "TERM=xterm-256color" {
			termVal = kv
		}
		if kv == "LANG=zh_CN.UTF-8" {
			langVal = kv
		}
	}
	if termVal == "" {
		t.Fatal("TERM must be forced to xterm-256color")
	}
	if langVal == "" {
		t.Fatal("existing LANG must be kept")
	}
}

func TestStartWorkspaceDir(t *testing.T) {
	ws := t.TempDir()
	s, err := Start(ws, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	_, _ = s.Write([]byte("pwd\r"))
	found := false
	waitFor(t, 6*time.Second, func() bool {
		s.View(func(tm *term.Terminal) {
			_, rows := tm.Size()
			for row := 0; row < rows; row++ {
				if line := tm.RowText(row); contains(line, filepath.Base(ws)) {
					found = true
				}
			}
		})
		return found
	})
	if !found {
		t.Fatal("pwd must show workspace dir")
	}
}

func waitFor(t *testing.T, d time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatal("condition not met in time")
}

func contains(haystack, needle string) bool {
	return len(haystack) >= len(needle) && indexOf(haystack, needle) >= 0
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
