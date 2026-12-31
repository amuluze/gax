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

// projectConfig is the read-only tightening layer loaded from
// <workspace>/.gax/config.yml. Unknown keys (including attempts to disable a
// hard deny) are rejected instead of silently accepted.
type projectConfig struct {
	floor     session.ApprovalMode
	denyPaths []string
}

func projectConfigError(path string, line, col int, format string, args ...any) error {
	return fmt.Errorf("project config %s:%d:%d: %s", path, line, col, fmt.Sprintf(format, args...))
}

func loadProjectConfig(cwd string) (projectConfig, error) {
	if cwd == "" {
		return projectConfig{}, nil
	}
	path := filepath.Join(cwd, ".gax", "config.yml")
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return projectConfig{}, nil
		}
		return projectConfig{}, fmt.Errorf("project config %s: %w", path, err)
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		if err == io.EOF {
			return projectConfig{}, nil
		}
		return projectConfig{}, fmt.Errorf("project config %s: %w", path, err)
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
			return projectConfig{}, projectConfigError(path, line, col, "multiple YAML documents are not allowed")
		}
		return projectConfig{}, fmt.Errorf("project config %s: %w", path, err)
	}
	if len(doc.Content) == 0 {
		return projectConfig{}, nil
	}
	root := doc.Content[0]
	if root.Kind == yaml.ScalarNode && root.Tag == "!!null" {
		return projectConfig{}, nil
	}
	if root.Kind != yaml.MappingNode {
		return projectConfig{}, projectConfigError(path, root.Line, root.Column, "top level must be a mapping")
	}
	var out projectConfig
	seen := make(map[string]int, len(root.Content)/2)
	for i := 0; i+1 < len(root.Content); i += 2 {
		key, val := root.Content[i], root.Content[i+1]
		if key.Kind != yaml.ScalarNode || key.Tag != "!!str" {
			return projectConfig{}, projectConfigError(path, key.Line, key.Column, "config key must be a string")
		}
		if line, ok := seen[key.Value]; ok {
			return projectConfig{}, projectConfigError(path, key.Line, key.Column, "duplicate key %q (first at line %d)", key.Value, line)
		}
		seen[key.Value] = key.Line
		switch key.Value {
		case "approval_floor":
			if val.Kind != yaml.ScalarNode || val.Tag != "!!str" {
				return projectConfig{}, projectConfigError(path, val.Line, val.Column, "approval_floor must be a string")
			}
			floor := session.ApprovalMode(val.Value)
			if !validMode(floor) {
				return projectConfig{}, projectConfigError(path, val.Line, val.Column, "approval_floor must be yolo, write, or always-ask")
			}
			out.floor = floor
		case "deny_paths":
			if val.Kind != yaml.SequenceNode {
				return projectConfig{}, projectConfigError(path, val.Line, val.Column, "deny_paths must be a sequence of paths")
			}
			for _, item := range val.Content {
				if item.Kind != yaml.ScalarNode || item.Tag != "!!str" || item.Value == "" {
					return projectConfig{}, projectConfigError(path, item.Line, item.Column, "deny_paths entries must be non-empty strings")
				}
				for _, segment := range strings.Split(filepath.ToSlash(item.Value), "/") {
					if segment == "**" {
						continue
					}
					if _, err := stdpath.Match(segment, ""); err != nil {
						return projectConfig{}, projectConfigError(path, item.Line, item.Column, "invalid deny path pattern %q", item.Value)
					}
				}
				out.denyPaths = append(out.denyPaths, item.Value)
			}
		default:
			return projectConfig{}, projectConfigError(path, key.Line, key.Column, "unknown key %q", key.Value)
		}
	}
	return out, nil
}

func combineFloor(base, project session.ApprovalMode) session.ApprovalMode {
	if project != "" && approvalStrict(project) > approvalStrict(base) {
		return project
	}
	return base
}
