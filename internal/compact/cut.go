// Package compact selects cumulative compaction cut points on complete turn
// boundaries and validates monotonic coversUpTo advancement.
package compact

import (
	"errors"
	"unicode/utf8"

	"github.com/amu/gax/internal/history"
	"github.com/amu/gax/sdk/message"
)

var ErrNoCut = errors.New("compact: no beneficial cut boundary")

type Plan struct {
	CoversUpTo    message.EntryID
	PrevCover     message.EntryID
	PrevSummary   string
	SummaryInput  []message.Message // previous summary (once) + incremental messages after PrevCover
	ProjectedBase int64             // estimated tokens of current full projection
}

// LatestCover returns coversUpTo and Summary of the latest valid cumulative
// compaction attached to leaf's current path, mirroring history.ProjectMessages.
func LatestCover(entries []history.Entry, leaf message.EntryID) (message.EntryID, string) {
	if leaf == "" {
		return "", ""
	}
	g, err := history.Build(entries)
	if err != nil {
		return "", ""
	}
	path := g.Path(leaf)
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
		if covPos > parPos || covPos <= bestCoverPos {
			continue
		}
		bestCoverPos = covPos
		bestIdx = i
	}
	if bestIdx < 0 {
		return "", ""
	}
	return entries[bestIdx].CoversUpTo, entries[bestIdx].Summary
}

// ChoosePlan picks the furthest coversUpTo that ends a complete model turn
// (non-tool assistant reply or a complete tool-result batch), is strictly after
// any previous coversUpTo on the path, precedes every protected entry (e.g.
// unconsumed job notes), and leaves at least keepRecentTurns complete turn
// boundaries after the cut.
func ChoosePlan(entries []history.Entry, leaf message.EntryID, keepRecentTurns int, protected map[message.EntryID]bool) (Plan, error) {
	if keepRecentTurns < 0 {
		keepRecentTurns = 0
	}
	g, err := history.Build(entries)
	if err != nil {
		return Plan{}, err
	}
	path := g.Path(leaf)
	if len(path) == 0 {
		return Plan{}, ErrNoCut
	}
	prevCover, prevSummary := LatestCover(entries, leaf)
	prevPos := -1
	if prevCover != "" {
		for i, pe := range path {
			if pe.ID == prevCover {
				prevPos = i
				break
			}
		}
		if prevPos < 0 {
			return Plan{}, ErrNoCut
		}
	}

	batchTotal := map[uint64]int{}
	for _, pe := range path {
		if pe.Advance && pe.Type == "message" && pe.Message != nil {
			if pe.Message.Role == "assistant" {
				for _, p := range pe.Message.Parts {
					if _, ok := p.(message.Call); ok {
						batchTotal[pe.Batch]++
					}
				}
			}
		}
	}
	batchSeen := map[uint64]int{}
	var turnEnds []int
	for i, pe := range path {
		if !pe.Advance || pe.Type != "message" || pe.Message == nil {
			continue
		}
		switch pe.Message.Role {
		case "assistant":
			hasCalls := false
			for _, p := range pe.Message.Parts {
				if _, ok := p.(message.Call); ok {
					hasCalls = true
					break
				}
			}
			if !hasCalls {
				turnEnds = append(turnEnds, i)
			}
		case "tool":
			batchSeen[pe.Batch]++
			if batchTotal[pe.Batch] > 0 && batchSeen[pe.Batch] == batchTotal[pe.Batch] {
				turnEnds = append(turnEnds, i)
			}
		}
	}

	protectedBefore := len(path)
	for i, pe := range path {
		if protected != nil && protected[pe.ID] && i < protectedBefore {
			protectedBefore = i
		}
	}

	chosen := -1
	for _, p := range turnEnds {
		if p <= prevPos || p >= protectedBefore {
			continue
		}
		remainingTurns := 0
		for _, te := range turnEnds {
			if te > p {
				remainingTurns++
			}
		}
		if remainingTurns >= keepRecentTurns {
			chosen = p
		}
	}
	if chosen < 0 {
		return Plan{}, ErrNoCut
	}
	cover := path[chosen].ID
	var summaryIn []message.Message
	if prevCover != "" {
		summaryIn = append(summaryIn, message.Message{Role: "user", Parts: []message.Part{message.Text(prevSummary)}})
	}
	inc, err := history.ProjectRange(entries, prevCover, cover)
	if err != nil {
		return Plan{}, err
	}
	summaryIn = append(summaryIn, inc...)
	full, err := history.ProjectMessages(entries, leaf)
	if err != nil {
		return Plan{}, err
	}
	return Plan{CoversUpTo: cover, PrevCover: prevCover, PrevSummary: prevSummary, SummaryInput: summaryIn, ProjectedBase: EstimateMessages(full)}, nil
}

// ProspectiveProjection returns what history.ProjectMessages produces with a
// compaction covering cover appended at parent.
func ProspectiveProjection(entries []history.Entry, leaf message.EntryID, cover, parent message.EntryID, summary string) ([]message.Message, error) {
	cp := make([]history.Entry, len(entries), len(entries)+1)
	copy(cp, entries)
	cp = append(cp, history.Entry{ID: "__prospective_compaction__", Type: "compaction", ParentID: parent, CoversUpTo: cover, Summary: summary})
	return history.ProjectMessages(cp, leaf)
}

func EstimateMessages(msgs []message.Message) int64 {
	var n int64
	for _, m := range msgs {
		for _, p := range m.Parts {
			switch v := p.(type) {
			case message.Text:
				n += int64(utf8.RuneCountInString(string(v)))
			case message.Call:
				n += int64(utf8.RuneCountInString(v.Name + v.Arguments))
			case message.Result:
				n += int64(utf8.RuneCountInString(v.Text))
			case message.Attachment:
				n += 1
			}
		}
	}
	return n
}
