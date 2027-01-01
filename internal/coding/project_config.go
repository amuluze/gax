package coding

import (
	"bytes"
	"fmt"
	"io"
	"os"
	stdpath "path"
	"path/filepath"
	"strings"
	"sync"

	"github.com/amu/gax/sdk/session"
	"gopkg.in/yaml.v3"
)

// configPolicy is the read-only permission policy produced by merging the user
// layer (<DataDir>/config.yml, default ~/.gax/config.yml) and the project layer
// (<workspace>/.gax/config.yml). Unknown keys (including attempts to disable a
// hard deny) are rejected instead of silently accepted. The documented schema
// defines approval_floor, approval_mode and deny_paths.
type configPolicy struct {
	floor session.ApprovalMode
	// mode is the layered default selection for sessions that store no choice
	// of their own; empty means unset and resolves to the built-in yolo.
	mode      session.ApprovalMode
	denyPaths []string
}

func configError(layer, path string, line, col int, format string, args ...any) error {
	return fmt.Errorf("%s config %s:%d:%d: %s", layer, path, line, col, fmt.Sprintf(format, args...))
}

// defaultGlobalConfigPath is the user-layer file when Config.GlobalConfig is
// empty: ~/.gax/config.yml. Empty means no home directory could be resolved.
func defaultGlobalConfigPath() string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".gax", "config.yml")
	}
	return ""
}

// loadConfig merges the user and project layers; project is applied after user
// while both layers may only tighten the effective policy. Floors and default
// selections take the stricter mode and deny_paths are appended
// deterministically (user then project). A missing file is an empty layer;
// malformed files are errors. globalPath empty selects ~/.gax/config.yml.
func loadConfig(globalPath, cwd string) (configPolicy, error) {
	if globalPath == "" {
		globalPath = defaultGlobalConfigPath()
	}
	global, err := loadConfigFile(globalPath, "global")
	if err != nil {
		return configPolicy{}, err
	}
	if cwd == "" {
		return global, nil
	}
	project, err := loadConfigFile(filepath.Join(cwd, ".gax", "config.yml"), "project")
	if err != nil {
		return configPolicy{}, err
	}
	return mergeConfig(global, project), nil
}

// decodeConfigFile reads the single YAML document at path. A missing or empty
// file yields a nil document; multiple documents are rejected here and every
// other shape by parseConfigPolicy. The document node is returned so a writer
// can modify and re-encode it without losing other keys or comments.
func decodeConfigFile(path, layer string) (*yaml.Node, error) {
	if path == "" {
		return nil, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("%s config %s: %w", layer, path, err)
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		if err == io.EOF {
			return nil, nil
		}
		return nil, fmt.Errorf("%s config %s: %w", layer, path, err)
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			line, col := extra.Line, extra.Column
			if len(extra.Content) != 0 {
				line, col = extra.Content[0].Line, extra.Content[0].Column
			}
			if line == 0 {
				line, col = 1, 1
			}
			return nil, configError(layer, path, line, col, "multiple YAML documents are not allowed")
		}
		return nil, fmt.Errorf("%s config %s: %w", layer, path, err)
	}
	if len(doc.Content) == 0 {
		return nil, nil
	}
	root := doc.Content[0]
	if root.Kind == yaml.ScalarNode && root.Tag == "!!null" {
		return nil, nil
	}
	return &doc, nil
}

func loadConfigFile(path, layer string) (configPolicy, error) {
	doc, err := decodeConfigFile(path, layer)
	if err != nil || doc == nil {
		return configPolicy{}, err
	}
	return parseConfigPolicy(doc.Content[0], path, layer)
}

func parseConfigPolicy(root *yaml.Node, path, layer string) (configPolicy, error) {
	if root.Kind != yaml.MappingNode {
		return configPolicy{}, configError(layer, path, root.Line, root.Column, "top level must be a mapping")
	}
	var out configPolicy
	seen := make(map[string]int, len(root.Content)/2)
	for i := 0; i+1 < len(root.Content); i += 2 {
		key, val := root.Content[i], root.Content[i+1]
		if key.Kind != yaml.ScalarNode || key.Tag != "!!str" {
			return configPolicy{}, configError(layer, path, key.Line, key.Column, "config key must be a string")
		}
		if line, ok := seen[key.Value]; ok {
			return configPolicy{}, configError(layer, path, key.Line, key.Column, "duplicate key %q (first at line %d)", key.Value, line)
		}
		seen[key.Value] = key.Line
		switch key.Value {
		case "approval_floor", "approval_mode":
			if val.Kind != yaml.ScalarNode || val.Tag != "!!str" {
				return configPolicy{}, configError(layer, path, val.Line, val.Column, "%s must be a string", key.Value)
			}
			mode := session.ApprovalMode(val.Value)
			if !validMode(mode) {
				return configPolicy{}, configError(layer, path, val.Line, val.Column, "%s must be yolo, write, or always-ask", key.Value)
			}
			if key.Value == "approval_floor" {
				out.floor = mode
			} else {
				out.mode = mode
			}
		case "deny_paths":
			if val.Kind != yaml.SequenceNode {
				return configPolicy{}, configError(layer, path, val.Line, val.Column, "deny_paths must be a sequence of paths")
			}
			for _, item := range val.Content {
				if item.Kind != yaml.ScalarNode || item.Tag != "!!str" || item.Value == "" {
					return configPolicy{}, configError(layer, path, item.Line, item.Column, "deny_paths entries must be non-empty strings")
				}
				for _, segment := range strings.Split(filepath.ToSlash(item.Value), "/") {
					if segment == "**" {
						continue
					}
					if _, err := stdpath.Match(segment, ""); err != nil {
						return configPolicy{}, configError(layer, path, item.Line, item.Column, "invalid deny path pattern %q", item.Value)
					}
				}
				out.denyPaths = append(out.denyPaths, item.Value)
			}
		default:
			return configPolicy{}, configError(layer, path, key.Line, key.Column, "unknown key %q", key.Value)
		}
	}
	return out, nil
}

func mergeConfig(base, overlay configPolicy) configPolicy {
	out := configPolicy{floor: combineFloor(base.floor, overlay.floor), mode: combineDefault(base.mode, overlay.mode)}
	if len(base.denyPaths) != 0 || len(overlay.denyPaths) != 0 {
		out.denyPaths = make([]string, 0, len(base.denyPaths)+len(overlay.denyPaths))
		out.denyPaths = append(out.denyPaths, base.denyPaths...)
		out.denyPaths = append(out.denyPaths, overlay.denyPaths...)
	}
	return out
}

func combineFloor(base, project session.ApprovalMode) session.ApprovalMode {
	if project == "" {
		return base
	}
	if base == "" {
		return project
	}
	if approvalStrict(project) > approvalStrict(base) {
		return project
	}
	return base
}

// combineDefault merges two default selections. The project layer has no
// opinion when unset; otherwise the stricter mode wins, with an unset user
// layer counting as the built-in yolo so a project can only tighten.
func combineDefault(base, project session.ApprovalMode) session.ApprovalMode {
	if project == "" {
		return base
	}
	return stricterApproval(approvalModeName(base), project)
}

var configWriteMu sync.Mutex

// SaveGlobalApprovalMode persists approval_mode as the user-layer default at
// path (empty selects ~/.gax/config.yml). Every other key and comment survives;
// a malformed file is never rewritten; the value may not be looser than the
// file's own approval_floor (ErrConflict, like SetApprovalMode below a floor).
// The write is atomic: temp file, fsync, rename, directory fsync.
func SaveGlobalApprovalMode(path string, mode session.ApprovalMode) error {
	if !validMode(mode) {
		return session.ErrConflict
	}
	if path == "" {
		if path = defaultGlobalConfigPath(); path == "" {
			return fmt.Errorf("global config: home directory unavailable")
		}
	}
	configWriteMu.Lock()
	defer configWriteMu.Unlock()
	doc, err := decodeConfigFile(path, "global")
	if err != nil {
		return err
	}
	var root *yaml.Node
	if doc == nil {
		root = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		doc = &yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{root}}
	} else {
		root = doc.Content[0]
		policy, err := parseConfigPolicy(root, path, "global")
		if err != nil {
			return err
		}
		if approvalStrict(mode) < approvalStrict(policy.floor) {
			return session.ErrConflict
		}
	}
	replaced := false
	for i := 0; i+1 < len(root.Content); i += 2 {
		if key := root.Content[i]; key.Kind == yaml.ScalarNode && key.Value == "approval_mode" {
			val := root.Content[i+1]
			val.Kind, val.Tag, val.Value, val.Style = yaml.ScalarNode, "!!str", string(mode), 0
			replaced = true
			break
		}
	}
	if !replaced {
		root.Content = append(root.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "approval_mode"},
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: string(mode)})
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		_ = enc.Close()
		return fmt.Errorf("global config %s: %w", path, err)
	}
	if err := enc.Close(); err != nil {
		return fmt.Errorf("global config %s: %w", path, err)
	}
	return atomicWriteConfig(path, buf.Bytes())
}

func atomicWriteConfig(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("global config %s: %w", path, err)
	}
	tmp, err := os.CreateTemp(dir, ".config-*.yml")
	if err != nil {
		return fmt.Errorf("global config %s: %w", path, err)
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err = tmp.Write(data); err == nil {
		err = tmp.Chmod(0o600)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(tmpName, path)
	}
	if err != nil {
		return fmt.Errorf("global config %s: %w", path, err)
	}
	df, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("global config %s: %w", path, err)
	}
	defer df.Close()
	if err := df.Sync(); err != nil {
		return fmt.Errorf("global config %s: %w", path, err)
	}
	return nil
}
