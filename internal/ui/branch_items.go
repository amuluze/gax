package ui

import (
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
)

// selectBranchItems returns entries on the current leaf's ParentID chain (onChain)
// plus non-advancing private notes attached to onChain entries (or chained off
// such notes). Advancing entries on sibling branches never enter onChain, so
// notes attached to old/other branch tips (OriginLeaf) are excluded and never
// impersonate the current reply.
func selectBranchItems(entries []session.HistoryItem, leaf message.EntryID) []session.HistoryItem {
	byID := make(map[message.EntryID]session.HistoryItem, len(entries))
	for _, it := range entries {
		byID[it.ID] = it
	}
	onChain := map[message.EntryID]bool{}
	if leaf != "" {
		cur := leaf
		for cur != "" && !onChain[cur] {
			onChain[cur] = true
			it, ok := byID[cur]
			if !ok || it.ParentID == "" {
				break
			}
			cur = it.ParentID
		}
	} else {
		for _, it := range entries {
			if it.OnPath {
				onChain[it.ID] = true
			}
		}
	}

	// attachableParents starts strictly from the current leaf chain.
	attachable := map[message.EntryID]bool{}
	for id := range onChain {
		attachable[id] = true
	}
	selected := map[message.EntryID]bool{}
	for _, it := range entries {
		if onChain[it.ID] {
			selected[it.ID] = true
		}
	}
	// Fixed-point inclusion of non-advancing notes attached to current branch notes.
	changed := true
	for changed {
		changed = false
		for _, it := range entries {
			if selected[it.ID] || it.Advance || it.ID == "" {
				continue
			}
			if attachable[it.ParentID] {
				selected[it.ID] = true
				attachable[it.ID] = true
				changed = true
			}
		}
	}
	out := make([]session.HistoryItem, 0, len(selected))
	for _, it := range entries {
		if selected[it.ID] {
			out = append(out, it)
		}
	}
	return out
}
