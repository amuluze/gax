package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amu/gax/internal/provider"
	"github.com/vivaui/viva/app"
)

// TestSettingsProfiles 设置 Modal：保存（fail-closed 校验）→ 文件落盘 → 列表刷新 → 删除。
// 表单 TextField 提交属键盘面，headless 未模拟——提交侧直调与按钮同闭包的方法。
func TestSettingsProfiles(t *testing.T) {
	deps, _, _ := newUIDeps(t, provider.DefaultDemoScript())
	deps.ProfilesPath = filepath.Join(deps.Workspace.Path, "profiles.json")
	m := NewModel(deps)
	delivery := &app.Delivery{}
	m.delivery = delivery
	m.split.Pos = 220
	driver := openDriver(t, m, delivery)
	paintN(t, driver, 2)

	// 顶栏「设置」打开 Modal（Hits 断言按钮与表单存在）。
	if !clickLabel(t, driver, "设置") {
		var labels []string
		for _, h := range driver.Snapshot().Hits {
			labels = append(labels, h.Label)
		}
		t.Fatalf("设置按钮缺失: %v", labels)
	}
	paintN(t, driver, 2)
	joined := ""
	for _, h := range driver.Snapshot().Hits {
		joined += h.Label + "|"
	}
	for _, want := range []string{"保存", "关闭"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("Modal 缺 %q: %s", want, joined)
		}
	}

	// 表单直填 + 保存（同保存按钮闭包）。
	m.formProfileID = "work.openai"
	m.formProvider = "openai"
	m.formEndpoint = "https://api.openai.com/v1/responses"
	m.formModelID = "gpt-4.1"
	m.saveProfileFromForm()
	if !strings.Contains(m.budget, "已保存") {
		t.Fatalf("保存未确认: %q", m.budget)
	}
	// 文件落盘 + 重新加载可见。
	data, err := os.ReadFile(deps.ProfilesPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "work.openai") {
		t.Fatalf("文件缺 profile: %s", data)
	}
	// 校验失败（坏 id）不污染。
	m.formProfileID = "bad id!"
	m.formProvider = "openai"
	m.formEndpoint = "https://a.b"
	m.formModelID = "m"
	m.saveProfileFromForm()
	if !strings.Contains(m.budget, "保存失败") {
		t.Fatalf("校验失败未报: %q", m.budget)
	}
	// 列表刷新可见。
	m.reloadProfiles()
	if len(m.profiles) != 1 || m.profiles[0].ProfileID != "work.openai" {
		t.Fatalf("profiles = %+v", m.profiles)
	}
	// 删除选中。
	m.profilesSel = 0
	m.deleteSelectedProfile()
	m.reloadProfiles()
	if len(m.profiles) != 0 {
		t.Fatalf("删除后 profiles = %d", len(m.profiles))
	}
}
