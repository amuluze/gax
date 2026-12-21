// Package rails 的浏览器 Rail：发现并启动本机 Chromium 系浏览器，
// 经 CDP（DevTools 协议）做导航与 screencast，把页面渲染进 Viva 视图。
//
// 安全边界：
//   - 调试端口只绑回环（127.0.0.1，Chromium 默认；从不传 --remote-debugging-address）；
//   - 专用 user-data-dir（~/.gax/browser-profile），不碰用户日常浏览器配置；
//   - 浏览器进程独立进程组，rail 关闭即清理。
package rails

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// BrowserCandidate 是按优先级排列的可执行探测候选。
var browserCandidates = map[string][]string{
	"darwin": {
		"/Applications/Chromium.app/Contents/MacOS/Chromium",
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
		"/Applications/Google Chrome Canary.app/Contents/MacOS/Google Chrome Canary",
		"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
		"/Applications/Brave Browser.app/Contents/MacOS/Brave Browser",
	},
	"linux": {
		"/usr/bin/chromium",
		"/usr/bin/chromium-browser",
		"/usr/bin/google-chrome",
		"/usr/bin/microsoft-edge",
	},
}

// ErrNoBrowser 表示本机没有可用的 Chromium 系浏览器。
var ErrNoBrowser = errors.New("未找到 Chromium 系浏览器（可用 GAX_BROWSER 指定路径）")

// FindBrowser 返回浏览器可执行路径：GAX_BROWSER 优先，其次平台候选表。
// GAX_BROWSER 设了但文件不存在 → 直接报错（显式配置不许静默回退）。
func FindBrowser() (string, error) {
	if p := strings.TrimSpace(os.Getenv("GAX_BROWSER")); p != "" {
		if st, err := os.Stat(p); err != nil || st.IsDir() {
			return "", fmt.Errorf("GAX_BROWSER=%s 不可用: %w", p, err)
		}
		return p, nil
	}
	for _, p := range browserCandidates[runtime.GOOS] {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, nil
		}
	}
	return "", ErrNoBrowser
}

// freshBrowserProfile 重建专用配置目录：每次启动全新 profile，
// 顺带清掉上次异常退出留下的 SingletonLock。
func freshBrowserProfile() (string, error) {
	dir, err := browserProfileDir()
	if err != nil {
		return "", err
	}
	if err := os.RemoveAll(dir); err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return dir, nil
}

// devToolsPort 轮询 profile 目录的 DevToolsActivePort 文件（Chromium 以
// --remote-debugging-port=0 启动时把实际端口写在这里，首行是端口），
// 避免预占端口的 TOCTOU 竞态。
func devToolsPort(profileDir string, timeout time.Duration) (int, error) {
	path := filepath.Join(profileDir, "DevToolsActivePort")
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(path); err == nil {
			line := strings.TrimSpace(strings.SplitN(string(data), "\n", 2)[0])
			if port, err := strconv.Atoi(line); err == nil && port > 0 {
				return port, nil
			}
		}
		time.Sleep(150 * time.Millisecond)
	}
	return 0, errors.New("DevToolsActivePort 未出现（浏览器启动失败？）")
}

// browserProfileDir 返回专用配置目录（~/.gax/browser-profile）。
func browserProfileDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(home, ".gax", "browser-profile")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return dir, nil
}

// browserLaunchArgs 构建 Chromium 启动参数（纯函数，便于单测断言安全边界）。
// 禁止出现 --remote-debugging-address（防绑外接口）。
func browserLaunchArgs(browser, profileDir string, port int, url string) []string {
	args := []string{
		"--headless=new",
		"--remote-debugging-port=" + strconv.Itoa(port),
		"--user-data-dir=" + profileDir,
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-features=Translate,BackForwardCache",
		"--window-size=1280,900",
	}
	if url != "" {
		args = append(args, url)
	}
	return args
}

// StartBrowser 启动浏览器并连接首页，返回会话。
func StartBrowser(initialURL string) (*BrowserSession, error) {
	bin, err := FindBrowser()
	if err != nil {
		return nil, err
	}
	profile, err := freshBrowserProfile()
	if err != nil {
		return nil, err
	}
	// 端口 0 = 由 Chromium 自选并写入 DevToolsActivePort。
	args := browserLaunchArgs(bin, profile, 0, initialURL)
	cmd := exec.Command(bin, args...)
	cmd.SysProcAttr = processGroupAttr()
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("启动浏览器: %w", err)
	}
	port, err := devToolsPort(profile, 20*time.Second)
	if err != nil {
		_ = killProcessGroup(cmd)
		return nil, err
	}
	s, err := newBrowserSession(cmd, port, initialURL)
	if err != nil {
		_ = killProcessGroup(cmd)
		return nil, err
	}
	return s, nil
}
