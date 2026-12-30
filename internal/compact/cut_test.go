package compact

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/amu/gax/internal/history"
	"github.com/amu/gax/sdk/message"
)

func conv() []history.Entry {
	var out []history.Entry
	prev := message.EntryID("")
	add := func(e history.Entry) {
		e.ParentID = prev
		e.Advance = true
		if e.Type == "" {
			e.Type = "message"
		}
		out = append(out, e)
		prev = e.ID
	}
	for turn := 0; turn < 6; turn++ {
		batch := uint64(turn + 1)
		add(history.Entry{ID: message.EntryID(fmt.Sprintf("u%d", turn)), Message: &message.Message{Role: "user", Parts: []message.Part{message.Text(fmt.Sprintf("prompt turn %d padding body for compaction", turn))}}})
		if turn%2 == 1 {
			add(history.Entry{ID: message.EntryID(fmt.Sprintf("a%d", turn)), Batch: batch, Message: &message.Message{Role: "assistant", Parts: []message.Part{message.Call{ID: message.CallID(fmt.Sprintf("c%d", turn)), Name: "read", Arguments: "{}"}}}})
			add(history.Entry{ID: message.EntryID(fmt.Sprintf("t%d", turn)), Batch: batch, Message: &message.Message{Role: "tool", Parts: []message.Part{message.Result{For: message.CallID(fmt.Sprintf("c%d", turn)), Status: message.ResultOK, Text: "tool result body"}}}})
			continue
		}
		add(history.Entry{ID: message.EntryID(fmt.Sprintf("a%d", turn)), Message: &message.Message{Role: "assistant", Parts: []message.Part{message.Text(fmt.Sprintf("assistant answer %d long text body", turn))}}})
	}
	return out
}

func TestChoosePlanCompleteToolBoundaryAndSecondInheritance(t *testing.T) {
	entries := conv()
	plan, err := ChoosePlan(entries, entries[len(entries)-1].ID, 2, nil)
	if err != nil {
		t.Fatal(err)
	}
	// ChoosePlan must cover complete tool batch (assistant a3 + tool t3 both covered or both uncovered).
	projected, err := ProspectiveProjection(entries, entries[len(entries)-1].ID, plan.CoversUpTo, entries[len(entries)-1].ID, "SUMMARY_ONE")
	if err != nil {
		t.Fatalf("prospective projection broke tool pairing: %v", err)
	}
	if len(projected) == 0 || string(projected[0].Parts[0].(message.Text)) != "SUMMARY_ONE" {
		t.Fatalf("first projected message must be summary: %+v", projected)
	}
	// Append first compaction as side entry on current leaf.
	leaf0 := findPathLeaf(t, entries)
	entries = append(entries, history.Entry{ID: "c1", Type: "compaction", Advance: false, ParentID: leaf0, CoversUpTo: plan.CoversUpTo, Summary: "SUMMARY_ONE"})
	// Append two more complete turns so a second compaction can advance past first.
	leaf := leaf0
	for _, turn := range []int{6, 7} {
		id := message.EntryID(fmt.Sprintf("u%d", turn))
		entries = append(entries, history.Entry{ID: id, ParentID: leaf, Advance: true, Type: "message", Message: &message.Message{Role: "user", Parts: []message.Part{message.Text(fmt.Sprintf("next user turn %d new content to compress", turn))}}})
		leaf = id
		aid := message.EntryID(fmt.Sprintf("a%d", turn))
		entries = append(entries, history.Entry{ID: aid, ParentID: leaf, Advance: true, Type: "message", Message: &message.Message{Role: "assistant", Parts: []message.Part{message.Text(fmt.Sprintf("next assistant answer %d verbose content", turn))}}})
		leaf = aid
	}
	plan2, err := ChoosePlan(entries, leaf, 2, nil)
	if err != nil {
		t.Fatal(err)
	}
	if plan2.PrevCover != plan.CoversUpTo || plan2.PrevSummary != "SUMMARY_ONE" {
		t.Fatalf("second plan must inherit previous summary: %+v", plan2)
	}
	if plan2.CoversUpTo == plan.CoversUpTo {
		t.Fatal("second coversUpTo must strictly advance")
	}
	if len(plan2.SummaryInput) < 2 {
		t.Fatalf("expected prior summary + incremental messages, got %d", len(plan2.SummaryInput))
	}
	firstTxt := string(plan2.SummaryInput[0].Parts[0].(message.Text))
	if firstTxt != "SUMMARY_ONE" {
		t.Fatalf("first summary input item should be prior summary, got %q", firstTxt)
	}
	summaryCount := 0
	for _, m := range plan2.SummaryInput {
		for _, p := range m.Parts {
			if s, ok := p.(message.Text); ok && strings.Contains(string(s), "SUMMARY_ONE") {
				summaryCount++
			}
		}
	}
	if summaryCount != 1 {
		t.Fatalf("prior summary must appear exactly once, got %d", summaryCount)
	}
}

func findPathLeaf(t *testing.T, entries []history.Entry) message.EntryID {
	t.Helper()
	// Last parent-linked entry (append order tracks path here).
	for i := len(entries) - 1; i >= 0; i-- {
		if entries[i].Advance {
			return entries[i].ID
		}
	}
	return ""
}

func TestChoosePlanProtectedAndHistoryItemCoversUpTo(t *testing.T) {
	entries := conv()
	leaf := entries[len(entries)-1].ID
	plan, err := ChoosePlan(entries, leaf, 2, map[message.EntryID]bool{"a2": true})
	if err != nil {
		t.Fatal(err)
	}
	g, _ := history.Build(entries)
	path := g.Path(leaf)
	for i, pe := range path {
		if pe.ID == plan.CoversUpTo && i > 0 {
			for _, prev := range path[:i] {
				if prev.ID == "a2" {
					t.Fatal("protected entry was covered by compaction cut")
				}
			}
		}
	}
	// Insufficient history for cut -> ErrNoCut.
	if _, err := ChoosePlan(entries[:2], entries[1].ID, 2, nil); !errors.Is(err, ErrNoCut) {
		t.Fatalf("expected ErrNoCut, got %v", err)
	}
	// CoversUpTo survives session.HistoryItem conversion (used by Session history cache).
	ce := history.Entry{ID: "comp", Type: "compaction", ParentID: leaf, CoversUpTo: plan.CoversUpTo, Summary: "s"}
	round := history.FromHistoryItem(history.ToHistoryItem(ce))
	if round.CoversUpTo != plan.CoversUpTo || round.Summary != "s" || round.Type != "compaction" {
		t.Fatalf("CoversUpTo lost in HistoryItem conversion: %+v", round)
	}
}
