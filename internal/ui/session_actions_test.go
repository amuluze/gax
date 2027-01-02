package ui

import (
	"testing"

	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
)

// TestUnknownTargetEntryUsesEventResultEntryK39 pins the UI half of the
// EventTool.ResultEntry contract: the unknown-hold card becomes live from the
// EventTool channel before the EventMessage carrying the result entry reaches
// HistSig. During that window UnknownTargetEntry must resolve the target from
// the event (not from history), so 记录核实结果 works on the first click.
func TestUnknownTargetEntryUsesEventResultEntryK39(t *testing.T) {
	fp, obs, _, ctrl := newBaseController(t, "i1", 5)
	defer ctrl.CloseOnUI()
	push := func(seq uint64, kind session.EventKind, payload session.EventPayload) {
		obs.push(session.Event{Stamp: baseStamp("i1", seq, "gen1", 1, "L1", 1), Kind: kind, Payload: payload})
	}

	// Before any tool result: no target.
	if got := ctrl.UnknownTargetEntry("c1"); got != "" {
		t.Fatalf("before any result: target = %q, want empty", got)
	}

	// Window under test: terminal EventTool lands (with ResultEntry) while the
	// result entry is NOT yet in HistSig.
	push(6, session.EventTool, session.ToolEvent{
		Card:        session.Card{Key: "c1", Kind: "tool", Status: "unknown", Preview: "c1"},
		Result:      &message.Result{For: "c1", Status: message.ResultUnknown, Text: "unknown"},
		ResultEntry: "entry-res-c1",
	})
	pumpUntil(t, fp, "terminal tool event applied", func() bool { return ctrl.cursor.Seq == 6 })
	if r, ok := ctrl.ToolOutSig.Peek()["c1"]; !ok || r.Status != message.ResultUnknown {
		t.Fatalf("tool result not projected: %+v", ctrl.ToolOutSig.Peek())
	}
	for _, h := range ctrl.HistSig.Peek() {
		if h.ID == "entry-res-c1" {
			t.Fatalf("test setup: result entry must not be in history during the window")
		}
	}
	if got := ctrl.UnknownTargetEntry("c1"); got != "entry-res-c1" {
		t.Fatalf("during event-before-history window: target = %q, want entry-res-c1 from the event", got)
	}
	// Unrelated callID must not borrow the event's entry (no fallback match on For).
	if got := ctrl.UnknownTargetEntry("c-other"); got != "" {
		t.Fatalf("unrelated callID during window: target = %q, want empty (event entry belongs to c1)", got)
	}

	// History catches up: the result entry arrives. Both the direct match and
	// the history lookup now agree.
	push(7, session.EventMessage, session.MessageEvent{
		Version: 1, Entry: "entry-res-c1", Kind: "text", Block: 0,
		Final: &message.Message{Role: "tool", Parts: []message.Part{message.Result{For: "c1", Status: message.ResultUnknown}}},
	})
	pumpUntil(t, fp, "result entry in history", func() bool { return histHasUnknownResultFor(ctrl, "c1") })
	if got := ctrl.UnknownTargetEntry("c1"); got != "entry-res-c1" {
		t.Fatalf("after history caught up: target = %q, want entry-res-c1", got)
	}

	// A history-driven rebuild drops the event bridge; the history lookup still
	// resolves the target (that is the only source after a rebuild).
	ctrl.rebuildCardsFromHistoryOnUI()
	if got := ctrl.UnknownTargetEntry("c1"); got != "entry-res-c1" {
		t.Fatalf("after rebuildCardsFromHistory: target = %q, want entry-res-c1 via history", got)
	}
}

// TestUnknownTargetEntryHistoryFallbackWithoutResultEntry pins backward
// compatibility: a ToolEvent without ResultEntry (older producer) still
// resolves through the history lookup once the entry arrives, and reports no
// target before that.
func TestUnknownTargetEntryHistoryFallbackWithoutResultEntry(t *testing.T) {
	fp, obs, _, ctrl := newBaseController(t, "i1", 5)
	defer ctrl.CloseOnUI()
	push := func(seq uint64, kind session.EventKind, payload session.EventPayload) {
		obs.push(session.Event{Stamp: baseStamp("i1", seq, "gen1", 1, "L1", 1), Kind: kind, Payload: payload})
	}
	push(6, session.EventTool, session.ToolEvent{
		Card:   session.Card{Key: "c1", Kind: "tool", Status: "unknown", Preview: "c1"},
		Result: &message.Result{For: "c1", Status: message.ResultUnknown},
	})
	pumpUntil(t, fp, "terminal tool event applied", func() bool { return ctrl.cursor.Seq == 6 })
	if got := ctrl.UnknownTargetEntry("c1"); got != "" {
		t.Fatalf("no ResultEntry and not in history: target = %q, want empty", got)
	}
	push(7, session.EventMessage, session.MessageEvent{
		Version: 1, Entry: "entry-res-c1", Kind: "text", Block: 0,
		Final: &message.Message{Role: "tool", Parts: []message.Part{message.Result{For: "c1", Status: message.ResultUnknown}}},
	})
	pumpUntil(t, fp, "result entry in history", func() bool { return histHasUnknownResultFor(ctrl, "c1") })
	if got := ctrl.UnknownTargetEntry("c1"); got != "entry-res-c1" {
		t.Fatalf("history fallback: target = %q, want entry-res-c1", got)
	}
}
