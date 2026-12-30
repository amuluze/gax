package history

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/amu/gax/sdk/message"
)

const MissingToolResultText = "会话中断，工具是否已执行及副作用未知，请先检查现场"

// ReconcilePending matches persisted user entries' inputId against pending handoffs.
func ReconcilePending(entries []Entry, pending []message.PendingRecord) (matched []message.InputID, unmatched []message.PendingRecord, err error) {
	type found struct {
		entry Entry
		count int
	}
	byInput := map[message.InputID]*found{}
	for _, e := range entries {
		if e.InputID == "" {
			continue
		}
		f := byInput[e.InputID]
		if f == nil {
			f = &found{entry: e}
			byInput[e.InputID] = f
		}
		f.count++
	}
	for id, f := range byInput {
		if f.count > 1 {
			return nil, nil, fmt.Errorf("history: duplicate persisted inputId %s (%d entries)", id, f.count)
		}
	}

	seenPending := map[message.InputID]bool{}
	for _, p := range pending {
		if p.InputID != "" && seenPending[p.InputID] {
			return nil, nil, fmt.Errorf("history: duplicate pending inputId %s", p.InputID)
		}
		seenPending[p.InputID] = true
		f := byInput[p.InputID]
		if f == nil {
			unmatched = append(unmatched, p)
			continue
		}
		d := draftFromMessage(f.entry.Message)
		if f.entry.Message != nil && (d.Text != p.Text || !slices.Equal(d.Files, p.Files)) {
			return nil, nil, fmt.Errorf("history: pending inputId %s content mismatch with persisted entry %s", p.InputID, f.entry.ID)
		}
		matched = append(matched, p.InputID)
	}
	return matched, unmatched, nil
}

// MissingToolResults synthesizes unknown toolResult entries for Calls on the leaf
// path that lack a persisted result (including prior synthetic results).
// New entries chain linearly starting from tailParent (or leaf when tailParent is "").
func MissingToolResults(entries []Entry, leaf message.EntryID, tailParent message.EntryID, nextID func() message.EntryID, now func() time.Time) ([]Entry, error) {
	if leaf == "" {
		return nil, nil
	}
	g, err := Build(entries)
	if err != nil {
		return nil, err
	}
	path := g.Path(leaf)
	if len(path) == 0 {
		return nil, fmt.Errorf("history: leaf %s not found", leaf)
	}
	// Existing persisted/synthetic results along path by CallID and batch.
	existing := map[message.CallID]bool{}
	for _, pe := range path {
		if r, ok := isToolResultEntry(pe); ok {
			existing[r.For] = true
		}
	}
	parent := tailParent
	if parent == "" {
		parent = leaf
	}
	existingIDs := map[message.EntryID]bool{}
	for _, e := range entries {
		existingIDs[e.ID] = true
	}
	var out []Entry
	for _, pe := range path {
		calls := hasCalls(pe.Message)
		for ord, c := range calls {
			if existing[c.ID] {
				continue
			}
			id := nextID()
			if id == "" || existingIDs[id] {
				return nil, errors.New("history: nextID produced empty or duplicate entry id")
			}
			existingIDs[id] = true
			e := Entry{
				ID:        id,
				ParentID:  parent,
				Advance:   true,
				Type:      "message",
				Batch:     pe.Batch,
				Ordinal:   ord,
				At:        now().UTC(),
				Synthetic: true,
				Message: &message.Message{
					Role: "tool",
					Parts: []message.Part{message.Result{
						For:    c.ID,
						Status: message.ResultUnknown,
						Text:   MissingToolResultText,
					}},
				},
			}
			out = append(out, e)
			parent = id
			existing[c.ID] = true
		}
	}
	return out, nil
}
