package catalog

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/amu/gax/sdk/model"
	"gopkg.in/yaml.v3"
)

type diskState struct {
	defaultModel model.ModelRef
	providers    []storedProvider
}

type storedProvider struct {
	ID               string
	Name             string
	APIType          string
	Endpoint         string
	EnvVar           string
	Enabled          bool
	Discovery        string
	TargetGeneration string
	Models           []model.ModelSpec
}

func (p storedProvider) spec() model.ProviderSpec {
	return model.ProviderSpec{
		ID:        p.ID,
		Name:      p.Name,
		APIType:   p.APIType,
		Endpoint:  p.Endpoint,
		EnvVar:    p.EnvVar,
		Enabled:   p.Enabled,
		Discovery: p.Discovery,
	}
}

func cloneModels(in []model.ModelSpec) []model.ModelSpec {
	if len(in) == 0 {
		return nil
	}
	out := make([]model.ModelSpec, len(in))
	for i, m := range in {
		out[i] = m
		out[i].ThinkingLevels = append([]string(nil), m.ThinkingLevels...)
	}
	return out
}

func cloneStoredProviders(in []storedProvider) []storedProvider {
	out := make([]storedProvider, len(in))
	for i, p := range in {
		out[i] = p
		out[i].Models = cloneModels(p.Models)
	}
	return out
}

func fileError(path string, line, col int, msg string) *model.CatalogFileError {
	return &model.CatalogFileError{Path: path, Line: line, Column: col, Message: msg}
}

func nodeError(path string, n *yaml.Node, msg string) *model.CatalogFileError {
	line, col := 0, 0
	if n != nil {
		line, col = n.Line, n.Column
	}
	return fileError(path, line, col, msg)
}

// fieldNode returns the node of key when present, otherwise fallback.
func fieldNode(fields map[string]yamlField, fallback *yaml.Node, key string) *yaml.Node {
	if f, ok := fields[key]; ok {
		return f.key
	}
	return fallback
}

// itemFieldNode locates a missing model field relative to its model_id key so
// semantic errors point at the model entry rather than the sequence dash.
func itemFieldNode(fields map[string]yamlField, fallback *yaml.Node, key string) *yaml.Node {
	if f, ok := fields[key]; ok {
		return f.key
	}
	if f, ok := fields["model_id"]; ok {
		return f.key
	}
	return fallback
}

func extractYAMLLocation(err error) (int, int) {
	msg := err.Error()
	// yaml.v3 reports e.g. "yaml: line 4: did not find expected key".
	idx := strings.Index(msg, "line ")
	if idx < 0 {
		return 0, 0
	}
	rest := msg[idx+len("line "):]
	end := 0
	for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
		end++
	}
	if end == 0 {
		return 0, 0
	}
	line, convErr := strconv.Atoi(rest[:end])
	if convErr != nil {
		return 0, 0
	}
	return line, 0
}

var (
	rootKeys     = map[string]bool{"version": true, "default_model": true, "providers": true}
	defaultKeys  = map[string]bool{"provider": true, "model": true}
	providerKeys = map[string]bool{"id": true, "name": true, "api_type": true, "endpoint": true, "env_var": true, "enabled": true, "discovery": true, "target_generation": true, "models": true}
	modelKeys    = map[string]bool{"model_id": true, "name": true, "context_window": true, "max_output": true, "thinking_levels": true}
)

type yamlField struct {
	key *yaml.Node
	val *yaml.Node
}

func checkMapping(path string, n *yaml.Node, allowed map[string]bool) (*model.CatalogFileError, map[string]yamlField) {
	if n.Kind != yaml.MappingNode {
		return nodeError(path, n, "字段必须是 YAML 映射"), nil
	}
	seen := make(map[string]bool, len(n.Content)/2)
	vals := make(map[string]yamlField, len(n.Content)/2)
	for i := 0; i+1 < len(n.Content); i += 2 {
		k := n.Content[i]
		v := n.Content[i+1]
		if k.Kind != yaml.ScalarNode || k.Tag != "!!str" {
			return nodeError(path, k, "映射键必须是字符串"), nil
		}
		if !allowed[k.Value] {
			return nodeError(path, k, "未知字段: "+k.Value), nil
		}
		if seen[k.Value] {
			return nodeError(path, k, "重复字段: "+k.Value), nil
		}
		seen[k.Value] = true
		vals[k.Value] = yamlField{key: k, val: v}
	}
	return nil, vals
}

func isNull(n *yaml.Node) bool {
	return n == nil || (n.Kind == yaml.ScalarNode && n.Tag == "!!null")
}

func strField(path string, fields map[string]yamlField, key string) (string, *model.CatalogFileError) {
	f, ok := fields[key]
	if !ok || isNull(f.val) {
		return "", nil
	}
	n := f.val
	if n.Kind != yaml.ScalarNode || n.Tag != "!!str" {
		return "", nodeError(path, f.key, "字段 "+key+" 必须是字符串")
	}
	return n.Value, nil
}

func intField(path string, fields map[string]yamlField, key string, required bool) (int, bool, *model.CatalogFileError) {
	f, ok := fields[key]
	if !ok {
		if required {
			return 0, false, nodeError(path, nil, "缺少字段 "+key)
		}
		return 0, false, nil
	}
	n := f.val
	if n.Kind != yaml.ScalarNode || n.Tag != "!!int" {
		return 0, true, nodeError(path, f.key, "字段 "+key+" 必须是整数")
	}
	var v int
	if err := n.Decode(&v); err != nil {
		return 0, true, nodeError(path, f.key, "字段 "+key+" 整数值无效")
	}
	return v, true, nil
}

func boolField(path string, fields map[string]yamlField, key string) (bool, bool, *model.CatalogFileError) {
	f, ok := fields[key]
	if !ok {
		return false, false, nil
	}
	n := f.val
	if n.Kind != yaml.ScalarNode || n.Tag != "!!bool" {
		return false, true, nodeError(path, f.key, "字段 "+key+" 必须是布尔值 true/false")
	}
	return n.Value == "true" || n.Value == "True" || n.Value == "TRUE", true, nil
}

func parseDiskYAML(path string, raw []byte) (*diskState, *model.CatalogFileError) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return &diskState{providers: []storedProvider{}}, nil
	}
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		line, col := extractYAMLLocation(err)
		return nil, fileError(path, line, col, "YAML 解析失败: "+err.Error())
	}
	if len(doc.Content) == 0 {
		return &diskState{providers: []storedProvider{}}, nil
	}
	var extra yaml.Node
	err := dec.Decode(&extra)
	if err != io.EOF {
		if err != nil {
			line, col := extractYAMLLocation(err)
			return nil, fileError(path, line, col, "不允许包含多个 YAML 文档")
		}
		line, col := 0, 0
		if len(extra.Content) > 0 {
			line, col = extra.Content[0].Line, extra.Content[0].Column
		}
		return nil, fileError(path, line, col, "不允许包含多个 YAML 文档")
	}
	top := doc.Content[0]
	fe, fields := checkMapping(path, top, rootKeys)
	if fe != nil {
		return nil, fe
	}
	if vf, ok := fields["version"]; ok {
		v, _, fe := intField(path, fields, "version", false)
		if fe != nil {
			return nil, fe
		}
		if v != 1 {
			return nil, nodeError(path, vf.key, "不支持的 version 版本号（仅支持 1）")
		}
	}
	st := &diskState{providers: []storedProvider{}}
	if df, ok := fields["default_model"]; ok && !isNull(df.val) {
		fe, dfields := checkMapping(path, df.val, defaultKeys)
		if fe != nil {
			return nil, fe
		}
		p, fe := strField(path, dfields, "provider")
		if fe != nil {
			return nil, fe
		}
		m, fe := strField(path, dfields, "model")
		if fe != nil {
			return nil, fe
		}
		if (p == "") != (m == "") {
			return nil, nodeError(path, df.key, "default_model 必须同时提供 provider 和 model")
		}
		st.defaultModel = model.ModelRef{Provider: p, Model: m}
	}
	if pfld, ok := fields["providers"]; ok && !isNull(pfld.val) {
		pn := pfld.val
		if pn.Kind != yaml.SequenceNode {
			return nil, nodeError(path, pfld.key, "providers 必须是列表")
		}
		ids := make(map[string]bool, len(pn.Content))
		for _, item := range pn.Content {
			fe, pf := checkMapping(path, item, providerKeys)
			if fe != nil {
				return nil, fe
			}
			var sp storedProvider
			var fe2 *model.CatalogFileError
			if sp.ID, fe2 = strField(path, pf, "id"); fe2 != nil {
				return nil, fe2
			}
			if sp.ID == "" {
				return nil, nodeError(path, item, "provider id 不能为空")
			}
			if ids[sp.ID] {
				return nil, nodeError(path, item, "provider id 重复: "+sp.ID)
			}
			ids[sp.ID] = true
			if sp.Name, fe2 = strField(path, pf, "name"); fe2 != nil {
				return nil, fe2
			}
			if sp.APIType, fe2 = strField(path, pf, "api_type"); fe2 != nil {
				return nil, fe2
			}
			if sp.Endpoint, fe2 = strField(path, pf, "endpoint"); fe2 != nil {
				return nil, fe2
			}
			if sp.EnvVar, fe2 = strField(path, pf, "env_var"); fe2 != nil {
				return nil, fe2
			}
			if sp.Discovery, fe2 = strField(path, pf, "discovery"); fe2 != nil {
				return nil, fe2
			}
			if sp.TargetGeneration, fe2 = strField(path, pf, "target_generation"); fe2 != nil {
				return nil, fe2
			}
			en, _, fe2 := boolField(path, pf, "enabled")
			if fe2 != nil {
				return nil, fe2
			}
			if _, present := pf["enabled"]; present {
				sp.Enabled = en
			} else {
				sp.Enabled = true
			}
			if mnf, ok := pf["models"]; ok && !isNull(mnf.val) {
				mn := mnf.val
				if mn.Kind != yaml.SequenceNode {
					return nil, nodeError(path, mnf.key, "models 必须是列表")
				}
				modelIDs := make(map[string]bool, len(mn.Content))
				for _, mItem := range mn.Content {
					fe, mf := checkMapping(path, mItem, modelKeys)
					if fe != nil {
						return nil, fe
					}
					var ms model.ModelSpec
					if ms.ModelID, fe2 = strField(path, mf, "model_id"); fe2 != nil {
						return nil, fe2
					}
					if ms.ModelID == "" {
						return nil, nodeError(path, mItem, "model_id 不能为空")
					}
					if modelIDs[ms.ModelID] {
						return nil, nodeError(path, mItem, "model_id 重复: "+ms.ModelID)
					}
					modelIDs[ms.ModelID] = true
					if ms.Name, fe2 = strField(path, mf, "name"); fe2 != nil {
						return nil, fe2
					}
					if ms.Name == "" {
						ms.Name = ms.ModelID
					}
					ms.ContextWindow, _, fe2 = intField(path, mf, "context_window", false)
					if fe2 != nil {
						return nil, fe2
					}
					ms.MaxOutput, _, fe2 = intField(path, mf, "max_output", false)
					if fe2 != nil {
						return nil, fe2
					}
					if tnf, ok := mf["thinking_levels"]; ok && !isNull(tnf.val) {
						tn := tnf.val
						if tn.Kind != yaml.SequenceNode {
							return nil, nodeError(path, tnf.key, "thinking_levels 必须是字符串列表")
						}
						for _, t := range tn.Content {
							if t.Kind != yaml.ScalarNode || t.Tag != "!!str" {
								return nil, nodeError(path, t, "thinking_levels 元素必须是字符串")
							}
							ms.ThinkingLevels = append(ms.ThinkingLevels, t.Value)
						}
					}
					if fld, reason := modelSpecIssue(ms); fld != "" {
						return nil, nodeError(path, itemFieldNode(mf, mItem, fld), reason)
					}
					sp.Models = append(sp.Models, ms)
				}
			}
			if fld, reason := providerSpecIssue(sp.spec()); fld != "" {
				return nil, nodeError(path, fieldNode(pf, item, fld), reason)
			}
			st.providers = append(st.providers, sp)
		}
	}
	return st, nil
}

type yamlDefault struct {
	Provider string `yaml:"provider"`
	Model    string `yaml:"model"`
}

type yamlModel struct {
	ModelID        string   `yaml:"model_id"`
	Name           string   `yaml:"name"`
	ContextWindow  int      `yaml:"context_window"`
	MaxOutput      int      `yaml:"max_output"`
	ThinkingLevels []string `yaml:"thinking_levels,omitempty"`
}

type yamlProvider struct {
	ID               string      `yaml:"id"`
	Name             string      `yaml:"name"`
	APIType          string      `yaml:"api_type"`
	Endpoint         string      `yaml:"endpoint"`
	EnvVar           string      `yaml:"env_var"`
	Enabled          bool        `yaml:"enabled"`
	Discovery        string      `yaml:"discovery,omitempty"`
	TargetGeneration string      `yaml:"target_generation"`
	Models           []yamlModel `yaml:"models"`
}

type yamlFile struct {
	Version      int            `yaml:"version"`
	DefaultModel *yamlDefault   `yaml:"default_model,omitempty"`
	Providers    []yamlProvider `yaml:"providers"`
}

func marshalDiskYAML(providers []storedProvider, def model.ModelRef) ([]byte, error) {
	out := yamlFile{Version: 1, Providers: make([]yamlProvider, 0, len(providers))}
	if def.Provider != "" || def.Model != "" {
		out.DefaultModel = &yamlDefault{Provider: def.Provider, Model: def.Model}
	}
	for _, p := range providers {
		yp := yamlProvider{
			ID:               p.ID,
			Name:             p.Name,
			APIType:          p.APIType,
			Endpoint:         p.Endpoint,
			EnvVar:           p.EnvVar,
			Enabled:          p.Enabled,
			Discovery:        p.Discovery,
			TargetGeneration: p.TargetGeneration,
			Models:           make([]yamlModel, 0, len(p.Models)),
		}
		for _, m := range p.Models {
			name := m.Name
			if name == "" {
				name = m.ModelID
			}
			yp.Models = append(yp.Models, yamlModel{
				ModelID:        m.ModelID,
				Name:           name,
				ContextWindow:  m.ContextWindow,
				MaxOutput:      m.MaxOutput,
				ThinkingLevels: append([]string(nil), m.ThinkingLevels...),
			})
		}
		out.Providers = append(out.Providers, yp)
	}
	return yaml.Marshal(&out)
}

func readDisk(path string) (raw []byte, exists bool, err error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return b, true, nil
}

func atomicWriteFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".models-*.yml")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	df, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer df.Close()
	return df.Sync()
}
