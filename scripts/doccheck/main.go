// Command doccheck 实现 DOCUMENT.md §8.2 的 G1 文档结构门禁。
//
// 检查项（数据全部来自清单与受管文档，脚本内不硬编码路径表、模块表与数量）：
//
//	manifest     清单可解析、版本受支持、字段自洽
//	registry     受管文档 ↔ 磁盘 ↔ 入口文档地图 双向覆盖
//	entryCopy    入口副本逐字一致（未声明副本且磁盘无副本 → 不适用）
//	moduleEntry  模块目录能在入口文件中找到
//	headings     内容契约：每份文档的稳定结构标题存在
//	links        内部相对链接目标存在
//	sectionRefs  跨文件 § 引用指向存在的文件与章节
//	counts       声明计数与事实来源一致
//	idSets       声明的 id 集合与事实来源双向一致
//
// 结果三态：通过 / 失败 / 不适用。必需依赖缺失记「失败」（§8.4），可选来源缺失记
// 「不适用」并打印原因，不静默忽略。任一「失败」→ 退出码 1；清单或 IO 错误 → 退出码 2。
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const (
	statusPass = "通过"
	statusFail = "失败"
	statusNA   = "不适用"
)

type manifest struct {
	Version         int         `json:"version"`
	Entry           string      `json:"entry"`
	EntryMapHeading string      `json:"entryMapHeading"`
	EntryCopies     []string    `json:"entryCopies"`
	KnownCopyNames  []string    `json:"knownCopyNames"`
	ModuleRoots     []string    `json:"moduleRoots"`
	ScanDirs        []string    `json:"scanDirs"`
	SkillRoots      []string    `json:"skillRoots"`
	Docs            []docSpec   `json:"docs"`
	Counts          []countSpec `json:"counts"`
	IDSets          []idSetSpec `json:"idSets"`
}

type docSpec struct {
	Path             string   `json:"path"`
	RequiredHeadings []string `json:"requiredHeadings"`
}

type countSpec struct {
	ID     string     `json:"id"`
	Source sourceSpec `json:"source"`
	Claims []claim    `json:"claims"`
}

type claim struct {
	Doc   string `json:"doc"`
	Regex string `json:"regex"`
}

type idSetSpec struct {
	ID     string     `json:"id"`
	Doc    string     `json:"doc"`
	Regex  string     `json:"regex"`
	Source sourceSpec `json:"source"`
}

// sourceSpec 描述一个事实来源。dirs / json / manifestDocs 三选一。
type sourceSpec struct {
	Dirs         string    `json:"dirs"`
	JSON         string    `json:"json"`
	Pointer      string    `json:"pointer"`
	Count        string    `json:"count"`
	Where        []matcher `json:"where"`
	Field        string    `json:"field"`
	ManifestDocs bool      `json:"manifestDocs"`
	Optional     bool      `json:"optional"`
}

// matcher 是 counts 的筛选条件：字段间 AND，where 数组内 OR。
type matcher struct {
	Type       string `json:"$type"`
	NamePrefix string `json:"namePrefix"`
}

type result struct {
	Check  string
	ID     string
	Status string
	Detail string
}

type checker struct {
	root    string
	m       manifest
	results []result
	cache   map[string]string
	docs    map[string]bool
	failed  map[string]bool
}

var (
	headingRe    = regexp.MustCompile(`^(#{1,6})\s+(.*)$`)
	headingNumRe = regexp.MustCompile(`^(\d+(?:\.\d+)*)\.?\s`)
	linkRe       = regexp.MustCompile(`\[([^\]]*)\]\(([^)]+)\)`)
	sectionRefRe = regexp.MustCompile("([A-Za-z0-9_][A-Za-z0-9_./-]*\\.md)`?\\s*§\\s*(\\d+(?:\\.\\d+)*)")
)

func main() {
	root := flag.String("root", ".", "仓库根目录")
	manifestPath := flag.String("manifest", "docs/MANIFEST.json", "文档清单路径（相对 root）")
	flag.Parse()

	results, err := run(*root, *manifestPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "doccheck: %v\n", err)
		os.Exit(2)
	}
	fails := 0
	for _, r := range results {
		fmt.Printf("[%s] %-12s %s", r.Status, r.Check, r.ID)
		if r.Detail != "" {
			fmt.Printf("：%s", strings.ReplaceAll(r.Detail, "\n", "\n    "))
		}
		fmt.Println()
		if r.Status == statusFail {
			fails++
		}
	}
	fmt.Printf("G1 结构门禁：通过 %d / 失败 %d / 不适用 %d（root=%s）\n",
		countStatus(results, statusPass), fails, countStatus(results, statusNA), *root)
	if fails > 0 {
		os.Exit(1)
	}
}

func countStatus(rs []result, st string) int {
	n := 0
	for _, r := range rs {
		if r.Status == st {
			n++
		}
	}
	return n
}

func run(root, manifestRel string) ([]result, error) {
	manifestPath := manifestRel
	if !filepath.IsAbs(manifestPath) {
		manifestPath = filepath.Join(root, manifestRel)
	}
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return nil, fmt.Errorf("读取清单 %s: %w", manifestRel, err)
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	var m manifest
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("解析清单 %s: %w", manifestRel, err)
	}
	if err := validate(m); err != nil {
		return nil, fmt.Errorf("清单 %s: %w", manifestRel, err)
	}
	c := &checker{
		root:   root,
		m:      m,
		cache:  map[string]string{},
		docs:   map[string]bool{},
		failed: map[string]bool{},
	}
	for _, d := range m.Docs {
		c.docs[d.Path] = true
	}
	c.checkManifest()
	c.checkRegistry()
	c.checkEntryCopy()
	c.checkModuleEntry()
	c.checkHeadings()
	c.checkLinks()
	c.checkSectionRefs()
	c.checkCounts()
	c.checkIDSets()
	return c.results, nil
}

func validate(m manifest) error {
	if m.Version != 1 {
		return fmt.Errorf("version=%d，期望 1", m.Version)
	}
	if m.Entry == "" || m.EntryMapHeading == "" {
		return errors.New("entry 与 entryMapHeading 必填")
	}
	if len(m.Docs) == 0 {
		return errors.New("docs 为空")
	}
	seen := map[string]bool{}
	for _, d := range m.Docs {
		if d.Path == "" || strings.HasPrefix(d.Path, "/") {
			return fmt.Errorf("docs.path 非法：%q", d.Path)
		}
		if seen[d.Path] {
			return fmt.Errorf("docs.path 重复：%s", d.Path)
		}
		seen[d.Path] = true
	}
	if !seen[m.Entry] {
		return fmt.Errorf("entry=%s 未登记在 docs", m.Entry)
	}
	ids := map[string]bool{}
	for _, c := range m.Counts {
		if c.ID == "" || ids[c.ID] {
			return fmt.Errorf("counts.id 非法或重复：%q", c.ID)
		}
		ids[c.ID] = true
		if len(c.Claims) == 0 {
			return fmt.Errorf("counts[%s] 没有 claims", c.ID)
		}
	}
	for _, s := range m.IDSets {
		if s.ID == "" || ids[s.ID] {
			return fmt.Errorf("idSets.id 非法或重复：%q", s.ID)
		}
		ids[s.ID] = true
	}
	return nil
}

func (c *checker) add(check, id, status, detail string) {
	c.results = append(c.results, result{Check: check, ID: id, Status: status, Detail: detail})
}

func (c *checker) fail(check, id, format string, args ...any) {
	c.failed[check] = true
	c.add(check, id, statusFail, fmt.Sprintf(format, args...))
}

// summary 只在该检查项没有失败时给出汇总通过行，避免「有失败仍显示通过」。
func (c *checker) summary(check, id, format string, args ...any) {
	if c.failed[check] {
		return
	}
	c.add(check, id, statusPass, fmt.Sprintf(format, args...))
}

func (c *checker) read(rel string) (string, error) {
	if s, ok := c.cache[rel]; ok {
		return s, nil
	}
	b, err := os.ReadFile(filepath.Join(c.root, rel))
	if err != nil {
		return "", err
	}
	s := string(b)
	c.cache[rel] = s
	return s, nil
}

// stripFences 去掉围栏代码块，避免把示例文本里的链接与 § 当成声明。
func stripFences(s string) string {
	var b strings.Builder
	inFence := false
	var fence string
	for _, line := range strings.Split(s, "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case !inFence && (strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~")):
			inFence = true
			fence = trimmed[:3]
		case inFence && strings.HasPrefix(trimmed, fence):
			inFence = false
			fence = ""
		case !inFence:
			b.WriteString(line)
			b.WriteString("\n")
		}
	}
	return b.String()
}

func (c *checker) body(rel string) (string, error) {
	s, err := c.read(rel)
	if err != nil {
		return "", err
	}
	return stripFences(s), nil
}

func headings(body string) []string {
	var out []string
	for _, line := range strings.Split(body, "\n") {
		if m := headingRe.FindStringSubmatch(line); m != nil {
			out = append(out, strings.TrimSpace(m[2]))
		}
	}
	return out
}

func (c *checker) checkManifest() {
	c.add("manifest", "docs", statusPass,
		fmt.Sprintf("%d 份受管文档、%d 项计数、%d 项 id 集合", len(c.m.Docs), len(c.m.Counts), len(c.m.IDSets)))
}

func (c *checker) checkRegistry() {
	const check = "registry"
	for _, d := range c.m.Docs {
		if _, err := os.Stat(filepath.Join(c.root, d.Path)); err != nil {
			c.fail(check, d.Path, "清单登记的文档不存在（%v）", err)
		}
	}
	// 磁盘 → 清单：顶层 *.md 与 scanDirs 下的 *.md 必须全部登记。
	onDisk := map[string]bool{}
	entries, err := os.ReadDir(c.root)
	if err != nil {
		c.fail(check, ".", "读取仓库根失败：%v", err)
	}
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".md") {
			onDisk[e.Name()] = true
		}
	}
	for _, dir := range c.m.ScanDirs {
		_ = filepath.WalkDir(filepath.Join(c.root, dir), func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".md") {
				return nil
			}
			rel, rerr := filepath.Rel(c.root, p)
			if rerr == nil {
				onDisk[filepath.ToSlash(rel)] = true
			}
			return nil
		})
	}
	var unregistered []string
	for p := range onDisk {
		if !c.docs[p] {
			unregistered = append(unregistered, p)
		}
	}
	sort.Strings(unregistered)
	for _, p := range unregistered {
		c.fail(check, p, "磁盘上的文档未登记进清单 docs[]（期望登记）")
	}

	// 清单 ↔ 入口文档地图。
	entryBody, err := c.body(c.m.Entry)
	if err != nil {
		c.fail(check, c.m.Entry, "读取入口失败：%v", err)
		return
	}
	mapLinks := c.entryMapLinks(entryBody)
	if mapLinks == nil {
		c.fail(check, c.m.Entry, "入口缺少「%s」章节或其中没有链接（期望覆盖全部受管文档）", c.m.EntryMapHeading)
		return
	}
	for _, d := range c.m.Docs {
		if !mapLinks[d.Path] {
			c.fail(check, d.Path, "受管文档未出现在 %s 的「%s」（期望出现）", c.m.Entry, c.m.EntryMapHeading)
		}
	}
	var extra []string
	for p := range mapLinks {
		if strings.HasSuffix(p, ".md") && !c.docs[p] {
			extra = append(extra, p)
		}
	}
	sort.Strings(extra)
	for _, p := range extra {
		c.fail(check, p, "%s 的「%s」列出的文档未登记进清单 docs[]（期望登记）", c.m.Entry, c.m.EntryMapHeading)
	}
	c.summary(check, "coverage", "%d 份文档双向覆盖", len(c.m.Docs))
}

// entryMapLinks 返回入口「文档地图」章节里的链接目标（仓库根相对路径）。
func (c *checker) entryMapLinks(entryBody string) map[string]bool {
	lines := strings.Split(entryBody, "\n")
	start, level := -1, 0
	for i, line := range lines {
		if m := headingRe.FindStringSubmatch(line); m != nil && strings.TrimSpace(m[2]) == c.m.EntryMapHeading {
			start, level = i, len(m[1])
			break
		}
	}
	if start < 0 {
		return nil
	}
	links := map[string]bool{}
	for _, line := range lines[start+1:] {
		if m := headingRe.FindStringSubmatch(line); m != nil && len(m[1]) <= level {
			break
		}
		for _, m := range linkRe.FindAllStringSubmatch(line, -1) {
			target := cleanTarget(m[2])
			if target == "" {
				continue
			}
			links[path.Clean(path.Join(path.Dir(c.m.Entry), target))] = true
		}
	}
	if len(links) == 0 {
		return nil
	}
	return links
}

func cleanTarget(t string) string {
	t = strings.TrimSpace(t)
	if i := strings.IndexByte(t, '#'); i >= 0 {
		t = t[:i]
	}
	return strings.TrimSpace(t)
}

func (c *checker) checkEntryCopy() {
	const check = "entryCopy"
	entryRaw, err := c.read(c.m.Entry)
	if err != nil {
		c.fail(check, c.m.Entry, "读取入口失败：%v", err)
		return
	}
	declared := map[string]bool{}
	for _, name := range c.m.EntryCopies {
		declared[name] = true
		raw, err := c.read(name)
		if err != nil {
			c.fail(check, name, "清单声明的入口副本不存在（%v）", err)
			continue
		}
		if raw != entryRaw {
			c.fail(check, name, "与 %s 不是逐字一致（期望字节相同；%s 首次差异在第 %d 行）",
				c.m.Entry, name, firstDiffLine(entryRaw, raw))
		}
	}
	for _, name := range c.m.KnownCopyNames {
		if declared[name] {
			continue
		}
		if _, err := os.Stat(filepath.Join(c.root, name)); err == nil {
			c.fail(check, name, "磁盘上的入口副本未登记进清单 entryCopies（期望登记并与 %s 逐字一致）", c.m.Entry)
		}
	}
	if len(c.m.EntryCopies) == 0 {
		c.add(check, c.m.Entry, statusNA, "清单未声明入口副本，磁盘上也没有已知副本名")
		return
	}
	c.summary(check, c.m.Entry, "%d 份副本逐字一致", len(c.m.EntryCopies))
}

func firstDiffLine(a, b string) int {
	al, bl := strings.Split(a, "\n"), strings.Split(b, "\n")
	for i := 0; i < len(al) || i < len(bl); i++ {
		var x, y string
		if i < len(al) {
			x = al[i]
		}
		if i < len(bl) {
			y = bl[i]
		}
		if x != y {
			return i + 1
		}
	}
	return 0
}

func (c *checker) checkModuleEntry() {
	const check = "moduleEntry"
	entryBody, err := c.body(c.m.Entry)
	if err != nil {
		c.fail(check, c.m.Entry, "读取入口失败：%v", err)
		return
	}
	total := 0
	for _, root := range c.m.ModuleRoots {
		entries, err := os.ReadDir(filepath.Join(c.root, root))
		if err != nil {
			c.fail(check, root, "读取模块根失败：%v", err)
			continue
		}
		for _, e := range entries {
			if !e.IsDir() || strings.HasPrefix(e.Name(), ".") || strings.HasPrefix(e.Name(), "_") {
				continue
			}
			total++
			token := "`" + root + "/" + e.Name() + "`"
			if !strings.Contains(entryBody, token) {
				c.fail(check, root+"/"+e.Name(), "%s 中找不到 %s（期望入口列出该模块）", c.m.Entry, token)
			}
		}
	}
	if total == 0 {
		c.add(check, "modules", statusNA, "moduleRoots 下没有模块目录")
		return
	}
	c.summary(check, "modules", "%d 个模块目录在入口可发现", total)
}

func (c *checker) checkHeadings() {
	const check = "headings"
	for _, d := range c.m.Docs {
		body, err := c.body(d.Path)
		if err != nil {
			c.fail(check, d.Path, "读取失败：%v", err)
			continue
		}
		have := headings(body)
		for _, want := range d.RequiredHeadings {
			prefix := strings.HasSuffix(want, "*")
			needle := strings.TrimSuffix(want, "*")
			ok := false
			for _, h := range have {
				if (prefix && strings.HasPrefix(h, needle)) || (!prefix && h == needle) {
					ok = true
					break
				}
			}
			if !ok {
				c.fail(check, d.Path, "缺少结构标题「%s」（期望存在于 %s）", want, d.Path)
			}
		}
	}
	c.summary(check, "contracts", "%d 份文档的结构标题已核对", len(c.m.Docs))
}

func (c *checker) checkLinks() {
	const check = "links"
	checked := 0
	for _, d := range c.m.Docs {
		body, err := c.body(d.Path)
		if err != nil {
			c.fail(check, d.Path, "读取失败：%v", err)
			continue
		}
		for _, m := range linkRe.FindAllStringSubmatch(body, -1) {
			target := cleanTarget(m[2])
			if target == "" || strings.Contains(target, "://") || strings.HasPrefix(target, "mailto:") {
				continue
			}
			checked++
			rel := path.Clean(path.Join(path.Dir(d.Path), target))
			if _, err := os.Stat(filepath.Join(c.root, rel)); err != nil {
				if _, err2 := os.Stat(filepath.Join(c.root, target)); err2 != nil {
					c.fail(check, d.Path, "链接 [%s](%s) 目标不存在（期望 %s 存在）", m[1], m[2], rel)
				}
			}
		}
	}
	c.summary(check, "internal", "%d 条内部链接目标存在", checked)
}

func (c *checker) checkSectionRefs() {
	const check = "sectionRefs"
	skillsInstalled := false
	for _, r := range c.m.SkillRoots {
		if _, err := os.Stat(filepath.Join(c.root, r)); err == nil {
			skillsInstalled = true
		}
	}
	checked := 0
	for _, d := range c.m.Docs {
		body, err := c.body(d.Path)
		if err != nil {
			c.fail(check, d.Path, "读取失败：%v", err)
			continue
		}
		for _, m := range sectionRefRe.FindAllStringSubmatch(body, -1) {
			file, sec := m[1], m[2]
			resolved, ok := c.resolveRef(d.Path, file)
			if !ok {
				if strings.HasPrefix(file, "references/") && !skillsInstalled {
					c.add(check, d.Path, statusNA,
						fmt.Sprintf("%s §%s 指向技能内文件 %s，但 skillRoots 均未安装", d.Path, sec, file))
					continue
				}
				c.fail(check, d.Path, "引用 %s §%s，但文件不存在（期望在仓库、文档目录或 skillRoots 下可解析）", file, sec)
				continue
			}
			target, err := c.body(resolved)
			if err != nil {
				c.fail(check, d.Path, "引用 %s §%s，读取 %s 失败：%v", file, sec, resolved, err)
				continue
			}
			checked++
			if !hasSection(target, sec) {
				c.fail(check, d.Path, "引用 %s §%s，但 %s 没有编号为 %s 的标题（期望存在）", file, sec, resolved, sec)
			}
		}
	}
	c.summary(check, "refs", "%d 条跨文件 § 引用可解析", checked)
}

func (c *checker) resolveRef(fromDoc, file string) (string, bool) {
	cands := []string{path.Clean(file), path.Clean(path.Join(path.Dir(fromDoc), file))}
	for _, root := range c.m.SkillRoots {
		matches, err := filepath.Glob(filepath.Join(c.root, root, "*", file))
		if err != nil {
			continue
		}
		for _, p := range matches {
			if rel, err := filepath.Rel(c.root, p); err == nil {
				cands = append(cands, filepath.ToSlash(rel))
			}
		}
	}
	for _, cand := range cands {
		if cand == "" || strings.HasPrefix(cand, "..") {
			continue
		}
		if st, err := os.Stat(filepath.Join(c.root, cand)); err == nil && !st.IsDir() {
			return cand, true
		}
	}
	return "", false
}

func hasSection(body, sec string) bool {
	for _, h := range headings(body) {
		if m := headingNumRe.FindStringSubmatch(h); m != nil && m[1] == sec {
			return true
		}
	}
	return false
}

func (c *checker) checkCounts() {
	const check = "counts"
	for _, spec := range c.m.Counts {
		actual, applicable, err := c.countActual(spec.Source)
		if err != nil {
			c.fail(check, spec.ID, "事实来源不可用：%v", err)
			continue
		}
		if !applicable {
			c.add(check, spec.ID, statusNA, "可选来源缺失（optional=true），本次不核对")
			continue
		}
		for _, cl := range spec.Claims {
			if !c.docs[cl.Doc] {
				c.fail(check, spec.ID, "claim 引用未登记的文档 %s（期望在 docs[] 中）", cl.Doc)
				continue
			}
			body, err := c.body(cl.Doc)
			if err != nil {
				c.fail(check, spec.ID, "读取 %s 失败：%v", cl.Doc, err)
				continue
			}
			re, err := regexp.Compile("(?m)" + cl.Regex)
			if err != nil {
				c.fail(check, spec.ID, "claim 正则不可编译（%s）：%v", cl.Regex, err)
				continue
			}
			ms := re.FindAllStringSubmatch(body, -1)
			if len(ms) != 1 {
				c.fail(check, spec.ID, "%s 中正则 %s 命中 %d 处（期望恰好 1 处声明）", cl.Doc, cl.Regex, len(ms))
				continue
			}
			declared, err := strconv.Atoi(ms[0][1])
			if err != nil {
				c.fail(check, spec.ID, "%s 声明值 %q 不是整数", cl.Doc, ms[0][1])
				continue
			}
			if declared != actual {
				c.fail(check, spec.ID, "%s 声明 %d，事实来源为 %d（期望相等）", cl.Doc, declared, actual)
			}
		}
	}
	c.summary(check, "declared", "%d 项计数已核对", len(c.m.Counts))
}

// countActual 返回 (值, 是否适用, 错误)。可选来源缺失时返回 applicable=false。
func (c *checker) countActual(s sourceSpec) (int, bool, error) {
	switch {
	case s.ManifestDocs:
		return len(c.m.Docs), true, nil
	case s.Dirs != "":
		entries, err := os.ReadDir(filepath.Join(c.root, s.Dirs))
		if err != nil {
			if s.Optional && errors.Is(err, os.ErrNotExist) {
				return 0, false, nil
			}
			return 0, false, fmt.Errorf("目录 %s: %w", s.Dirs, err)
		}
		n := 0
		for _, e := range entries {
			if e.IsDir() {
				n++
			}
		}
		return n, true, nil
	case s.JSON != "":
		node, err := c.jsonNode(s)
		if err != nil {
			if s.Optional && errors.Is(err, os.ErrNotExist) {
				return 0, false, nil
			}
			return 0, false, err
		}
		switch s.Count {
		case "keys":
			obj, ok := node.(map[string]any)
			if !ok {
				return 0, false, fmt.Errorf("%s %s 不是对象（期望 count=keys）", s.JSON, s.Pointer)
			}
			n := 0
			for k, v := range obj {
				if matchesWhere(k, v, s.Where) {
					n++
				}
			}
			return n, true, nil
		case "array":
			arr, ok := node.([]any)
			if !ok {
				return 0, false, fmt.Errorf("%s %s 不是数组（期望 count=array）", s.JSON, s.Pointer)
			}
			return len(arr), true, nil
		default:
			return 0, false, fmt.Errorf("count=%q 不支持（期望 keys 或 array）", s.Count)
		}
	}
	return 0, false, errors.New("source 未指定 dirs / json / manifestDocs")
}

func matchesWhere(key string, val any, where []matcher) bool {
	if len(where) == 0 {
		return true
	}
	for _, w := range where {
		ok := true
		if w.Type != "" {
			obj, isObj := val.(map[string]any)
			if !isObj {
				ok = false
			} else if t, isStr := obj["$type"].(string); !isStr || t != w.Type {
				ok = false
			}
		}
		if ok && w.NamePrefix != "" && !strings.HasPrefix(key, w.NamePrefix) {
			ok = false
		}
		if ok {
			return true
		}
	}
	return false
}

func (c *checker) jsonNode(s sourceSpec) (any, error) {
	raw, err := os.ReadFile(filepath.Join(c.root, s.JSON))
	if err != nil {
		return nil, fmt.Errorf("读取 %s: %w", s.JSON, err)
	}
	var doc any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("解析 %s: %w", s.JSON, err)
	}
	node := doc
	for _, seg := range strings.Split(strings.TrimPrefix(s.Pointer, "/"), "/") {
		if seg == "" {
			continue
		}
		switch cur := node.(type) {
		case map[string]any:
			next, ok := cur[seg]
			if !ok {
				return nil, fmt.Errorf("%s 缺少键 %s（pointer=%s）", s.JSON, seg, s.Pointer)
			}
			node = next
		case []any:
			idx, err := strconv.Atoi(seg)
			if err != nil || idx < 0 || idx >= len(cur) {
				return nil, fmt.Errorf("%s 指针 %s 的数组下标 %s 非法", s.JSON, s.Pointer, seg)
			}
			node = cur[idx]
		default:
			return nil, fmt.Errorf("%s 指针 %s 在标量处继续下钻", s.JSON, s.Pointer)
		}
	}
	return node, nil
}

func (c *checker) checkIDSets() {
	const check = "idSets"
	for _, spec := range c.m.IDSets {
		if !c.docs[spec.Doc] {
			c.fail(check, spec.ID, "引用未登记的文档 %s（期望在 docs[] 中）", spec.Doc)
			continue
		}
		body, err := c.body(spec.Doc)
		if err != nil {
			c.fail(check, spec.ID, "读取 %s 失败：%v", spec.Doc, err)
			continue
		}
		re, err := regexp.Compile(spec.Regex)
		if err != nil {
			c.fail(check, spec.ID, "正则不可编译（%s）：%v", spec.Regex, err)
			continue
		}
		declared := map[string]bool{}
		for _, m := range re.FindAllStringSubmatch(body, -1) {
			declared[m[1]] = true
		}
		node, err := c.jsonNode(spec.Source)
		if err != nil {
			if spec.Source.Optional && errors.Is(err, os.ErrNotExist) {
				c.add(check, spec.ID, statusNA, "可选来源缺失（optional=true），本次不核对")
				continue
			}
			c.fail(check, spec.ID, "事实来源不可用：%v", err)
			continue
		}
		arr, ok := node.([]any)
		if !ok || spec.Source.Field == "" {
			c.fail(check, spec.ID, "%s %s 期望为对象数组并指定 field", spec.Source.JSON, spec.Source.Pointer)
			continue
		}
		actual := map[string]bool{}
		for _, item := range arr {
			obj, ok := item.(map[string]any)
			if !ok {
				c.fail(check, spec.ID, "%s %s 元素不是对象", spec.Source.JSON, spec.Source.Pointer)
				break
			}
			s, ok := obj[spec.Source.Field].(string)
			if !ok {
				c.fail(check, spec.ID, "%s %s 元素缺少字符串字段 %s", spec.Source.JSON, spec.Source.Pointer, spec.Source.Field)
				break
			}
			actual[s] = true
		}
		var missing, extra []string
		for id := range actual {
			if !declared[id] {
				missing = append(missing, id)
			}
		}
		for id := range declared {
			if !actual[id] {
				extra = append(extra, id)
			}
		}
		sort.Strings(missing)
		sort.Strings(extra)
		if len(missing) > 0 {
			c.fail(check, spec.ID, "%s 缺少来源里的 id：%s（期望全部声明）", spec.Doc, strings.Join(missing, ", "))
		}
		if len(extra) > 0 {
			c.fail(check, spec.ID, "%s 声明了来源里没有的 id：%s（期望删除或补来源）", spec.Doc, strings.Join(extra, ", "))
		}
		if len(missing) == 0 && len(extra) == 0 {
			c.add(check, spec.ID, statusPass, fmt.Sprintf("%d 个 id 双向一致", len(actual)))
		}
	}
}
