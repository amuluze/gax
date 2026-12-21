// Package gfxutil 桥接标准库 image 与 Viva gfx.Bitmap：
// 提供 YCbCr→RGBA 转换与不可变位图构建（rail 渲染用）。
package gfxutil

import (
	"image"
	"image/draw"
	"sync/atomic"

	"github.com/vivaui/viva/gfx"
)

var bitmapID atomic.Uint64

// BitmapFromImage 把任意标准库图像转为 gfx.Bitmap（RGBA、新缓冲、递增 ID），
// 返回位图与其 DPR 缩放（图像宽 / CSS 宽；浏览器帧按 deviceWidth 推导）。
// 此处 scale 返回图像宽高与给定的 CSS 尺寸无关，恒为 1（调用方按需换算）。
func BitmapFromImage(img image.Image) (gfx.Bitmap, float64) {
	b := img.Bounds()
	rgba, ok := img.(*image.RGBA)
	if !ok || rgba.Stride != b.Dx()*4 {
		rgba = image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
		draw.Draw(rgba, rgba.Bounds(), img, b.Min, draw.Src)
	}
	id := bitmapID.Add(1)
	bmp := gfx.Bitmap{
		Pix:    append([]byte(nil), rgba.Pix...),
		Width:  b.Dx(),
		Height: b.Dy(),
		Stride: rgba.Stride,
		ID:     id,
	}
	return bmp, 1
}
