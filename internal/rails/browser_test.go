package rails

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/amu/gax/internal/gfxutil"
)

func TestBrowserLaunchArgsSecurityBoundary(t *testing.T) {
	dir := "/tmp/fake-profile"
	args := browserLaunchArgs("/Applications/Chromium.app/Contents/MacOS/Chromium", dir, 9222, "https://example.com")
	joined := strings.Join(args, " ")
	for _, bad := range []string{"--remote-debugging-address", "--no-sandbox"} {
		if strings.Contains(joined, bad) {
			t.Fatalf("禁止参数出现: %s in %s", bad, joined)
		}
	}
	if !strings.Contains(joined, "--remote-debugging-port=9222") {
		t.Fatalf("缺调试端口: %s", joined)
	}
	if !strings.Contains(joined, "--user-data-dir="+dir) {
		t.Fatalf("缺专用 profile: %s", joined)
	}
	if !strings.Contains(joined, "--headless=new") {
		t.Fatalf("缺 headless: %s", joined)
	}
}

func TestFindBrowserOverrideFailsClosed(t *testing.T) {
	t.Setenv("GAX_BROWSER", "/nonexistent/browser-bin")
	if _, err := FindBrowser(); err == nil {
		t.Fatal("显式配置不存在必须报错")
	}
	t.Setenv("GAX_BROWSER", "")
	_, _ = FindBrowser() // 无浏览器环境允许 ErrNoBrowser
}

func TestBitmapFromImageRed(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for i := range 4 {
		for j := range 4 {
			img.Set(i, j, color.RGBA{R: 255, A: 255})
		}
	}
	bmp, scale := gfxutil.BitmapFromImage(img)
	if scale != 1 || bmp.Width != 4 || bmp.Height != 4 {
		t.Fatalf("bmp=%dx%d scale=%g", bmp.Width, bmp.Height, scale)
	}
	if bmp.Pix[0] != 255 || bmp.Pix[1] != 0 || bmp.Pix[2] != 0 {
		t.Fatalf("首像素不是纯红: %v", bmp.Pix[:3])
	}
}

func TestBrowserSessionFrameDecode(t *testing.T) {
	// 合成 2x2 纯蓝 jpeg，验证 applyFrame 解码管线。
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	for i := range 2 {
		for j := range 2 {
			img.Set(i, j, color.RGBA{B: 255, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	s := &BrowserSession{}
	s.applyFrame(buf.Bytes(), 2, 2)
	bmp := s.Bitmap()
	if bmp.Width != 2 || bmp.Height != 2 || len(bmp.Pix) != 16 {
		t.Fatalf("bmp %dx%d pix=%d", bmp.Width, bmp.Height, len(bmp.Pix))
	}
	// jpeg 有损，蓝通道应显著大于红。
	if !(bmp.Pix[2] > bmp.Pix[0]) {
		t.Fatalf("蓝帧异常: %v", bmp.Pix[:3])
	}
}

// TestBrowserLive 有浏览器时实跑：启动 → data: URL 导航 → 收到帧 → 清理。
func TestBrowserLive(t *testing.T) {
	bin, err := FindBrowser()
	if err != nil {
		t.Skip("无浏览器:", err)
	}
	if _, err := os.Stat(bin); err != nil {
		t.Skip("浏览器不存在")
	}
	s, err := StartBrowser("about:blank")
	if err != nil {
		t.Fatalf("启动失败: %v", err)
	}
	defer s.Close()
	page := url.QueryEscape("<body style='background:#f00;width:99px'></body>")
	if err := s.Navigate("data:text/html," + page); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(20 * time.Second)
	for s.Bitmap().Width == 0 && time.Now().Before(deadline) {
		time.Sleep(200 * time.Millisecond)
	}
	bmp := s.Bitmap()
	if bmp.Width == 0 {
		t.Fatal("未收到 screencast 帧")
	}
	if bmp.Width < 10 || bmp.Height < 10 {
		t.Fatalf("帧尺寸异常: %dx%d", bmp.Width, bmp.Height)
	}
	if !s.Alive() {
		t.Fatal("会话提前死亡")
	}
}

func TestNavigateSchemeFixup(t *testing.T) {
	cases := []struct{ in, want string }{
		{"example.com", "https://example.com"},
		{"https://a.b", "https://a.b"},
		{"localhost:3000", "http://localhost:3000"},
		{"file:///tmp/x", "file:///tmp/x"},
		{"data:text/html,x", "data:text/html,x"},
	}
	for _, c := range cases {
		if got := fixupURL(c.in); got != c.want {
			t.Fatalf("fixup(%q)=%q want %q", c.in, got, c.want)
		}
	}
}

func TestProfileDirUnderHomeGax(t *testing.T) {
	dir, err := browserProfileDir()
	if err != nil {
		t.Skip("无 HOME:", err)
	}
	if !strings.Contains(filepath.ToSlash(dir), "/.gax/browser-profile") {
		t.Fatalf("profile 目录: %s", dir)
	}
}
