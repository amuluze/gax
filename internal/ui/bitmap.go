package ui

import (
	"image"
	"image/draw"
	"image/png"
	"os"
	"sync/atomic"

	"github.com/vivaui/viva/gfx"
)

// WritePNG 把图像写盘（画布导出用）。
func WritePNG(path string, img image.Image) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return png.Encode(f, img)
}

// BitmapFromImage 把标准库图像转 Viva 位图（画布/浏览器 rail 共用）。
func BitmapFromImage(img image.Image) gfx.Bitmap {
	b := img.Bounds()
	rgba, ok := img.(*image.RGBA)
	if !ok {
		rgba = image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
		draw.Draw(rgba, rgba.Bounds(), img, b.Min, draw.Src)
	}
	id := bitmapSeq.Add(1)
	return gfx.Bitmap{Pix: append([]byte(nil), rgba.Pix...), Width: b.Dx(), Height: b.Dy(), Stride: rgba.Stride, ID: id}
}

var bitmapSeq atomic.Uint64
