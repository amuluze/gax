package provider

import (
	"encoding/json"
	"fmt"
	"strings"
)

// DecodeProfileWithMetadata 对齐 TS decodeProviderProfileWithMetadataImpl：
// v5 直读；v4/v3 补声明迁移重持久化；v2 迁移 secret namespace；
// legacy kind 整体迁移；其余拒绝。
func DecodeProfileWithMetadata(value map[string]any) (DecodedProfile, error) {
	sv, _ := value["schemaVersion"].(float64)
	switch int(sv) {
	case schemaV5:
		p, err := decodeFields(value, schemaV5)
		if err != nil {
			return DecodedProfile{}, err
		}
		return DecodedProfile{Profile: p}, nil
	case schemaV4:
		p, err := decodeFields(value, schemaV4)
		if err != nil {
			return DecodedProfile{}, err
		}
		// v4 缺 imageInput：按「跟随目录」解释（catalog），只需重写版本号。
		return DecodedProfile{Profile: p, RequiresPersistenceMigration: true}, nil
	case schemaV3:
		p, err := decodeFields(value, schemaV3)
		if err != nil {
			return DecodedProfile{}, err
		}
		return DecodedProfile{Profile: p, RequiresPersistenceMigration: true}, nil
	case schemaV2:
		p, err := decodeFields(value, schemaV2)
		if err != nil {
			return DecodedProfile{}, err
		}
		out := DecodedProfile{Profile: p, RequiresPersistenceMigration: true}
		if mig := secretMigration(value, p); mig != ([2]string{}) {
			out.SecretSourceID, out.SecretTargetID = mig[0], mig[1]
		}
		return out, nil
	}
	if kind, ok := value["kind"].(string); ok && legacyKinds[kind] {
		p, err := migrateLegacy(value)
		if err != nil {
			return DecodedProfile{}, err
		}
		out := DecodedProfile{Profile: p, RequiresPersistenceMigration: true}
		if mig := secretMigration(value, p); mig != ([2]string{}) {
			out.SecretSourceID, out.SecretTargetID = mig[0], mig[1]
		}
		return out, nil
	}
	return DecodedProfile{}, fmt.Errorf("Provider Profile 格式无效")
}

// DecodeProfile 是便捷入口（对齐 decodeProviderProfileImpl）。
func DecodeProfile(value map[string]any) (Profile, error) {
	decoded, err := DecodeProfileWithMetadata(value)
	if err != nil {
		return Profile{}, err
	}
	return decoded.Profile, nil
}

// decodeFields 对齐 decodeProviderProfileFieldsImpl。
func decodeFields(value map[string]any, version int) (Profile, error) {
	allowed := []string{
		"schemaVersion", "profileId", "providerId", "apiFormat", "endpoint",
		"modelId", "modelName", "website", "timeoutMs", "maxOutputTokens",
		"contextWindow", "capabilities",
		"secretId",
	}
	if version >= imageInputDeclMin {
		allowed = append(allowed[:12], "imageInput", "secretId")
	}
	if err := assertExactFields(value, allowed, fmt.Sprintf("Provider Profile v%d", version)); err != nil {
		return Profile{}, err
	}
	if !isString(value["profileId"]) || !isString(value["providerId"]) ||
		!isString(value["apiFormat"]) || !isString(value["endpoint"]) ||
		!isString(value["modelId"]) ||
		(value["modelName"] != nil && !isString(value["modelName"])) ||
		(value["website"] != nil && !isString(value["website"])) ||
		!isRecordMap(value["capabilities"]) ||
		(value["secretId"] != nil && !isString(value["secretId"])) {
		return Profile{}, fmt.Errorf("Provider Profile v%d 字段格式无效", version)
	}
	caps := value["capabilities"].(map[string]any)
	if !isBool(caps["toolReferences"]) || !isBool(caps["toolSearch"]) {
		return Profile{}, fmt.Errorf("Provider Profile v%d 字段格式无效", version)
	}
	if err := assertExactFields(caps, []string{"toolReferences", "toolSearch"}, "Provider capabilities"); err != nil {
		return Profile{}, err
	}
	// 已移除的 minimax → generic-anthropic-compatible（原始字符串比较）。
	rawProvider := value["providerId"].(string)
	providerID := rawProvider
	if providerID == "minimax" {
		providerID = "generic-anthropic-compatible"
	}
	def, known := providerDefs[providerID]
	var migratedSecret any
	switch {
	case known && version == schemaV2:
		migratedSecret = migrateSecretID(providerID, value["secretId"])
	case known:
		if value["secretId"] != nil {
			migratedSecret = value["secretId"]
		} else if !def.auth.none {
			migratedSecret = def.auth.defaultSecret
		}
	default:
		migratedSecret = value["secretId"]
	}
	timeoutMs, err := strictInt(value["timeoutMs"], timeoutMinMs, timeoutMaxMs, "Provider timeoutMs")
	if err != nil {
		return Profile{}, err
	}
	maxOut, err := strictInt(value["maxOutputTokens"], maxOutputMin, maxOutputMax, "Provider maxOutputTokens")
	if err != nil {
		return Profile{}, err
	}
	ctxWin, err := strictInt(value["contextWindow"], contextMin, contextMax, "Provider contextWindow")
	if err != nil {
		return Profile{}, err
	}
	var imageInput any = "catalog"
	if version >= imageInputDeclMin {
		normalized, err := normalizeImageInput(value["imageInput"], fmt.Sprintf("Provider Profile v%d", version))
		if err != nil {
			return Profile{}, err
		}
		imageInput = normalized
	}
	normalized, err := normalizeDraft(draft{
		profileID: value["profileId"].(string), providerID: providerID,
		apiFormat: value["apiFormat"].(string), endpoint: value["endpoint"].(string),
		modelID:   value["modelId"].(string),
		modelName: value["modelName"], website: value["website"],
		timeoutMs: float64(timeoutMs), maxOutputTokens: float64(maxOut), contextWindow: float64(ctxWin),
		toolRefs: caps["toolReferences"], toolSearch: caps["toolSearch"],
		imageInput: imageInput,
		secretID:   asString(migratedSecret),
	})
	if err != nil {
		return Profile{}, err
	}
	// 规范化重校验（与 TS 逐字段比对一致）。
	if normalized.ProfileID != value["profileId"] ||
		normalized.Endpoint != value["endpoint"] ||
		normalized.ModelID != value["modelId"] ||
		normalized.ModelName != asString(value["modelName"]) ||
		normalized.Website != asString(value["website"]) ||
		normalized.TimeoutMs != timeoutMs ||
		normalized.MaxOutputTokens != maxOut ||
		normalized.ContextWindow != ctxWin ||
		normalized.SecretID != asString(migratedSecret) ||
		(providerID == "demo" && value["imageInput"] != nil) ||
		(providerID != "demo" && normalized.ImageInput != imageInput) ||
		normalized.Capabilities.ToolReferences != caps["toolReferences"].(bool) ||
		normalized.Capabilities.ToolSearch != caps["toolSearch"].(bool) {
		return Profile{}, fmt.Errorf("Provider Profile v%d 不是规范化数据", version)
	}
	return normalized, nil
}

// secretMigration 对齐 providerSecretMigration：v2 文档的旧 secret 前缀迁移。
func secretMigration(value map[string]any, p Profile) [2]string {
	def := providerDefs[p.ProviderID]
	if def.auth.none || p.SecretID == "" || len(def.auth.legacyPrefixes) == 0 {
		return [2]string{}
	}
	stored := asString(value["secretId"])
	if stored == "" {
		stored = def.auth.legacyPrefixes[0]
	}
	for _, legacy := range def.auth.legacyPrefixes {
		if stored == legacy || strings.HasPrefix(stored, legacy+".") {
			return [2]string{stored, p.SecretID}
		}
	}
	return [2]string{}
}

// migrateLegacy 对齐 migrateLegacyProviderConfigImpl。
func migrateLegacy(value map[string]any) (Profile, error) {
	kind := value["kind"].(string)
	if !legacyKinds[kind] {
		return Profile{}, fmt.Errorf("不支持的旧版 Provider 协议")
	}
	providerID := legacyProviderID(kind)
	def := providerDefs[providerID]
	var secretID any
	if value["secretId"] != nil {
		secretID = migrateSecretID(providerID, value["secretId"])
	}
	return normalizeDraft(draft{
		profileID: "migrated." + providerID, providerID: providerID,
		apiFormat: def.apiFormat, endpoint: asString(value["endpoint"]),
		modelID:         asString(value["model"]),
		timeoutMs:       asFloat(value["timeoutMs"]),
		maxOutputTokens: asFloat(value["maxTokens"]),
		contextWindow:   asFloat(value["contextWindow"]),
		toolRefs:        value["supportsToolReferences"] == true,
		toolSearch:      value["supportsToolSearch"] == true,
		secretID:        asString(secretID),
	})
}

func isString(v any) bool { _, ok := v.(string); return ok }
func isBool(v any) bool   { _, ok := v.(bool); return ok }

func isRecordMap(v any) bool {
	_, ok := v.(map[string]any)
	return ok
}

// ParseDocument 从 JSON 字节解析（便捷入口）。
func ParseDocument(data []byte) (DecodedProfile, error) {
	var value map[string]any
	if err := json.Unmarshal(data, &value); err != nil {
		return DecodedProfile{}, fmt.Errorf("Provider Profile 格式无效")
	}
	return DecodeProfileWithMetadata(value)
}
