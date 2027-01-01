package coding

import (
	"path/filepath"
	"testing"

	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
	"github.com/amu/gax/sdk/tool"
)

// K57: explicit workspace authorization and target confirmation are removed.
// A new session opens with the yolo approval default, so write tools run with
// no enable/confirm step; approval floor and hard denies still bind.
func TestK57NewSessionDefaultsYoloWithoutAuthorizationGates(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	write := &countingTool{name: "write_file"}
	p := &queuedProvider{}
	cfg := scriptedConfig(journal.NewMemory(), p, []tool.Registration{toolRegistration(write, tool.Write)})
	s := openWith(t, cfg, OpenOptions{CWD: dir, Interactive: false})
	snap, err := s.Snapshot(ctx)
	if err != nil || snap.ApprovalMode != session.ApprovalYolo || snap.ApprovalFloor != session.ApprovalYolo || snap.WorkspaceID == "" {
		t.Fatalf("new session snapshot = %+v err=%v", snap, err)
	}
	args := `{"path":"` + filepath.Join(dir, "a.txt") + `"}`
	p.push(callFinal("c1", "write_file", args), textFinal("done"))
	r, err := s.Submit(ctx, session.Input{ID: "p1", Route: session.Prompt, Text: "write"})
	if err != nil {
		t.Fatal(err)
	}
	if res, err := s.WaitRun(ctx, r.Run); err != nil || res.Outcome != session.RunCompleted {
		t.Fatal(res, err)
	}
	_, _ = s.WaitForSettled(ctx)
	if write.calls.Load() != 1 || lastToolResult(t, s).Status != message.ResultOK {
		t.Fatalf("write tool did not run on a fresh session: calls=%d result=%+v", write.calls.Load(), lastToolResult(t, s))
	}
	// Hard deny still wins under the yolo default.
	bad := `{"path":"` + filepath.Join(dir, ".env") + `"}`
	p.push(callFinal("c2", "write_file", bad), textFinal("done"))
	r, err = s.Submit(ctx, session.Input{ID: "p2", Route: session.Prompt, Text: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	if res, err := s.WaitRun(ctx, r.Run); err != nil || res.Outcome != session.RunCompleted {
		t.Fatal(res, err)
	}
	_, _ = s.WaitForSettled(ctx)
	if write.calls.Load() != 1 || lastToolResult(t, s).Text != "sensitive_path" {
		t.Fatalf("hard deny under yolo: calls=%d result=%+v", write.calls.Load(), lastToolResult(t, s))
	}
}

func TestK57ApprovalFloorStillClampsDefault(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	write := &countingTool{name: "write_file"}
	p := &queuedProvider{}
	cfg := scriptedConfig(journal.NewMemory(), p, []tool.Registration{toolRegistration(write, tool.Write)})
	cfg.ApprovalFloor = session.ApprovalAlwaysAsk
	s := openWith(t, cfg, OpenOptions{CWD: dir, Interactive: false})
	snap, err := s.Snapshot(ctx)
	if err != nil || snap.ApprovalMode != session.ApprovalAlwaysAsk || snap.ApprovalFloor != session.ApprovalAlwaysAsk {
		t.Fatalf("floor did not clamp yolo default: %+v err=%v", snap, err)
	}
	args := `{"path":"` + filepath.Join(dir, "a.txt") + `"}`
	p.push(callFinal("c1", "write_file", args), textFinal("done"))
	r, err := s.Submit(ctx, session.Input{ID: "p1", Route: session.Prompt, Text: "write"})
	if err != nil {
		t.Fatal(err)
	}
	if res, err := s.WaitRun(ctx, r.Run); err != nil || res.Outcome != session.RunCompleted {
		t.Fatal(res, err)
	}
	_, _ = s.WaitForSettled(ctx)
	if write.calls.Load() != 0 || lastToolResult(t, s).Text != "interactive_required" {
		t.Fatalf("floor always-ask must require approval: calls=%d result=%+v", write.calls.Load(), lastToolResult(t, s))
	}
}
