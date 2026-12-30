package history

import (
	"errors"
	"fmt"
	"sort"

	"github.com/amu/gax/sdk/message"
)

var (
	ErrInvalidCut = errors.New("history: invalid cut")
	ErrUnpaired   = errors.New("history: unpaired tool calls and results")
)

type CutKind int

const (
	NavigateTarget CutKind = iota + 1
	BranchTarget
	ForkTarget
)

type DraftInfo struct {
	Text  string
	Files []message.Blob
}

// Graph indexes entries by ID and children in physical order.
type Graph struct {
	entries  []Entry
	index    map[message.EntryID]int
	children map[message.EntryID][]int
}

// Build constructs a Graph; every non-root parentId must already have appeared.
func Build(entries []Entry) (*Graph, error) {
	g := &Graph{
		entries:  append([]Entry(nil), entries...),
		index:    make(map[message.EntryID]int, len(entries)),
		children: make(map[message.EntryID][]int, len(entries)),
	}
	for i, e := range entries {
		if e.ID == "" {
			return nil, fmt.Errorf("%w: entry %d has empty id", ErrInvalidEntry, i)
		}
		if _, exists := g.index[e.ID]; exists {
			return nil, fmt.Errorf("%w: duplicate id %s", ErrInvalidEntry, e.ID)
		}
		if e.ParentID != "" {
			if _, ok := g.index[e.ParentID]; !ok {
				return nil, fmt.Errorf("%w: parent %s of %s not previously seen", ErrInvalidEntry, e.ParentID, e.ID)
			}
		}
		g.index[e.ID] = i
		g.children[e.ParentID] = append(g.children[e.ParentID], i)
	}
	return g, nil
}

// Entries returns the physical entries backing g.
func (g *Graph) Entries() []Entry { return g.entries }

// Children returns the physical indices of direct children of id.
func (g *Graph) Children(id message.EntryID) []int { return g.children[id] }

// Path returns entries from root to leaf following parentId. Empty or unknown leaf returns nil.
func (g *Graph) Path(leaf message.EntryID) []Entry {
	if leaf == "" {
		return nil
	}
	var rev []Entry
	seen := map[message.EntryID]bool{}
	cur := leaf
	for cur != "" {
		if seen[cur] {
			return nil
		}
		seen[cur] = true
		idx, ok := g.index[cur]
		if !ok {
			return nil
		}
		e := g.entries[idx]
		rev = append(rev, e)
		cur = e.ParentID
	}
	out := make([]Entry, len(rev))
	for i := range rev {
		out[i] = rev[len(rev)-1-i]
	}
	return out
}

func isUserMessage(e Entry) bool {
	if e.Message == nil || e.Message.Role != "user" {
		return false
	}
	for _, p := range e.Message.Parts {
		if _, ok := p.(message.Result); ok {
			return false
		}
	}
	return true
}

func draftFromMessage(m *message.Message) DraftInfo {
	var d DraftInfo
	if m == nil {
		return d
	}
	for _, p := range m.Parts {
		switch v := p.(type) {
		case message.Text:
			d.Text += string(v)
		case message.Attachment:
			d.Files = append(d.Files, v.Ref)
		}
	}
	return d
}

func hasCalls(m *message.Message) []message.Call {
	var calls []message.Call
	if m == nil {
		return calls
	}
	for _, p := range m.Parts {
		if c, ok := p.(message.Call); ok {
			calls = append(calls, c)
		}
	}
	return calls
}

func isToolResultEntry(e Entry) (message.Result, bool) {
	if e.Message == nil || e.Message.Role != "tool" {
		return message.Result{}, false
	}
	for _, p := range e.Message.Parts {
		if r, ok := p.(message.Result); ok {
			return r, true
		}
	}
	return message.Result{}, false
}

// ResolveCut implements G38 pure cut resolution and closure validation.
func ResolveCut(g *Graph, leaf message.EntryID, entry message.EntryID, kind CutKind) (resolved message.EntryID, candidate DraftInfo, err error) {
	_ = leaf // G38 cut validity depends on target and resolved ancestor path, not current leaf.
	if g == nil || entry == "" {
		return "", DraftInfo{}, fmt.Errorf("%w: empty or missing target", ErrInvalidCut)
	}
	idx, ok := g.index[entry]
	if !ok {
		return "", DraftInfo{}, fmt.Errorf("%w: unknown target %s", ErrInvalidCut, entry)
	}
	target := g.entries[idx]
	if !target.Advance {
		return "", DraftInfo{}, fmt.Errorf("%w: side entry %s cannot be cut target", ErrInvalidCut, entry)
	}

	switch kind {
	case NavigateTarget:
		if isUserMessage(target) {
			resolved = target.ParentID
			candidate = draftFromMessage(target.Message)
		} else {
			resolved = target.ID
		}
	case BranchTarget:
		if !isUserMessage(target) {
			return "", DraftInfo{}, fmt.Errorf("%w: Branch requires user message", ErrInvalidCut)
		}
		resolved = target.ParentID
		candidate = draftFromMessage(target.Message)
	case ForkTarget:
		resolved = target.ID
	default:
		return "", DraftInfo{}, fmt.Errorf("%w: unknown cut kind %d", ErrInvalidCut, kind)
	}

	if resolved == "" {
		return "", candidate, nil
	}
	// Validate resolved advancing path: every node on parent chain must Advance.
	path := g.Path(resolved)
	if len(path) == 0 || path[len(path)-1].ID != resolved {
		return "", DraftInfo{}, fmt.Errorf("%w: broken path for %s", ErrInvalidCut, resolved)
	}
	for _, pe := range path {
		if !pe.Advance {
			return "", DraftInfo{}, fmt.Errorf("%w: non-advancing ancestor %s", ErrInvalidCut, pe.ID)
		}
	}
	if err := checkPathClosure(g, path); err != nil {
		return "", DraftInfo{}, err
	}
	return resolved, candidate, nil
}

// checkPathClosure verifies all tool Calls declared on path have Results on path.
func checkPathClosure(g *Graph, path []Entry) error {
	// Pair by batchId and exact CallID multiplicity. Non-advancing notes are
	// not on the advancing parent chain: they make themselves unselectable,
	// while partial results remain unselectable because earlier Calls are
	// still unpaired. Once the final result closes every Call, the path is a
	// valid cut even if side notes sat physically inside the batch span.
	resByBatch := map[uint64]map[message.CallID]int{}
	for _, pe := range path {
		if r, ok := isToolResultEntry(pe); ok {
			if resByBatch[pe.Batch] == nil {
				resByBatch[pe.Batch] = map[message.CallID]int{}
			}
			resByBatch[pe.Batch][r.For]++
		}
	}
	for _, pe := range path {
		visibleJobNote := pe.Type == "note" && pe.Advance && pe.Source == "job_result" && pe.ModelVisible
		if pe.Type != "message" && !visibleJobNote {
			return fmt.Errorf("%w: non-message advancing entry %s on cut path", ErrInvalidCut, pe.ID)
		}
		calls := hasCalls(pe.Message)
		if len(calls) == 0 {
			continue
		}
		want := map[message.CallID]int{}
		for _, c := range calls {
			want[c.ID]++
		}
		got := resByBatch[pe.Batch]
		if !equalCountMap(want, got) {
			return fmt.Errorf("%w: batch %d calls=%v results=%v", ErrInvalidCut, pe.Batch, want, got)
		}
	}
	return nil
}

// ProjectMessages projects the leaf path into provider-ready messages with paired tools.
func ProjectMessages(entries []Entry, leaf message.EntryID) ([]message.Message, error) {
	if leaf == "" {
		return nil, nil
	}
	g, err := Build(entries)
	if err != nil {
		return nil, err
	}
	path := g.Path(leaf)
	if len(path) == 0 {
		return nil, fmt.Errorf("%w: unknown leaf %s", ErrInvalidEntry, leaf)
	}
	// Only the latest valid cumulative compaction on the current path replaces
	// the covered prefix; compaction records on abandoned branches are ignored.
	pos := make(map[message.EntryID]int, len(path))
	for i, pe := range path {
		pos[pe.ID] = i
	}
	bestIdx, bestCoverPos := -1, -1
	for i := range entries {
		e := entries[i]
		if e.Type != "compaction" || e.Summary == "" || e.CoversUpTo == "" {
			continue
		}
		covPos, ok := pos[e.CoversUpTo]
		if !ok {
			continue
		}
		parPos := -1
		if e.ParentID != "" {
			p, ok := pos[e.ParentID]
			if !ok {
				continue
			}
			parPos = p
		}
		if covPos > parPos {
			continue
		}
		if covPos > bestCoverPos {
			bestCoverPos = covPos
			bestIdx = i
		}
	}
	if bestIdx < 0 {
		return projectPathMessages(path)
	}
	tail, err := projectPathMessages(path[bestCoverPos+1:])
	if err != nil {
		return nil, err
	}
	out := make([]message.Message, 0, len(tail)+1)
	out = append(out, message.Message{Role: "user", Parts: []message.Part{message.Text(entries[bestIdx].Summary)}})
	return append(out, tail...), nil
}

// ProjectRange projects visible path messages strictly after `after` and through
// and including `upTo` (`after` empty means from the root).
func ProjectRange(entries []Entry, after, upTo message.EntryID) ([]message.Message, error) {
	g, err := Build(entries)
	if err != nil {
		return nil, err
	}
	path := g.Path(upTo)
	if len(path) == 0 || path[len(path)-1].ID != upTo {
		return nil, fmt.Errorf("%w: unknown upTo %s", ErrInvalidEntry, upTo)
	}
	start := 0
	if after != "" {
		found := false
		for i, pe := range path {
			if pe.ID == after {
				start = i + 1
				found = true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("%w: after %s not ancestor of %s", ErrInvalidEntry, after, upTo)
		}
	}
	return projectPathMessages(path[start:])
}

func projectPathMessages(path []Entry) ([]message.Message, error) {
	// Group tool results on the path by batchId, sorted by ordinal (stable).
	resultsByBatch := map[uint64][]Entry{}
	resultIDs := map[message.EntryID]bool{}
	for _, pe := range path {
		if !pe.Advance || pe.Type != "message" {
			continue
		}
		if _, ok := isToolResultEntry(pe); ok {
			resultsByBatch[pe.Batch] = append(resultsByBatch[pe.Batch], pe)
			resultIDs[pe.ID] = true
		}
	}
	for b := range resultsByBatch {
		list := resultsByBatch[b]
		sort.SliceStable(list, func(i, j int) bool { return list[i].Ordinal < list[j].Ordinal })
		resultsByBatch[b] = list
	}

	var out []message.Message
	usedResult := map[message.EntryID]bool{}
	for _, pe := range path {
		if !pe.Advance {
			continue
		}
		if pe.Type == "note" {
			if pe.ModelVisible && pe.Source == "job_result" {
				// Notes without a recorded ExitCode fall back to 0; real terminal
				// job_result notes always carry the real exit code.
				exitCode := 0
				if pe.ExitCode != nil {
					exitCode = *pe.ExitCode
				}
				noteText := pe.Note
				if noteText == "" {
					noteText = pe.Summary
				}
				body := fmt.Sprintf("[后台作业 %s 完成 · 退出码 %d] %s", pe.JobID, exitCode, noteText)
				out = append(out, message.Message{Role: "user", Parts: []message.Part{message.Text(body)}})
			}
			continue
		}
		if pe.Type != "message" {
			continue
		}
		if resultIDs[pe.ID] {
			continue // emitted after its owning assistant
		}
		if pe.Message == nil {
			continue
		}
		m := pe.Message.Clone()
		out = append(out, m)
		calls := hasCalls(&m)
		if len(calls) > 0 {
			group := resultsByBatch[pe.Batch]
			want := map[message.CallID]int{}
			for _, c := range calls {
				want[c.ID]++
			}
			got := map[message.CallID]int{}
			var pending []message.Message
			for _, re := range group {
				r, _ := isToolResultEntry(re)
				got[r.For]++
				pending = append(pending, message.Message{Role: "tool", Parts: []message.Part{r}})
				usedResult[re.ID] = true
			}
			if len(group) > 0 || len(calls) > 0 {
				if !equalCountMap(want, got) {
					return nil, fmt.Errorf("%w: batch %d calls=%v results=%v", ErrUnpaired, pe.Batch, want, got)
				}
				out = append(out, pending...)
			}
		}
	}
	for _, pe := range path {
		if resultIDs[pe.ID] && !usedResult[pe.ID] {
			return nil, fmt.Errorf("%w: orphan tool result %s", ErrUnpaired, pe.ID)
		}
	}
	return out, nil
}

func equalCountMap(a, b map[message.CallID]int) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}
