package sdk_test

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amu/gax/sdk"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
	"github.com/amu/gax/sdk/session"
)

func TestOfflineControls(t *testing.T) {
	ctx := t.Context()
	rt, err := sdk.New(ctx, sdk.Options{OfflineDemo: true})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close(ctx)
	s, err := rt.Open(ctx, sdk.OpenOptions{CWD: "/logical/not-a-project"})
	if err != nil {
		t.Fatal(err)
	}
	snap, err := s.Observer().Snapshot(ctx)
	if err != nil || snap.WorkspaceID == "" || snap.WorkspaceEnabled || snap.ApprovalMode != session.ApprovalWrite || snap.ApprovalFloor != session.ApprovalYolo {
		t.Fatal(snap, err)
	}
	cfg := s.Config()
	rev, err := cfg.SetWorkspaceEnabled(ctx, snap.WorkspaceID, true)
	if err != nil || rev <= snap.ConfigRevision {
		t.Fatal(rev, err)
	}
	if rev, err = cfg.SetThinking(ctx, model.ThinkingConfig{Level: "high", BudgetTokens: 512}); err != nil || rev <= 1 {
		t.Fatal(rev, err)
	}
	if rev, err = cfg.SetApprovalMode(ctx, session.ApprovalAlwaysAsk); err != nil {
		t.Fatal(rev, err)
	}
	if rev, err = cfg.SetApprovalMode(ctx, session.ApprovalYolo); err != nil {
		t.Fatal(rev, err)
	}
	if rev, err = cfg.SetModel(ctx, session.ModelSelection{Provider: "demo", Model: "offline", TargetID: "demo/offline"}); err != nil {
		t.Fatalf("SetModel explicit confirmed target: %v", err)
	}
	if rev, err = cfg.ConfirmTarget(ctx, "demo/offline"); err != nil {
		t.Fatal(err)
	}
	if rev, err = cfg.ConfirmSummaryTarget(ctx, "demo/offline"); err != nil {
		t.Fatal(err)
	}
	if _, err = cfg.Reload(ctx, session.ReloadConfig); !errors.Is(err, session.ErrUnsupported) {
		t.Fatalf("reload scope not implemented in 1B: %v", err)
	}
	snap, err = s.Observer().Snapshot(ctx)
	if err != nil || !snap.WorkspaceEnabled || !snap.WorkspaceSavedEnabled || snap.Thinking.Level != "high" || snap.ApprovalMode != session.ApprovalYolo || !snap.TargetConfirmed || !snap.SummaryTargetConfirmed || snap.ConfigRevision != rev {
		t.Fatal(snap, err)
	}

	// Inbox and attachment calls work through the narrow SDK types only.
	revDraft, err := s.Inbox().SaveDraft(ctx, message.DraftState{Text: "saved"})
	if err != nil || revDraft != 1 {
		t.Fatal(revDraft, err)
	}
	if _, err = s.Inbox().SaveDraft(ctx, message.DraftState{Revision: 0, Text: "stale"}); !errors.Is(err, session.ErrConflict) {
		t.Fatal(err)
	}
	if err = s.Inbox().ResolveRestore(ctx, "absent", session.RestoreResolution{ToStaged: true}); err != nil {
		t.Fatal(err)
	}
	if err = s.Inbox().RemoveStaged(ctx, "absent"); err != nil {
		t.Fatal(err)
	}
	if err = s.Inbox().CancelInput(ctx, "absent", true); !errors.Is(err, session.ErrConflict) {
		t.Fatal(err)
	}
	if err = s.Control().Respond(ctx, session.Response{RequestID: "absent", Decision: "allow"}); !errors.Is(err, session.ErrStale) {
		t.Fatal(err)
	}
	blob, err := s.PutAttachment(ctx, "text/plain", strings.NewReader("body"))
	if err != nil {
		t.Fatal(err)
	}
	r, err := s.OpenAttachment(ctx, blob)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(r)
	if closeErr := r.Close(); err != nil || closeErr != nil || string(data) != "body" {
		t.Fatal(string(data), err, closeErr)
	}
	forged := blob
	forged.MediaType = "image/png"
	if _, err = s.OpenAttachment(ctx, forged); !errors.Is(err, session.ErrConflict) {
		t.Fatal(err)
	}
}

func TestOfflineDemoNeverReadsProjectConfig(t *testing.T) {
	ctx := t.Context()
	home := t.TempDir()
	t.Setenv("HOME", home)
	globalDir := filepath.Join(home, ".gax")
	if err := os.MkdirAll(globalDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(globalDir, "config.yml"), []byte("approval_floor: always-ask\ndeny_paths: [broken\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	cfgDir := filepath.Join(dir, ".gax")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "config.yml"), []byte("hard_deny: false\napproval_floor: [broken\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rt, err := sdk.New(ctx, sdk.Options{OfflineDemo: true})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close(ctx)
	s, err := rt.Open(ctx, sdk.OpenOptions{CWD: dir})
	if err != nil {
		t.Fatalf("OfflineDemo read project config: %v", err)
	}
	snap, err := s.Observer().Snapshot(ctx)
	if err != nil || snap.ApprovalFloor != session.ApprovalYolo {
		t.Fatal(snap.ApprovalFloor, err)
	}
	if _, err := s.Config().Reload(ctx, session.ReloadConfig); !errors.Is(err, session.ErrUnsupported) {
		t.Fatalf("OfflineDemo ReloadConfig touched files: %v", err)
	}
}
