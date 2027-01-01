package coding

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
	"github.com/amu/gax/sdk/session"
	"github.com/amu/gax/sdk/tool"
)

const toolOutputAwaitLimit = 15 * time.Second

// await polls cond until it holds and fails the test at the deadline, so no
// negative assertion depends on an unchecked sleep.
func await(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(toolOutputAwaitLimit)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func callsFinal(prefix, name string, n int) model.Final {
	parts := make([]message.Part, 0, n)
	for i := range n {
		parts = append(parts, message.Call{ID: message.CallID(fmt.Sprintf("%s-%d", prefix, i+1)), Name: name, Arguments: "{}"})
	}
	return model.Final{Stop: model.StopToolCalls, Assistant: message.Message{Role: "assistant", Parts: parts}}
}

func toolResults(t *testing.T, s *Session) []message.Result {
	t.Helper()
	page, err := s.HistoryPage(t.Context(), "", 100)
	if err != nil {
		t.Fatal(err)
	}
	var out []message.Result
	for _, e := range page.Entries {
		if e.Message == nil || e.Message.Role != "tool" {
			continue
		}
		for _, p := range e.Message.Parts {
			if r, ok := p.(message.Result); ok {
				out = append(out, r)
			}
		}
	}
	return out
}

func toolResultOf(t *testing.T, s *Session, call message.CallID) message.Result {
	t.Helper()
	for _, r := range toolResults(t, s) {
		if r.For == call {
			return r
		}
	}
	t.Fatalf("no tool result for %s", call)
	return message.Result{}
}

// noPutStore is a memory backend whose Blob publication always fails, so the
// explicit-truncation fallback of the per-slot cap is reachable: a session
// always has a Blob store, but the publish itself may fail (quota, I/O).
type noPutStore struct{ journal.MemoryBackend }

func (noPutStore) Put(context.Context, message.SessionID, string, io.Reader) (message.Blob, error) {
	return message.Blob{}, session.ErrUnsupported
}

// bigTool returns a fixed payload of size bytes.
type bigTool struct{ size int }

func (b *bigTool) Execute(_ context.Context, inv tool.Invocation, _ func(tool.Progress) error) (message.Result, error) {
	return message.Result{For: inv.Call.ID, Status: message.ResultOK, Text: strings.Repeat("x", b.size)}, nil
}

func bigRegistration(b *bigTool) tool.Registration {
	return tool.Registration{
		Name: "big", Schema: `{"type":"object"}`, Source: "test", Effect: tool.Read,
		New: func(message.SessionID) (tool.Tool, error) { return b, nil },
	}
}

// blockingTool counts its entries and then waits until released or canceled.
type blockingTool struct {
	entered atomic.Int32
}

func (b *blockingTool) Execute(ctx context.Context, inv tool.Invocation, _ func(tool.Progress) error) (message.Result, error) {
	b.entered.Add(1)
	<-ctx.Done()
	return message.Result{}, ctx.Err()
}

func blockingRegistration(b *blockingTool) tool.Registration {
	return tool.Registration{
		Name: "block", Schema: `{"type":"object"}`, Source: "test", Effect: tool.Read,
		New: func(message.SessionID) (tool.Tool, error) { return b, nil },
	}
}

// cancelProvider answers the first Generate with five blocking calls, the
// second with one immediate call and everything after with a text final.
type cancelProvider struct{ calls atomic.Int32 }

func (p *cancelProvider) Generate(ctx context.Context, _ model.Request, _ func(model.Delta) error) (model.Final, error) {
	if err := ctx.Err(); err != nil {
		return model.Final{}, err
	}
	switch p.calls.Add(1) {
	case 1:
		return callsFinal("block", "block", 5), nil
	case 2:
		return callFinal("fast-1", "fast", "{}"), nil
	}
	return textFinal("done"), nil
}

func openToolOutputSession(t *testing.T, cfg Config, interactive bool) *Session {
	t.Helper()
	s := openWith(t, cfg, OpenOptions{CWD: t.TempDir(), Interactive: interactive})
	snap, err := s.Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetWorkspaceEnabled(t.Context(), snap.WorkspaceID, true); err != nil {
		t.Fatal(err)
	}
	return s
}

// TestToolOutputSlotCapSpillsToBlob pins the §5.2 per-slot cap: a tool returning
// more than 8 MiB keeps at most 8 MiB of model-visible text, reports the true
// size in an explicit marker, exposes the full output through a Blob artifact
// when the publish succeeds (and says so when it fails), and keeps the tool's
// own status. The model's next request only sees the bounded text.
func TestToolOutputSlotCapSpillsToBlobK29(t *testing.T) {
	for _, tc := range []struct {
		name     string
		store    func() journal.MemoryBackend
		wantArt  int
		wantTail string
	}{
		{name: "blob_store", store: journal.NewMemory, wantArt: 1, wantTail: "; full output in Artifacts blob "},
		{name: "blob_publish_fails", store: func() journal.MemoryBackend { return &noPutStore{MemoryBackend: journal.NewMemory()} }, wantArt: 0, wantTail: "; full output not retained]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			mem := tc.store()
			total := toolOutputSlotLimit + 1<<20
			big := &bigTool{size: total}
			p := &queuedProvider{}
			cfg := scriptedConfig(mem, p, []tool.Registration{bigRegistration(big)})
			cfg.Blobs = mem
			cfg.Loop.MaxTokens = 64 << 20
			s := openToolOutputSession(t, cfg, false)
			p.push(callFinal("big-1", "big", "{}"), textFinal("done"))

			r, err := s.Submit(ctx, session.Input{ID: "p1", Route: session.Prompt, Text: "go"})
			if err != nil || r.Run == "" {
				t.Fatal(r, err)
			}
			if res, err := s.WaitRun(ctx, r.Run); err != nil || res.Outcome != session.RunCompleted {
				t.Fatalf("run: %+v %v", res, err)
			}

			got := toolResultOf(t, s, "big-1")
			if got.Status != message.ResultOK {
				t.Fatalf("overflow must keep the tool's status, got %q", got.Status)
			}
			if len(got.Text) > toolOutputSlotLimit {
				t.Fatalf("slot retains %d bytes, cap is %d", len(got.Text), toolOutputSlotLimit)
			}
			wantHead := fmt.Sprintf("[output truncated: %d bytes produced, slot limit %d", total, toolOutputSlotLimit)
			if !strings.HasPrefix(got.Text, wantHead) || !strings.Contains(got.Text, tc.wantTail) {
				t.Fatalf("marker must state the true size and where the output went, head: %.200q", got.Text)
			}
			if len(got.Artifacts) != tc.wantArt {
				t.Fatalf("artifacts = %d, want %d", len(got.Artifacts), tc.wantArt)
			}
			if tc.wantArt == 1 {
				rc, err := cfg.Blobs.OpenBlob(ctx, s.id, got.Artifacts[0])
				if err != nil {
					t.Fatal(err)
				}
				data, err := io.ReadAll(rc)
				rc.Close()
				if err != nil || len(data) != total || len(bytes.Trim(data, "x")) != 0 {
					t.Fatalf("artifact must hold the complete output: %d bytes, err=%v", len(data), err)
				}
			}

			p.mu.Lock()
			reqs := slices.Clone(p.requests)
			p.mu.Unlock()
			if len(reqs) != 2 {
				t.Fatalf("requests = %d, want 2", len(reqs))
			}
			last := reqs[1].History[len(reqs[1].History)-1]
			visible, ok := last.Parts[0].(message.Result)
			if !ok || len(visible.Text) > toolOutputSlotLimit || !strings.HasPrefix(visible.Text, wantHead) {
				t.Fatalf("model must see the bounded text only: %T %.200q", last.Parts[0], visible.Text)
			}
		})
	}
}

// TestCompletionBufferStopsDispatchUntilCommit pins the §5.2 session budget:
// four outstanding slots exhaust the 32 MiB reservation (4 × 8 MiB), so a fifth
// slot is not dispatched until one of them commits its result. Approval
// responses and queries are still answered while the fifth slot waits.
func TestCompletionBufferStopsDispatchUntilCommitK29(t *testing.T) {
	ctx := t.Context()
	exec := &countingTool{name: "run_cmd"}
	p := &queuedProvider{}
	cfg := scriptedConfig(journal.NewMemory(), p, []tool.Registration{toolRegistration(exec, tool.Exec)})
	cfg.ApprovalTimeout = time.Minute
	cfg.MaxToolConcurrencyPerSession = 8
	s := openToolOutputSession(t, cfg, true)
	p.push(callsFinal("cmd", "run_cmd", 5), textFinal("done"))

	r, err := s.Submit(ctx, session.Input{ID: "p1", Route: session.Prompt, Text: "go"})
	if err != nil || r.Run == "" {
		t.Fatal(r, err)
	}

	// Every slot needs approval: four hold the whole budget at their gates,
	// the fifth is parked waiting for a reservation and cannot reach its gate.
	var held []string
	await(t, "four reservations held and fifth slot parked", func() bool {
		used, waiting := s.completionReserved()
		if used != toolOutputSessionLimit || waiting != 1 {
			return false
		}
		snap, err := s.Snapshot(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(snap.Questions) == 4 {
			held = make([]string, 0, 4)
			for _, q := range snap.Questions {
				held = append(held, q.ID)
			}
			slices.Sort(held)
		}
		return held != nil
	})
	if exec.calls.Load() != 0 {
		t.Fatalf("nothing was approved, yet %d slots executed", exec.calls.Load())
	}

	// Control plane while the fifth slot waits: a query and an approval reply.
	promptly, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if _, err := s.Snapshot(promptly); err != nil {
		t.Fatalf("Snapshot while budget full: %v", err)
	}
	if err := s.Respond(promptly, session.Response{RequestID: held[0], Decision: "deny"}); err != nil {
		t.Fatalf("Respond while budget full: %v", err)
	}

	// The committed denial frees one reservation; only then does the parked
	// slot take it and reach its own gate.
	var fifth string
	await(t, "fifth slot dispatched after one commit", func() bool {
		used, waiting := s.completionReserved()
		if used != toolOutputSessionLimit || waiting != 0 {
			return false
		}
		snap, err := s.Snapshot(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, q := range snap.Questions {
			if !slices.Contains(held, q.ID) {
				fifth = q.ID
			}
		}
		return fifth != ""
	})
	if exec.calls.Load() != 0 {
		t.Fatalf("fifth slot executed without approval: %d calls", exec.calls.Load())
	}

	// Approval is answered again; the fifth slot runs and the rest is denied
	// so the batch completes and the whole budget is released.
	if err := s.Respond(promptly, session.Response{RequestID: fifth, Decision: "allow"}); err != nil {
		t.Fatal(err)
	}
	await(t, "fifth slot executed", func() bool { return exec.calls.Load() == 1 })
	for _, id := range held[1:] {
		if err := s.Respond(ctx, session.Response{RequestID: id, Decision: "deny"}); err != nil {
			t.Fatal(err)
		}
	}
	if res, err := s.WaitRun(ctx, r.Run); err != nil || res.Outcome != session.RunCompleted {
		t.Fatalf("run: %+v %v", res, err)
	}
	if used, waiting := s.completionReserved(); used != 0 || waiting != 0 {
		t.Fatalf("budget must be free after the batch: used=%d waiting=%d", used, waiting)
	}
	var ok, denied int
	for _, r := range toolResults(t, s) {
		switch r.Status {
		case message.ResultOK:
			ok++
		case message.ResultDenied:
			denied++
		}
	}
	if ok != 1 || denied != 4 {
		t.Fatalf("results: %d ok (want the one approved slot), %d denied (want the four denied)", ok, denied)
	}
}

// TestCompletionBufferReleasedOnRunCancel pins that canceling a run frees the
// reservations of its outstanding slots, including a slot parked waiting for
// one, and that Abort is still answered while such a slot waits; the next run
// dispatches immediately because nothing leaked.
func TestCompletionBufferReleasedOnRunCancel(t *testing.T) {
	ctx := t.Context()
	block := &blockingTool{}
	fast := &countingTool{name: "fast"}
	p := &cancelProvider{}
	cfg := scriptedConfig(journal.NewMemory(), p, []tool.Registration{blockingRegistration(block), toolRegistration(fast, tool.Read)})
	cfg.MaxToolConcurrencyPerSession = 8
	s := openToolOutputSession(t, cfg, false)

	r1, err := s.Submit(ctx, session.Input{ID: "p1", Route: session.Prompt, Text: "first"})
	if err != nil || r1.Run == "" {
		t.Fatal(r1, err)
	}
	await(t, "four slots running and fifth parked", func() bool {
		used, waiting := s.completionReserved()
		return block.entered.Load() == 4 && used == toolOutputSessionLimit && waiting == 1
	})

	promptly, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if res, err := s.Abort(promptly, r1.Run, session.Interrupt); err != nil {
		t.Fatalf("Abort while a slot waits for the budget: %+v %v", res, err)
	}
	if res, err := s.WaitRun(ctx, r1.Run); err != nil || res.Outcome != session.RunStopped {
		t.Fatalf("run: %+v %v", res, err)
	}
	await(t, "reservations released after cancel", func() bool {
		used, waiting := s.completionReserved()
		return used == 0 && waiting == 0
	})
	for _, id := range []message.CallID{"block-1", "block-2", "block-3", "block-4", "block-5"} {
		if got := toolResultOf(t, s, id); got.Status != message.ResultCanceled {
			t.Fatalf("%s must be paired as canceled, got %+v", id, got)
		}
	}

	// A new run dispatches its slot without waiting on anything left over.
	r2, err := s.Submit(ctx, session.Input{ID: "p2", Route: session.Prompt, Text: "second"})
	if err != nil || r2.Run == "" || r2.Run == r1.Run {
		t.Fatal(r2, err)
	}
	await(t, "next run's slot dispatched", func() bool { return fast.calls.Load() == 1 })
	if _, waiting := s.completionReserved(); waiting != 0 {
		t.Fatalf("next run had to wait for the budget: %d waiting", waiting)
	}
	if res, err := s.WaitRun(ctx, r2.Run); err != nil || res.Outcome != session.RunCompleted {
		t.Fatalf("run: %+v %v", res, err)
	}
	if used, _ := s.completionReserved(); used != 0 {
		t.Fatalf("budget after the run: used=%d", used)
	}
}
