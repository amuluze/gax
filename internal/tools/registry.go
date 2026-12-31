// Package tools instantiates and validates registered tools. Session policy,
// approval and durability remain with the coordinator.
package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"

	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
	"github.com/amu/gax/sdk/session"
	"github.com/amu/gax/sdk/tool"
)

type Entry struct {
	Registration tool.Registration
	Tool         tool.Tool
	Spec         model.ToolSpec
}

type Registry struct {
	entries   map[string]*Entry
	order     []string
	closeOnce sync.Once
	closeErr  error
}

// New validates the immutable registry before instantiating session tools.
// A failed instance creation closes the instances already built.
func New(ctx context.Context, regs []tool.Registration, allowed []string, sid message.SessionID, interactive bool) (*Registry, error) {
	byName := make(map[string]tool.Registration, len(regs))
	for _, r := range regs {
		if r.Name == "" || r.New == nil || r.Schema == "" {
			return nil, fmt.Errorf("tools: invalid registration %q", r.Name)
		}
		if _, ok := byName[r.Name]; ok {
			return nil, fmt.Errorf("tools: duplicate %q", r.Name)
		}
		byName[r.Name] = r
	}
	var allowedSet map[string]bool
	if allowed != nil {
		allowedSet = make(map[string]bool, len(allowed))
		for _, name := range allowed {
			allowedSet[name] = true
			if _, ok := byName[name]; !ok {
				return nil, fmt.Errorf("tools: unknown selected tool %q", name)
			}
		}
	}
	names := make([]string, 0, len(byName))
	for name := range byName {
		names = append(names, name)
	}
	sort.Strings(names)
	reg := &Registry{entries: make(map[string]*Entry)}
	fail := func(err error) (*Registry, error) { reg.Close(context.Background()); return nil, err }
	for _, name := range names {
		r := byName[name]
		if allowedSet != nil && !allowedSet[name] || !available(r.Availability, interactive) {
			continue
		}
		inst, err := r.New(sid)
		if err != nil || inst == nil {
			if err == nil {
				err = errors.New("nil tool instance")
			}
			return fail(fmt.Errorf("tools: initialize %q: %w", name, err))
		}
		reg.entries[name] = &Entry{Registration: r, Tool: inst, Spec: model.ToolSpec{Name: r.Name, Description: r.Description, Schema: r.Schema}}
		reg.order = append(reg.order, name)
	}
	return reg, nil
}

func available(a tool.Availability, interactive bool) bool {
	for _, p := range a.Platforms {
		if p != runtime.GOOS {
			return false
		}
	}
	for _, r := range a.Requires {
		if r == "interactive" && !interactive {
			return false
		}
	}
	return true
}

func (r *Registry) Lookup(name string) (*Entry, bool) {
	e, ok := r.entries[name]
	return e, ok
}

func (r *Registry) Specs() []model.ToolSpec {
	if len(r.order) == 0 {
		return nil
	}
	specs := make([]model.ToolSpec, 0, len(r.order))
	for _, name := range r.order {
		specs = append(specs, r.entries[name].Spec)
	}
	return specs
}

func (r *Registry) Close(ctx context.Context) error {
	if r == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	r.closeOnce.Do(func() {
		// Close ManagedTool instances in reverse construction order, at most once,
		// bounded by ctx so a stuck Close cannot wedge session shutdown forever.
		for i := len(r.order) - 1; i >= 0; i-- {
			name := r.order[i]
			m, ok := r.entries[name].Tool.(tool.ManagedTool)
			if !ok {
				continue
			}
			cctx, cancel := context.WithCancel(ctx)
			done := make(chan error, 1)
			go func(m tool.ManagedTool) {
				defer func() {
					if recover() != nil {
						done <- errors.New("ManagedTool.Close panic")
					}
				}()
				done <- m.Close(cctx)
			}(m)
			select {
			case err := <-done:
				if err != nil {
					r.closeErr = errors.Join(r.closeErr, err)
				}
			case <-ctx.Done():
				r.closeErr = errors.Join(r.closeErr, ctx.Err())
			}
			cancel()
			if ctx.Err() != nil {
				break
			}
		}
	})
	return r.closeErr
}

// DecodeArguments checks an exact JSON object while preserving the original
// text for invocation and fingerprinting.
func DecodeArguments(raw string) (map[string]any, error) {
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var obj map[string]any
	if err := dec.Decode(&obj); err != nil || obj == nil {
		return nil, session.ErrConflict
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, session.ErrConflict
	}
	return obj, nil
}

func (r *Registry) Resources(call message.Call) ([]tool.Resource, bool) {
	e, ok := r.entries[call.Name]
	if !ok || e.Registration.Resources == nil {
		return nil, false
	}
	res, err := e.Registration.Resources(call)
	if err != nil || len(res) == 0 {
		return nil, false
	}
	return res, true
}

// DeniedPath reports whether one path is denied by the default credential rules
// (including symlink targets) or by project deny patterns. Controlled readers
// outside the tool registry (project notes) share this decision.
func DeniedPath(path, cwd string, extraDeny []string) bool {
	if sensitivePath(path, cwd) || rawSensitivePath(path, cwd) {
		return true
	}
	for _, pattern := range extraDeny {
		if denyPathMatch(path, cwd, pattern) {
			return true
		}
	}
	return false
}

// SensitivePaths enforces the default credential-file denylist before approval
// or resource scheduling. Unknown path syntax cannot hide an explicit path.
func SensitivePaths(call message.Call, cwd string, resources []tool.Resource, extraDeny ...string) bool {
	paths := make([]string, 0, len(resources)+1)
	for _, r := range resources {
		if r.Kind == "path" && r.Key != "" {
			paths = append(paths, r.Key)
		}
	}
	if obj, err := DecodeArguments(call.Arguments); err == nil {
		if p, ok := obj["path"].(string); ok && p != "" {
			paths = append(paths, p)
		}
	}
	for _, p := range paths {
		if sensitivePath(p, cwd) {
			return true
		}
		for _, pattern := range extraDeny {
			if denyPathMatch(p, cwd, pattern) {
				return true
			}
		}
	}
	return false
}

func policyPath(path, cwd string) string {
	if strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			path = filepath.Join(home, path[2:])
		}
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(cwd, path)
	}
	path = filepath.Clean(path)
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	} else if parent, err := filepath.EvalSymlinks(filepath.Dir(path)); err == nil {
		return filepath.Join(parent, filepath.Base(path))
	}
	return path
}

func denyPathMatch(path, cwd, pattern string) bool {
	if pattern == "" {
		return false
	}
	candidate := filepath.ToSlash(policyPath(path, cwd))
	target := filepath.ToSlash(policyPath(pattern, cwd))
	if !strings.ContainsAny(target, "*?[") {
		target = strings.TrimSuffix(target, "/")
		return candidate == target || strings.HasPrefix(candidate, target+"/")
	}
	return matchPathPattern(strings.Split(strings.Trim(target, "/"), "/"), strings.Split(strings.Trim(candidate, "/"), "/"))
}

func matchPathPattern(pattern, candidate []string) bool {
	if len(pattern) == 0 {
		return len(candidate) == 0
	}
	if pattern[0] == "**" {
		for skip := 0; skip <= len(candidate); skip++ {
			if matchPathPattern(pattern[1:], candidate[skip:]) {
				return true
			}
		}
		return false
	}
	if len(candidate) == 0 {
		return false
	}
	ok, err := path.Match(pattern[0], candidate[0])
	if err != nil || !ok {
		return false
	}
	return matchPathPattern(pattern[1:], candidate[1:])
}

func sensitivePath(path, cwd string) bool {
	path = policyPath(path, cwd)
	base := filepath.Base(path)
	if base == ".env" || strings.HasPrefix(base, ".env.") && base != ".env.example" {
		return true
	}
	sep := string(filepath.Separator)
	if strings.HasSuffix(path, sep+"credentials") && strings.Contains(path, sep+".aws"+sep) {
		return true
	}
	if strings.Contains(path, sep+".ssh"+sep) && (strings.HasPrefix(base, "id_") || base == "config") {
		return true
	}
	return false
}
