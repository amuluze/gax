// Command doccheck verifies the structural and code-coupled consistency of
// gax's documentation system as defined in DOCUMENT.md: managed doc presence,
// links, cross-file section references, version sync (including cross-doc
// headers and diagram SVGs), design-draft counts, ID coverage and references,
// stale placeholders, navigation tables, unique section numbers, balanced code
// fences, referenced repository paths, package inventory, dependency pins, and
// gate registration, absence of process artifacts, README entry budget,
// stale-phrase regression, Markdown table integrity, Go code-block syntax and
// path headers, and unregistered/unreferenced files. It does not judge
// semantic correctness. The same checks run as a Go test via
// go test ./scripts/doccheck (and therefore go test ./...).
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

var (
	managedDocs = []string{
		"AGENTS.md",
		"README.md",
		"DOCUMENT.md",
		"DESIGN.md",
		".docs/design/desktop.md",
		".docs/architecture.md",
		".docs/go-kernel.md",
		".docs/architecture-diagrams.md",
		".docs/batches.md",
		".docs/acceptance-matrix.md",
	}
	// versionKey is the token DOCUMENT.md uses in its version matrix.
	versionKey = map[string]string{
		".docs/architecture.md":          "architecture",
		".docs/go-kernel.md":             "go-kernel",
		".docs/architecture-diagrams.md": "architecture-diagrams",
		".docs/batches.md":               "batches",
		"DESIGN.md":                      "DESIGN",
		".docs/design/desktop.md":        "desktop",
		"DOCUMENT.md":                    "DOCUMENT",
	}
	mainDocs = []string{
		".docs/architecture.md",
		".docs/go-kernel.md",
		".docs/architecture-diagrams.md",
		".docs/batches.md",
		"DESIGN.md",
		".docs/design/desktop.md",
	}
)

var (
	reTitleVersion = regexp.MustCompile(`v(\d+\.\d+(?:\.\d+)?)`)
	reLink         = regexp.MustCompile(`\[[^\]]*\]\(([^)]+)\)`)
	reLinkSection  = regexp.MustCompile(`\[[^\]]*§\s*(\d+(?:\.\d+)*)[^\]]*\]\(([^)]+)\)`)
	reHeading      = regexp.MustCompile(`(?m)^#{2,4}\s+(\d+(?:\.\d+)+|\d+\.)(?:\s|$)`)
	reSection      = regexp.MustCompile(`§\s*(\d+(?:\.\d+)*)`)
	reAttachedQual = regexp.MustCompile("(?:`?)(\\.docs/design/desktop\\.md|design/desktop\\.md|desktop\\.md|DESIGN\\.md|architecture-diagrams\\.md|architecture\\.md|go-kernel\\.md|batches\\.md|DOCUMENT\\.md|README\\.md|图索引|架构图索引|架构图|架构设计|架构|Go 内核设计|内核|实现批次|批次|本规范|本文件|本文)(?:`?)(?:\\s*v\\d+(?:\\.\\d+)+)?\\s*$")
	reLinkedQual   = regexp.MustCompile(`\[[^\]]*\]\(([^)]+)\)\s*$`)
	reKRow         = regexp.MustCompile(`(?m)^\| *(K\d{2})\b`)
	reGRow         = regexp.MustCompile(`(?m)^\| *(G\d{2})\b`)
	reSRow         = regexp.MustCompile(`(?m)^\| *(S\d+[ab]?)\b`)
	reTCRow        = regexp.MustCompile(`(?m)^\| *(TC-\d{2})\b`)
	reMatrixRow    = regexp.MustCompile(`(?m)^\| *(K\d{2}|S\d{1,2}[ab]?) *\| *([^|]+?) *\| *([^|]*) *\|`)
	reMatrixSum    = regexp.MustCompile(`通过 (\d+) / 部分 (\d+) / 未执行 (\d+) / 不可验证 (\d+) / 未登记 (\d+)`)
	reMatrixCode   = regexp.MustCompile(`K[0-9]{2}|S[0-9]{1,2}[ab]?`)
	rePlaceholder  = regexp.MustCompile(`\b(TODO|FIXME)\b`)
	reInlineCode   = regexp.MustCompile("`[^`]*`")
	reBacktick     = regexp.MustCompile("`([^`\n]+)`")
	reDate         = regexp.MustCompile(`20\d{2}-\d{2}-\d{2}`)
	reKRef         = regexp.MustCompile(`\bK\d{2}\b`)
	reGRef         = regexp.MustCompile(`\bG\d{2}\b`)
	reSRef         = regexp.MustCompile(`\bS\d{1,2}[ab]?\b`)
	reTCRef        = regexp.MustCompile(`\bTC-\d{2}\b`)
	reNavHeading   = regexp.MustCompile(`(?m)^##\s+(?:0\.\s*)?阅读导航\s*$`)
	reAnyHeading   = regexp.MustCompile(`(?m)^#{1,6}\s+(.+?)\s*$`)
	reGoCmd        = regexp.MustCompile(`\bgo\s+(?:test|build|vet|list|run)\b`)
	reGoPathArg    = regexp.MustCompile(`(?:^|\s)(\./[A-Za-z0-9_./-]+)`)
	reCatalogClaim = regexp.MustCompile("(\\d+)\\s*方法\\s*`model\\.Catalog`")
	reIconClaim    = regexp.MustCompile(`当前词表 (\d+) 个[^：]*：([^。；\n]+)`)
	reGoDirective  = regexp.MustCompile(`(?m)^go\s+(\d+\.\d+)`)
	reFenceGo      = regexp.MustCompile("(?s)```go\\n(.*?)```")
	reTestFunc     = regexp.MustCompile(`(?m)^func\s+(Test[A-Za-z0-9_]*)\s*\(`)
	reTestIdent    = regexp.MustCompile(`\b(Test[A-Za-z0-9_]*)\b`)
	reSourceSymbol = regexp.MustCompile(`(?m)^(?:func\s+(?:\([^)]*\)\s*)?|type\s+)([A-Za-z_][A-Za-z0-9_]*)`)
	reTableSep     = regexp.MustCompile(`^\s*\|[\s:|-]+\|\s*$`)
	reReplace      = regexp.MustCompile(`(?m)^\s*replace\s`)
)

var qualifierOwner = map[string]string{
	"DESIGN.md":                "DESIGN.md",
	"desktop.md":               ".docs/design/desktop.md",
	"design/desktop.md":        ".docs/design/desktop.md",
	".docs/design/desktop.md":  ".docs/design/desktop.md",
	"architecture.md":          ".docs/architecture.md",
	"architecture-diagrams.md": ".docs/architecture-diagrams.md",
	"go-kernel.md":             ".docs/go-kernel.md",
	"batches.md":               ".docs/batches.md",
	"DOCUMENT.md":              "DOCUMENT.md",
	"README.md":                "README.md",
	"架构":                       ".docs/architecture.md",
	"架构设计":                     ".docs/architecture.md",
	"架构图":                      ".docs/architecture-diagrams.md",
	"架构图索引":                    ".docs/architecture-diagrams.md",
	"图索引":                      ".docs/architecture-diagrams.md",
	"内核":                       ".docs/go-kernel.md",
	"Go 内核设计":                  ".docs/go-kernel.md",
	"批次":                       ".docs/batches.md",
	"实现批次":                     ".docs/batches.md",
	"本文件":                      "",
	"本规范":                      "",
	"本文":                       "",
}

// stalePhrases are obsolete status statements cleaned during doc audits; they
// must not reappear in managed documents.
var stalePhrases = []string{
	"当前开放 1B 内存切片",
	"MCP、Headless CLI 和桌面窗口分别在后续批次接入",
	"本仓库已生成并启动",
}

type checker struct {
	root     string
	docs     map[string]string
	sections map[string]map[string]bool
	ids      map[string]map[string]bool
	slugs    map[string]map[string]bool
	dups     []string
	unclosed []string
	failures []string
	checks   int
}

func main() {
	root, err := findRoot()
	if err != nil {
		fmt.Fprintln(os.Stderr, "doccheck:", err)
		os.Exit(1)
	}
	c := newChecker(root)
	c.run()
	for _, f := range c.failures {
		fmt.Println("FAIL", f)
	}
	if len(c.failures) > 0 {
		fmt.Printf("doccheck: %d checks, %d failures\n", c.checks, len(c.failures))
		os.Exit(1)
	}
	fmt.Printf("doccheck: ok (%d checks)\n", c.checks)
}

func newChecker(root string) *checker {
	return &checker{
		root:     root,
		docs:     make(map[string]string, len(managedDocs)),
		sections: make(map[string]map[string]bool, len(managedDocs)),
		ids:      make(map[string]map[string]bool),
		slugs:    make(map[string]map[string]bool),
	}
}

func findRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for range 8 {
		if _, err := os.Stat(filepath.Join(dir, "DOCUMENT.md")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", errors.New("DOCUMENT.md not found from working directory upwards")
}

func (c *checker) fail(format string, args ...any) {
	c.failures = append(c.failures, fmt.Sprintf(format, args...))
}

func (c *checker) check(ok bool, format string, args ...any) {
	c.checks++
	if !ok {
		c.fail(format, args...)
	}
}

func (c *checker) doc(path string) string { return c.docs[path] }

func (c *checker) run() {
	c.loadDocs()
	c.checkPresence()
	c.checkDesignSplit()
	c.checkIndexCoverage()
	c.checkLinks()
	c.checkSectionRefs()
	c.checkVersions()
	c.checkDraftCounts()
	c.checkIDCoverage()
	c.checkIDReferences()
	c.checkPlaceholders()
	c.checkReferencedPaths()
	c.checkPackageInventory()
	c.checkDependencyPins()
	c.checkHeaderDates()
	c.checkGateRegistration()
	c.checkStalePhrases()
	c.checkProcessArtifacts()
	c.checkGoBlocks()
	c.checkGoBlockMembers()
	c.checkReferencedTests()
	c.checkAcceptanceMatrix()
	c.checkTables()
	c.checkOrphanFiles()
	c.checkStructure()
	c.checkSVGVersions()
	c.checkCrossDocVersions()
	c.checkDocCommands()
	c.checkCodeFactClaims()
}

func (c *checker) loadDocs() {
	for _, path := range managedDocs {
		data, err := os.ReadFile(filepath.Join(c.root, path))
		if err != nil {
			continue
		}
		c.docs[path] = string(data)
		secs := map[string]bool{}
		inFence := false
		lineNo := 0
		for _, line := range strings.Split(string(data), "\n") {
			lineNo++
			if strings.HasPrefix(strings.TrimSpace(line), "```") {
				inFence = !inFence
				continue
			}
			if inFence {
				continue
			}
			if m := reHeading.FindStringSubmatch(line); m != nil {
				num := strings.TrimSuffix(m[1], ".")
				if secs[num] {
					c.dups = append(c.dups, fmt.Sprintf("%s:%d: duplicate section §%s", path, lineNo, num))
				}
				secs[num] = true
			}
		}
		if inFence {
			c.unclosed = append(c.unclosed, path)
		}
		c.sections[path] = secs
		slugs := map[string]bool{}
		inFence = false
		for _, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "```") {
				inFence = !inFence
				continue
			}
			if inFence {
				continue
			}
			if m := reAnyHeading.FindStringSubmatch(line); m != nil {
				base := slugify(m[1])
				slug := base
				for n := 1; slugs[slug]; n++ {
					slug = fmt.Sprintf("%s-%d", base, n)
				}
				slugs[slug] = true
			}
		}
		c.slugs[path] = slugs
	}
}

func (c *checker) checkPresence() {
	for _, path := range managedDocs {
		_, err := os.Stat(filepath.Join(c.root, path))
		c.check(err == nil, "managed doc missing: %s", path)
	}
}

// The design spec is split into a root summary and a product-surface module.
// The root must stay within the lazy-load cap; both files share a version.
func (c *checker) checkDesignSplit() {
	rootDoc, okRoot := c.docs["DESIGN.md"]
	modDoc, okMod := c.docs[".docs/design/desktop.md"]
	c.check(okRoot && okMod, "design split files missing")
	if !okRoot || !okMod {
		return
	}
	lines := strings.Count(rootDoc, "\n")
	c.check(lines <= 300, "DESIGN.md root exceeds 300 lines (%d)", lines)
	c.check(len(rootDoc) <= 16*1024, "DESIGN.md root exceeds 16 KiB (%d bytes)", len(rootDoc))
	c.check(strings.Contains(rootDoc, "design/desktop.md"), "DESIGN.md root does not link the product-surface module")
	c.check(strings.Contains(modDoc, "../../DESIGN.md"), "desktop.md does not link the root DESIGN.md")
	c.check(strings.Contains(rootDoc, "v1.15") && strings.Contains(modDoc, "v1.15"), "design files not on v1.15 baseline")
}

func (c *checker) checkIndexCoverage() {
	readme := c.doc("README.md")
	document := c.doc("DOCUMENT.md")
	for _, path := range mainDocs {
		c.check(hasLinkTo(readme, path), "README.md doc index missing link to %s", path)
		c.check(hasLinkTo(document, path), "DOCUMENT.md carrier table missing link to %s", path)
	}
	c.check(hasLinkTo(readme, "DOCUMENT.md"), "README.md doc index missing link to DOCUMENT.md")
}

func hasLinkTo(text, target string) bool {
	want := filepath.ToSlash(filepath.Clean(target))
	for _, m := range reLink.FindAllStringSubmatch(text, -1) {
		href := m[1]
		if strings.HasPrefix(href, "http") || strings.HasPrefix(href, "mailto:") || strings.HasPrefix(href, "#") {
			continue
		}
		if i := strings.IndexByte(href, '#'); i >= 0 {
			href = href[:i]
		}
		if filepath.ToSlash(filepath.Clean(href)) == want {
			return true
		}
	}
	return false
}

func (c *checker) checkLinks() {
	for _, path := range managedDocs {
		text, ok := c.docs[path]
		if !ok {
			continue
		}
		c.checks++
		for _, m := range reLink.FindAllStringSubmatch(text, -1) {
			raw := strings.TrimSpace(m[1])
			if raw == "" || strings.HasPrefix(raw, "http://") || strings.HasPrefix(raw, "https://") ||
				strings.HasPrefix(raw, "mailto:") {
				continue
			}
			href, frag := raw, ""
			if i := strings.IndexByte(raw, '#'); i >= 0 {
				href, frag = raw[:i], raw[i+1:]
			}
			if href == "" {
				if frag != "" {
					c.checks++
					if !c.hasAnchor(path, frag) {
						c.fail("%s: broken anchor link %q", path, raw)
					}
				}
				continue
			}
			target := filepath.Join(c.root, filepath.Dir(path), filepath.FromSlash(href))
			if _, err := os.Stat(target); err != nil {
				c.fail("%s: broken link %q", path, m[1])
				continue
			}
			if frag != "" {
				rel := filepath.ToSlash(filepath.Clean(filepath.Join(filepath.Dir(path), filepath.FromSlash(href))))
				if _, isDoc := c.slugs[rel]; isDoc {
					c.checks++
					if !c.hasAnchor(rel, frag) {
						c.fail("%s: broken anchor link %q (no heading slug %q in %s)", path, raw, frag, rel)
					}
				}
			}
		}
	}
}

func (c *checker) hasAnchor(doc, frag string) bool {
	if c.slugs[doc][frag] {
		return true
	}
	return c.slugs[doc][strings.ToLower(frag)]
}

// slugify approximates GitHub heading anchors: lowercase, keep letters, digits,
// hyphens, underscores and spaces, then join whitespace with hyphens.
func slugify(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_' || unicode.IsSpace(r) {
			b.WriteRune(r)
		}
	}
	return strings.Join(strings.Fields(b.String()), "-")
}

// checkSectionRefs verifies every § reference resolves in the intended file:
// markdown links [§x](file), qualifier-attached refs (DESIGN.md §x, 架构 §x),
// and bare §x refs resolved against the current file.
func (c *checker) checkSectionRefs() {
	for _, path := range managedDocs {
		text, ok := c.docs[path]
		if !ok {
			continue
		}
		// Markdown links that carry a section in link text.
		for _, m := range reLinkSection.FindAllStringSubmatch(text, -1) {
			sec, href := m[1], strings.TrimSpace(m[2])
			if strings.HasPrefix(href, "http") {
				continue
			}
			if i := strings.IndexByte(href, '#'); i >= 0 {
				href = href[:i]
			}
			target := filepath.ToSlash(filepath.Clean(filepath.Join(filepath.Dir(path), filepath.FromSlash(href))))
			c.checks++
			if !c.sections[target][sec] {
				c.fail("%s: link §%s target %s has no such section", path, sec, target)
			}
		}
		inFence := false
		for ln, line := range strings.Split(text, "\n") {
			trim := strings.TrimSpace(line)
			if strings.HasPrefix(trim, "```") {
				inFence = !inFence
				continue
			}
			if inFence {
				continue
			}
			// Skip markdown section links already validated above.
			lineNoLinks := reLinkSection.ReplaceAllString(line, "")
			owner := path
			prevEnd := 0
			for _, m := range reSection.FindAllStringSubmatchIndex(lineNoLinks, -1) {
				sec := lineNoLinks[m[2]:m[3]]
				if strings.ContainsAny(lineNoLinks[prevEnd:m[0]], "|。") {
					owner = path
				}
				if o, ok := c.attachedOwner(path, lineNoLinks[:m[0]]); ok {
					owner = o
				}
				prevEnd = m[1]
				if _, known := c.sections[owner]; !known {
					continue
				}
				c.checks++
				if !c.sections[owner][sec] {
					c.fail("%s:%d: §%s not found in %s", path, ln+1, sec, owner)
				}
			}
		}
	}
}

// attachedOwner reports whether the text immediately before a § token names
// the owning file (DESIGN.md §x, desktop.md §x, 架构 §x) or is a markdown
// link ending at that point. Bare § refs stay in the current file.
func (c *checker) attachedOwner(path, prefix string) (string, bool) {
	if m := reLinkedQual.FindStringSubmatch(prefix); m != nil {
		href := strings.TrimSpace(m[1])
		if strings.HasPrefix(href, "http") {
			return "", false
		}
		if i := strings.IndexByte(href, '#'); i >= 0 {
			href = href[:i]
		}
		target := filepath.ToSlash(filepath.Clean(filepath.Join(filepath.Dir(path), filepath.FromSlash(href))))
		if _, known := c.sections[target]; known {
			return target, true
		}
		return "", false
	}
	if m := reAttachedQual.FindStringSubmatch(prefix); m != nil {
		raw := strings.Trim(m[1], "`")
		owner, ok := qualifierOwner[raw]
		if !ok {
			return "", false
		}
		if owner == "" {
			owner = path
		}
		return owner, true
	}
	return "", false
}

func titleVersion(text string) string {
	first := text
	if i := strings.IndexByte(text, '\n'); i >= 0 {
		first = text[:i]
	}
	m := reTitleVersion.FindStringSubmatch(first)
	if m == nil {
		return ""
	}
	return m[1]
}

func (c *checker) checkVersions() {
	versions := map[string]string{}
	for _, path := range mainDocs {
		text, ok := c.docs[path]
		c.check(ok, "main doc missing: %s", path)
		if !ok {
			continue
		}
		v := titleVersion(text)
		c.check(v != "", "%s: title missing version", path)
		versions[path] = v
	}
	document := c.doc("DOCUMENT.md")
	readme := c.doc("README.md")
	for _, path := range mainDocs {
		v := versions[path]
		if v == "" {
			continue
		}
		key := versionKey[path]
		c.check(strings.Contains(document, key+" v"+v), "DOCUMENT.md version matrix missing %s v%s", key, v)
		c.check(strings.Contains(readme, "v"+v), "README.md missing version v%s for %s", v, path)
	}
	c.check(versions["DESIGN.md"] == versions[".docs/design/desktop.md"],
		"DESIGN.md v%s and desktop.md v%s must share one version",
		versions["DESIGN.md"], versions[".docs/design/desktop.md"])
	// DESIGN root carries the downstream version row; keep it in sync.
	design := c.doc("DESIGN.md")
	for _, path := range []string{".docs/architecture.md", ".docs/go-kernel.md", ".docs/batches.md", ".docs/design/desktop.md"} {
		if v := versions[path]; v != "" {
			c.check(strings.Contains(design, "v"+v), "DESIGN.md missing version v%s for %s", v, path)
		}
	}
	mod := c.doc(".docs/design/desktop.md")
	for _, path := range []string{".docs/architecture.md", ".docs/go-kernel.md"} {
		if v := versions[path]; v != "" {
			c.check(strings.Contains(mod, "v"+v), "desktop.md missing version v%s for %s", v, path)
		}
	}
	c.check(titleVersion(document) != "", "DOCUMENT.md title missing version")
	docV := titleVersion(document)
	c.check(docV != "" && strings.Contains(readme, "文档系统规范 v"+docV), "README.md doc index missing DOCUMENT.md v%s", docV)
}

func (c *checker) checkDraftCounts() {
	data, err := os.ReadFile(filepath.Join(c.root, ".pen/gax.ax"))
	c.check(err == nil, ".pen/gax.ax unreadable: %v", err)
	if err != nil {
		return
	}
	var ax struct {
		Pages   []json.RawMessage          `json:"pages"`
		Tokens  map[string]json.RawMessage `json:"tokens"`
		Symbols map[string]json.RawMessage `json:"symbols"`
	}
	c.check(json.Unmarshal(data, &ax) == nil, ".pen/gax.ax is not valid ax JSON")
	mod := c.doc(".docs/design/desktop.md")
	c.check(strings.Contains(mod, fmt.Sprintf("（%d 项", len(ax.Tokens))), "desktop.md token count claim does not match draft (%d)", len(ax.Tokens))
	c.check(strings.Contains(mod, fmt.Sprintf("%d 页", len(ax.Pages))), "desktop.md page count claim does not match draft (%d)", len(ax.Pages))
	c.check(strings.Contains(mod, fmt.Sprintf("%d 个 symbol", len(ax.Symbols))), "desktop.md symbol count claim does not match draft (%d)", len(ax.Symbols))
	document := c.doc("DOCUMENT.md")
	c.check(strings.Contains(document, fmt.Sprintf("%d 页 / %d symbol", len(ax.Pages), len(ax.Symbols))),
		"DOCUMENT.md draft count claim does not match draft (%d pages / %d symbols)", len(ax.Pages), len(ax.Symbols))
}

func (c *checker) checkIDCoverage() {
	kernel := c.doc(".docs/go-kernel.md")
	wantK := seq("K", 1, 63)
	wantG := seq("G", 1, 99)
	c.checkExactIDs("go-kernel.md", kernel, reKRow, wantK, len(wantK))
	c.checkExactIDs("go-kernel.md", kernel, reGRow, wantG, len(wantG))

	arch := c.doc(".docs/architecture.md")
	wantS := []string{"S1", "S2", "S3", "S4", "S5a", "S5b", "S6", "S7", "S8", "S9", "S10", "S11", "S12"}
	c.checkExactIDs("architecture.md", arch, reSRow, wantS, len(wantS))

	mod := c.doc(".docs/design/desktop.md")
	seen := map[int]bool{}
	for _, m := range reTCRow.FindAllStringSubmatch(mod, -1) {
		n, err := strconv.Atoi(strings.TrimPrefix(m[1], "TC-"))
		if err != nil {
			continue
		}
		c.check(!seen[n], "desktop.md duplicate %s row", m[1])
		seen[n] = true
	}
	c.checks++
	max := 0
	for n := range seen {
		if n > max {
			max = n
		}
	}
	if max == 0 {
		c.fail("desktop.md has no TC-xx gap rows")
	}
	tcSet := map[string]bool{}
	for n := 1; n <= max; n++ {
		c.check(seen[n], "desktop.md missing TC-%02d row", n)
		if seen[n] {
			tcSet[fmt.Sprintf("TC-%02d", n)] = true
		}
	}
	c.ids["K"] = toSet(wantK)
	c.ids["G"] = toSet(wantG)
	c.ids["S"] = toSet(wantS)
	c.ids["TC"] = tcSet
}

func (c *checker) checkExactIDs(label, text string, re *regexp.Regexp, want []string, wantCount int) {
	seen := map[string]bool{}
	for _, m := range re.FindAllStringSubmatch(text, -1) {
		id := m[1]
		c.check(!seen[id], "%s duplicate %s row", label, id)
		seen[id] = true
	}
	c.checks++
	if len(seen) != wantCount {
		c.fail("%s has %d distinct rows, want %d", label, len(seen), wantCount)
	}
	for _, id := range want {
		c.checks++
		if !seen[id] {
			c.fail("%s missing %s row", label, id)
		}
	}
	// Report unexpected rows once.
	var extra []string
	for id := range seen {
		if !contains(want, id) {
			extra = append(extra, id)
		}
	}
	if len(extra) > 0 {
		sort.Strings(extra)
		c.fail("%s unexpected rows: %s", label, strings.Join(extra, ", "))
	}
}

func (c *checker) checkPlaceholders() {
	for _, path := range managedDocs {
		text, ok := c.docs[path]
		if !ok {
			continue
		}
		for ln, line := range strings.Split(text, "\n") {
			plain := reInlineCode.ReplaceAllString(line, "")
			if rePlaceholder.MatchString(plain) {
				c.fail("%s:%d: placeholder marker found", path, ln+1)
			}
		}
	}
}

// checkIDReferences ensures every K/G/S/TC mention in managed docs resolves to
// a defined row. Ranges such as "K01–K63" list valid endpoints only.
func (c *checker) checkIDReferences() {
	for _, path := range managedDocs {
		text, ok := c.docs[path]
		if !ok {
			continue
		}
		for _, m := range reKRef.FindAllString(text, -1) {
			c.checks++
			if !c.ids["K"][m] {
				c.fail("%s references undefined kernel item %s", path, m)
			}
		}
		for _, m := range reGRef.FindAllString(text, -1) {
			c.checks++
			if !c.ids["G"][m] {
				c.fail("%s references undefined gap %s", path, m)
			}
		}
		for _, m := range reSRef.FindAllString(text, -1) {
			c.checks++
			if !c.ids["S"][m] {
				c.fail("%s references undefined scenario %s", path, m)
			}
		}
		for _, m := range reTCRef.FindAllString(text, -1) {
			c.checks++
			if !c.ids["TC"][m] {
				c.fail("%s references undefined design gap %s", path, m)
			}
		}
	}
}

// externalDocPaths are repository-looking paths in the docs that deliberately
// do not exist in this repository: Kite upstream sources referenced by the
// architecture/batches docs.
var externalDocPaths = map[string]bool{
	"cmd/kite/vet.go":        true,
	"internal/macos/view.go": true,
}

// checkReferencedPaths verifies backticked repository paths (cmd/, internal/,
// sdk/, scripts/, .docs/, .pen/ with a file extension) exist. Runtime paths
// (.gax/, docs/ workspace candidates) and package.symbol expressions are not
// repository files and are skipped.
func (c *checker) checkReferencedPaths() {
	exts := []string{".go", ".md", ".json", ".jsonl", ".yml", ".yaml", ".ax", ".svg", ".sh", ".txt"}
	prefixes := []string{"cmd/", "internal/", "sdk/", "scripts/", ".docs/", ".pen/"}
	for _, path := range managedDocs {
		text, ok := c.docs[path]
		if !ok {
			continue
		}
		for _, m := range reBacktick.FindAllStringSubmatch(text, -1) {
			p := strings.TrimSpace(m[1])
			if p == "" || strings.ContainsAny(p, "*<>~ \t") || strings.Contains(p, "://") {
				continue
			}
			matchedPrefix := false
			for _, prefix := range prefixes {
				if strings.HasPrefix(p, prefix) {
					matchedPrefix = true
					break
				}
			}
			if !matchedPrefix || !hasAnySuffix(p, exts) || externalDocPaths[p] {
				continue
			}
			c.checks++
			if _, err := os.Stat(filepath.Join(c.root, filepath.FromSlash(p))); err != nil {
				c.fail("%s: referenced repository path does not exist: %s", path, p)
			}
		}
	}
}

// checkPackageInventory keeps the go-kernel package tables aligned with the
// actual internal/ and sdk/ package directories.
func (c *checker) checkPackageInventory() {
	kernel := c.doc(".docs/go-kernel.md")
	for _, base := range []string{"internal", "sdk"} {
		entries, err := os.ReadDir(filepath.Join(c.root, base))
		if err != nil {
			c.fail("package inventory: cannot read %s: %v", base, err)
			continue
		}
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			pkg := base + "/" + e.Name()
			files, err := os.ReadDir(filepath.Join(c.root, pkg))
			if err != nil {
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
				continue
			}
			c.checks++
			if !strings.Contains(kernel, pkg) {
				c.fail("go-kernel.md package tables do not mention %s", pkg)
			}
		}
	}
	c.checks++
	if !strings.Contains(kernel, "cmd/gax") {
		c.fail("go-kernel.md package tables do not mention cmd/gax")
	}
}

// checkDependencyPins verifies go.mod module versions are declared in
// THIRD_PARTY_NOTICES, the Kite pin is mirrored in README and the architecture
// baseline, and no local replace directive is present.
func (c *checker) checkDependencyPins() {
	gomod, err := os.ReadFile(filepath.Join(c.root, "go.mod"))
	c.check(err == nil, "go.mod unreadable: %v", err)
	notices, err := os.ReadFile(filepath.Join(c.root, "THIRD_PARTY_NOTICES"))
	c.check(err == nil, "THIRD_PARTY_NOTICES unreadable: %v", err)
	if err != nil {
		return
	}
	c.check(!reReplace.MatchString(string(gomod)), "go.mod must not contain a replace directive (pins use module proxy)")
	nt := string(notices)
	c.check(!strings.Contains(strings.ToLower(nt), "motty"), "THIRD_PARTY_NOTICES still lists removed motty")
	mods := parseGoModRequires(string(gomod))
	c.check(len(mods) > 0, "go.mod has no require entries")
	for mod, ver := range mods {
		c.checks++
		if !strings.Contains(nt, mod) {
			c.fail("THIRD_PARTY_NOTICES missing module %s", mod)
		}
		c.checks++
		if !strings.Contains(nt, ver) {
			c.fail("THIRD_PARTY_NOTICES missing version %s for %s", ver, mod)
		}
	}
	if kite, ok := mods["github.com/amuluze/kite"]; ok {
		for _, path := range []string{"README.md", ".docs/architecture.md", ".docs/go-kernel.md", ".docs/batches.md"} {
			c.checks++
			if !strings.Contains(c.doc(path), kite) {
				c.fail("%s missing Kite module pin %s", path, kite)
			}
		}
	} else {
		c.fail("go.mod is missing the github.com/amuluze/kite require entry")
	}
}

func parseGoModRequires(text string) map[string]string {
	out := map[string]string{}
	inBlock := false
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if i := strings.Index(line, "//"); i >= 0 {
			line = strings.TrimSpace(line[:i])
		}
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "require (") {
			inBlock = true
			continue
		}
		if inBlock {
			if line == ")" {
				inBlock = false
				continue
			}
			fields := strings.Fields(line)
			if len(fields) >= 2 && strings.HasPrefix(fields[1], "v") {
				out[fields[0]] = fields[1]
			}
			continue
		}
		if strings.HasPrefix(line, "require ") {
			fields := strings.Fields(line)
			if len(fields) >= 3 && strings.HasPrefix(fields[2], "v") {
				out[fields[1]] = fields[2]
			}
		}
	}
	return out
}

// checkHeaderDates requires a revision date in the header of every main doc
// and DOCUMENT.md so versioned documents stay dated.
func (c *checker) checkHeaderDates() {
	paths := append(append([]string{}, mainDocs...), "DOCUMENT.md")
	for _, path := range paths {
		lines := strings.SplitN(c.doc(path), "\n", 13)
		if len(lines) > 12 {
			lines = lines[:12]
		}
		head := strings.Join(lines, "\n")
		c.checks++
		if !reDate.MatchString(head) {
			c.fail("%s header has no revision date (YYYY-MM-DD)", path)
		}
	}
}

// checkGateRegistration keeps the automated gate discoverable from the entry
// documents and ensures the CI workflow exists.
func (c *checker) checkGateRegistration() {
	for _, path := range []string{"README.md", "DOCUMENT.md", "AGENTS.md"} {
		c.checks++
		if !strings.Contains(c.doc(path), "scripts/doccheck") {
			c.fail("%s does not mention scripts/doccheck", path)
		}
	}
	c.checks++
	if !strings.Contains(c.doc("DOCUMENT.md"), "go test ./scripts/doccheck") {
		c.fail("DOCUMENT.md does not register go test ./scripts/doccheck")
	}
	c.checks++
	if _, err := os.Stat(filepath.Join(c.root, ".github/workflows/docs.yml")); err != nil {
		c.fail("CI workflow .github/workflows/docs.yml missing")
	}
	document := c.doc("DOCUMENT.md")
	for _, path := range managedDocs {
		c.checks++
		if !strings.Contains(document, path) {
			c.fail("DOCUMENT.md ownership/carrier table does not mention managed doc %s", path)
		}
	}
}

// checkDocCommands verifies ./package paths in README/AGENTS go commands exist.
func (c *checker) checkDocCommands() {
	for _, path := range []string{"README.md", "AGENTS.md"} {
		text := c.doc(path)
		for _, m := range reBacktick.FindAllStringSubmatch(text, -1) {
			cmd := m[1]
			if !reGoCmd.MatchString(cmd) {
				continue
			}
			for _, pm := range reGoPathArg.FindAllStringSubmatch(cmd, -1) {
				p := pm[1]
				if strings.Contains(p, "...") {
					continue
				}
				c.checks++
				if _, err := os.Stat(filepath.Join(c.root, filepath.FromSlash(p))); err != nil {
					c.fail("%s: go command references missing path %s", path, p)
				}
			}
		}
	}
}

// checkCodeFactClaims ties selected documented facts to the source of truth:
// Go version (go.mod), icon vocabulary (internal/ui/icons.go), and the
// model.Catalog method count (sdk/model/catalog.go).
func (c *checker) checkCodeFactClaims() {
	if gomod, err := os.ReadFile(filepath.Join(c.root, "go.mod")); err == nil {
		if m := reGoDirective.FindStringSubmatch(string(gomod)); m != nil {
			for _, path := range []string{"README.md", ".docs/architecture.md", ".docs/go-kernel.md"} {
				c.checks++
				if !strings.Contains(c.doc(path), "Go "+m[1]) {
					c.fail("%s does not state Go %s from go.mod", path, m[1])
				}
			}
		}
	}
	mod := c.doc(".docs/design/desktop.md")
	if m := reIconClaim.FindStringSubmatch(mod); m != nil {
		claimed, _ := strconv.Atoi(m[1])
		var names []string
		for _, bm := range reBacktick.FindAllStringSubmatch(m[2], -1) {
			names = append(names, strings.TrimSpace(bm[1]))
		}
		c.checks++
		if len(names) != claimed {
			c.fail("desktop.md claims %d icon names but lists %d", claimed, len(names))
		}
		if keys, err := parseIconKeys(c.root); err != nil {
			c.checks++
			c.fail("cannot parse icon map in internal/ui/icons.go: %v", err)
		} else {
			nameSet := toSet(names)
			for k := range keys {
				c.checks++
				if !nameSet[k] {
					c.fail("desktop.md icon vocabulary missing %q from internal/ui/icons.go", k)
				}
			}
			for _, n := range names {
				c.checks++
				if !keys[n] {
					c.fail("desktop.md lists icon %q not present in internal/ui/icons.go", n)
				}
			}
		}
	}
	if n, err := parseCatalogMethodCount(c.root); err != nil {
		c.checks++
		c.fail("cannot parse model.Catalog in sdk/model/catalog.go: %v", err)
	} else {
		for _, path := range managedDocs {
			for _, m := range reCatalogClaim.FindAllStringSubmatch(c.doc(path), -1) {
				got, _ := strconv.Atoi(m[1])
				c.checks++
				if got != n {
					c.fail("%s claims %d methods on model.Catalog, source has %d", path, got, n)
				}
			}
		}
	}
}

func parseIconKeys(root string) (map[string]bool, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, filepath.Join(root, "internal/ui/icons.go"), nil, 0)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	ast.Inspect(f, func(n ast.Node) bool {
		vs, ok := n.(*ast.ValueSpec)
		if !ok {
			return true
		}
		for i, name := range vs.Names {
			if name.Name != "lucideIconSources" || i >= len(vs.Values) {
				continue
			}
			cl, ok := vs.Values[i].(*ast.CompositeLit)
			if !ok {
				continue
			}
			for _, el := range cl.Elts {
				kv, ok := el.(*ast.KeyValueExpr)
				if !ok {
					continue
				}
				bl, ok := kv.Key.(*ast.BasicLit)
				if !ok {
					continue
				}
				if v, err := strconv.Unquote(bl.Value); err == nil {
					out[v] = true
				}
			}
		}
		return true
	})
	return out, nil
}

func parseCatalogMethodCount(root string) (int, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, filepath.Join(root, "sdk/model/catalog.go"), nil, 0)
	if err != nil {
		return 0, err
	}
	count, found := 0, false
	ast.Inspect(f, func(n ast.Node) bool {
		ts, ok := n.(*ast.TypeSpec)
		if !ok || ts.Name.Name != "Catalog" {
			return true
		}
		it, ok := ts.Type.(*ast.InterfaceType)
		if !ok {
			return true
		}
		found = true
		if it.Methods == nil {
			return true
		}
		for _, field := range it.Methods.List {
			if len(field.Names) == 0 {
				count++
			} else {
				count += len(field.Names)
			}
		}
		return true
	})
	if !found {
		return 0, errors.New("type Catalog interface not found")
	}
	return count, nil
}

// checkStructure enforces per-document hygiene: every main doc starts with a
// task → minimal-reading navigation table, section numbers are unique, and
// code fences are balanced.
func (c *checker) checkStructure() {
	c.checks++
	if len(c.doc("README.md")) > 16*1024 {
		c.fail("README.md exceeds 16 KiB entry budget (%d bytes); move details to batches/architecture/go-kernel", len(c.doc("README.md")))
	}
	for _, d := range c.dups {
		c.checks++
		c.fail("%s", d)
	}
	for _, path := range c.unclosed {
		c.checks++
		c.fail("%s: unclosed code fence", path)
	}
	for _, path := range mainDocs {
		text, ok := c.docs[path]
		if !ok {
			continue
		}
		c.checks++
		if !reNavHeading.MatchString(text) {
			c.fail("%s missing navigation heading (## 0. 阅读导航 or ## 阅读导航)", path)
		}
		c.checks++
		if !strings.Contains(text, "| 任务 | 必读 | 按需补读 |") {
			c.fail("%s missing task → minimal reading table", path)
		}
		sec := navSection(text)
		if sec == "" {
			continue
		}
		rows := 0
		for _, line := range strings.Split(sec, "\n") {
			l := strings.TrimSpace(line)
			if !strings.HasPrefix(l, "|") || strings.HasPrefix(l, "|-") || strings.Contains(l, "| 任务 | 必读 |") {
				continue
			}
			rows++
		}
		c.checks++
		if rows < 3 {
			c.fail("%s navigation table has only %d task rows (need >= 3)", path, rows)
		}
		c.checks++
		if !strings.Contains(sec, "§") {
			c.fail("%s navigation table has no § references", path)
		}
	}
}

// navSection returns the text of the 阅读导航 section up to the next level-2
// heading.
func navSection(text string) string {
	loc := reNavHeading.FindStringIndex(text)
	if loc == nil {
		return ""
	}
	rest := text[loc[1]:]
	if i := strings.Index(rest, "\n## "); i >= 0 {
		rest = rest[:i]
	}
	return rest
}

// checkSVGVersions keeps the diagram assets aligned with the architecture,
// kernel and batches baselines.
func (c *checker) checkSVGVersions() {
	arch := titleVersion(c.doc(".docs/architecture.md"))
	kernel := titleVersion(c.doc(".docs/go-kernel.md"))
	batches := titleVersion(c.doc(".docs/batches.md"))
	assets, err := filepath.Glob(filepath.Join(c.root, ".docs/assets/*.svg"))
	c.check(err == nil && len(assets) > 0, "no diagram SVG assets found under .docs/assets")
	for _, asset := range assets {
		data, err := os.ReadFile(asset)
		rel, _ := filepath.Rel(c.root, asset)
		c.check(err == nil, "diagram asset unreadable: %s: %v", rel, err)
		if err != nil {
			continue
		}
		text := string(data)
		if arch != "" {
			c.checks++
			if !strings.Contains(text, "v"+arch) {
				c.fail("%s missing architecture version v%s", rel, arch)
			}
		}
		if kernel != "" {
			c.checks++
			if !strings.Contains(text, "v"+kernel) {
				c.fail("%s missing Go kernel version v%s", rel, kernel)
			}
		}
		if batches != "" && strings.Contains(text, "实现批次") {
			c.checks++
			if !strings.Contains(text, "v"+batches) {
				c.fail("%s mentions batches without its version v%s", rel, batches)
			}
		}
	}
}

// checkCrossDocVersions verifies the baseline version citations in the header
// blocks of long-lived docs (diagram index, architecture, kernel, batches).
func (c *checker) checkCrossDocVersions() {
	arch := titleVersion(c.doc(".docs/architecture.md"))
	kernel := titleVersion(c.doc(".docs/go-kernel.md"))
	batches := titleVersion(c.doc(".docs/batches.md"))
	head := func(path string, lines int) string {
		parts := strings.SplitN(c.doc(path), "\n", lines+1)
		if len(parts) > lines {
			parts = parts[:lines]
		}
		return strings.Join(parts, "\n")
	}
	expect := []struct{ path, doc, ver string }{
		{".docs/architecture.md", "Go kernel", kernel},
		{".docs/go-kernel.md", "architecture", arch},
		{".docs/batches.md", "architecture", arch},
		{".docs/batches.md", "Go kernel", kernel},
		{".docs/architecture-diagrams.md", "architecture", arch},
		{".docs/architecture-diagrams.md", "Go kernel", kernel},
		{".docs/architecture-diagrams.md", "batches", batches},
	}
	for _, e := range expect {
		if e.ver == "" {
			continue
		}
		c.checks++
		if !strings.Contains(head(e.path, 10), "v"+e.ver) {
			c.fail("%s header does not cite %s v%s", e.path, e.doc, e.ver)
		}
	}
}

// checkStalePhrases guards against regressions of cleaned-up status claims.
func (c *checker) checkStalePhrases() {
	for _, path := range managedDocs {
		text := c.doc(path)
		for _, phrase := range stalePhrases {
			c.checks++
			if strings.Contains(text, phrase) {
				c.fail("%s contains stale phrase %q", path, phrase)
			}
		}
	}
}

// checkProcessArtifacts enforces that process plans/tasks (.plans/,
// .specs/tasks/) do not remain in the repository as markdown files; their
// conclusions belong in long-term docs.
func (c *checker) checkProcessArtifacts() {
	if data, err := os.ReadFile(filepath.Join(c.root, ".gitignore")); err == nil {
		for _, pattern := range []string{".plans/", ".specs/tasks/"} {
			c.checks++
			if !strings.Contains(string(data), pattern) {
				c.fail(".gitignore missing %s (process artifacts must stay local)", pattern)
			}
		}
	}
	for _, dir := range []string{".plans", ".specs/tasks"} {
		base := filepath.Join(c.root, dir)
		if _, err := os.Stat(base); err != nil {
			continue
		}
		_ = filepath.WalkDir(base, func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			if strings.HasSuffix(strings.ToLower(d.Name()), ".md") {
				rel, _ := filepath.Rel(c.root, p)
				c.checks++
				c.fail("%s is a leftover process artifact; move conclusions to long-term docs and remove it", filepath.ToSlash(rel))
			}
			return nil
		})
	}
}

// checkGoBlocks verifies Go code blocks in managed docs parse and, when the
// first line is a // path comment, point to an existing file.
func (c *checker) checkGoBlocks() {
	for _, path := range managedDocs {
		text := c.doc(path)
		for _, m := range reFenceGo.FindAllStringSubmatch(text, -1) {
			block := m[1]
			c.checks++
			if _, err := parser.ParseFile(token.NewFileSet(), filepath.Base(path)+".go", block, parser.AllErrors); err != nil {
				c.fail("%s: invalid Go code block: %v", path, err)
				continue
			}
			first := strings.SplitN(block, "\n", 2)[0]
			if strings.HasPrefix(first, "// ") {
				p := strings.TrimSpace(strings.TrimPrefix(first, "// "))
				if strings.HasSuffix(p, ".go") {
					c.checks++
					if _, err := os.Stat(filepath.Join(c.root, filepath.FromSlash(p))); err != nil {
						c.fail("%s: Go block path %s does not exist", path, p)
					}
				}
			} else if path == ".docs/go-kernel.md" {
				c.checks++
				c.fail("%s: Go code block missing leading // path comment", path)
			}
		}
	}
}

// strictBlockTypes are the go-kernel code-block types that must list exactly the
// source members; other documented types only have to exist in the source.
var strictBlockTypes = map[string]bool{
	"Catalog":     true,
	"Snapshot":    true,
	"HistoryItem": true,
	"ConfigEvent": true,
}

// checkGoBlockMembers keeps go-kernel.md Go code blocks aligned with the source
// types they document: every documented exported field or interface method must
// exist in the package named by the block's // path header, and the types that
// are published as complete contracts must not omit source members.
func (c *checker) checkGoBlockMembers() {
	text := c.doc(".docs/go-kernel.md")
	for _, m := range reFenceGo.FindAllStringSubmatch(text, -1) {
		block := m[1]
		first := strings.SplitN(block, "\n", 2)[0]
		if !strings.HasPrefix(first, "// ") {
			continue
		}
		p := strings.TrimSpace(strings.TrimPrefix(first, "// "))
		if !strings.HasSuffix(p, ".go") {
			continue
		}
		docFile, err := parser.ParseFile(token.NewFileSet(), "block.go", block, parser.AllErrors)
		if err != nil {
			continue // checkGoBlocks already reports the syntax error
		}
		src, err := parseDirTypeMembers(filepath.Join(c.root, filepath.Dir(filepath.FromSlash(p))))
		if err != nil {
			c.fail("go-kernel.md: cannot parse source package for %s: %v", p, err)
			continue
		}
		for name, docMembers := range typeMembersOf(docFile) {
			srcMembers, ok := src[name]
			if !ok {
				if strictBlockTypes[name] {
					c.fail("go-kernel.md: documented type %s not found in %s", name, p)
				}
				continue
			}
			for member := range docMembers {
				c.checks++
				if !srcMembers[member] {
					c.fail("go-kernel.md: %s documents %s.%s which does not exist in %s", p, name, member, filepath.ToSlash(filepath.Dir(p)))
				}
			}
			if !strictBlockTypes[name] {
				continue
			}
			for member := range srcMembers {
				c.checks++
				if !docMembers[member] {
					c.fail("go-kernel.md: %s block for %s omits source member %s", p, name, member)
				}
			}
		}
	}
}

// typeMembersOf collects exported struct fields and interface methods per type.
func typeMembersOf(f *ast.File) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	for _, decl := range f.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.TYPE {
			continue
		}
		for _, spec := range gd.Specs {
			ts, ok := spec.(*ast.TypeSpec)
			if !ok || !ts.Name.IsExported() {
				continue
			}
			members := out[ts.Name.Name]
			if members == nil {
				members = map[string]bool{}
				out[ts.Name.Name] = members
			}
			var list *ast.FieldList
			switch t := ts.Type.(type) {
			case *ast.StructType:
				list = t.Fields
			case *ast.InterfaceType:
				list = t.Methods
			}
			if list == nil {
				continue
			}
			for _, field := range list.List {
				for _, n := range field.Names {
					if n.IsExported() {
						members[n.Name] = true
					}
				}
			}
		}
	}
	return out
}

// parseDirTypeMembers merges typeMembersOf over every non-test file in dir.
func parseDirTypeMembers(dir string) (map[string]map[string]bool, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	out := map[string]map[string]bool{}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, name), nil, 0)
		if err != nil {
			return nil, err
		}
		for typ, members := range typeMembersOf(f) {
			merged := out[typ]
			if merged == nil {
				merged = map[string]bool{}
				out[typ] = merged
			}
			for member := range members {
				merged[member] = true
			}
		}
	}
	return out, nil
}

// externalTestNames are Test* identifiers that documents cite from the Kite
// upstream repository; gax does not define them.
var externalTestNames = map[string]bool{
	"Tester":                              true, // Kite ui.Tester 宿主测试驱动
	"TestSampleProcDoesNotOverflowStruct": true, // Kite 上游 K-VET 回归用例
}

// collectTestAndSymbolNames returns every Test* function defined in *_test.go
// and every declared top-level symbol (func, method or type) in non-test sources.
func collectTestAndSymbolNames(root string) (tests, symbols map[string]bool) {
	tests, symbols = map[string]bool{}, map[string]bool{}
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "dist", "node_modules", ".pen":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		if strings.HasSuffix(p, "_test.go") {
			for _, m := range reTestFunc.FindAllStringSubmatch(string(data), -1) {
				tests[m[1]] = true
			}
			return nil
		}
		for _, m := range reSourceSymbol.FindAllStringSubmatch(string(data), -1) {
			symbols[m[1]] = true
		}
		return nil
	})
	return tests, symbols
}

// checkReferencedTests fails when a managed document cites a Test* identifier
// in backticks that no *_test.go defines. Identifiers that are declared source
// symbols (for example the Catalog.TestConnection method), documented prefixes
// of real test functions, and Kite upstream names are not test references.
func (c *checker) checkReferencedTests() {
	tests, symbols := collectTestAndSymbolNames(c.root)
	for _, path := range managedDocs {
		for _, span := range reBacktick.FindAllStringSubmatch(c.doc(path), -1) {
			for _, m := range reTestIdent.FindAllStringSubmatch(span[1], -1) {
				name := m[1]
				c.checks++
				if tests[name] || symbols[name] || externalTestNames[name] {
					continue
				}
				if strings.HasSuffix(name, "_") || hasTestPrefix(tests, name) {
					continue // documented shorthand such as TestK35 / TestLive_
				}
				c.fail("%s references test %s which no *_test.go defines", path, name)
			}
		}
	}
}

func hasTestPrefix(tests map[string]bool, prefix string) bool {
	for name := range tests {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

// testCodesInName returns the matrix IDs whose code appears as a standalone
// number in a Go test name. Codes followed by another digit and unknown IDs
// are ignored, so shared names such as TestK55K83 still map only to K55.
func testCodesInName(name string, valid map[string]bool) []string {
	var out []string
	seen := map[string]bool{}
	for _, loc := range reMatrixCode.FindAllStringIndex(name, -1) {
		if loc[1] < len(name) && name[loc[1]] >= '0' && name[loc[1]] <= '9' {
			continue
		}
		code := name[loc[0]:loc[1]]
		if !valid[code] || seen[code] {
			continue
		}
		seen[code] = true
		out = append(out, code)
	}
	return out
}

func sortedTestNames(set map[string]bool) []string {
	if len(set) == 0 {
		return nil
	}
	out := make([]string, 0, len(set))
	for name := range set {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// checkAcceptanceMatrix verifies .docs/acceptance-matrix.md: every K01–K63 and
// S1–S12 (including S5a/S5b) row appears exactly once with a state from the
// fixed vocabulary, 通过/部分 rows cite at least one existing Test* function,
// and the summary counts match the table. It is also the coverage guard: every
// Test* named with a matrix code must be cited by its row, such a test may not
// live under 未执行/未登记, and a 部分 row must cite at least one matching test.
func (c *checker) checkAcceptanceMatrix() {
	const path = ".docs/acceptance-matrix.md"
	text, ok := c.docs[path]
	if !ok {
		c.fail("%s missing", path)
		return
	}
	want := append(seq("K", 1, 63), "S1", "S2", "S3", "S4", "S5a", "S5b", "S6", "S7", "S8", "S9", "S10", "S11", "S12")
	valid := map[string]bool{}
	for _, id := range want {
		valid[id] = true
	}
	states := map[string]bool{"通过": true, "部分": true, "未执行": true, "不可验证": true, "未登记": true}
	tests, _ := collectTestAndSymbolNames(c.root)
	seen := map[string]int{}
	counts := map[string]int{}
	rowState := map[string]string{}
	rowTests := map[string]map[string]bool{}
	for _, m := range reMatrixRow.FindAllStringSubmatch(text, -1) {
		id, state, ev := m[1], strings.TrimSpace(m[2]), m[3]
		c.checks++
		seen[id]++
		if !states[state] {
			c.fail("%s: %s has unknown state %q", path, id, state)
			continue
		}
		counts[state]++
		rowState[id] = state
		if rowTests[id] == nil {
			rowTests[id] = map[string]bool{}
		}
		cited := 0
		for _, span := range reBacktick.FindAllStringSubmatch(ev, -1) {
			for _, t := range reTestIdent.FindAllStringSubmatch(span[1], -1) {
				if tests[t[1]] {
					cited++
					rowTests[id][t[1]] = true
				}
			}
		}
		if state == "通过" || state == "部分" {
			c.checks++
			if cited == 0 {
				c.fail("%s: %s state %s cites no existing Test* function", path, id, state)
			}
		}
	}
	for _, id := range want {
		c.checks++
		if seen[id] != 1 {
			c.fail("%s: %s row count %d, want 1", path, id, seen[id])
		}
	}
	for id := range seen {
		if !contains(want, id) {
			c.fail("%s: unexpected matrix row %s", path, id)
		}
	}
	codeTests := map[string]map[string]bool{}
	for name := range tests {
		for _, code := range testCodesInName(name, valid) {
			if codeTests[code] == nil {
				codeTests[code] = map[string]bool{}
			}
			codeTests[code][name] = true
		}
	}
	for _, id := range want {
		for _, name := range sortedTestNames(codeTests[id]) {
			c.check(rowState[id] == "通过" || rowState[id] == "部分",
				"%s: %s state %q ignores numbered test %s", path, id, rowState[id], name)
			c.check(rowTests[id][name], "%s: %s evidence omits numbered test %s", path, id, name)
		}
		if rowState[id] == "部分" {
			matched := false
			for name := range rowTests[id] {
				if codeTests[id][name] {
					matched = true
					break
				}
			}
			c.check(matched, "%s: %s state 部分 cites no Test* named with %s", path, id, id)
		}
	}
	sum := reMatrixSum.FindStringSubmatch(text)
	c.checks++
	if sum == nil {
		c.fail("%s: missing summary line (通过 N / 部分 N / 未执行 N / 不可验证 N / 未登记 N)", path)
	} else {
		order := []string{"通过", "部分", "未执行", "不可验证", "未登记"}
		for i, st := range order {
			c.checks++
			if n, _ := strconv.Atoi(sum[i+1]); n != counts[st] {
				c.fail("%s: summary %s=%d but table has %d", path, st, n, counts[st])
			}
		}
	}
}

// checkTables verifies every markdown table has a consistent column count.
func (c *checker) checkTables() {
	for _, path := range managedDocs {
		lines := strings.Split(c.doc(path), "\n")
		inFence := false
		for i := 0; i < len(lines); i++ {
			if strings.HasPrefix(strings.TrimSpace(lines[i]), "```") {
				inFence = !inFence
				continue
			}
			if inFence || i+1 >= len(lines) {
				continue
			}
			if !strings.HasPrefix(strings.TrimSpace(lines[i]), "|") || !reTableSep.MatchString(lines[i+1]) {
				continue
			}
			want := tableCols(lines[i])
			j := i + 2
			for j < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[j]), "|") {
				c.checks++
				if got := tableCols(lines[j]); got != want {
					c.fail("%s:%d: table row has %d columns, header has %d", path, j+1, got, want)
				}
				j++
			}
			i = j - 1
		}
	}
}

func tableCols(line string) int {
	s := strings.TrimSpace(line)
	s = strings.TrimPrefix(s, "|")
	s = strings.TrimSuffix(s, "|")
	n, esc := 1, false
	for _, r := range s {
		if esc {
			esc = false
			continue
		}
		if r == '\\' {
			esc = true
			continue
		}
		if r == '|' {
			n++
		}
	}
	return n
}

// checkOrphanFiles fails on unregistered markdown files in root/.docs and
// unreferenced non-markdown assets under .docs.
func (c *checker) checkOrphanFiles() {
	managed := toSet(managedDocs)
	refs := map[string]bool{}
	for _, path := range managedDocs {
		for _, m := range reLink.FindAllStringSubmatch(c.doc(path), -1) {
			href := strings.TrimSpace(m[1])
			if href == "" || strings.HasPrefix(href, "http://") || strings.HasPrefix(href, "https://") ||
				strings.HasPrefix(href, "mailto:") || strings.HasPrefix(href, "#") {
				continue
			}
			if i := strings.IndexByte(href, '#'); i >= 0 {
				href = href[:i]
			}
			if href == "" {
				continue
			}
			rel := filepath.ToSlash(filepath.Clean(filepath.Join(filepath.Dir(path), filepath.FromSlash(href))))
			refs[rel] = true
		}
	}
	if entries, err := os.ReadDir(c.root); err == nil {
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
				continue
			}
			c.checks++
			if !managed[e.Name()] {
				c.fail("unregistered root markdown file %s (register in doccheck and DOCUMENT.md or remove)", e.Name())
			}
		}
	}
	base := filepath.Join(c.root, ".docs")
	_ = filepath.WalkDir(base, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(c.root, p)
		rel = filepath.ToSlash(rel)
		if strings.HasSuffix(strings.ToLower(rel), ".md") {
			c.checks++
			if !managed[rel] {
				c.fail("unregistered documentation file %s (register in doccheck and DOCUMENT.md or remove)", rel)
			}
		} else {
			c.checks++
			if !refs[rel] {
				c.fail("unreferenced asset %s under .docs", rel)
			}
		}
		return nil
	})
}

func toSet(xs []string) map[string]bool {
	out := make(map[string]bool, len(xs))
	for _, x := range xs {
		out[x] = true
	}
	return out
}

func hasAnySuffix(s string, suffixes []string) bool {
	for _, suffix := range suffixes {
		if strings.HasSuffix(s, suffix) {
			return true
		}
	}
	return false
}

func seq(prefix string, from, to int) []string {
	out := make([]string, 0, to-from+1)
	for i := from; i <= to; i++ {
		out = append(out, fmt.Sprintf("%s%02d", prefix, i))
	}
	return out
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}
