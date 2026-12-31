package coding

import (
	"bytes"
	"fmt"
	"io"
	"os"
	stdpath "path"
	"path/filepath"
	"strings"

	"github.com/amu/gax/sdk/session"
	"gopkg.in/yaml.v3"
)

// configPolicy is the read-only permission policy produced by merging the user
// layer (~/.gax/config.yml) and the project layer
// (<workspace>/.gax/config.yml). Unknown keys (including attempts to disable a
// hard deny) are rejected instead of silently accepted. The documented schema
// currently defines only approval_floor and deny_paths.
type configPolicy struct {
	floor     session.ApprovalMode
	denyPaths []string
}

func configError(layer, path string, line, col int, format string, args ...any) error {
	return fmt.Errorf("%s config %s:%d:%d: %s", layer, path, line, col, fmt.Sprintf(format, args...))
}

// loadConfig merges the user and project layers; project is applied after user
// while both layers may only tighten the effective policy. Floors take the
// stricter mode and deny_paths are appended deterministically (user then
// project). A missing file is an empty layer; malformed files are errors.
func loadConfig(cwd string) (configPolicy, error) {
	globalPath := ""
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		globalPath = filepath.Join(home, ".gax", "config.yml")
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

func loadConfigFile(path, layer string) (configPolicy, error) {
	if path == "" {
		return configPolicy{}, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return configPolicy{}, nil
		}
		return configPolicy{}, fmt.Errorf("%s config %s: %w", layer, path, err)
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		if err == io.EOF {
			return configPolicy{}, nil
		}
		return configPolicy{}, fmt.Errorf("%s config %s: %w", layer, path, err)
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
			return configPolicy{}, configError(layer, path, line, col, "multiple YAML documents are not allowed")
		}
		return configPolicy{}, fmt.Errorf("%s config %s: %w", layer, path, err)
	}
	if len(doc.Content) == 0 {
		return configPolicy{}, nil
	}
	root := doc.Content[0]
	if root.Kind == yaml.ScalarNode && root.Tag == "!!null" {
		return configPolicy{}, nil
	}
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
		case "approval_floor":
			if val.Kind != yaml.ScalarNode || val.Tag != "!!str" {
				return configPolicy{}, configError(layer, path, val.Line, val.Column, "approval_floor must be a string")
			}
			floor := session.ApprovalMode(val.Value)
			if !validMode(floor) {
				return configPolicy{}, configError(layer, path, val.Line, val.Column, "approval_floor must be yolo, write, or always-ask")
			}
			out.floor = floor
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
	out := configPolicy{floor: combineFloor(base.floor, overlay.floor)}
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
