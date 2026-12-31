package coding

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/amu/gax/internal/providers"
	"github.com/amu/gax/sdk/extension"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
)

// TestColdIndexCoversCommands pins that the cold receipt index also answers
// evicted /command inputs (go-kernel K45 / G97): a retried command PromptID
// replays its recorded receipt and the command never runs a second time, while
// the same PromptID with different content conflicts.
func TestColdIndexCoversCommands(t *testing.T) {
	ctx := t.Context()
	var runs atomic.Int32
	_, cfg, dir := coldFileConfig(t, providers.Demo{})
	cfg.Commands = []extension.Command{{
		Name: "tick",
		Run: func(context.Context, extension.CommandContext, string) (extension.CommandResult, error) {
			runs.Add(1)
			return extension.CommandResult{Text: "ticked"}, nil
		},
	}}
	s := coldOpen(t, cfg, dir, "")

	in := session.Input{ID: message.PromptID("c1"), Route: session.Prompt, Text: "/tick"}
	first, err := s.Submit(ctx, in)
	if err != nil || first.Disposition != session.Handled {
		t.Fatalf("submit command: %+v %v", first, err)
	}
	if n := runs.Load(); n != 1 {
		t.Fatalf("command runs = %d, want 1", n)
	}

	evictFromHot(t, s, in.ID)

	replay, err := s.Submit(ctx, in)
	if err != nil || replay != first {
		t.Fatalf("cold command replay: %+v %v, want %+v", replay, err, first)
	}
	if n := runs.Load(); n != 1 {
		t.Fatalf("cold command replay ran the command again: %d runs", n)
	}
	if r, err := s.LookupInput(ctx, in.ID); err != nil || r != first {
		t.Fatalf("cold command lookup: %+v %v, want %+v", r, err, first)
	}
	if r, err := s.Submit(ctx, session.Input{ID: in.ID, Route: session.Prompt, Text: "/tick other"}); !errors.Is(err, session.ErrConflict) {
		t.Fatalf("same PromptID with different command content: %+v %v, want ErrConflict", r, err)
	}
	if n := runs.Load(); n != 1 {
		t.Fatalf("conflicting replay ran the command: %d runs", n)
	}
}
