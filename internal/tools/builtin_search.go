package tools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/tool"
)

type gitignoreRule struct {
	baseDir  string
	pattern  string
	negated  bool
	dirOnly  bool
	hasSlash bool
}

func parseGitignoreFile(filePath, baseDir string) []gitignoreRule {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return nil
	}
	var rules []gitignoreRule
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSuffix(raw, "\r")
		// Trailing unescaped spaces are ignored by git.
		for strings.HasSuffix(line, " ") && !strings.HasSuffix(line, "\\ ") {
			line = line[:len(line)-1]
		}
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		r := gitignoreRule{baseDir: baseDir}
		if strings.HasPrefix(line, "!") {
			r.negated = true
			line = line[1:]
		} else if strings.HasPrefix(line, `\!`) || strings.HasPrefix(line, `\#`) {
			line = line[1:]
		}
		if line == "" {
			continue
		}
		if strings.HasSuffix(line, "/") {
			r.dirOnly = true
			line = strings.TrimRight(line, "/")
		}
		line = strings.TrimPrefix(line, "/")
		line = strings.TrimSuffix(line, "/")
		if line == "" {
			continue
		}
		r.pattern = line
		r.hasSlash = strings.Contains(line, "/")
		rules = append(rules, r)
	}
	return rules
}

func ruleMatches(rule gitignoreRule, full string, isDir bool) bool {
	rel, err := filepath.Rel(rule.baseDir, full)
	if err != nil {
		return false
	}
	relSlash := filepath.ToSlash(rel)
	if relSlash == "." || strings.HasPrefix(relSlash, "../") || relSlash == ".." {
		return false
	}
	segs := strings.Split(relSlash, "/")
	if rule.hasSlash {
		patSegs := strings.Split(rule.pattern, "/")
		for k := 1; k <= len(segs); k++ {
			if k == len(segs) && rule.dirOnly && !isDir {
				continue
			}
			if matchPathPattern(patSegs, segs[:k]) {
				return true
			}
		}
		return false
	}
	// Slash-less pattern matches basename of file or directory at any level.
	for i, seg := range segs {
		segIsDir := i < len(segs)-1 || isDir
		if rule.dirOnly && !segIsDir {
			continue
		}
		ok, err := path.Match(rule.pattern, seg)
		if err == nil && ok {
			return true
		}
		if matchPathPattern([]string{rule.pattern}, []string{seg}) {
			return true
		}
	}
	return false
}

func ignoredByGit(rules []gitignoreRule, full string, isDir bool) bool {
	ignored := false
	for _, r := range rules {
		if ruleMatches(r, full, isDir) {
			ignored = !r.negated
		}
	}
	return ignored
}

func dirNameAlwaysSkipped(name string) bool {
	return name == ".git" || name == ".ssh" || name == ".aws"
}

func matchGlobRel(pattern, relSlash string) bool {
	p := filepath.ToSlash(pattern)
	p = strings.TrimPrefix(p, "./")
	p = strings.TrimSuffix(p, "/")
	if p == "" {
		return false
	}
	return matchPathPattern(strings.Split(p, "/"), strings.Split(relSlash, "/"))
}

func matchGrepFileGlob(globPat, relSlash string) bool {
	if globPat == "" {
		return true
	}
	g := filepath.ToSlash(globPat)
	if strings.Contains(g, "/") {
		g = strings.TrimPrefix(g, "./")
		return matchPathPattern(strings.Split(g, "/"), strings.Split(relSlash, "/"))
	}
	base := relSlash
	if idx := strings.LastIndexByte(relSlash, '/'); idx >= 0 {
		base = relSlash[idx+1:]
	}
	ok, err := path.Match(g, base)
	if err != nil {
		return false
	}
	return ok
}

func (t *builtinTool) execGlob(ctx context.Context, inv tool.Invocation) message.Result {
	args := struct {
		Pattern string `json:"pattern"`
		Path    string `json:"path"`
		Limit   int    `json:"limit"`
	}{Path: ".", Limit: 500}
	if err := decodeStrict(inv.Call.Arguments, &args); err != nil {
		return errResult(inv, "invalid glob arguments: %v", err)
	}
	if strings.TrimSpace(args.Pattern) == "" {
		return errResult(inv, "glob pattern is required")
	}
	if args.Path == "" {
		args.Path = "."
	}
	if args.Limit < 1 {
		return errResult(inv, "glob limit must be >= 1")
	}
	if args.Limit > 2000 {
		args.Limit = 2000
	}
	cwd := cwdOf(inv)
	if t.denied(inv, cwd, args.Path) {
		return errResult(inv, "glob base path %q is denied (sensitive or project-denied)", args.Path)
	}
	base := policyPath(args.Path, cwd)
	info, err := os.Stat(base)
	if err != nil {
		return errResult(inv, "glob base stat failed: %v", err)
	}
	if !info.IsDir() {
		return errResult(inv, "glob base path %q is not a directory", args.Path)
	}
	pd := t.projectDeny(cwd)
	projectDenied := func(p string) bool {
		for _, pat := range pd {
			if denyPathMatch(p, cwd, pat) {
				return true
			}
		}
		return false
	}

	var matches []string
	rulesByDir := map[string][]gitignoreRule{}
	walkErr := filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		parentRules := rulesByDir[filepath.Dir(p)]
		if p == base {
			parentRules = nil
		}
		if d.IsDir() {
			name := d.Name()
			if p != base && dirNameAlwaysSkipped(name) {
				return filepath.SkipDir
			}
			if p != base && projectDenied(p) {
				return filepath.SkipDir
			}
			rules := parentRules
			giRules := parseGitignoreFile(filepath.Join(p, ".gitignore"), p)
			if len(giRules) > 0 {
				rules = make([]gitignoreRule, 0, len(parentRules)+len(giRules))
				rules = append(rules, parentRules...)
				rules = append(rules, giRules...)
			}
			rulesByDir[p] = rules
			if p != base && ignoredByGit(rules, p, true) {
				return filepath.SkipDir
			}
			return nil
		}
		// Files and symlinks: never follow directory symlinks into results/cycles.
		if d.Type()&fs.ModeSymlink != 0 {
			targetInfo, statErr := os.Stat(p)
			if statErr != nil || targetInfo.IsDir() {
				return nil
			}
		}
		if d.Name() == ".git" || d.Name() == ".ssh" || d.Name() == ".aws" {
			return nil
		}
		rules := rulesByDir[filepath.Dir(p)]
		if ignoredByGit(rules, p, false) {
			return nil
		}
		// Filter sensitive paths (including symlink targets and projectDeny) BEFORE adding.
		if t.denied(inv, cwd, p) {
			return nil
		}
		rel, err := filepath.Rel(base, p)
		if err != nil {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		if matchGlobRel(args.Pattern, relSlash) {
			matches = append(matches, relSlash)
		}
		return nil
	})
	if errors.Is(walkErr, context.Canceled) || ctx.Err() != nil {
		return canceledResult(inv)
	}
	if walkErr != nil {
		return errResult(inv, "glob walk failed: %v", walkErr)
	}
	sort.Strings(matches)
	return t.finishEnumeration(ctx, inv, matches, args.Limit, "glob")
}

func (t *builtinTool) execGrep(ctx context.Context, inv tool.Invocation) message.Result {
	args := struct {
		Pattern string `json:"pattern"`
		Path    string `json:"path"`
		Glob    string `json:"glob"`
		Limit   int    `json:"limit"`
	}{Path: ".", Limit: 200}
	if err := decodeStrict(inv.Call.Arguments, &args); err != nil {
		return errResult(inv, "invalid grep arguments: %v", err)
	}
	if args.Pattern == "" {
		return errResult(inv, "grep pattern is required")
	}
	if args.Path == "" {
		args.Path = "."
	}
	if args.Limit < 1 {
		return errResult(inv, "grep limit must be >= 1")
	}
	if args.Limit > 1000 {
		args.Limit = 1000
	}
	// Compile regex before touching disk; invalid regex is zero side effects.
	re, err := regexp.Compile(args.Pattern)
	if err != nil {
		return errResult(inv, "invalid regex pattern: %v", err)
	}
	cwd := cwdOf(inv)
	if t.denied(inv, cwd, args.Path) {
		return errResult(inv, "grep denied: path %q is sensitive or project-denied", args.Path)
	}
	base := policyPath(args.Path, cwd)
	info, err := os.Stat(base)
	if err != nil {
		return errResult(inv, "grep path stat failed: %v", err)
	}

	pd := t.projectDeny(cwd)
	projectDenied := func(p string) bool {
		for _, pat := range pd {
			if denyPathMatch(p, cwd, pat) {
				return true
			}
		}
		return false
	}

	var fileList []struct{ full, rel string }
	addFile := func(p, relSlash string) {
		// Per-file sensitive check (resolves symlinks) before ever opening the file.
		if t.denied(inv, cwd, p) {
			return
		}
		fileList = append(fileList, struct{ full, rel string }{p, relSlash})
	}

	if !info.IsDir() {
		if !matchGrepFileGlob(args.Glob, filepath.Base(base)) {
			return message.Result{For: inv.Call.ID, Status: message.ResultOK, Text: "(no matches)\n"}
		}
		addFile(base, filepath.ToSlash(filepath.Base(base)))
	} else {
		rulesByDir := map[string][]gitignoreRule{}
		walkErr := filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				if d != nil && d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if d.IsDir() {
				if p != base && dirNameAlwaysSkipped(d.Name()) {
					return filepath.SkipDir
				}
				if p != base && projectDenied(p) {
					return filepath.SkipDir
				}
				parentRules := rulesByDir[filepath.Dir(p)]
				if p == base {
					parentRules = nil
				}
				rules := parentRules
				if gi := parseGitignoreFile(filepath.Join(p, ".gitignore"), p); len(gi) > 0 {
					rules = make([]gitignoreRule, 0, len(parentRules)+len(gi))
					rules = append(rules, parentRules...)
					rules = append(rules, gi...)
				}
				rulesByDir[p] = rules
				if p != base && ignoredByGit(rules, p, true) {
					return filepath.SkipDir
				}
				return nil
			}
			// Never descend into or read through directory symlinks.
			if d.Type()&fs.ModeSymlink != 0 {
				targetInfo, statErr := os.Stat(p)
				if statErr != nil || targetInfo.IsDir() {
					return nil
				}
			}
			if ignoredByGit(rulesByDir[filepath.Dir(p)], p, false) {
				return nil
			}
			if !matchGrepFileGlob(args.Glob, mustRelSlash(base, p)) {
				return nil
			}
			addFile(p, mustRelSlash(base, p))
			return nil
		})
		if errors.Is(walkErr, context.Canceled) || ctx.Err() != nil {
			return canceledResult(inv)
		}
		if walkErr != nil {
			return errResult(inv, "grep walk failed: %v", walkErr)
		}
	}

	var allMatches []string
	for _, f := range fileList {
		if ctx.Err() != nil {
			return canceledResult(inv)
		}
		// Never open sensitive paths even if raced into place after filtering.
		if t.denied(inv, cwd, f.full) {
			continue
		}
		data, err := os.ReadFile(f.full)
		if err != nil || len(data) == 0 {
			continue
		}
		if bytes.IndexByte(data, 0) >= 0 {
			continue // skip binary files
		}
		lines := splitLines(string(data))
		for i, l := range lines {
			if re.MatchString(l) {
				r := []rune(l)
				if len(r) > 500 {
					l = string(r[:500]) + "…"
				}
				allMatches = append(allMatches, fmt.Sprintf("%s:%d:%s", f.rel, i+1, l))
			}
		}
	}
	return t.finishEnumeration(ctx, inv, allMatches, args.Limit, "grep")
}

func mustRelSlash(base, p string) string {
	rel, err := filepath.Rel(base, p)
	if err != nil {
		return filepath.ToSlash(p)
	}
	return filepath.ToSlash(rel)
}

func (t *builtinTool) finishEnumeration(ctx context.Context, inv tool.Invocation, all []string, limit int, kind string) message.Result {
	res := message.Result{For: inv.Call.ID, Status: message.ResultOK}
	if len(all) == 0 {
		if kind == "grep" {
			res.Text = "(no matches)\n"
		} else {
			res.Text = ""
		}
		return res
	}
	shown := all
	overflow := len(all) > limit
	if overflow {
		shown = all[:limit]
	}
	var b strings.Builder
	b.WriteString(strings.Join(shown, "\n"))
	b.WriteByte('\n')
	if overflow {
		if t.cfg.PublishBlob != nil {
			fullText := strings.Join(all, "\n") + "\n"
			blob, err := t.cfg.PublishBlob(ctx, t.sessionID(inv), "text/plain", strings.NewReader(fullText))
			if err != nil {
				return errResult(inv, "%s overflow artifact publish failed: %v", kind, err)
			}
			res.Artifacts = []message.Blob{blob}
			fmt.Fprintf(&b, "... truncated: showing %d of %d results (未完整显示); full sorted list in artifact %s\n", len(shown), len(all), blob.ID)
		} else {
			fmt.Fprintf(&b, "... truncated: showing %d of %d results (未完整显示)\n", len(shown), len(all))
		}
	}
	res.Text = b.String()
	return res
}
