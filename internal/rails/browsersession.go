package rails

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image/jpeg"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/amu/gax/internal/gfxutil"
	"github.com/vivaui/viva/gfx"
)

// schemeRe 匹配带 // 的协议前缀（http:// 等；不把 localhost:3000 当协议）。
var schemeRe = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.-]*://`)

// hasHostDot 判断输入像不像一个域名（含点且无空格）。
func hasHostDot(s string) bool {
	return strings.Contains(s, ".") && !strings.ContainsAny(s, " \t")
}

// BrowserSession 是浏览器 rail 的会话：浏览器进程 + 页面级 CDP + screencast 位图。
type BrowserSession struct {
	cmd  *exec.Cmd
	port int
	conn *cdpConn

	mu     sync.Mutex
	bitmap gfx.Bitmap
	scale  float64 // 位图像素 / CSS 像素（DPR）
	url    string
	title  string
	dead   bool
	wake   chan struct{}

	pumpMu sync.Mutex
	once   sync.Once
}

func newBrowserSession(cmd *exec.Cmd, port int, initialURL string) (*BrowserSession, error) {
	if err := waitDevTools(port, 15*time.Second); err != nil {
		return nil, err
	}
	wsURL, err := createTarget(port, initialURL, 10*time.Second)
	if err != nil {
		return nil, err
	}
	s := &BrowserSession{cmd: cmd, port: port, url: initialURL, wake: make(chan struct{}, 1)}
	conn, err := dialCDP(context.Background(), wsURL, s.onEventRaw)
	if err != nil {
		return nil, err
	}
	s.conn = conn
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := conn.Call(ctx, "Page.enable", nil); err != nil {
		conn.Close()
		return nil, fmt.Errorf("Page.enable: %w", err)
	}
	if _, err := conn.Call(ctx, "Runtime.enable", nil); err != nil {
		conn.Close()
		return nil, fmt.Errorf("Runtime.enable: %w", err)
	}
	s.StartScreencast()
	go func() {
		<-conn.Done()
		s.mu.Lock()
		s.dead = true
		s.mu.Unlock()
	}()
	return s, nil
}

// onEventRaw 桥接 json.RawMessage 事件到具体处理。
func (s *BrowserSession) onEventRaw(method string, params json.RawMessage) {
	s.onEvent(method, []byte(params))
}

// onEvent 处理页面事件（CDP 读 goroutine，禁止阻塞）。
func (s *BrowserSession) onEvent(method string, params []byte) {
	switch method {
	case "Page.screencastFrame":
		// 注意：CDP screencastFrame 的 sessionId 是整数（不是字符串）。
		var raw struct {
			Data      string `json:"data"`
			SessionID int64  `json:"sessionId"`
			Metadata  struct {
				OffsetTop       float64 `json:"offsetTop"`
				PageScaleFactor float64 `json:"pageScaleFactor"`
				DeviceWidth     int64   `json:"deviceWidth"`
				DeviceHeight    int64   `json:"deviceHeight"`
			} `json:"metadata"`
		}
		if err := json.Unmarshal(params, &raw); err != nil {
			return
		}
		jpegBytes, err := base64.StdEncoding.DecodeString(raw.Data)
		if err != nil {
			return
		}
		s.applyFrame(jpegBytes, raw.Metadata.DeviceWidth, raw.Metadata.DeviceHeight)
		// 必须确认帧，Chromium 才继续推流。ACK 只写不等响应：
		// 读循环内等响应 = 自己等自己，事件泵会卡死。
		_ = s.conn.Notify("Page.screencastFrameAck", map[string]any{"sessionId": raw.SessionID})
	case "Page.frameNavigated":
		var p struct {
			Frame struct {
				URL string `json:"url"`
			} `json:"frame"`
			Type string `json:"type"`
		}
		if json.Unmarshal(params, &p) == nil && p.Type == "Navigation" {
			s.mu.Lock()
			s.url = p.Frame.URL
			s.mu.Unlock()
		}
	case "Page.titleChanged":
		var p struct {
			Title string `json:"title"`
		}
		if json.Unmarshal(params, &p) == nil {
			s.mu.Lock()
			s.title = p.Title
			s.mu.Unlock()
		}
	}
}

// applyFrame 解码 jpeg 并替换当前视口位图。
func (s *BrowserSession) applyFrame(jpegBytes []byte, devW, devH int64) {
	img, err := jpeg.Decode(bytes.NewReader(jpegBytes))
	if err != nil {
		return
	}
	bmp, scale := gfxutil.BitmapFromImage(img)
	if scale <= 0 {
		return
	}
	s.mu.Lock()
	s.bitmap = bmp
	s.scale = scale
	s.mu.Unlock()
}

// Bitmap 返回当前视口位图快照（不可变）。
func (s *BrowserSession) Bitmap() gfx.Bitmap {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bitmap
}

// URL 返回当前页面地址。
func (s *BrowserSession) URL() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.url
}

// Title 返回页面标题。
func (s *BrowserSession) Title() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.title
}

// StartScreencast 开始抓帧。
func (s *BrowserSession) StartScreencast() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _ = s.conn.Call(ctx, "Page.startScreencast", map[string]any{
		"format": "jpeg", "quality": 62, "maxWidth": 1600, "maxHeight": 1200, "everyNthFrame": 1,
	})
}

// Navigate 导航到地址（无 scheme 补 https://）。
func (s *BrowserSession) Navigate(url string) error {
	_, err := s.conn.Call(context.Background(), "Page.navigate", map[string]any{"url": fixupURL(url)})
	return err
}

// bareSchemes 是不需要补 https 的特殊协议。
var bareSchemes = []string{"data:", "about:", "mailto:", "chrome:", "view-source:"}

// fixupURL 规范化用户输入：localhost/环回补 http，其余域名补 https；
// 特殊协议原样。host 提取需先剥掉 port（"localhost:3000"）与路径。
func fixupURL(url string) string {
	if schemeRe.MatchString(url) {
		return url
	}
	lower := strings.ToLower(url)
	for _, s := range bareSchemes {
		if strings.HasPrefix(lower, s) {
			return url
		}
	}
	host := url
	if i := strings.IndexAny(host, "/"); i >= 0 {
		host = host[:i]
	}
	if i := strings.LastIndex(host, ":"); i >= 0 {
		host = host[:i]
	}
	if host == "localhost" || strings.HasPrefix(host, "127.") || host == "::1" {
		return "http://" + url
	}
	if strings.Contains(host, ".") {
		return "https://" + url
	}
	return url
}

// Back / Forward / Stop 使用导航历史。
func (s *BrowserSession) Back() error    { return s.traverse(-1) }
func (s *BrowserSession) Forward() error { return s.traverse(1) }

func (s *BrowserSession) traverse(delta int) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	res, err := s.conn.Call(ctx, "Page.getNavigationHistory", nil)
	if err != nil {
		return err
	}
	var hist struct {
		Index   int `json:"currentIndex"`
		Entries []struct {
			ID int64 `json:"id"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(res, &hist); err != nil {
		return err
	}
	idx := hist.Index + delta
	if idx < 0 || idx >= len(hist.Entries) {
		return nil
	}
	_, err = s.conn.Call(ctx, "Page.navigateToHistoryEntry",
		map[string]any{"entryId": hist.Entries[idx].ID})
	return err
}

// StopLoading 停止当前加载。
func (s *BrowserSession) StopLoading() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := s.conn.Call(ctx, "Page.stopLoading", nil)
	return err
}

// Click 在 CSS 坐标点击（viewX/viewY 为位图像素坐标）。
func (s *BrowserSession) Click(viewX, viewY float64) error {
	scale := s.currentScale()
	x := viewX / scale
	y := viewY / scale
	for _, typ := range []string{"mousePressed", "mouseReleased"} {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_, err := s.conn.Call(ctx, "Input.dispatchMouseEvent", map[string]any{
			"type": typ, "x": x, "y": y, "button": "left", "clickCount": 1,
		})
		cancel()
		if err != nil {
			return err
		}
	}
	return nil
}

// Wheel 在 CSS 坐标滚动。
func (s *BrowserSession) Wheel(viewX, viewY float64, deltaY float64) error {
	scale := s.currentScale()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err := s.conn.Call(ctx, "Input.dispatchMouseEvent", map[string]any{
		"type": "mouseWheel", "x": viewX / scale, "y": viewY / scale,
		"deltaX": 0, "deltaY": deltaY,
	})
	return err
}

// InsertText 向页面输入文本（焦点元素）。
func (s *BrowserSession) InsertText(text string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err := s.conn.Call(ctx, "Input.insertText", map[string]any{"text": text})
	return err
}

func (s *BrowserSession) currentScale() float64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.scale > 0 {
		return s.scale
	}
	return 1
}

// Close 停止 screencast、断开 CDP、清理浏览器进程组。
func (s *BrowserSession) Close() {
	s.once.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_, _ = s.conn.Call(ctx, "Page.stopScreencast", nil)
		cancel()
		_ = s.conn.Close()
		_ = s.cmd.Process.Kill()
	})
}

// Alive 报告会话是否仍连接。
func (s *BrowserSession) Alive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.dead
}

// Wake 帧到达信号（渲染端重绘）。
func (s *BrowserSession) Wake() <-chan struct{} { return s.wake }

// Dead 会话结束信号（CDP 断开）。
func (s *BrowserSession) Dead() <-chan struct{} { return s.conn.Done() }

// signalWake 非阻塞唤醒渲染。
func (s *BrowserSession) signalWake() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}
