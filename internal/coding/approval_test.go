package coding

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
	"github.com/amu/gax/sdk/session"
	"github.com/amu/gax/sdk/tool"
)

type queuedProvider struct {
	mu       sync.Mutex
	steps    []model.Final
	requests []model.Request
}

func (p *queuedProvider) push(f ...model.Final) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.steps = append(p.steps, f...)
}

func (p *queuedProvider) Generate(ctx context.Context, req model.Request, emit func(model.Delta) error) (model.Final, error) {
	if err := ctx.Err(); err != nil {
		return model.Final{}, err
	}
	p.mu.Lock()
	if len(p.steps) == 0 {
		p.mu.Unlock()
		return model.Final{}, &model.Error{Category: model.ErrorModelUnavailable}
	}
	f := p.steps[0]
	p.steps = p.steps[1:]
	p.requests = append(p.requests, req)
	p.mu.Unlock()
	for _, part := range f.Assistant.Parts {
		if text, ok := part.(message.Text); ok && emit != nil {
			if err := emit(model.Delta{Kind: "text", Fragment: string(text)}); err != nil {
				return f, err
			}
		}
	}
	return f, nil
}

func callFinal(id message.CallID, name, args string) model.Final {
	return model.Final{
		Stop: model.StopToolCalls,
		Assistant: message.Message{Role: "assistant", Parts: []message.Part{
			message.Call{ID: id, Name: name, Arguments: args},
		}},
	}
}

func textFinal(text string) model.Final {
	return model.Final{Stop: model.StopEnd, Assistant: message.Message{Role: "assistant", Parts: []message.Part{message.Text(text)}}}
}

type countingTool struct {
	name            string
	calls           atomic.Int32
	err             error
	sideEffectFirst bool
	needsConfirm    bool
	entered         chan struct{}
	release         chan struct{}
}

func (t *countingTool) Execute(ctx context.Context, inv tool.Invocation, progress func(tool.Progress) error) (message.Result, error) {
	if t.entered != nil {
		close(t.entered)
	}
	if t.release != nil {
		select {
		case <-t.release:
		case <-ctx.Done():
			return message.Result{}, ctx.Err()
		}
	}
	if t.sideEffectFirst && progress != nil {
		_ = progress(tool.Progress{SideEffectStarted: true})
	}
	if t.err != nil {
		return message.Result{}, t.err
	}
	t.calls.Add(1)
	return message.Result{For: inv.Call.ID, Status: message.ResultOK, Text: "executed " + inv.Call.Name}, nil
}

func toolRegistration(t *countingTool, effect tool.Effect) tool.Registration {
	return tool.Registration{
		Name: t.name, Schema: `{"type":"object","properties":{"path":{"type":"string"}}}`, Source: "test", Effect: effect,
		Approval: tool.Approval{NeedsConfirm: t.needsConfirm},
		Resources: func(call message.Call) ([]tool.Resource, error) {
			args, err := decodeArgs(call.Arguments)
			if err != nil {
				return nil, err
			}
			if p, ok := args["path"].(string); ok && p != "" {
				return []tool.Resource{{Kind: "path", Key: p}}, nil
			}
			return nil, nil
		},
		New: func(message.SessionID) (tool.Tool, error) { return t, nil },
	}
}

func decodeArgs(raw string) (map[string]any, error) {
	// Tests use a full JSON object with a fixed path value.
	var out map[string]any
	if len(raw) < 2 || raw[0] != '{' || raw[len(raw)-1] != '}' {
		return nil, errors.New("invalid args")
	}
	out = map[string]any{}
	if raw == "{}" {
		return out, nil
	}
	const prefix = `{"path":"`
	if len(raw) > len(prefix) && raw[:len(prefix)] == prefix {
		out["path"] = raw[len(prefix) : len(raw)-2]
		return out, nil
	}
	return nil, errors.New("unsupported test args")
}

func lastToolResult(t *testing.T, s *Session) message.Result {
	t.Helper()
	page, err := s.HistoryPage(t.Context(), "", 100)
	if err != nil {
		t.Fatal(err)
	}
	var out *message.Result
	for _, e := range page.Entries {
		if e.Message == nil || e.Message.Role != "tool" {
			continue
		}
		for _, p := range e.Message.Parts {
			if r, ok := p.(message.Result); ok {
				cp := r
				out = &cp
			}
		}
	}
	if out == nil {
		t.Fatal("no tool result history entry")
	}
	return *out
}

func waitQuestion(t *testing.T, s *Session, after session.Cursor) (session.Interaction, session.Subscription) {
	t.Helper()
	sub, err := s.Subscribe(t.Context(), after)
	if err != nil {
		t.Fatal(err)
	}
	for {
		e, err := sub.Next(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if ev, ok := e.Payload.(session.InteractionEvent); ok && !ev.Resolved {
			return ev.Interaction, sub
		}
	}
}

func TestWorkspaceAndWriteApprovalK34S3(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	write := &countingTool{name: "write_file"}
	execTool := &countingTool{name: "run_cmd"}
	b := journal.NewMemory()
	p := &queuedProvider{}
	cfg := scriptedConfig(b, p, []tool.Registration{toolRegistration(write, tool.Write), toolRegistration(execTool, tool.Exec)})
	cfg.ApprovalFloor = session.ApprovalWrite
	s := openWith(t, cfg, OpenOptions{CWD: dir, Interactive: false})
	snap, err := s.Snapshot(ctx)
	if err != nil || snap.WorkspaceID == "" || snap.WorkspaceEnabled || snap.ApprovalMode != session.ApprovalWrite || snap.ApprovalFloor != session.ApprovalWrite {
		t.Fatal(snap, err)
	}
	if _, err := s.SetApprovalMode(ctx, session.ApprovalYolo); !errors.Is(err, session.ErrConflict) {
		t.Fatal(err)
	}
	if _, err := s.SetWorkspaceEnabled(ctx, "wrong", true); !errors.Is(err, session.ErrWorkspaceChanged) {
		t.Fatal(err)
	}
	// Non-read tools are denied before workspace authorization, even with
	// Interactive=false and the default write mode.
	args := `{"path":"` + filepath.Join(dir, "a.txt") + `"}`
	p.push(callFinal("c0", "write_file", args), textFinal("done"))
	r, err := s.Submit(ctx, session.Input{ID: "p0", Route: session.Prompt, Text: "write"})
	if err != nil {
		t.Fatal(err)
	}
	if res, err := s.WaitRun(ctx, r.Run); err != nil || res.Outcome != session.RunCompleted {
		t.Fatal(res, err)
	}
	_, _ = s.WaitForSettled(ctx)
	if write.calls.Load() != 0 {
		t.Fatal("tool ran before workspace enable")
	}
	res := lastToolResult(t, s)
	if res.Status != message.ResultDenied || res.Text != "workspace_disabled" {
		t.Fatal(res)
	}
	// Explicit authorization is durable and visible.
	if _, err := s.SetWorkspaceEnabled(ctx, snap.WorkspaceID, true); err != nil {
		t.Fatal(err)
	}
	snap, _ = s.Snapshot(ctx)
	if !snap.WorkspaceEnabled || !snap.WorkspaceSavedEnabled || snap.RevocationPending {
		t.Fatal(snap.WorkspaceEnabled, snap.WorkspaceSavedEnabled, snap.RevocationPending)
	}
	p.push(callFinal("c1", "write_file", args), textFinal("done"))
	r, err = s.Submit(ctx, session.Input{ID: "p1", Route: session.Prompt, Text: "write"})
	if err != nil {
		t.Fatal(err)
	}
	if res, err := s.WaitRun(ctx, r.Run); err != nil || res.Outcome != session.RunCompleted {
		t.Fatal(res, err)
	}
	_, _ = s.WaitForSettled(ctx)
	if write.calls.Load() != 1 {
		t.Fatal("write tool did not run after enable")
	}
	if res := lastToolResult(t, s); res.Status != message.ResultOK || res.Text != "executed write_file" {
		t.Fatal(res)
	}
	// Under write mode, exec requires approval; Interactive=false fails closed.
	if _, err := s.SetApprovalMode(ctx, session.ApprovalWrite); err != nil {
		t.Fatal(err)
	}
	after, _ := s.Snapshot(ctx)
	sub, err := s.Subscribe(ctx, after.Stamp.At)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	p.push(callFinal("c2", "run_cmd", args), textFinal("done"))
	r, err = s.Submit(ctx, session.Input{ID: "p2", Route: session.Prompt, Text: "run"})
	if err != nil {
		t.Fatal(err)
	}
	if res, err := s.WaitRun(ctx, r.Run); err != nil || res.Outcome != session.RunCompleted {
		t.Fatal(res, err)
	}
	_, _ = s.WaitForSettled(ctx)
	if execTool.calls.Load() != 0 {
		t.Fatal("exec ran without approval")
	}
	if res := lastToolResult(t, s); res.Status != message.ResultDenied || res.Text != "interactive_required" {
		t.Fatal(res)
	}
}

func TestApprovalQuestionsAndModesS3(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	write := &countingTool{name: "write_file"}
	b := journal.NewMemory()
	p := &queuedProvider{}
	cfg := scriptedConfig(b, p, []tool.Registration{toolRegistration(write, tool.Write)})
	cfg.ApprovalFloor = session.ApprovalYolo
	s := openWith(t, cfg, OpenOptions{CWD: dir, Interactive: true})
	snap, _ := s.Snapshot(ctx)
	if _, err := s.SetWorkspaceEnabled(ctx, snap.WorkspaceID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetApprovalMode(ctx, session.ApprovalAlwaysAsk); err != nil {
		t.Fatal(err)
	}
	snap, _ = s.Snapshot(ctx)
	if snap.ApprovalMode != session.ApprovalAlwaysAsk {
		t.Fatal(snap.ApprovalMode)
	}
	args := `{"path":"` + filepath.Join(dir, "a.txt") + `"}`

	p.push(callFinal("c1", "write_file", args), textFinal("done"))
	r, err := s.Submit(ctx, session.Input{ID: "p1", Route: session.Prompt, Text: "go"})
	if err != nil {
		t.Fatal(err)
	}
	q, sub := waitQuestion(t, s, snap.Stamp.At)
	defer sub.Close()
	if q.Kind != "approval" || q.Source != "test" || q.ID == "" || !q.ExpiresAt.After(cfg.Now()) || !strings.Contains(q.Body, "write_file") || !strings.Contains(q.Body, "a.txt") {
		t.Fatal(q)
	}
	snap, _ = s.Snapshot(ctx)
	if len(snap.Questions) != 1 || snap.Questions[0].ID != q.ID {
		t.Fatal(snap.Questions)
	}
	if err := s.Respond(ctx, session.Response{RequestID: q.ID, Decision: "allow"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Respond(ctx, session.Response{RequestID: q.ID, Decision: "allow"}); !errors.Is(err, session.ErrStale) {
		t.Fatal(err)
	}
	if res, err := s.WaitRun(ctx, r.Run); err != nil || res.Outcome != session.RunCompleted {
		t.Fatal(res, err)
	}
	_, _ = s.WaitForSettled(ctx)
	if write.calls.Load() != 1 || lastToolResult(t, s).Status != message.ResultOK {
		t.Fatal(write.calls.Load(), lastToolResult(t, s))
	}
	p.mu.Lock()
	reqs := append([]model.Request(nil), p.requests...)
	p.mu.Unlock()
	if len(reqs) < 2 || reqs[1].Model != "script" || len(reqs[0].Tools) != 1 || reqs[1].History[len(reqs[1].History)-1].Role != "tool" {
		t.Fatal(reqs)
	}
	if _, ok := reqs[1].History[len(reqs[1].History)-1].Parts[0].(message.Result); !ok {
		t.Fatal(reqs[1].History)
	}
	// A denied approval yields a Denied result and the Run still finishes.
	snap, _ = s.Snapshot(ctx)
	p.push(callFinal("c2", "write_file", args), textFinal("done"))
	r, err = s.Submit(ctx, session.Input{ID: "p2", Route: session.Prompt, Text: "no"})
	if err != nil {
		t.Fatal(err)
	}
	q, sub2 := waitQuestion(t, s, snap.Stamp.At)
	defer sub2.Close()
	if err := s.Respond(ctx, session.Response{RequestID: q.ID, Decision: "deny"}); err != nil {
		t.Fatal(err)
	}
	if res, err := s.WaitRun(ctx, r.Run); err != nil || res.Outcome != session.RunCompleted {
		t.Fatal(res, err)
	}
	_, _ = s.WaitForSettled(ctx)
	if write.calls.Load() != 1 || lastToolResult(t, s).Status != message.ResultDenied {
		t.Fatal(write.calls.Load(), lastToolResult(t, s))
	}
	// Hard denylist beats yolo and workspace authorization.
	if _, err := s.SetApprovalMode(ctx, session.ApprovalYolo); err != nil {
		t.Fatal(err)
	}
	bad := `{"path":"` + filepath.Join(dir, ".env") + `"}`
	p.push(callFinal("c3", "write_file", bad), textFinal("done"))
	r, err = s.Submit(ctx, session.Input{ID: "p3", Route: session.Prompt, Text: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	if res, err := s.WaitRun(ctx, r.Run); err != nil || res.Outcome != session.RunCompleted {
		t.Fatal(res, err)
	}
	_, _ = s.WaitForSettled(ctx)
	if write.calls.Load() != 1 {
		t.Fatal("hard-denied tool executed")
	}
	if res := lastToolResult(t, s); res.Status != message.ResultDenied || res.Text != "sensitive_path" {
		t.Fatal(res)
	}
	// Revocation invalidates a pending approval before execution.
	if _, err := s.SetApprovalMode(ctx, session.ApprovalAlwaysAsk); err != nil {
		t.Fatal(err)
	}
	snap, _ = s.Snapshot(ctx)
	p.push(callFinal("c4", "write_file", args), textFinal("done"))
	r, err = s.Submit(ctx, session.Input{ID: "p4", Route: session.Prompt, Text: "revoke"})
	if err != nil {
		t.Fatal(err)
	}
	q, sub3 := waitQuestion(t, s, snap.Stamp.At)
	defer sub3.Close()
	if _, err := s.SetWorkspaceEnabled(ctx, snap.WorkspaceID, false); err != nil {
		t.Fatal(err)
	}
	if err := s.Respond(ctx, session.Response{RequestID: q.ID, Decision: "allow"}); !errors.Is(err, session.ErrStale) {
		t.Fatal(err)
	}
	if res, err := s.WaitRun(ctx, r.Run); err != nil || res.Outcome != session.RunCompleted {
		t.Fatal(res, err)
	}
	_, _ = s.WaitForSettled(ctx)
	if write.calls.Load() != 1 {
		t.Fatal("tool executed after revocation")
	}
	snap, _ = s.Snapshot(ctx)
	if snap.WorkspaceEnabled || snap.WorkspaceSavedEnabled || snap.RevocationPending {
		t.Fatal(snap.WorkspaceEnabled, snap.WorkspaceSavedEnabled, snap.RevocationPending)
	}
}

func TestApprovalBodyRedactsSecrets(t *testing.T) {
	reg := tool.Registration{Name: "exec_tool", Source: "test"}
	body := approvalBody(message.Call{Name: "exec_tool", Arguments: `{"command":"curl https://user:password@example.test -H 'Authorization: Bearer SECRET-TOKEN'","path":"/tmp/a.txt"}`}, reg, tool.Exec)
	if !strings.Contains(body, "executes a process") || !strings.Contains(body, "path=/tmp/a.txt") || !strings.Contains(body, "command=") {
		t.Fatal(body)
	}
	if strings.Contains(body, "password") || strings.Contains(body, "SECRET-TOKEN") {
		t.Fatal("approval body leaked credentials:", body)
	}
}

func TestApprovalTimeoutAndForcedConfirmS3(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	timer := make(chan time.Time)
	write := &countingTool{name: "forced", needsConfirm: true}
	b := journal.NewMemory()
	p := &queuedProvider{}
	cfg := scriptedConfig(b, p, []tool.Registration{toolRegistration(write, tool.Write)})
	cfg.NewTimer = func(time.Duration) <-chan time.Time { return timer }
	s := openWith(t, cfg, OpenOptions{CWD: dir, Interactive: true})
	snap, _ := s.Snapshot(ctx)
	if _, err := s.SetWorkspaceEnabled(ctx, snap.WorkspaceID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetApprovalMode(ctx, session.ApprovalYolo); err != nil {
		t.Fatal(err)
	}
	args := `{"path":"` + filepath.Join(dir, "a.txt") + `"}`
	// NeedsConfirm requires approval even under yolo.
	snap, _ = s.Snapshot(ctx)
	p.push(callFinal("c1", "forced", args), textFinal("done"))
	r, err := s.Submit(ctx, session.Input{ID: "p1", Route: session.Prompt, Text: "go"})
	if err != nil {
		t.Fatal(err)
	}
	q, sub := waitQuestion(t, s, snap.Stamp.At)
	defer sub.Close()
	close(timer)
	for {
		e, err := sub.Next(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if ev, ok := e.Payload.(session.InteractionEvent); ok && ev.Resolved {
			break
		}
	}
	if err := s.Respond(ctx, session.Response{RequestID: q.ID, Decision: "allow"}); !errors.Is(err, session.ErrStale) {
		t.Fatal(err)
	}
	if res, err := s.WaitRun(ctx, r.Run); err != nil || res.Outcome != session.RunCompleted {
		t.Fatal(res, err)
	}
	_, _ = s.WaitForSettled(ctx)
	if write.calls.Load() != 0 || lastToolResult(t, s).Status != message.ResultDenied {
		t.Fatal(write.calls.Load(), lastToolResult(t, s))
	}
}

func TestInteractiveFalseNeedsConfirmK07S3(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	write := &countingTool{name: "write_file"}
	b := journal.NewMemory()
	p := &queuedProvider{}
	cfg := scriptedConfig(b, p, []tool.Registration{toolRegistration(write, tool.Write)})
	cfg.ApprovalFloor = session.ApprovalAlwaysAsk
	s := openWith(t, cfg, OpenOptions{CWD: dir, Interactive: false})
	snap, _ := s.Snapshot(ctx)
	if _, err := s.SetWorkspaceEnabled(ctx, snap.WorkspaceID, true); err != nil {
		t.Fatal(err)
	}
	// floor is always-ask; non-interactive host cannot approve.
	args := `{"path":"` + filepath.Join(dir, "a.txt") + `"}`
	p.push(callFinal("c1", "write_file", args), textFinal("done"))
	r, err := s.Submit(ctx, session.Input{ID: "p1", Route: session.Prompt, Text: "go"})
	if err != nil {
		t.Fatal(err)
	}
	if res, err := s.WaitRun(ctx, r.Run); err != nil || res.Outcome != session.RunCompleted {
		t.Fatal(res, err)
	}
	_, _ = s.WaitForSettled(ctx)
	if write.calls.Load() != 0 || lastToolResult(t, s).Status != message.ResultDenied || lastToolResult(t, s).Text != "interactive_required" {
		t.Fatal(write.calls.Load(), lastToolResult(t, s))
	}
}

type failManifestStore struct {
	journal.MemoryBackend
	failManifest atomic.Bool
}

func (b *failManifestStore) SaveManifest(ctx context.Context, expected uint64, m journal.Manifest) (uint64, error) {
	if b.failManifest.Swap(false) {
		return 0, errors.New("injected SaveManifest failure")
	}
	return b.MemoryBackend.SaveManifest(ctx, expected, m)
}

func TestRevocationFailureAndDirectoryReplacementK34S3(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	base := journal.NewMemory()
	b := &failManifestStore{MemoryBackend: base}
	write := &countingTool{name: "write_file"}
	p := &queuedProvider{}
	cfg := scriptedConfig(b, p, []tool.Registration{toolRegistration(write, tool.Write)})
	s := openWith(t, cfg, OpenOptions{CWD: dir, Interactive: false})
	snap, _ := s.Snapshot(ctx)
	id := snap.WorkspaceID
	if _, err := s.SetWorkspaceEnabled(ctx, id, true); err != nil {
		t.Fatal(err)
	}
	b.failManifest.Store(true)
	if _, err := s.SetWorkspaceEnabled(ctx, id, false); err == nil {
		t.Fatal("expected revocation persist failure")
	}
	snap, _ = s.Snapshot(ctx)
	if snap.WorkspaceEnabled || !snap.RevocationPending || !snap.WorkspaceSavedEnabled {
		t.Fatal(snap.WorkspaceEnabled, snap.RevocationPending, snap.WorkspaceSavedEnabled)
	}
	args := `{"path":"` + filepath.Join(dir, "a.txt") + `"}`
	p.push(callFinal("c1", "write_file", args), textFinal("done"))
	r, err := s.Submit(ctx, session.Input{ID: "p1", Route: session.Prompt, Text: "deny"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.WaitRun(ctx, r.Run); err != nil {
		t.Fatal(err)
	}
	_, _ = s.WaitForSettled(ctx)
	if write.calls.Load() != 0 || lastToolResult(t, s).Status != message.ResultDenied {
		t.Fatal(write.calls.Load(), lastToolResult(t, s))
	}
	if _, err := s.SetWorkspaceEnabled(ctx, id, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.WaitForSettled(ctx); err != nil {
		t.Fatal(err)
	}

	// Replacing the bound directory invalidates that identity.
	old := dir + ".old"
	if err := os.Rename(dir, old); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.RemoveAll(dir)
		_ = os.Rename(old, dir)
	})
	p.push(callFinal("c2", "write_file", args), textFinal("done"))
	r, err = s.Submit(ctx, session.Input{ID: "p2", Route: session.Prompt, Text: "changed"})
	if err != nil {
		t.Fatal(err)
	}
	if res, err := s.WaitRun(ctx, r.Run); err != nil || res.Outcome != session.RunCompleted {
		t.Fatal(res, err)
	}
	_, _ = s.WaitForSettled(ctx)
	if write.calls.Load() != 0 {
		t.Fatal("tool executed after workspace replacement")
	}
	if res := lastToolResult(t, s); res.Status != message.ResultDenied || res.Text != "workspace_changed" {
		t.Fatal(res)
	}
	if _, err := s.SetWorkspaceEnabled(ctx, id, true); !errors.Is(err, session.ErrWorkspaceChanged) {
		t.Fatal(err)
	}
}

func TestRevocationMetaFailureRecoversAfterManifestMarker(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	base := journal.NewMemory()
	b := &failMetaStore{MemoryBackend: base}
	write := &countingTool{name: "write_file"}
	p := &queuedProvider{}
	cfg := scriptedConfig(b, p, []tool.Registration{toolRegistration(write, tool.Write)})
	s := openWith(t, cfg, OpenOptions{CWD: dir, Interactive: false})
	snap, _ := s.Snapshot(ctx)
	id := snap.WorkspaceID
	if _, err := s.SetWorkspaceEnabled(ctx, id, true); err != nil {
		t.Fatal(err)
	}
	// Manifest DenyExecution is written first; Meta clear fails afterwards.
	b.fail.Store(true)
	if _, err := s.SetWorkspaceEnabled(ctx, id, false); err == nil {
		t.Fatal("expected Meta failure after manifest marker")
	}
	snap, _ = s.Snapshot(ctx)
	if snap.WorkspaceEnabled || !snap.WorkspaceSavedEnabled || !snap.RevocationPending {
		t.Fatal(snap.WorkspaceEnabled, snap.WorkspaceSavedEnabled, snap.RevocationPending)
	}
	// The confirmed manifest revision must advance even though Meta failed;
	// otherwise a later explicit enable would CAS against a stale revision.
	if _, err := s.SetWorkspaceEnabled(ctx, id, true); err != nil {
		t.Fatal("reenable failed after partial revocation:", err)
	}
	snap, _ = s.Snapshot(ctx)
	if !snap.WorkspaceEnabled || !snap.WorkspaceSavedEnabled || snap.RevocationPending {
		t.Fatal(snap.WorkspaceEnabled, snap.WorkspaceSavedEnabled, snap.RevocationPending)
	}
	// The cleared permission really persisted and causes fail-closed behavior
	// on another attempt to execute while a revocation fence exists.
	p.push(callFinal("c1", "write_file", `{"path":"`+filepath.Join(dir, "a.txt")+`"}`), textFinal("done"))
	r, err := s.Submit(ctx, session.Input{ID: "p", Route: session.Prompt, Text: "run"})
	if err != nil {
		t.Fatal(err)
	}
	if res, err := s.WaitRun(ctx, r.Run); err != nil || res.Outcome != session.RunCompleted {
		t.Fatal(res, err)
	}
	_, _ = s.WaitForSettled(ctx)
	if write.calls.Load() != 1 {
		t.Fatal(write.calls.Load())
	}
}

func TestNoProgressStopsRepeatedDeniedBatches(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	write := &countingTool{name: "write_file"}
	p := &queuedProvider{}
	cfg := scriptedConfig(journal.NewMemory(), p, []tool.Registration{toolRegistration(write, tool.Write)})
	cfg.MaxNoProgress = 3
	s := openWith(t, cfg, OpenOptions{CWD: dir, Interactive: false})
	args := `{"path":"` + filepath.Join(dir, "a.txt") + `"}`
	p.push(callFinal("c1", "write_file", args), callFinal("c2", "write_file", args), callFinal("c3", "write_file", args), textFinal("must not be reached"))
	r, err := s.Submit(ctx, session.Input{ID: "p", Route: session.Prompt, Text: "retry"})
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.WaitRun(ctx, r.Run)
	if err != nil || res.Outcome != session.RunFailed || res.Reason != "no_progress" {
		t.Fatal(res, err)
	}
	if _, err := s.WaitForSettled(ctx); err != nil {
		t.Fatal(err)
	}
	p.mu.Lock()
	calls := len(p.requests)
	left := len(p.steps)
	p.mu.Unlock()
	if write.calls.Load() != 0 || calls != 3 || left != 1 {
		t.Fatal("executed", write.calls.Load(), "requests", calls, "remaining script", left)
	}
}

func TestToolErrorAfterSideEffectIsUnknown(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	bad := &countingTool{name: "write_file", err: errors.New("lost connection"), sideEffectFirst: true}
	p := &queuedProvider{}
	cfg := scriptedConfig(journal.NewMemory(), p, []tool.Registration{toolRegistration(bad, tool.Write)})
	s := openWith(t, cfg, OpenOptions{CWD: dir, Interactive: false})
	snap, _ := s.Snapshot(ctx)
	if _, err := s.SetWorkspaceEnabled(ctx, snap.WorkspaceID, true); err != nil {
		t.Fatal(err)
	}
	args := `{"path":"` + filepath.Join(dir, "a.txt") + `"}`
	p.push(callFinal("c1", "write_file", args), textFinal("done"))
	r, err := s.Submit(ctx, session.Input{ID: "p1", Route: session.Prompt, Text: "go"})
	if err != nil {
		t.Fatal(err)
	}
	if res, err := s.WaitRun(ctx, r.Run); err != nil || res.Outcome != session.RunCompleted {
		t.Fatal(res, err)
	}
	_, _ = s.WaitForSettled(ctx)
	if res := lastToolResult(t, s); res.Status != message.ResultUnknown {
		t.Fatal(res)
	}
}
