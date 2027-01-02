package ui

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/amu/gax/sdk/extension"
	kui "github.com/amuluze/kite/ui"
)

// completionItem is one inline slash-command / skill suggestion.
type completionItem struct {
	Key    string
	Label  string
	Detail string
	Insert string
}

// slashCompletionItems derives inline suggestions for a single-line draft that
// begins with "/" and has not yet been given arguments. Prefix matching is
// case-insensitive; commands and /skill:<name> entries share one ordered list.
func slashCompletionItems(draft string, commands []extension.Command, skills []extension.SkillMeta) []completionItem {
	if !strings.HasPrefix(draft, "/") || strings.ContainsAny(draft, " \t\r\n") {
		return nil
	}
	query := strings.ToLower(strings.TrimPrefix(draft, "/"))
	matches := func(name string) bool {
		return query == "" || strings.HasPrefix(strings.ToLower(name), query)
	}
	out := make([]completionItem, 0, 8)
	for _, c := range commands {
		if c.Name == "" || !matches(c.Name) {
			continue
		}
		detail := "扩展命令"
		if strings.TrimSpace(c.Description) != "" {
			detail = c.Description
		}
		out = append(out, completionItem{
			Key: "cmd:" + c.Name, Label: "/" + c.Name, Detail: detail, Insert: "/" + c.Name + " ",
		})
		if len(out) >= 8 {
			return out
		}
	}
	for _, s := range skills {
		if s.Name == "" {
			continue
		}
		full := "skill:" + s.Name
		if !matches(full) {
			continue
		}
		detail := s.Description
		if detail == "" {
			detail = "Skill · " + s.Source
		}
		out = append(out, completionItem{
			Key: "skill:" + s.Name, Label: "/" + full, Detail: detail, Insert: "/" + full + " ",
		})
		if len(out) >= 8 {
			break
		}
	}
	return out
}

// fileCompletionToken returns the @query token at the end of a draft and its
// byte offset. Only the current trailing token participates; earlier text and
// spacing stay untouched when a candidate is accepted.
func fileCompletionToken(draft string) (query string, start int, ok bool) {
	i := strings.LastIndexAny(draft, " \t\r\n") + 1
	token := draft[i:]
	if !strings.HasPrefix(token, "@") {
		return "", 0, false
	}
	return token[1:], i, true
}

// completionItemsForDraft dispatches between leading slash commands/skills and
// trailing @file mentions. fileLister returns workspace-relative slash paths.
func completionItemsForDraft(
	draft string, commands []extension.Command, skills []extension.SkillMeta,
	fileLister func(query string) []string,
) []completionItem {
	if strings.HasPrefix(draft, "/") && !strings.ContainsAny(draft, " \t\r\n") {
		return slashCompletionItems(draft, commands, skills)
	}
	query, start, ok := fileCompletionToken(draft)
	if !ok || fileLister == nil {
		return nil
	}
	files := fileLister(query)
	if len(files) == 0 {
		return nil
	}
	q := strings.ToLower(query)
	prefix := make([]string, 0, len(files))
	contains := make([]string, 0, len(files))
	for _, f := range files {
		lf := strings.ToLower(f)
		switch {
		case strings.HasPrefix(lf, q):
			prefix = append(prefix, f)
		case q != "" && strings.Contains(lf, q):
			contains = append(contains, f)
		}
	}
	all := append(prefix, contains...)
	if len(all) > 8 {
		all = all[:8]
	}
	base := draft[:start]
	out := make([]completionItem, 0, len(all))
	for _, f := range all {
		out = append(out, completionItem{
			Key:    "file:" + f,
			Label:  f,
			Detail: "工作区文件",
			Insert: base + f + " ",
		})
	}
	return out
}

// fileIndexer lazily walks workspaces and caches relative file paths for @file
// completion. Lookups stay on the UI thread; walks refresh in the background.
type fileIndexer struct {
	mu       sync.Mutex
	vals     map[string][]string
	loadedAt map[string]time.Time
	inflight map[string]bool
	post     func(func())
	sig      *kui.Signal[int]
}

func newFileIndexer(post func(func())) *fileIndexer {
	return &fileIndexer{
		vals:     map[string][]string{},
		loadedAt: map[string]time.Time{},
		inflight: map[string]bool{},
		post:     post,
		sig:      kui.NewSignal(0),
	}
}

func (f *fileIndexer) Match(root, query string) []string {
	// Subscribe before locking so the caller's reactive block reruns when the
	// background walk publishes results.
	_ = f.sig.Get()
	f.mu.Lock()
	now := time.Now()
	files := append([]string(nil), f.vals[root]...)
	stale := f.loadedAt[root].IsZero() || now.Sub(f.loadedAt[root]) > 3*time.Second
	if stale && !f.inflight[root] {
		f.inflight[root] = true
		go f.walk(root)
	}
	f.mu.Unlock()
	if len(files) == 0 {
		return nil
	}
	q := strings.ToLower(query)
	if q == "" {
		if len(files) > 24 {
			return files[:24]
		}
		return files
	}
	prefix := make([]string, 0, 24)
	contains := make([]string, 0, 24)
	for _, rel := range files {
		lower := strings.ToLower(rel)
		if strings.HasPrefix(lower, q) {
			prefix = append(prefix, rel)
		} else if strings.Contains(lower, q) {
			contains = append(contains, rel)
		}
		if len(prefix) >= 24 {
			break
		}
	}
	out := append(prefix, contains...)
	if len(out) > 24 {
		out = out[:24]
	}
	return out
}

var fileIndexSkippedDirs = map[string]bool{
	".git": true, ".idea": true, ".cache": true, "node_modules": true,
	"vendor": true, "dist": true, "build": true, "target": true,
}

func (f *fileIndexer) walk(root string) {
	files := make([]string, 0, 512)
	const maxFiles = 2000
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == root {
				return err
			}
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if path == root {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if strings.HasPrefix(name, ".") || fileIndexSkippedDirs[name] {
				return filepath.SkipDir
			}
			rel, relErr := filepath.Rel(root, path)
			if relErr != nil || strings.Count(rel, string(filepath.Separator)) >= 8 {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 || strings.HasPrefix(name, ".") {
			return nil
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return nil
		}
		files = append(files, filepath.ToSlash(rel))
		if len(files) >= maxFiles {
			return fs.SkipAll
		}
		return nil
	})
	sort.Strings(files)
	f.mu.Lock()
	if err == nil || len(files) > 0 {
		f.vals[root] = files
	}
	f.loadedAt[root] = time.Now()
	delete(f.inflight, root)
	f.mu.Unlock()
	if f.post != nil {
		f.post(func() { f.sig.Set(f.sig.Peek() + 1) })
	}
}

func completionSelection(index, n int) int {
	if n <= 0 {
		return 0
	}
	if index < 0 {
		index = 0
	}
	return index % n
}

// completionKeyHandler consumes Up/Down/Tab/Enter/Escape only while the inline
// list is visible; other keys keep their normal meaning (plain Enter still sends
// when no candidate is visible).
func completionKeyHandler(
	draft func() string,
	itemsFn func() []completionItem,
	indexSig *kui.Signal[int],
	suppressSig *kui.Signal[string],
	accept func(completionItem),
) func(kui.KeyEvent) bool {
	return func(ev kui.KeyEvent) bool {
		if ev.Mods != 0 {
			return false
		}
		d := draft()
		items := itemsFn()
		if len(items) == 0 || completionSuppressed(d, suppressSig.Peek()) {
			return false
		}
		switch ev.Key {
		case "Up":
			n := len(items)
			indexSig.Set((completionSelection(indexSig.Peek(), n) - 1 + n) % n)
			return true
		case "Down":
			n := len(items)
			indexSig.Set((completionSelection(indexSig.Peek(), n) + 1) % n)
			return true
		case "Tab", "Enter":
			accept(items[completionSelection(indexSig.Peek(), len(items))])
			return true
		case "Escape":
			suppressSig.Set(d)
			return true
		}
		return false
	}
}

func completionSuppressed(draft, suppressed string) bool {
	return suppressed != "" && strings.HasPrefix(draft, suppressed)
}

func completionVisible(draft string, items []completionItem, suppressed string) bool {
	return len(items) > 0 && !completionSuppressed(draft, suppressed)
}

// buildCompletionBox renders the inline suggestion list above the composer
// input. Selection and items are reactive so typing filters without remounting.
func buildCompletionBox(
	a *DesktopApp, keyPrefix string, itemsFn func() []completionItem,
	indexSig *kui.Signal[int], accept func(completionItem),
) *kui.Node {
	box := kui.Column().FillWidth().Background(func() kui.Color { return a.activePaletteOnUI().BgCard }).
		Border(1, func() kui.Color { return a.activePaletteOnUI().BorderSubtle }).
		Radius(RadiusItem).Pad(4).Gap(2).Key(keyPrefix + "-completion")
	box.Children(func() {
		kui.Each(itemsFn, func(it completionItem) string { return it.Key }, func(it completionItem) {
			selected := func() bool {
				items := itemsFn()
				if len(items) == 0 {
					return false
				}
				idx := completionSelection(indexSig.Get(), len(items))
				return items[idx].Key == it.Key
			}
			row := pressableRow(func() { accept(it) }).FillWidth().Height(26).Gap(8).Align(kui.AlignCenter).
				Style(kui.PaddingLTRB(8, 0, 8, 0)).Key(keyPrefix + "-completion-" + it.Key)
			row.Background(func() kui.Color {
				if selected() {
					return a.activePaletteOnUI().BgInput
				}
				return kui.ColorClear
			})
			row.Children(func() {
				lbl := kui.Text(it.Label).Monospace().FontSize(a.fs(FontSM)).NoShrink().
					Foreground(func() kui.Color {
						if selected() {
							return a.activePaletteOnUI().TextPrimary
						}
						return a.activePaletteOnUI().TextSecondary
					})
				semibold(lbl)
				kui.Text(it.Detail).FontSize(a.fs(FontXS)).MaxLines(1, true).Ellipsis("…").
					Grow(1).MinWidth(0).Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
			})
		})
	})
	return box
}
