package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/amu/gax/internal/provider"
	"github.com/vivaui/viva/app"
)

// TestCanvasRailHeadless 画布 rail：加载合成 .ax → 渲染位图 → 导出 PNG 落盘。
// UI 表面（Driver）：顶栏「画布」开关 → 页 Select → 导出按钮（Hits）。
func TestCanvasRailHeadless(t *testing.T) {
	deps, _, _ := newUIDeps(t, provider.DefaultDemoScript())
	axPath := filepath.Join(deps.Workspace.Path, "mini.ax")
	mini := `{"ax":"1.6","tokens":{"bg":{"$type":"color","$value":{"light":"#101010","dark":"#202024"}}},
		"pages":[
			{"id":"p1","name":"首页","width":100,"height":60,"background":"$bg",
			 "tree":[{"id":"r","kind":"rect","width":30,"height":10,"fill":"#FF0000"}]},
			{"id":"p2","name":"次页","width":80,"height":40,
			 "tree":[{"id":"g","kind":"rect","width":20,"height":10,"fill":"#00CC00"}]}
		]}`
	if err := os.WriteFile(axPath, []byte(mini), 0o644); err != nil {
		t.Fatal(err)
	}
	deps.AxPath = axPath
	delivery := &app.Delivery{}
	m := NewModel(deps)
	m.delivery = delivery
	m.split.Pos = 220
	driver := openDriver(t, m, delivery)

	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(snapText(t, driver), "画布") {
		t.Fatalf("画布按钮缺失\n%s", snapText(t, driver))
	}
	if !clickLabel(t, driver, "画布") {
		t.Fatal("点击画布失败")
	}
	// 重绘数帧（面板按钮是 Hits，不是 Labels）。
	for i := 0; i < 3; i++ {
		if err := driver.Pump(); err != nil {
			t.Fatalf("pump: %v", err)
		}
		if err := driver.Paint(); err != nil {
			t.Fatalf("paint: %v", err)
		}
	}
	if !clickLabel(t, driver, "导出") {
		var labels []string
		for _, h := range driver.Snapshot().Hits {
			labels = append(labels, h.Label)
		}
		t.Fatalf("导出按钮缺失: hits=%d labels=%v", len(labels), labels)
	}
	// 参数对话框 → 点对话框内「导出」（第二段）。
	paintN(t, driver, 2)
	var dlg []string
	for _, h := range driver.Snapshot().Hits {
		dlg = append(dlg, h.Label)
	}
	t.Logf("dialog hits: %v", dlg)
	// 「导出」命中重复（rail + 对话框）：点最后一个（对话框层在上）。
	clicked := false
	for i := len(driver.Snapshot().Hits) - 1; i >= 0; i-- {
		h := driver.Snapshot().Hits[i]
		if h.Label == "导出" {
			if err := driver.Click(h.Bounds.X+h.Bounds.Width/2, h.Bounds.Y+h.Bounds.Height/2); err != nil {
				t.Fatalf("click 导出: %v", err)
			}
			clicked = true
			break
		}
	}
	if !clicked {
		t.Fatalf("对话框导出按钮缺失: %v", dlg)
	}
	// 导出完成以 budget 文本（Label）出现为准。
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		_ = driver.Pump()
		if err := driver.Paint(); err != nil {
			t.Fatalf("paint: %v", err)
		}
		if strings.Contains(m.budget, "已导出") {
			break
		}
	}
	if !strings.Contains(m.budget, "已导出") {
		t.Fatalf("导出未确认: budget=%q", m.budget)
	}
	out := filepath.Join(deps.Workspace.Path, ".gax-export", "page-01-dark.png")
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("导出文件缺失: %v", err)
	}
	if len(data) < 4 || data[1] != 'P' || data[2] != 'N' || data[3] != 'G' {
		t.Fatal("导出非 PNG")
	}
}
