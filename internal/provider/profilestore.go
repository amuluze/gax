package provider

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ErrProfilesCorrupt 表示 profile 存储损坏（fail-closed，不回退空集）。
var ErrProfilesCorrupt = errors.New("provider profiles 存储损坏")

// DefaultProfilesPath 返回默认存储路径 ~/.gax/provider-profiles.json。
func DefaultProfilesPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".gax", "provider-profiles.json")
}

// ProviderIDs 返回全部可配置 provider（不含 demo；名字序）。
func ProviderIDs() []string {
	ids := []string{}
	for id := range providerDefs {
		if id == "demo" {
			continue
		}
		ids = append(ids, id)
	}
	// 稳定顺序。
	for i := range ids {
		for j := i + 1; j < len(ids); j++ {
			if ids[j] < ids[i] {
				ids[i], ids[j] = ids[j], ids[i]
			}
		}
	}
	return ids
}

// ProfileDraft 是设置表单的原始输入。
type ProfileDraft struct {
	ProfileID string
	Provider  string
	Endpoint  string
	ModelID   string
	SecretID  string
}

// LoadProfiles 读存储并逐条走权威解析（schema v5）。损坏 → ErrProfilesCorrupt。
func LoadProfiles(path string) ([]Profile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var doc struct {
		SchemaVersion int               `json:"schemaVersion"`
		Profiles      []json.RawMessage `json:"profiles"`
	}
	if err := json.Unmarshal(data, &doc); err != nil || doc.SchemaVersion != 1 {
		return nil, fmt.Errorf("%w: %v", ErrProfilesCorrupt, err)
	}
	out := make([]Profile, 0, len(doc.Profiles))
	for i, raw := range doc.Profiles {
		var value map[string]any
		if err := json.Unmarshal(raw, &value); err != nil {
			return nil, fmt.Errorf("%w: profiles[%d]: %v", ErrProfilesCorrupt, i, err)
		}
		p, err := DecodeProfile(value)
		if err != nil {
			return nil, fmt.Errorf("%w: profiles[%d]: %v", ErrProfilesCorrupt, i, err)
		}
		out = append(out, p)
	}
	return out, nil
}

// UpsertProfile 归一化 draft 并按 profileId 写回存储（原子替换）。
// 返回规范化后的 profile。
func UpsertProfile(path string, draft ProfileDraft) (Profile, error) {
	profiles, err := LoadProfiles(path)
	if err != nil {
		return Profile{}, err
	}
	doc := map[string]any{
		"schemaVersion":   float64(schemaV5),
		"profileId":       draft.ProfileID,
		"providerId":      draft.Provider,
		"apiFormat":       apiFormatOf(draft.Provider),
		"endpoint":        draft.Endpoint,
		"modelId":         draft.ModelID,
		"timeoutMs":       float64(timeoutDefaultMs),
		"maxOutputTokens": float64(maxOutputDefault),
		"contextWindow":   float64(contextDefault),
		"capabilities":    map[string]any{"toolReferences": false, "toolSearch": false},
	}
	if strings.TrimSpace(draft.SecretID) != "" {
		doc["secretId"] = strings.TrimSpace(draft.SecretID)
	}
	normalized, err := DecodeProfile(doc)
	if err != nil {
		return Profile{}, err
	}
	replaced := false
	for i := range profiles {
		if profiles[i].ProfileID == normalized.ProfileID {
			profiles[i] = normalized
			replaced = true
		}
	}
	if !replaced {
		profiles = append(profiles, normalized)
	}
	if err := writeProfiles(path, profiles); err != nil {
		return Profile{}, err
	}
	return normalized, nil
}

// DeleteProfile 按 profileId 删除（不存在不动）。
func DeleteProfile(path, profileID string) error {
	profiles, err := LoadProfiles(path)
	if err != nil {
		return err
	}
	out := profiles[:0]
	for _, p := range profiles {
		if p.ProfileID != profileID {
			out = append(out, p)
		}
	}
	return writeProfiles(path, out)
}

// writeProfiles 原子写（临时文件 + rename）。
func writeProfiles(path string, profiles []Profile) error {
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	docs := make([]map[string]any, len(profiles))
	for i, p := range profiles {
		b, err := json.Marshal(p)
		if err != nil {
			return err
		}
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			return err
		}
		docs[i] = m
	}
	data, err := json.MarshalIndent(map[string]any{
		"schemaVersion": 1,
		"profiles":      docs,
	}, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// FindProfile 按 profileId 查找。
func FindProfile(path, profileID string) (Profile, error) {
	profiles, err := LoadProfiles(path)
	if err != nil {
		return Profile{}, err
	}
	for _, p := range profiles {
		if p.ProfileID == profileID {
			return p, nil
		}
	}
	return Profile{}, fmt.Errorf("profile %q 不存在", profileID)
}

func apiFormatOf(providerID string) string {
	if def, ok := providerDefs[providerID]; ok {
		return def.apiFormat
	}
	return ""
}
