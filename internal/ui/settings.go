package ui

import (
	"fmt"

	"github.com/amu/gax/internal/provider"
	"github.com/vivaui/viva/ui"
)

// 设置 Modal：provider profile 管理（列表/新增/删除）。
// 存储走 provider.UpsertProfile（fail-closed 解析 + 原子写）。

// profilesPath 返回 profile 存储路径（默认 ~/.gax/provider-profiles.json）。
func (m *Model) profilesPath() string {
	if m.deps.ProfilesPath != "" {
		return m.deps.ProfilesPath
	}
	return provider.DefaultProfilesPath()
}

// openSettings 打开设置 Modal 并刷新列表。
func (m *Model) openSettings() {
	m.settingsOpen = true
	m.reloadProfiles()
}

// reloadProfiles 读存储（损坏 fail-closed 报状态行）。
func (m *Model) reloadProfiles() {
	profiles, err := provider.LoadProfiles(m.profilesPath())
	if err != nil {
		m.budget = "profiles 读取失败：" + err.Error()
		m.profiles = nil
		return
	}
	m.profiles = profiles
	m.profilesSel = -1
}

// saveProfileFromForm 提交表单（校验失败报状态行，存储不污染）。
func (m *Model) saveProfileFromForm() {
	p, err := provider.UpsertProfile(m.profilesPath(), provider.ProfileDraft{
		ProfileID: m.formProfileID,
		Provider:  m.formProvider,
		Endpoint:  m.formEndpoint,
		ModelID:   m.formModelID,
		SecretID:  m.formSecret,
	})
	if err != nil {
		m.budget = "保存失败：" + err.Error()
		return
	}
	m.formProfileID, m.formEndpoint, m.formModelID, m.formSecret = "", "", "", ""
	m.budget = "已保存 profile " + p.ProfileID
	m.reloadProfiles()
}

// deleteSelectedProfile 删除列表选中项。
func (m *Model) deleteSelectedProfile() {
	if m.profilesSel < 0 || m.profilesSel >= len(m.profiles) {
		return
	}
	target := m.profiles[m.profilesSel].ProfileID
	if err := provider.DeleteProfile(m.profilesPath(), target); err != nil {
		m.budget = "删除失败：" + err.Error()
		return
	}
	m.budget = "已删除 " + target
	m.reloadProfiles()
}

// settingsButton 是顶栏入口（有 profile 存储路径即可用）。
func (m *Model) settingsButton() {
	if ui.Button("设置").Ghost().Clicked() {
		m.openSettings()
	}
}

// settingsModal 渲染设置弹窗。
func (m *Model) settingsModal() {
	ui.Modal(&m.settingsOpen, "设置 · Provider Profiles", ui.ModalSpec{Width: 520}, func() {
		// 已存列表。
		ui.Text("已存 profiles").Bold()
		if len(m.profiles) == 0 {
			ui.Text("（空）").Muted()
		}
		for i, p := range m.profiles {
			label := fmt.Sprintf("%s · %s · %s", p.ProfileID, p.ProviderID, p.ModelID)
			ui.Row().FillWidth().Children(func() {
				if ui.Button(label).Outline().Clicked() {
					m.profilesSel = i
				}
				if m.profilesSel == i {
					if ui.Button("删除").Ghost().Clicked() {
						m.deleteSelectedProfile()
					}
				}
			})
		}
		ui.Divider()
		ui.Text("新增 / 覆盖").Bold()
		ui.TextField(&m.formProfileID, "Profile ID", "work.openai")
		ids := provider.ProviderIDs()
		ui.Select(&m.formProvider, ids, func(s string) string { return s })
		ui.TextField(&m.formEndpoint, "Endpoint", "https://…/v1/chat/completions")
		ui.TextField(&m.formModelID, "模型 ID", "gpt-4.1")
		ui.TextField(&m.formSecret, "Secret ID（可选）", "provider.openai.api-key")
		ui.Row().FillWidth().Gap(6).Children(func() {
			if ui.Button("保存").Outline().Clicked() {
				m.saveProfileFromForm()
			}
			if ui.Button("关闭").Ghost().Clicked() {
				m.settingsOpen = false
			}
		})
	}, nil)
}

// profileForTransport 按 -profile 选择配置：返回 endpoint/model/密钥 env 名。
// 密钥仍走环境变量链（profile.secretId 是标识不是密钥本体）。
type profileBinding struct {
	Endpoint, Model string
}

// bindProfile 返回指定 profile 的传输绑定（不存在时报错）。
func bindProfile(path, profileID string) (profileBinding, error) {
	p, err := provider.FindProfile(path, profileID)
	if err != nil {
		return profileBinding{}, err
	}
	if p.Endpoint == "" || p.ModelID == "" {
		return profileBinding{}, fmt.Errorf("profile %q 缺 endpoint/model", profileID)
	}
	return profileBinding{Endpoint: p.Endpoint, Model: p.ModelID}, nil
}
