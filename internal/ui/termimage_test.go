// 终端图片上屏：kitty 图形经真实 PTY 输出 → 引擎解析 → 画布图像记录。
// Snapshot 不暴露位图原语，用 gfx.Canvas.Images() 直接断言绘制产物。
package ui

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/amu/gax/internal/rails"
	"github.com/amu/gax/internal/term"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

func kittySession(t *testing.T) (*rails.Session, []term.ImagePlacement) {
	t.Helper()
	// 2×2 红色 PNG。
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	for y := range 2 {
		for x := range 2 {
			img.SetRGBA(x, y, color.RGBA{R: 255, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	b64 := base64.StdEncoding.EncodeToString(buf.Bytes())
	// a=T 传输并上屏；f=100(PNG)；q=1 无响应。
	esc := "\x1b_Ga=T,f=100,q=1;" + b64 + "\x1b\\"
	esc = strings.ReplaceAll(esc, "%", "%%") // printf 转义

	sess, err := rails.StartCustom(exec.Command("/bin/sh", "-c", "printf '"+esc+"'"), 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })

	deadline := time.Now().Add(6 * time.Second)
	var imgs []term.ImagePlacement
	for time.Now().Before(deadline) {
		sess.View(func(tm *term.Terminal) { imgs = tm.Images() })
		if len(imgs) > 0 {
			return sess, imgs
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("引擎未收到 kitty 图片")
	return nil, nil
}

func TestTermKittyImageOnScreen(t *testing.T) {
	sess, imgs := kittySession(t)
	tv := NewTermView(func() {})
	tv.rail = sess

	cv := &gfx.Canvas{}
	theme := gfx.DarkTheme()
	d := &ui.DrawContext{Canvas: cv, Theme: &theme, Rect: gfx.Rect{X: 0, Y: 0, Width: 800, Height: 480}}
	sess.View(func(tm *term.Terminal) { tv.drawLocked(d, tm) })

	found := false
	var got gfx.Image
	for _, im := range cv.Images() {
		if im.Bitmap.ID == imgs[0].ID && im.Bitmap.Width == 2 && im.Bitmap.Height == 2 {
			found, got = true, im
		}
	}
	if !found {
		t.Fatalf("画布无位图图像（id=%d, images=%d）", imgs[0].ID, len(cv.Images()))
	}
	if got.Bounds.Width <= 0 || got.Bounds.Height <= 0 {
		t.Fatalf("位图 bounds 异常: %v", got.Bounds)
	}
	if got.Bounds.X < termPadX {
		t.Fatalf("位图 X 越界: %v", got.Bounds.X)
	}
}

func TestTermImageCellsLayering(t *testing.T) {
	sess, imgs := kittySession(t)
	tv := NewTermView(func() {})
	tv.rail = sess

	// kitty 浮动图：不在 Cells 层（inCells=false 那一遍绘制）。
	cv := &gfx.Canvas{}
	theme := gfx.DarkTheme()
	d := &ui.DrawContext{Canvas: cv, Theme: &theme, Rect: gfx.Rect{X: 0, Y: 0, Width: 800, Height: 480}}
	sess.View(func(tm *term.Terminal) {
		if len(tm.Images()) == 0 {
			t.Skip("图片未就绪")
		}
		if tm.Images()[0].Cells {
			t.Fatalf("kitty 图不应占格")
		}
		tv.drawLocked(d, tm)
	})
	if len(cv.Images()) != 1 {
		t.Fatalf("期望恰好记录 1 张图（kitty 不重复绘制）: %d", len(cv.Images()))
	}
	_ = imgs
}
