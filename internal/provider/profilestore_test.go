package provider

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProfilesRoundtripUpsertDelete(t *testing.T) {
	path := filepath.Join(t.TempDir(), "provider-profiles.json")
	// 空库读取 = 空集。
	profiles, err := LoadProfiles(path)
	if err != nil || len(profiles) != 0 {
		t.Fatalf("空库 = %v, %v", profiles, err)
	}
	// Upsert 归一化（secretId 缺省补默认）。
	p, err := UpsertProfile(path, ProfileDraft{
		ProfileID: "work.openai", Provider: "openai",
		Endpoint: "https://api.openai.com/v1/responses", ModelID: "gpt-4.1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if p.SecretID != "provider.openai-responses.api-key" || p.ImageInput != "catalog" {
		t.Fatalf("归一化: %+v", p)
	}
	// 再插一条 + 同名覆盖。
	if _, err := UpsertProfile(path, ProfileDraft{ProfileID: "glm", Provider: "zhipu-glm",
		Endpoint: "https://open.bigmodel.cn/api/paas/v4/chat/completions", ModelID: "glm-5"}); err != nil {
		t.Fatal(err)
	}
	if _, err := UpsertProfile(path, ProfileDraft{ProfileID: "work.openai", Provider: "openai",
		Endpoint: "https://api.openai.com/v1/responses", ModelID: "gpt-4.1-mini"}); err != nil {
		t.Fatal(err)
	}
	profiles, err = LoadProfiles(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(profiles) != 2 {
		t.Fatalf("profiles = %d, want 2（同 id 覆盖）", len(profiles))
	}
	if profiles[0].ModelID != "gpt-4.1-mini" {
		t.Fatalf("覆盖失败: %+v", profiles[0])
	}
	// 查找 + 删除。
	if _, err := FindProfile(path, "glm"); err != nil {
		t.Fatal(err)
	}
	if err := DeleteProfile(path, "glm"); err != nil {
		t.Fatal(err)
	}
	if _, err := FindProfile(path, "glm"); err == nil {
		t.Fatal("删除后仍找到")
	}
}

func TestProfilesCorruptFailClosed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadProfiles(path); !errors.Is(err, ErrProfilesCorrupt) {
		t.Fatalf("err = %v, want ErrProfilesCorrupt", err)
	}
	// 合法 JSON 但 profile 非法（缺 modelId）→ 拒绝整库。
	path2 := filepath.Join(t.TempDir(), "bad2.json")
	bad := `{"schemaVersion":1,"profiles":[{"schemaVersion":5,"profileId":"x","providerId":"openai",
		"apiFormat":"openai-responses","endpoint":"https://a.b","timeoutMs":60000,"maxOutputTokens":4096,
		"contextWindow":128000,"capabilities":{"toolReferences":false,"toolSearch":true}}]}`
	if err := os.WriteFile(path2, []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadProfiles(path2); !errors.Is(err, ErrProfilesCorrupt) {
		t.Fatalf("非法 profile 应整库拒绝: %v", err)
	}
	// Upsert 到损坏库 → 报错不写。
	if _, err := UpsertProfile(path, ProfileDraft{ProfileID: "x", Provider: "openai",
		Endpoint: "https://a.b", ModelID: "m"}); !errors.Is(err, ErrProfilesCorrupt) {
		t.Fatalf("损坏库 upsert 应拒绝: %v", err)
	}
}

func TestUpsertValidationFailsClosed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "p.json")
	cases := []ProfileDraft{
		{ProfileID: "bad id!", Provider: "openai", Endpoint: "https://a.b", ModelID: "m"},
		{ProfileID: "x", Provider: "nope", Endpoint: "https://a.b", ModelID: "m"},
		{ProfileID: "x", Provider: "openai", Endpoint: "ftp://a.b", ModelID: "m"},
		{ProfileID: "x", Provider: "openai", Endpoint: "https://a.b", ModelID: ""},
	}
	for i, d := range cases {
		if _, err := UpsertProfile(path, d); err == nil {
			t.Fatalf("case %d 应拒绝", i)
		}
	}
	// 校验失败不得污染存储。
	if profiles, err := LoadProfiles(path); err != nil || len(profiles) != 0 {
		t.Fatalf("存储被污染: %v %v", profiles, err)
	}
	_ = strings.TrimSpace
}
