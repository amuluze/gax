package coding

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
	"github.com/amu/gax/sdk/tool"
)

func writeProjectConfig(t *testing.T, dir, content string) string {
	t.Helper()
	cfgDir := filepath.Join(dir, ".gax")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(cfgDir, "config.yml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestProjectConfigTightensFloorAndDeniesPaths(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	writeProjectConfig(t, dir, "# project policy\napproval_floor: write\ndeny_paths:\n  - private/secrets\n  - \"*.restricted\"\n")
	write := &countingTool{name: "write_file"}
	p := &queuedProvider{}
	cfg := scriptedConfig(journal.NewMemory(), p, []tool.Registration{toolRegistration(write, tool.Write)})
	s := openWith(t, cfg, OpenOptions{CWD: dir, Interactive: false})
	snap, err := s.Snapshot(ctx)
	if err != nil || snap.ApprovalFloor != session.ApprovalWrite || snap.ApprovalMode != session.ApprovalWrite || snap.WorkspaceEnabled {
		t.Fatal(snap, err)
	}
	if _, err := s.SetApprovalMode(ctx, session.ApprovalYolo); !errors.Is(err, session.ErrConflict) {
		t.Fatal(err)
	}
	if _, err := s.SetWorkspaceEnabled(ctx, snap.WorkspaceID, true); err != nil {
		t.Fatal(err)
	}
	runWrite := func(id message.PromptID, target string) {
		p.push(callFinal(message.CallID(string(id)+"-call"), "write_file", `{"path":"`+target+`"}`), textFinal("done"))
		r, err := s.Submit(ctx, session.Input{ID: id, Route: session.Prompt, Text: string(id)})
		if err != nil {
			t.Fatal(err)
		}
		if result, err := s.WaitRun(ctx, r.Run); err != nil || result.Outcome != session.RunCompleted {
			t.Fatal(result, err)
		}
		_, _ = s.WaitForSettled(ctx)
	}
	runWrite("deny-dir", filepath.Join(dir, "private", "secrets", "token.txt"))
	if res := lastToolResult(t, s); res.Status != message.ResultDenied || res.Text != "sensitive_path" {
		t.Fatal(res)
	}
	runWrite("deny-glob", filepath.Join(dir, "notes.restricted"))
	if res := lastToolResult(t, s); res.Status != message.ResultDenied || res.Text != "sensitive_path" {
		t.Fatal(res)
	}
	runWrite("allow-file", filepath.Join(dir, "notes.txt"))
	if write.calls.Load() != 1 || lastToolResult(t, s).Status != message.ResultOK {
		t.Fatal(write.calls.Load(), lastToolResult(t, s))
	}
}

func TestProjectConfigRejectsMalformedAndLooseningBeforeCreation(t *testing.T) {
	for _, tc := range []struct {
		name string
		text string
		line string
	}{
		{"bad floor", "# comment\napproval_floor: invalid\n", ":2:"},
		{"disable hard deny", "# comment\nhard_deny: false\n", ":2:"},
		{"allow paths escape", "# comment\nallow_paths:\n  - .env\n", ":2:"},
		{"duplicate floor", "approval_floor: write\napproval_floor: always-ask\n", ":2:"},
		{"bad glob", "deny_paths:\n  - '[unclosed'\n", ":2:"},
		{"bad sequence item", "deny_paths:\n  - 123\n", ":2:"},
		{"second document", "approval_floor: write\n---\napproval_floor: yolo\n", ":3:"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := writeProjectConfig(t, dir, tc.text)
			base := journal.NewMemory()
			cfg := scriptedConfig(base, &queuedProvider{}, nil)
			_, err := Open(t.Context(), cfg, OpenOptions{CWD: dir}, func(message.SessionID) {})
			if err == nil || !strings.Contains(err.Error(), path+tc.line) {
				t.Fatalf("err=%v, want file %s line %s", err, path, tc.line)
			}
			metas, listErr := base.ListMeta(context.Background(), journal.MetaFilter{IncludeArchived: true})
			manifests, manifestErr := base.ListManifests(context.Background(), "")
			if listErr != nil || manifestErr != nil || len(metas) != 0 || len(manifests) != 0 {
				t.Fatalf("invalid config created a session: meta=%v manifest=%v err=%v/%v", metas, manifests, listErr, manifestErr)
			}
		})
	}
}

func TestProjectConfigReloadTightensAndPreservesOldOnError(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	path := writeProjectConfig(t, dir, "approval_floor: yolo\n")
	write := &countingTool{name: "write_file"}
	p := &queuedProvider{}
	base := journal.NewMemory()
	cfg := scriptedConfig(base, p, []tool.Registration{toolRegistration(write, tool.Write)})
	s := openWith(t, cfg, OpenOptions{CWD: dir, Interactive: true})
	snap, _ := s.Snapshot(ctx)
	if _, err := s.SetApprovalMode(ctx, session.ApprovalYolo); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetWorkspaceEnabled(ctx, snap.WorkspaceID, true); err != nil {
		t.Fatal(err)
	}
	snap, _ = s.Snapshot(ctx)
	beforeRev := snap.ConfigRevision

	// External edit tightens floor and adds a path deny rule.
	if err := os.WriteFile(path, []byte("approval_floor: always-ask\ndeny_paths:\n  - \"blocked/**\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rev, err := s.Reload(ctx, session.ReloadConfig)
	if err != nil || rev <= beforeRev {
		t.Fatal(rev, err)
	}
	snap, _ = s.Snapshot(ctx)
	if snap.ApprovalFloor != session.ApprovalAlwaysAsk || snap.ApprovalMode != session.ApprovalAlwaysAsk || snap.ConfigRevision != rev {
		t.Fatal(snap.ApprovalFloor, snap.ApprovalMode, snap.ConfigRevision)
	}
	meta, err := base.LoadMeta(ctx, s.ID())
	if err != nil || meta.ApprovalMode != "always-ask" {
		t.Fatal(meta, err)
	}
	runFile := func(id message.PromptID, target string) message.ResultStatus {
		p.push(callFinal(message.CallID(string(id)+"-c"), "write_file", `{"path":"`+target+`"}`), textFinal("done"))
		r, err := s.Submit(ctx, session.Input{ID: id, Route: session.Prompt, Text: string(id)})
		if err != nil {
			t.Fatal(err)
		}
		if res, err := s.WaitRun(ctx, r.Run); err != nil || res.Outcome != session.RunCompleted {
			t.Fatal(res, err)
		}
		_, _ = s.WaitForSettled(ctx)
		return lastToolResult(t, s).Status
	}
	if got := runFile("blocked", filepath.Join(dir, "blocked", "x.txt")); got != message.ResultDenied || lastToolResult(t, s).Text != "sensitive_path" {
		t.Fatal(got, lastToolResult(t, s))
	}
	if write.calls.Load() != 0 {
		t.Fatal("project deny path executed")
	}
	// Always-ask now requires confirmation even for a non-denied path.
	snap, _ = s.Snapshot(ctx)
	p.push(callFinal("ask-c", "write_file", `{"path":"`+filepath.Join(dir, "plain.txt")+`"}`), textFinal("done"))
	r, err := s.Submit(ctx, session.Input{ID: "ask", Route: session.Prompt, Text: "ask"})
	if err != nil {
		t.Fatal(err)
	}
	q, sub := waitQuestion(t, s, snap.Stamp.At)
	if err := s.Respond(ctx, session.Response{RequestID: q.ID, Decision: "deny"}); err != nil {
		t.Fatal(err)
	}
	if res, err := s.WaitRun(ctx, r.Run); err != nil || res.Outcome != session.RunCompleted {
		t.Fatal(res, err)
	}
	_, _ = s.WaitForSettled(ctx)
	sub.Close()
	if write.calls.Load() != 0 || lastToolResult(t, s).Text != "approval_denied" {
		t.Fatal(write.calls.Load(), lastToolResult(t, s))
	}

	// Invalid reload reports its line and keeps prior floor and deny paths.
	stable, _ := s.Snapshot(ctx)
	if err := os.WriteFile(path, []byte("# still comment\napproval_floor: nope\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Reload(ctx, session.ReloadConfig); err == nil || !strings.Contains(err.Error(), path+":2:") {
		t.Fatal(err)
	}
	afterBad, _ := s.Snapshot(ctx)
	if afterBad.ApprovalFloor != stable.ApprovalFloor || afterBad.ApprovalMode != stable.ApprovalMode || afterBad.ConfigRevision != stable.ConfigRevision {
		t.Fatal("invalid reload changed state", afterBad, stable)
	}
	if got := runFile("still-blocked", filepath.Join(dir, "blocked", "y.txt")); got != message.ResultDenied || lastToolResult(t, s).Text != "sensitive_path" {
		t.Fatal("invalid reload dropped deny_paths", got)
	}
	if _, err := s.Reload(ctx, session.ReloadSkills); err != nil {
		t.Fatalf("ReloadSkills should now succeed on non-offline sessions: %v", err)
	}
	if _, err := s.Reload(ctx, session.ReloadScope(99)); !errors.Is(err, session.ErrUnsupported) {
		t.Fatal("unknown ReloadScope must remain ErrUnsupported", err)
	}
}
