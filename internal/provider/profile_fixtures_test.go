package provider

import (
	"encoding/json"
	"os"
	"testing"
)

// TestProviderParityFixtures 是 axiom 契约黄金夹具的对拍：
// 与 TS reference / Rust 权威解析消费同一批 input 并断言 expected，
// 锁死解析行为漂移。expectError 为 true 时只断言解析失败（错误文案跨语言不对比）。
func TestProviderParityFixtures(t *testing.T) {
	raw, err := os.ReadFile("testdata/provider-parity-fixtures.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Fixtures []struct {
			Name     string         `json:"name"`
			Input    any            `json:"input"`
			Expected map[string]any `json:"expected"`
		} `json:"fixtures"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	for _, fx := range doc.Fixtures {
		fx := fx
		t.Run(fx.Name, func(t *testing.T) {
			input, ok := fx.Input.(map[string]any)
			if !ok {
				t.Fatalf("input 非 object")
			}
			expectError, _ := fx.Expected["expectError"].(bool)
			decoded, err := DecodeProfileWithMetadata(input)
			if expectError {
				if err == nil {
					t.Fatalf("期望解析失败，实际成功: %+v", decoded.Profile)
				}
				return
			}
			if err != nil {
				t.Fatalf("解析失败: %v", err)
			}
			var expected struct {
				Profile                      Profile `json:"profile"`
				RequiresPersistenceMigration bool    `json:"requiresPersistenceMigration"`
				SecretMigration              *struct {
					Source string `json:"sourceSecretId"`
					Target string `json:"targetSecretId"`
				} `json:"secretMigration"`
			}
			rawExp, _ := json.Marshal(fx.Expected)
			if err := json.Unmarshal(rawExp, &expected); err != nil {
				t.Fatalf("expected 解析失败: %v", err)
			}
			assertProfile(t, expected.Profile, decoded.Profile)
			if decoded.RequiresPersistenceMigration != expected.RequiresPersistenceMigration {
				t.Fatalf("requiresPersistenceMigration = %v, want %v",
					decoded.RequiresPersistenceMigration, expected.RequiresPersistenceMigration)
			}
			if expected.SecretMigration == nil {
				if decoded.SecretSourceID != "" || decoded.SecretTargetID != "" {
					t.Fatalf("意外 secret 迁移: %s -> %s", decoded.SecretSourceID, decoded.SecretTargetID)
				}
			} else {
				if decoded.SecretSourceID != expected.SecretMigration.Source ||
					decoded.SecretTargetID != expected.SecretMigration.Target {
					t.Fatalf("secret 迁移 = %s -> %s, want %s -> %s",
						decoded.SecretSourceID, decoded.SecretTargetID,
						expected.SecretMigration.Source, expected.SecretMigration.Target)
				}
			}
		})
	}
}

func assertProfile(t *testing.T, want, got Profile) {
	t.Helper()
	// JSON 形状对拍（omite 零值字段差异由 json tag 控制）。
	wantJSON, _ := json.Marshal(want)
	gotJSON, _ := json.Marshal(got)
	var wm, gm map[string]any
	_ = json.Unmarshal(wantJSON, &wm)
	_ = json.Unmarshal(gotJSON, &gm)
	for k, wv := range wm {
		gv, ok := gm[k]
		if !ok {
			// Go 侧 omitempty 字段在 TS expected 为空串时允许缺失。
			if s, isStr := wv.(string); isStr && s == "" {
				continue
			}
			t.Fatalf("字段缺失 %s: want %v", k, wv)
		}
		if wvJSON, _ := json.Marshal(wv); string(wvJSON) != mustJSON(gv) {
			t.Fatalf("字段 %s = %s, want %s", k, mustJSON(gv), wvJSON)
		}
	}
	for k := range gm {
		if _, ok := wm[k]; !ok {
			t.Fatalf("多余字段 %s: %s", k, mustJSON(gm[k]))
		}
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
