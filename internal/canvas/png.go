package canvas

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"strings"
)

// encodePNG 编码位图（导出/测试共用）。
//
// 渲染器写入 image.RGBA 的字节是**直通 alpha**（SetRGBA/draw.Src 原样落值），
// 而 png.Encode 对 *image.RGBA 按 Go 约定当作**预乘 alpha** 做反预乘——半透明
// fill（accent-soft 一类 #RRGGBBAA）通道会被错误换算。编码前按字节重解释为
// NRGBA（直通 alpha，png 逐字节写出），不透明像素不受影响。
func encodePNG(img *image.RGBA) ([]byte, error) {
	straight := image.NewNRGBA(img.Rect)
	copy(straight.Pix, img.Pix)
	var buf bytes.Buffer
	if err := png.Encode(&buf, straight); err != nil {
		return nil, fmt.Errorf("png encode: %w", err)
	}
	return buf.Bytes(), nil
}

var _ = strings.TrimSpace
