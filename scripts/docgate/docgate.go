// Package docgate 是文档门禁（G1 结构 / G2 事实对账）的共用底座：清单加载、结果三态、
// Markdown 解析与 JSON 指针。检查规则本身留在 scripts/doccheck 与 scripts/docfact。
package docgate

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// 结果三态：必需依赖缺失记「失败」，可选来源缺失记「不适用」，不静默忽略。
const (
	StatusPass = "通过"
	StatusFail = "失败"
	StatusNA   = "不适用"
)

type Manifest struct {
	Version         int             `json:"version"`
	Entry           string          `json:"entry"`
	EntryMapHeading string          `json:"entryMapHeading"`
	EntryCopies     []string        `json:"entryCopies"`
	KnownCopyNames  []string        `json:"knownCopyNames"`
	ModuleRoots     []string        `json:"moduleRoots"`
	ScanDirs        []string        `json:"scanDirs"`
	SkillRoots      []string        `json:"skillRoots"`
	Docs            []DocSpec       `json:"docs"`
	Counts          []CountSpec     `json:"counts"`
	IDSets          []IDSetSpec     `json:"idSets"`
	Facts           json.RawMessage `json:"facts"`
}

type DocSpec struct {
	Path             string   `json:"path"`
	RequiredHeadings []string `json:"requiredHeadings"`
}

type CountSpec struct {
	ID     string     `json:"id"`
	Source SourceSpec `json:"source"`
	Claims []Claim    `json:"claims"`
}

type Claim struct {
	Doc   string `json:"doc"`
	Regex string `json:"regex"`
}

type IDSetSpec struct {
	ID     string     `json:"id"`
	Doc    string     `json:"doc"`
	Regex  string     `json:"regex"`
	Source SourceSpec `json:"source"`
}

// SourceSpec 描述一个事实来源。dirs / json / manifestDocs 三选一。
type SourceSpec struct {
	Dirs         string    `json:"dirs"`
	JSON         string    `json:"json"`
	Pointer      string    `json:"pointer"`
	Count        string    `json:"count"`
	Where        []Matcher `json:"where"`
	Field        string    `json:"field"`
	ManifestDocs bool      `json:"manifestDocs"`
	Optional     bool      `json:"optional"`
}

// Matcher 是 counts 的筛选条件：字段间 AND，where 数组内 OR。
type Matcher struct {
	Type       string `json:"$type"`
	NamePrefix string `json:"namePrefix"`
}

// Load 读取并严格解析清单（未知字段即失败）；manifestRel 可以是绝对路径。
func Load(root, manifestRel string) (*Manifest, error) {
	path := manifestRel
	if !filepath.IsAbs(path) {
		path = filepath.Join(root, manifestRel)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取清单 %s: %w", manifestRel, err)
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	var m Manifest
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("解析清单 %s: %w", manifestRel, err)
	}
	if err := m.Validate(); err != nil {
		return nil, fmt.Errorf("清单 %s: %w", manifestRel, err)
	}
	return &m, nil
}

func (m *Manifest) Validate() error {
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

func (m *Manifest) DocPaths() []string {
	out := make([]string, 0, len(m.Docs))
	for _, d := range m.Docs {
		out = append(out, d.Path)
	}
	return out
}

func (m *Manifest) HasDoc(p string) bool {
	for _, d := range m.Docs {
		if d.Path == p {
			return true
		}
	}
	return false
}

// Result 是一条检查结果；Detail 必须带文件路径与期望值。
type Result struct {
	Check  string
	ID     string
	Status string
	Detail string
}

// Reporter 累积结果，并保证有失败的检查项不再输出汇总通过行。
type Reporter struct {
	Results []Result
	failed  map[string]bool
}

func NewReporter() *Reporter { return &Reporter{failed: map[string]bool{}} }

func (r *Reporter) Add(check, id, status, detail string) {
	r.Results = append(r.Results, Result{Check: check, ID: id, Status: status, Detail: detail})
}

func (r *Reporter) Fail(check, id, format string, args ...any) {
	r.failed[check] = true
	r.Add(check, id, StatusFail, fmt.Sprintf(format, args...))
}

func (r *Reporter) NA(check, id, format string, args ...any) {
	r.Add(check, id, StatusNA, fmt.Sprintf(format, args...))
}

func (r *Reporter) Summary(check, id, format string, args ...any) {
	if r.failed[check] {
		return
	}
	r.Add(check, id, StatusPass, fmt.Sprintf(format, args...))
}

func (r *Reporter) Failed(check string) bool { return r.failed[check] }

// Print 输出全部结果与汇总行，返回失败条数。
func (r *Reporter) Print(w io.Writer, title string) int {
	fails, pass, na := 0, 0, 0
	for _, res := range r.Results {
		fmt.Fprintf(w, "[%s] %-12s %s", res.Status, res.Check, res.ID)
		if res.Detail != "" {
			fmt.Fprintf(w, "：%s", strings.ReplaceAll(res.Detail, "\n", "\n    "))
		}
		fmt.Fprintln(w)
		switch res.Status {
		case StatusFail:
			fails++
		case StatusNA:
			na++
		default:
			pass++
		}
	}
	fmt.Fprintf(w, "%s：通过 %d / 失败 %d / 不适用 %d\n", title, pass, fails, na)
	return fails
}

var (
	headingRe    = regexp.MustCompile(`^(#{1,6})\s+(.*)$`)
	headingNumRe = regexp.MustCompile(`^(\d+(?:\.\d+)*)\.?\s`)
)

// StripFences 去掉围栏代码块，避免把示例文本里的链接、路径与 § 当成声明。
func StripFences(s string) string {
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

// Headings 返回全部标题文本（去掉 # 前缀）。
func Headings(body string) []string {
	var out []string
	for _, line := range strings.Split(body, "\n") {
		if m := headingRe.FindStringSubmatch(line); m != nil {
			out = append(out, strings.TrimSpace(m[2]))
		}
	}
	return out
}

// HasSection 判断 body 是否含编号为 num 的标题（如 "4.3"）。
func HasSection(body, num string) bool {
	for _, h := range Headings(body) {
		if m := headingNumRe.FindStringSubmatch(h); m != nil && m[1] == num {
			return true
		}
	}
	return false
}

// Section 返回编号为 num 的章节正文行（到同级或更高级标题为止）。
func Section(body, num string) ([]string, bool) {
	lines := strings.Split(body, "\n")
	start, level := -1, 0
	for i, line := range lines {
		m := headingRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		if hm := headingNumRe.FindStringSubmatch(strings.TrimSpace(m[2])); hm != nil && hm[1] == num {
			start, level = i, len(m[1])
			break
		}
	}
	if start < 0 {
		return nil, false
	}
	var out []string
	for _, line := range lines[start+1:] {
		if m := headingRe.FindStringSubmatch(line); m != nil && len(m[1]) <= level {
			break
		}
		out = append(out, line)
	}
	return out, true
}

var sepCellRe = regexp.MustCompile(`^:?-+:?$`)

// TableRows 解析 Markdown 表格行（跳过表头与分隔行），返回去空白的单元格。
func TableRows(lines []string) [][]string {
	var rows [][]string
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "|") || !strings.HasSuffix(trimmed, "|") {
			continue
		}
		cells := strings.Split(strings.TrimSuffix(strings.TrimPrefix(trimmed, "|"), "|"), "|")
		allSep := true
		for i := range cells {
			cells[i] = strings.TrimSpace(cells[i])
			if !sepCellRe.MatchString(cells[i]) {
				allSep = false
			}
		}
		if allSep {
			continue
		}
		rows = append(rows, cells)
	}
	if len(rows) > 0 {
		rows = rows[1:] // 首行是表头
	}
	return rows
}

// JSONPointer 在已解析的 JSON 文档里按简化指针（如 "/tokens"、"/pages/0"）取值。
func JSONPointer(doc any, pointer string) (any, error) {
	node := doc
	for _, seg := range strings.Split(strings.TrimPrefix(pointer, "/"), "/") {
		if seg == "" {
			continue
		}
		switch cur := node.(type) {
		case map[string]any:
			next, ok := cur[seg]
			if !ok {
				return nil, fmt.Errorf("缺少键 %s（pointer=%s）", seg, pointer)
			}
			node = next
		case []any:
			idx, err := strconv.Atoi(seg)
			if err != nil || idx < 0 || idx >= len(cur) {
				return nil, fmt.Errorf("数组下标 %s 非法（pointer=%s）", seg, pointer)
			}
			node = cur[idx]
		default:
			return nil, fmt.Errorf("指针 %s 在标量处继续下钻", pointer)
		}
	}
	return node, nil
}

// ReadJSON 读取并解析 JSON 文件。
func ReadJSON(path string) (any, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var doc any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("解析 %s: %w", path, err)
	}
	return doc, nil
}

// SortedKeys 返回 map 的键（字节序，locale 无关）。
func SortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
