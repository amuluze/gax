package canvas

import (
	"image"
	"os"
)

// CanvasDoc 是应用层使用的 .ax 文档句柄：解析 + token + 布局 + 渲染一体。
type CanvasDoc struct {
	doc    *axObj
	tokens *LayoutTokens
	colors colorTokens
	names  []string
}

// LoadCanvasDoc 从文件加载 .ax。
func LoadCanvasDoc(path string) (*CanvasDoc, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	doc, err := ParseAx(data)
	if err != nil {
		return nil, err
	}
	d := &CanvasDoc{doc: doc, tokens: BuildLayoutTokens(doc), colors: BuildColorTokens(doc)}
	pagesV, ok := objGet(doc, "pages")
	if !ok {
		return nil, os.ErrInvalid
	}
	pages, ok := pagesV.(axArr)
	if !ok {
		return nil, os.ErrInvalid
	}
	for _, pv := range pages {
		page, ok := pv.(*axObj)
		if !ok {
			d.names = append(d.names, "?")
			continue
		}
		name := ""
		if v, ok := objGet(page, "name"); ok {
			name, _ = v.(string)
		}
		d.names = append(d.names, name)
	}
	return d, nil
}

// Pages 返回页数。
func (d *CanvasDoc) Pages() int { return len(d.names) }

// PageName 返回页名。
func (d *CanvasDoc) PageName(i int) string { return d.names[i] }

// LayoutPage 布局第 i 页。
func (d *CanvasDoc) LayoutPage(i int) (*Box, error) {
	pagesV, _ := objGet(d.doc, "pages")
	pages := pagesV.(axArr)
	page, ok := pages[i].(*axObj)
	if !ok {
		return nil, os.ErrInvalid
	}
	return d.tokens.LayoutPage(page)
}

// RenderPage 渲染第 i 页为位图。
func (d *CanvasDoc) RenderPage(i int, theme RenderTheme, scale float64) (image.Image, error) {
	box, err := d.LayoutPage(i)
	if err != nil {
		return nil, err
	}
	return d.colors.RenderPage(box, RenderOptions{Theme: theme, Scale: scale}), nil
}

// ExportPagePNG 导出第 i 页 PNG 字节。
func (d *CanvasDoc) ExportPagePNG(i int, theme RenderTheme, scale float64) ([]byte, error) {
	box, err := d.LayoutPage(i)
	if err != nil {
		return nil, err
	}
	return d.colors.ExportPNG(box, RenderOptions{Theme: theme, Scale: scale})
}
