// Package skills builds read-only Skill indexes from built-in, user, project
// and custom SkillSource entries with deterministic priority and source labels.
package skills

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/amu/gax/sdk/extension"
	"gopkg.in/yaml.v3"
)

type Diagnostic struct {
	Source string
	Path   string
	Err    string
}

type skillEntry struct {
	meta     extension.SkillMeta
	prio     int
	baseDir  string
	content  string // cached body for file/builtin skills
	custom   extension.SkillSource
	uri      string
	isCustom bool
}

type Index struct {
	entries map[string]skillEntry
	names   []string
}

type Options struct {
	WorkspaceCWD string // project root for .gax/skills ("" skips project scan)
	HomeDir      string // home dir for ~/.gax/skills ("" uses os.UserHomeDir; also skips when explicitly set "-"? keep non-empty required for scan)
	SkipUserScan bool   // true skips scanning HomeDir even if non-empty
	Sources      []extension.SkillSource
	ScanTimeout  time.Duration // per custom source List timeout (default 3s)
}

func builtinEntries() []skillEntry {
	return []skillEntry{
		{
			prio:    0,
			meta:    extension.SkillMeta{Name: "code-review", Description: "审查代码改动中的正确性、回归与安全问题（内置）", Source: "builtin"},
			content: "对当前改动按文件逐项检查：正确性、边界条件、并发与资源释放、错误处理、测试覆盖。先读相关文件与 diff，再给出按严重度排序的具体发现（文件:行号）。",
		},
		{
			prio:    0,
			meta:    extension.SkillMeta{Name: "commit", Description: "整理变更并起草清晰的提交说明（内置）", Source: "builtin"},
			content: "先查看版本控制状态与 diff，归纳改动意图，按 Conventional Commits 风格起草简洁提交标题与要点正文；未经用户明确指示不要执行提交。",
		},
	}
}

// Build scans all sources and returns an immutable index plus non-fatal diagnostics.
func Build(ctx context.Context, opts Options) (*Index, []Diagnostic) {
	if ctx == nil {
		ctx = context.Background()
	}
	var diags []Diagnostic
	merged := map[string]skillEntry{}
	put := func(e skillEntry) {
		e.meta.URI = "skill://" + e.meta.Name
		if prev, ok := merged[e.meta.Name]; ok {
			if e.prio < prev.prio {
				return
			}
			if e.prio == prev.prio {
				// Stable first-wins on equal priority (caller order preserved).
				return
			}
		}
		merged[e.meta.Name] = e
	}
	for _, e := range builtinEntries() {
		put(e)
	}

	// Custom sources: priority 1 (between builtin 0 and user 2).
	for _, src := range opts.Sources {
		if src == nil {
			continue
		}
		metas, err := callList(ctx, src, timeoutOf(opts.ScanTimeout))
		if err != nil {
			diags = append(diags, Diagnostic{Source: "custom", Err: err.Error()})
			continue
		}
		for _, m := range metas {
			if !validSkillName(m.Name) {
				diags = append(diags, Diagnostic{Source: m.Source, Err: "invalid skill name"})
				continue
			}
			srcLabel := m.Source
			if srcLabel == "" {
				srcLabel = "custom"
			}
			put(skillEntry{prio: 1, meta: extension.SkillMeta{Name: m.Name, Description: m.Description, Source: srcLabel}, custom: src, uri: m.URI, isCustom: true})
		}
	}

	// User skills: priority 2.
	if !opts.SkipUserScan {
		home := opts.HomeDir
		if home == "" {
			if h, err := os.UserHomeDir(); err == nil {
				home = h
			}
		}
		if home != "" {
			scanSkillDir(filepath.Join(home, ".gax", "skills"), "user", 2, &diags, put)
		}
	}
	// Project skills: priority 3 (highest).
	if opts.WorkspaceCWD != "" {
		scanSkillDir(filepath.Join(opts.WorkspaceCWD, ".gax", "skills"), "project", 3, &diags, put)
	}

	names := make([]string, 0, len(merged))
	for n := range merged {
		names = append(names, n)
	}
	sort.Strings(names)
	return &Index{entries: merged, names: names}, diags
}

func timeoutOf(d time.Duration) time.Duration {
	if d <= 0 {
		return 3 * time.Second
	}
	return d
}

func validSkillName(name string) bool {
	if name == "" || strings.TrimSpace(name) != name || name == "." || name == ".." {
		return false
	}
	for _, r := range name {
		if r == '/' || r == '\\' || r <= 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

func scanSkillDir(dir, sourceLabel string, prio int, diags *[]Diagnostic, put func(skillEntry)) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return // directory absent is normal
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, de := range entries {
		if !de.IsDir() {
			continue
		}
		sub := filepath.Join(dir, de.Name())
		file := filepath.Join(sub, "SKILL.md")
		raw, err := os.ReadFile(file)
		if err != nil {
			if !os.IsNotExist(err) {
				*diags = append(*diags, Diagnostic{Source: sourceLabel, Path: file, Err: "cannot read SKILL.md"})
			}
			continue
		}
		if len(raw) > 2<<20 {
			*diags = append(*diags, Diagnostic{Source: sourceLabel, Path: file, Err: "SKILL.md too large"})
			continue
		}
		name, desc, body, err := parseFrontmatter(string(raw))
		if err != nil {
			*diags = append(*diags, Diagnostic{Source: sourceLabel, Path: file, Err: err.Error()})
			continue
		}
		if name == "" {
			name = de.Name()
		}
		if !validSkillName(name) {
			*diags = append(*diags, Diagnostic{Source: sourceLabel, Path: file, Err: "invalid skill name"})
			continue
		}
		put(skillEntry{prio: prio, meta: extension.SkillMeta{Name: name, Description: desc, Source: sourceLabel}, baseDir: sub, content: body})
	}
}

func parseFrontmatter(raw string) (name, desc, body string, err error) {
	norm := strings.ReplaceAll(raw, "\r\n", "\n")
	if !strings.HasPrefix(norm, "---\n") {
		return "", "", "", errors.New("SKILL.md missing YAML frontmatter")
	}
	rest := norm[len("---\n"):]
	idx := strings.Index(rest, "\n---\n")
	endLen := len("\n---\n")
	if idx < 0 {
		if strings.HasSuffix(rest, "\n---") {
			idx = len(rest) - len("\n---")
			endLen = len("\n---")
		} else {
			return "", "", "", errors.New("SKILL.md frontmatter not closed")
		}
	}
	fm := rest[:idx]
	var meta struct {
		Name        string `yaml:"name"`
		Description string `yaml:"description"`
	}
	if err := yaml.Unmarshal([]byte(fm), &meta); err != nil {
		return "", "", "", fmt.Errorf("invalid frontmatter YAML: %v", err)
	}
	return strings.TrimSpace(meta.Name), strings.TrimSpace(meta.Description), strings.TrimSpace(rest[idx+endLen:]), nil
}

func callList(ctx context.Context, src extension.SkillSource, timeout time.Duration) ([]extension.SkillMeta, error) {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	type out struct {
		m []extension.SkillMeta
		e error
	}
	ch := make(chan out, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				ch <- out{e: errors.New("skill source List panic")}
			}
		}()
		m, err := src.List(cctx)
		ch <- out{m: m, e: err}
	}()
	select {
	case o := <-ch:
		if o.e != nil {
			return nil, errors.New("skill source List failed")
		}
		return o.m, nil
	case <-cctx.Done():
		return nil, errors.New("skill source List timeout")
	}
}

func (ix *Index) Metas() []extension.SkillMeta {
	if ix == nil {
		return nil
	}
	out := make([]extension.SkillMeta, 0, len(ix.names))
	for _, n := range ix.names {
		out = append(out, ix.entries[n].meta)
	}
	return out
}

// SystemBlock renders the stable compact Skill index for the model system prompt.
func (ix *Index) SystemBlock() string {
	if ix == nil || len(ix.names) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("可用 Skills 索引（只读文本指令，不授予执行权限；需要时用 read 工具读取 skill:// URI）：")
	for _, n := range ix.names {
		m := ix.entries[n].meta
		b.WriteString("\n- ")
		b.WriteString(m.Name)
		b.WriteString(": ")
		b.WriteString(m.Description)
		b.WriteString(" (")
		b.WriteString(m.URI)
		b.WriteString(")")
	}
	return b.String()
}

// Read resolves skill://<name> or skill://<name>/<relative-resource> for the read tool.
func (ix *Index) Read(ctx context.Context, uri string) (string, error) {
	if ix == nil {
		return "", errors.New("skill index unavailable")
	}
	if !strings.HasPrefix(uri, "skill://") {
		return "", errors.New("not a skill URI")
	}
	rest := strings.TrimPrefix(uri, "skill://")
	name := rest
	subRel := ""
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		name = rest[:i]
		subRel = rest[i+1:]
	}
	e, ok := ix.entries[name]
	if !ok {
		return "", fmt.Errorf("skill %q not found in index", name)
	}
	if subRel != "" {
		return e.readResource(subRel)
	}
	content := e.content
	if e.isCustom {
		cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		sc, err := e.loadCustom(cctx)
		if err != nil {
			return "", err
		}
		if sc.Source != "" {
			e.meta.Source = sc.Source
		}
		content = sc.Content
		if e.baseDir == "" {
			e.baseDir = sc.BaseDir
		}
	}
	var b strings.Builder
	b.WriteString(content)
	b.WriteString("\n\n[Skill 来源: ")
	b.WriteString(e.meta.Source)
	b.WriteString("]")
	if e.baseDir != "" {
		files := listBaseFiles(e.baseDir, 50)
		if len(files) > 0 {
			b.WriteString("\n目录内相对资源（用 read 传 ")
			b.WriteString(e.meta.URI)
			b.WriteString("/<相对路径> 读取）：")
			for _, f := range files {
				b.WriteString("\n  - ")
				b.WriteString(f)
			}
		}
	}
	return b.String(), nil
}

func (e skillEntry) loadCustom(ctx context.Context) (sc extension.SkillContent, err error) {
	uri := e.meta.URI
	type out struct {
		sc  extension.SkillContent
		err error
	}
	ch := make(chan out, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				ch <- out{err: errors.New("skill source Load panic")}
			}
		}()
		c, err := e.custom.Load(ctx, uri)
		ch <- out{sc: c, err: err}
	}()
	select {
	case o := <-ch:
		return o.sc, o.err
	case <-ctx.Done():
		return extension.SkillContent{}, errors.New("skill source Load timeout")
	}
}

func (e skillEntry) readResource(rel string) (string, error) {
	if e.baseDir == "" {
		return "", errors.New("this skill has no directory resources")
	}
	clean := filepath.Clean(rel)
	if clean == "." || strings.HasPrefix(clean, "..") || filepath.IsAbs(clean) {
		return "", errors.New("skill resource path escapes base directory")
	}
	root, err := os.OpenRoot(e.baseDir)
	if err != nil {
		return "", errors.New("skill base directory unavailable")
	}
	defer root.Close()
	f, err := root.Open(clean)
	if err != nil {
		return "", errors.New("skill resource not found")
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 2<<20+1))
	if err != nil {
		return "", errors.New("read skill resource failed")
	}
	if len(data) > 2<<20 {
		return "", errors.New("skill resource exceeds 2 MiB limit")
	}
	return string(data), nil
}

func listBaseFiles(base string, capN int) []string {
	var out []string
	_ = filepath.WalkDir(base, func(p string, d os.DirEntry, err error) error {
		if err != nil || len(out) >= capN {
			return filepath.SkipDir
		}
		if d.IsDir() {
			if p != base && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		rel, rerr := filepath.Rel(base, p)
		if rerr == nil && !strings.HasPrefix(d.Name(), ".") {
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	sort.Strings(out)
	return out
}
