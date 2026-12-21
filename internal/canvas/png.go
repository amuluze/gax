package canvas

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"strings"
)

// encodePNG 编码位图（导出/测试共用；字符串缓冲仅为复用 fmt 签名占位——
// 实际输出走 bytes.Buffer）。
func encodePNG(img *image.RGBA) ([]byte, error) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, fmt.Errorf("png encode: %w", err)
	}
	return buf.Bytes(), nil
}

var _ = strings.TrimSpace
