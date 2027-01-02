package sdk_test

import (
	"context"
	"errors"
	"testing"

	"github.com/amu/gax/sdk"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
	"github.com/amu/gax/sdk/session"
	"github.com/amu/gax/sdk/tool"
)

// TestToolEventCarriesResultEntryK39 pins the EventTool contract addition:
// a ToolEvent with a non-nil Result also carries ResultEntry, the ID of the
// history entry holding that result. The UI's RecordVerification targets that
// entry; without it the UI has to wait for the result entry to reach HistoryPage
// and look it up by Result.For, during which the unknown-hold card is already
// live and the save action reports "未找到待核实的工具结果".
func TestToolEventCarriesResultEntryK39(t *testing.T) {
	dataDir, cwd := t.TempDir(), t.TempDir()
	m := &scriptModel{}
	m.push(func(context.Context, model.Request) (model.Final, error) {
		return toolCallsFinal(
			message.Call{ID: "c-ok", Name: "ok_tool", Arguments: `{"x":1}`},
			message.Call{ID: "c-unk", Name: "unk_tool", Arguments: `{"x":1}`},
		), nil
	})
	m.push(func(_ context.Context, req model.Request) (model.Final, error) {
		return textEndFinal("done"), nil
	})
	regs := []tool.Registration{
		{
			Name: "ok_tool", Source: "test-g100", Effect: tool.Read, Description: "ok", Schema: `{"type":"object","properties":{"x":{"type":"number"}}}`,
			New: func(message.SessionID) (tool.Tool, error) {
				return toolFunc(func(ctx context.Context, _ tool.Invocation, _ func(tool.Progress) error) (message.Result, error) {
					return message.Result{Status: message.ResultOK, Text: "fine"}, nil
				}), nil
			},
		},
		{
			Name: "unk_tool", Source: "test-g100", Effect: tool.Write, Description: "unknown outcome", Schema: `{"type":"object","properties":{"x":{"type":"number"}}}`,
			New: func(message.SessionID) (tool.Tool, error) {
				return toolFunc(func(ctx context.Context, _ tool.Invocation, progress func(tool.Progress) error) (message.Result, error) {
					_ = progress(tool.Progress{SideEffectStarted: true, Summary: "partial write"})
					return message.Result{}, errors.New("simulated write failure with unknown result")
				}), nil
			},
		},
	}
	s := openScriptedSession(t, dataDir, cwd, m, func(o *sdk.Options, _ *sdk.OpenOptions) {
		o.Tools = regs
	})
	enableToolsForTest(t, s)
	ctx := t.Context()
	snap, err := s.Observer().Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	sub, err := s.Observer().Subscribe(ctx, snap.Stamp.At)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	if _, err := s.Control().Submit(ctx, session.Input{ID: "g100-run", Route: session.Prompt, Text: "run two tools"}); err != nil {
		t.Fatal(err)
	}

	// Collect EventTool payloads until the run settles (one settled event).
	var finals []session.ToolEvent
	settled := false
	for !settled {
		ev, err := sub.Next(ctx)
		if err != nil {
			t.Fatal(err)
		}
		switch p := ev.Payload.(type) {
		case session.ToolEvent:
			if p.Result != nil {
				finals = append(finals, p)
			}
		case session.SettledEvent:
			settled = true
		}
	}
	if len(finals) != 2 {
		t.Fatalf("got %d terminal ToolEvents, want 2 (one per slot)", len(finals))
	}

	// Expected mapping from the durable history: Result.For -> holding entry.
	want := map[message.CallID]message.EntryID{}
	for _, it := range openPages(t, s) {
		if it.Message == nil || it.Message.Role != "tool" {
			continue
		}
		for _, p := range it.Message.Parts {
			if r, ok := p.(message.Result); ok {
				want[r.For] = it.ID
			}
		}
	}
	if len(want) != 2 {
		t.Fatalf("durable history has %d tool results, want 2", len(want))
	}
	for _, te := range finals {
		if te.ResultEntry == "" {
			t.Fatalf("ToolEvent for call %q has Result but empty ResultEntry", te.Card.Key)
		}
		if te.ResultEntry != want[te.Result.For] {
			t.Fatalf("ToolEvent for call %q: ResultEntry=%q, want the history entry %q", te.Card.Key, te.ResultEntry, want[te.Result.For])
		}
	}
	// Pending (pre-result) ToolEvents carry no ResultEntry: it does not exist yet.
	if te := finals[0]; te.Card.Key == "" {
		t.Fatalf("terminal ToolEvent lost its card key: %+v", te)
	}
}
