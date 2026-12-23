// Command docfact 实现 DOCUMENT.md §8.2 的 G2 事实对账：文档里声明的事实与来源逐项对账。
//
// 检查项（数据来自清单 facts 段与受管文档，脚本内不硬编码路径表与数量）：
//
//	inventory    源码库存：模块目录含 Go 文件、声明的包数与源码一致
//	tokens       设计 token：名称双向一致、取值与稿件一致、预留 token 未登记进稿件
//	commands     命令有效性：脚本存在且可执行、Go 包路径存在、入口 flag 已声明
//	evidence     证据台账：文档引用的仓库路径、文件名与测试名真实存在
//	unimplemented 尚未实现的 G2 项（Domain Spec、接口契约）：目录不存在记不适用，
//	              目录已存在但规则未实现记失败
//
// 结果三态：通过 / 失败 / 不适用。任一「失败」→ 退出码 1；清单或 IO 错误 → 退出码 2。
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/amu/gax/scripts/docgate"
)

type facts struct {
	Inventory     inventorySpec     `json:"inventory"`
	Tokens        tokensSpec        `json:"tokens"`
	Commands      commandsSpec      `json:"commands"`
	Evidence      evidenceSpec      `json:"evidence"`
	Unimplemented []unimplementedID `json:"unimplemented"`
}

type inventorySpec struct {
	Roots  []string         `json:"roots"`
	Claims []inventoryClaim `json:"claims"`
}

type inventoryClaim struct {
	Doc   string `json:"doc"`
	Regex string `json:"regex"`
	Root  string `json:"root"`
}

type tokensSpec struct {
	Doc     string      `json:"doc"`
	Source  string      `json:"source"`
	Pointer string      `json:"pointer"`
	Tables  []tableSpec `json:"tables"`
}

type tableSpec struct {
	Section     string `json:"section"`
	Kind        string `json:"kind"`
	ValueColumn int    `json:"valueColumn"`
}

type commandsSpec struct {
	Entry      string `json:"entry"`
	ScriptsDir string `json:"scriptsDir"`
}

type evidenceSpec struct {
	Roots       []string     `json:"roots"`
	Extensions  []string     `json:"extensions"`
	IgnorePaths []ignorePath `json:"ignorePaths"`
	IgnoreNames []ignoreName `json:"ignoreNames"`
}

type ignorePath struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

type ignoreName struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

type unimplementedID struct {
	ID     string `json:"id"`
	Dir    string `json:"dir"`
	Reason string `json:"reason"`
}

type checker struct {
	root  string
	m     *docgate.Manifest
	f     facts
	rep   *docgate.Reporter
	cache map[string]string
}

var (
	identRe      = regexp.MustCompile("`([A-Za-z][A-Za-z0-9-]*)`")
	shellFenceRe = regexp.MustCompile("^(`{3,}|~{3,})\\s*([A-Za-z0-9_+-]*)\\s*$")
	pathTokenRe  = regexp.MustCompile(`(?:^|\s)(\./[A-Za-z0-9_./-]+)`)
	flagTokenRe  = regexp.MustCompile(`(?:^|\s)-([a-z][a-z0-9-]*)`)
	testNameRe   = regexp.MustCompile("`(Test[A-Z][A-Za-z0-9_]*)`")
	flagDeclRe   = regexp.MustCompile(`flag\.[A-Za-z]+\("([^"]+)"`)
	testFuncRe   = regexp.MustCompile(`func (Test[A-Za-z0-9_]+)\(`)
	lineRefRe    = regexp.MustCompile(`:\d+$`)
)

// stripLineRef 去掉 path:line 尾缀，只对账文件是否存在（行号按 DOCUMENT.md §6.2 不作证据）。
func stripLineRef(s string) string { return lineRefRe.ReplaceAllString(s, "") }

func main() {
	root := flag.String("root", ".", "仓库根目录")
	manifestPath := flag.String("manifest", "docs/MANIFEST.json", "文档清单路径（相对 root）")
	flag.Parse()

	rep, err := run(*root, *manifestPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "docfact: %v\n", err)
		os.Exit(2)
	}
	if fails := rep.Print(os.Stdout, fmt.Sprintf("G2 事实对账（root=%s）", *root)); fails > 0 {
		os.Exit(1)
	}
}

func run(root, manifestRel string) (*docgate.Reporter, error) {
	m, err := docgate.Load(root, manifestRel)
	if err != nil {
		return nil, err
	}
	if len(m.Facts) == 0 {
		return nil, fmt.Errorf("清单 %s 缺少 facts 段（G2 需要）", manifestRel)
	}
	dec := json.NewDecoder(strings.NewReader(string(m.Facts)))
	dec.DisallowUnknownFields()
	var f facts
	if err := dec.Decode(&f); err != nil {
		return nil, fmt.Errorf("解析清单 %s 的 facts 段: %w", manifestRel, err)
	}
	c := &checker{root: root, m: m, f: f, rep: docgate.NewReporter(), cache: map[string]string{}}
	c.checkInventory()
	c.checkTokens()
	c.checkCommands()
	c.checkEvidence()
	c.checkUnimplemented()
	return c.rep, nil
}

func (c *checker) body(rel string) (string, error) {
	if s, ok := c.cache[rel]; ok {
		return s, nil
	}
	b, err := os.ReadFile(filepath.Join(c.root, rel))
	if err != nil {
		return "", err
	}
	s := docgate.StripFences(string(b))
	c.cache[rel] = s
	return s, nil
}

func (c *checker) raw(rel string) (string, error) {
	b, err := os.ReadFile(filepath.Join(c.root, rel))
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// goPackages 返回 root 下含 .go 文件的直接子目录名。
func (c *checker) goPackages(root string) ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(c.root, root))
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") || strings.HasPrefix(e.Name(), "_") {
			continue
		}
		files, err := os.ReadDir(filepath.Join(c.root, root, e.Name()))
		if err != nil {
			return nil, err
		}
		hasGo := false
		for _, f := range files {
			if !f.IsDir() && strings.HasSuffix(f.Name(), ".go") {
				hasGo = true
				break
			}
		}
		if hasGo {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out, nil
}

func (c *checker) checkInventory() {
	const check = "inventory"
	total := 0
	for _, root := range c.f.Inventory.Roots {
		entries, err := os.ReadDir(filepath.Join(c.root, root))
		if err != nil {
			c.rep.Fail(check, root, "读取模块根失败：%v", err)
			continue
		}
		for _, e := range entries {
			if !e.IsDir() || strings.HasPrefix(e.Name(), ".") || strings.HasPrefix(e.Name(), "_") {
				continue
			}
			files, err := os.ReadDir(filepath.Join(c.root, root, e.Name()))
			if err != nil {
				c.rep.Fail(check, root+"/"+e.Name(), "读取失败：%v", err)
				continue
			}
			hasGo := false
			for _, f := range files {
				if !f.IsDir() && strings.HasSuffix(f.Name(), ".go") {
					hasGo = true
					break
				}
			}
			if !hasGo {
				c.rep.Fail(check, root+"/"+e.Name(), "模块目录没有 .go 文件（期望至少一个，或从 moduleRoots 移除）")
				continue
			}
			total++
		}
	}
	for _, cl := range c.f.Inventory.Claims {
		if !c.m.HasDoc(cl.Doc) {
			c.rep.Fail(check, cl.Doc, "claim 引用未登记的文档（期望在 docs[] 中）")
			continue
		}
		pkgs, err := c.goPackages(cl.Root)
		if err != nil {
			c.rep.Fail(check, cl.Root, "读取失败：%v", err)
			continue
		}
		body, err := c.body(cl.Doc)
		if err != nil {
			c.rep.Fail(check, cl.Doc, "读取失败：%v", err)
			continue
		}
		re, err := regexp.Compile("(?m)" + cl.Regex)
		if err != nil {
			c.rep.Fail(check, cl.Doc, "claim 正则不可编译（%s）：%v", cl.Regex, err)
			continue
		}
		ms := re.FindAllStringSubmatch(body, -1)
		if len(ms) != 1 {
			c.rep.Fail(check, cl.Doc, "正则 %s 命中 %d 处（期望恰好 1 处声明）", cl.Regex, len(ms))
			continue
		}
		declared, err := strconv.Atoi(ms[0][1])
		if err != nil {
			c.rep.Fail(check, cl.Doc, "声明值 %q 不是整数", ms[0][1])
			continue
		}
		if declared != len(pkgs) {
			c.rep.Fail(check, cl.Doc, "%s 声明 %d 个包，%s 下实际 %d 个含 .go 的目录（期望相等）",
				cl.Doc, declared, cl.Root, len(pkgs))
		}
	}
	c.rep.Summary(check, "packages", "%d 个模块目录、%d 项声明计数已核对", total, len(c.f.Inventory.Claims))
}

func (c *checker) checkTokens() {
	const check = "tokens"
	spec := c.f.Tokens
	if !c.m.HasDoc(spec.Doc) {
		c.rep.Fail(check, spec.Doc, "tokens.doc 未登记在 docs[]（期望登记）")
		return
	}
	body, err := c.body(spec.Doc)
	if err != nil {
		c.rep.Fail(check, spec.Doc, "读取失败：%v", err)
		return
	}
	doc, err := docgate.ReadJSON(filepath.Join(c.root, spec.Source))
	if err != nil {
		c.rep.Fail(check, spec.Source, "事实来源不可用：%v", err)
		return
	}
	node, err := docgate.JSONPointer(doc, spec.Pointer)
	if err != nil {
		c.rep.Fail(check, spec.Source, "事实来源不可用：%s %s: %v", spec.Source, spec.Pointer, err)
		return
	}
	source, ok := node.(map[string]any)
	if !ok {
		c.rep.Fail(check, spec.Source, "%s %s 不是对象（期望 token 表）", spec.Source, spec.Pointer)
		return
	}

	declared := map[string]bool{}
	for _, t := range spec.Tables {
		lines, found := docgate.Section(body, t.Section)
		if !found {
			c.rep.Fail(check, t.Section, "%s 没有编号为 %s 的章节（期望存在）", spec.Doc, t.Section)
			continue
		}
		rows := docgate.TableRows(lines)
		if len(rows) == 0 {
			c.rep.Fail(check, t.Section, "%s §%s 没有表格行（期望 token 表）", spec.Doc, t.Section)
			continue
		}
		for _, row := range rows {
			names := identRe.FindAllStringSubmatch(row[0], -1)
			if len(names) == 0 {
				continue
			}
			var ids []string
			for _, n := range names {
				ids = append(ids, n[1])
			}
			switch t.Kind {
			case "reserved":
				for _, id := range ids {
					if _, exists := source[id]; exists {
						c.rep.Fail(check, id, "%s §%s 声明为预留 token，但 %s 已登记同名 token（期望未登记）",
							spec.Doc, t.Section, spec.Source)
					}
				}
			case "color", "scalar", "spacing":
				for _, id := range ids {
					declared[id] = true
				}
				c.checkTokenRow(check, spec, t, row, ids, source)
			default:
				c.rep.Fail(check, t.Section, "kind=%q 不支持（期望 color / scalar / spacing / reserved）", t.Kind)
			}
		}
	}

	var missing, extra []string
	for _, id := range docgate.SortedKeys(source) {
		if !declared[id] {
			missing = append(missing, id)
		}
	}
	for _, id := range docgate.SortedKeys(declared) {
		if _, ok := source[id]; !ok {
			extra = append(extra, id)
		}
	}
	if len(missing) > 0 {
		c.rep.Fail(check, "names-missing", "%s 未声明 %s 里的 token：%s（期望全部声明）", spec.Doc, spec.Source, strings.Join(missing, ", "))
	}
	if len(extra) > 0 {
		c.rep.Fail(check, "names-extra", "%s 声明了 %s 里没有的 token：%s（期望删除或补稿件）", spec.Doc, spec.Source, strings.Join(extra, ", "))
	}
	c.rep.Summary(check, "tokens", "%d 个 token 的名称与取值已对账", len(source))
}

func (c *checker) checkTokenRow(check string, spec tokensSpec, t tableSpec, row []string, ids []string, source map[string]any) {
	switch t.Kind {
	case "spacing":
		c.checkSpacingRow(check, spec, t, row, ids, source)
		return
	case "color":
		c.checkColorRow(check, spec, t, row, ids, source)
		return
	}
	for _, id := range ids {
		entry, ok := source[id].(map[string]any)
		if !ok {
			c.rep.Fail(check, id, "%s 里没有 token %s 的对象定义（期望 $type / $value）", spec.Source, id)
			continue
		}
		value, ok := entry["$value"]
		if !ok {
			c.rep.Fail(check, id, "%s 的 token %s 缺少 $value", spec.Source, id)
			continue
		}
		switch t.Kind {
		case "color":
			obj, ok := value.(map[string]any)
			if !ok || len(row) < 3 {
				c.rep.Fail(check, id, "%s §%s 的 %s 期望 light / dark 两列与对象取值", spec.Doc, t.Section, id)
				continue
			}
			for i, theme := range []string{"light", "dark"} {
				want, _ := obj[theme].(string)
				got := strings.TrimSpace(row[i+1])
				if !strings.EqualFold(got, want) {
					c.rep.Fail(check, id, "%s §%s 的 %s %s 写 %s，%s 为 %s（期望一致）",
						spec.Doc, t.Section, id, theme, got, spec.Source, want)
				}
			}
		case "scalar":
			want, ok := value.(string)
			if !ok || t.ValueColumn >= len(row) {
				c.rep.Fail(check, id, "%s §%s 的 %s 期望字符串取值与第 %d 列", spec.Doc, t.Section, id, t.ValueColumn)
				continue
			}
			if !strings.Contains(row[t.ValueColumn], want) {
				c.rep.Fail(check, id, "%s §%s 的 %s 取值列 %q 不含 %s 的 %q（期望包含）",
					spec.Doc, t.Section, id, row[t.ValueColumn], spec.Source, want)
			}
		}
	}
}

// checkColorRow 对账色彩行：每行可按位置声明多个 token（如红绿灯，单元格用「/」分隔），
// dark 列写「同左」表示与 light 相同；单元格里的反引号只是 Markdown 标注，比较前去掉。
func (c *checker) checkColorRow(check string, spec tokensSpec, t tableSpec, row []string, ids []string, source map[string]any) {
	lights, darks, errMsg := colorCells(row, len(ids))
	if errMsg != "" {
		c.rep.Fail(check, t.Section, "%s §%s %s（期望每个 token 与取值一一对应）", spec.Doc, t.Section, errMsg)
		return
	}
	for i, id := range ids {
		entry, ok := source[id].(map[string]any)
		if !ok {
			c.rep.Fail(check, id, "%s 里没有 token %s 的对象定义（期望 $type / $value）", spec.Source, id)
			continue
		}
		obj, ok := entry["$value"].(map[string]any)
		if !ok {
			c.rep.Fail(check, id, "%s 的 token %s 缺少 light / dark 对象取值", spec.Source, id)
			continue
		}
		for j, theme := range []string{"light", "dark"} {
			want, _ := obj[theme].(string)
			got := lights[i]
			if j == 1 {
				got = darks[i]
			}
			if !strings.EqualFold(got, want) {
				c.rep.Fail(check, id, "%s §%s 的 %s %s 写 %s，%s 为 %s（期望一致）",
					spec.Doc, t.Section, id, theme, got, spec.Source, want)
			}
		}
	}
}

// colorCells 从色彩行取 light / dark 两列取值；n 为该行声明的 token 数。
func colorCells(row []string, n int) (lights, darks []string, errMsg string) {
	if len(row) < 3 {
		return nil, nil, "期望 light / dark 两列"
	}
	if n == 1 {
		lights = []string{cleanCell(row[1])}
		if cleanCell(row[2]) == "同左" {
			return lights, lights, ""
		}
		return lights, []string{cleanCell(row[2])}, ""
	}
	lp := strings.Split(row[1], "/")
	if len(lp) != n {
		return nil, nil, fmt.Sprintf("light 列有 %d 项取值、声明 %d 个 token", len(lp), n)
	}
	lights = make([]string, n)
	for i := range lp {
		lights[i] = cleanCell(lp[i])
	}
	if cleanCell(row[2]) == "同左" {
		return lights, lights, ""
	}
	dp := strings.Split(row[2], "/")
	if len(dp) != n {
		return nil, nil, fmt.Sprintf("dark 列有 %d 项取值、声明 %d 个 token", len(dp), n)
	}
	darks = make([]string, n)
	for i := range dp {
		darks[i] = cleanCell(dp[i])
	}
	return lights, darks, ""
}

// cleanCell 去掉单元格首尾空白与 Markdown 行内代码反引号。
func cleanCell(s string) string {
	return strings.TrimSpace(strings.Trim(strings.TrimSpace(s), "`"))
}

// checkSpacingRow 按位置对账一行多 token 的间距档：names 与取值列用「/」分隔。
func (c *checker) checkSpacingRow(check string, spec tokensSpec, t tableSpec, row []string, ids []string, source map[string]any) {
	if t.ValueColumn >= len(row) {
		c.rep.Fail(check, t.Section, "%s §%s 缺少第 %d 列取值（期望存在）", spec.Doc, t.Section, t.ValueColumn)
		return
	}
	values := strings.Split(row[t.ValueColumn], "/")
	if len(values) != len(ids) {
		c.rep.Fail(check, t.Section, "%s §%s 一行声明 %d 个 token 但取值列有 %d 项（期望一一对应）",
			spec.Doc, t.Section, len(ids), len(values))
		return
	}
	for i, id := range ids {
		entry, ok := source[id].(map[string]any)
		if !ok {
			c.rep.Fail(check, id, "%s 里没有 token %s 的对象定义（期望 $type / $value）", spec.Source, id)
			continue
		}
		want, ok := entry["$value"].(string)
		if !ok {
			c.rep.Fail(check, id, "%s 的 token %s 缺少字符串 $value", spec.Source, id)
			continue
		}
		got := normalizePx(cleanCell(values[i]))
		if got != want {
			c.rep.Fail(check, id, "%s §%s 的 %s 写 %s，%s 为 %s（期望一致）",
				spec.Doc, t.Section, id, got, spec.Source, want)
		}
	}
}

// normalizePx 把「8」「8px」统一成「8px」。
func normalizePx(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || strings.HasSuffix(s, "px") {
		return s
	}
	if _, err := strconv.ParseFloat(s, 64); err == nil {
		return s + "px"
	}
	return s
}

func (c *checker) checkCommands() {
	const check = "commands"
	entry := c.f.Commands.Entry
	flags, err := c.entryFlags(entry)
	if err != nil {
		c.rep.Fail(check, entry, "读取入口失败：%v", err)
		return
	}
	lines := 0
	for _, d := range c.m.Docs {
		raw, err := c.raw(d.Path)
		if err != nil {
			c.rep.Fail(check, d.Path, "读取失败：%v", err)
			continue
		}
		for _, line := range shellLines(raw) {
			lines++
			for _, m := range pathTokenRe.FindAllStringSubmatch(line, -1) {
				tok := strings.TrimSuffix(m[1], "/")
				clean := strings.TrimSuffix(strings.TrimSuffix(tok, "..."), "/")
				if clean == "" || clean == "." {
					continue
				}
				st, err := os.Stat(filepath.Join(c.root, clean))
				if err != nil {
					c.rep.Fail(check, d.Path, "命令里的路径 %s 不存在（期望存在）", tok)
					continue
				}
				if st.IsDir() {
					continue
				}
				if strings.HasPrefix(clean, "./"+c.f.Commands.ScriptsDir+"/") {
					if st.Mode().Perm()&0o111 == 0 {
						c.rep.Fail(check, d.Path, "脚本 %s 不可执行（期望 chmod +x）", tok)
					}
				}
			}
			if strings.Contains(line, "go run ./"+entry) {
				for _, m := range flagTokenRe.FindAllStringSubmatch(line, -1) {
					if _, ok := flags[m[1]]; !ok {
						c.rep.Fail(check, d.Path, "命令使用未声明的 flag -%s（期望 %s 中已 flag.* 声明）", m[1], entry)
					}
				}
			}
		}
	}
	c.rep.Summary(check, "commands", "%d 行命令、%d 个入口 flag 已核对", lines, len(flags))
}

func (c *checker) entryFlags(entry string) (map[string]bool, error) {
	files, err := os.ReadDir(filepath.Join(c.root, entry))
	if err != nil {
		return nil, err
	}
	flags := map[string]bool{}
	for _, f := range files {
		if f.IsDir() || !strings.HasSuffix(f.Name(), ".go") || strings.HasSuffix(f.Name(), "_test.go") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(c.root, entry, f.Name()))
		if err != nil {
			return nil, err
		}
		for _, m := range flagDeclRe.FindAllStringSubmatch(string(b), -1) {
			flags[m[1]] = true
		}
	}
	return flags, nil
}

// shellLines 返回围栏语言为 shell / bash / sh / zsh 的代码块里的命令行。
func shellLines(raw string) []string {
	var out []string
	inFence := false
	var fence, info string
	for _, line := range strings.Split(raw, "\n") {
		trimmed := strings.TrimSpace(line)
		if m := shellFenceRe.FindStringSubmatch(trimmed); m != nil {
			if !inFence {
				inFence, fence, info = true, m[1][:3], m[2]
			} else if strings.HasPrefix(m[1], fence) {
				inFence, fence, info = false, "", ""
			}
			continue
		}
		if !inFence {
			continue
		}
		switch info {
		case "shell", "bash", "sh", "zsh":
			if trimmed != "" && !strings.HasPrefix(trimmed, "#") {
				out = append(out, line)
			}
		}
	}
	return out
}

type repoIndex struct {
	paths     map[string]bool
	basenames map[string]bool
	tests     map[string]bool
}

func buildIndex(root string) (*repoIndex, error) {
	idx := &repoIndex{paths: map[string]bool{}, basenames: map[string]bool{}, tests: map[string]bool{}}
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, rerr := filepath.Rel(root, p)
		if rerr != nil {
			return rerr
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if rel == ".git" || strings.HasPrefix(rel, ".git/") {
				return filepath.SkipDir
			}
			return nil
		}
		idx.paths[rel] = true
		idx.basenames[filepath.Base(rel)] = true
		if strings.HasSuffix(rel, "_test.go") {
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			for _, m := range testFuncRe.FindAllStringSubmatch(string(b), -1) {
				idx.tests[m[1]] = true
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return idx, nil
}

func (c *checker) checkEvidence() {
	const check = "evidence"
	idx, err := buildIndex(c.root)
	if err != nil {
		c.rep.Fail(check, ".", "建立仓库索引失败：%v", err)
		return
	}
	spec := c.f.Evidence
	rootRe := regexp.MustCompile("`((?:" + strings.Join(quoteAll(spec.Roots), "|") + `)/[A-Za-z0-9_./-]+(?::\d+)?)`)
	nameRe := regexp.MustCompile("`([A-Za-z0-9_][A-Za-z0-9_.-]*\\.(?:" + strings.Join(quoteAll(spec.Extensions), "|") + `)(?::\d+)?)`)

	ignorePath := map[string]string{}
	for _, ig := range spec.IgnorePaths {
		ignorePath[strings.TrimSuffix(ig.Path, "/")] = ig.Reason
	}
	ignoreName := map[string]string{}
	for _, ig := range spec.IgnoreNames {
		ignoreName[ig.Name] = ig.Reason
	}

	ignored := map[string]bool{}
	checked := 0
	for _, d := range c.m.Docs {
		body, err := c.body(d.Path)
		if err != nil {
			c.rep.Fail(check, d.Path, "读取失败：%v", err)
			continue
		}
		for _, m := range rootRe.FindAllStringSubmatch(body, -1) {
			tok := strings.TrimSuffix(stripLineRef(m[1]), "/")
			checked++
			if idx.paths[tok] {
				continue
			}
			if st, err := os.Stat(filepath.Join(c.root, tok)); err == nil && st.IsDir() {
				continue
			}
			if ignoredPath(tok, ignorePath) {
				ignored[tok] = true
				continue
			}
			c.rep.Fail(check, d.Path, "引用的路径 %s 不存在（期望存在，或在清单 ignorePaths 登记原因）", tok)
		}
		for _, m := range nameRe.FindAllStringSubmatch(body, -1) {
			name := stripLineRef(m[1])
			if strings.Contains(name, "/") {
				continue
			}
			checked++
			if idx.basenames[name] {
				continue
			}
			if _, ok := ignoreName[name]; ok {
				ignored[name] = true
				continue
			}
			c.rep.Fail(check, d.Path, "引用的文件 %s 在仓库里不存在（期望存在，或在清单 ignoreNames 登记原因）", name)
		}
		for _, m := range testNameRe.FindAllStringSubmatch(body, -1) {
			checked++
			if idx.tests[m[1]] {
				continue
			}
			c.rep.Fail(check, d.Path, "引用的测试 %s 在任何 *_test.go 里都不存在（期望存在，见 TEST.md §5.3）", m[1])
		}
	}
	c.rep.Summary(check, "evidence", "%d 条引用已核对，%d 条按清单声明忽略", checked, len(ignored))
}

func quoteAll(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		out = append(out, regexp.QuoteMeta(s))
	}
	return out
}

// ignoredPath 判断路径引用是否命中清单 ignorePaths：登记项自身或其下任意路径都忽略。
func ignoredPath(tok string, ig map[string]string) bool {
	if _, ok := ig[tok]; ok {
		return true
	}
	for p := range ig {
		if strings.HasPrefix(tok, p+"/") {
			return true
		}
	}
	return false
}

func (c *checker) checkUnimplemented() {
	const check = "unimplemented"
	for _, item := range c.f.Unimplemented {
		if st, err := os.Stat(filepath.Join(c.root, item.Dir)); err == nil && st.IsDir() {
			c.rep.Fail(check, item.ID, "%s 已存在但未实现对账规则：%s", item.Dir, item.Reason)
			continue
		}
		c.rep.NA(check, item.ID, "%s：%s", item.Dir, item.Reason)
	}
	if len(c.f.Unimplemented) == 0 {
		c.rep.NA(check, "none", "清单未声明未实现的 G2 项")
	}
}
