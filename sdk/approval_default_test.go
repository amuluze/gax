package sdk_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amu/gax/sdk"
	"github.com/amu/gax/sdk/session"
)

// OpenOptions.ApprovalMode is the per-open selection and
// Runtime.SetDefaultApprovalMode persists the user-layer default under
// DataDir: open sessions keep their selection, new sessions start there, and
// OfflineDemo refuses the write.
func TestApprovalDefaultAndOpenOptionThroughRuntime(t *testing.T) {
	ctx := t.Context()
	dataDir := t.TempDir()
	rt, err := sdk.New(ctx, sdk.Options{DataDir: dataDir})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close(ctx)

	s, err := rt.Open(ctx, sdk.OpenOptions{CWD: t.TempDir(), Interactive: false, ApprovalMode: session.ApprovalAlwaysAsk})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(ctx)
	snap, err := s.Observer().Snapshot(ctx)
	if err != nil || snap.ApprovalMode != session.ApprovalAlwaysAsk {
		t.Fatalf("per-open selection not applied: %+v err=%v", snap, err)
	}
	if _, err := rt.Open(ctx, sdk.OpenOptions{CWD: t.TempDir(), ApprovalMode: "bogus"}); !errors.Is(err, session.ErrConflict) {
		t.Fatalf("invalid selection accepted: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "config.yml")); !os.IsNotExist(err) {
		t.Fatalf("per-open selection must not write the user layer: %v", err)
	}

	if err := rt.SetDefaultApprovalMode(ctx, session.ApprovalYolo); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dataDir, "config.yml"))
	if err != nil || !strings.Contains(string(data), "approval_mode: yolo") {
		t.Fatalf("default not persisted under DataDir: %q err=%v", data, err)
	}
	if err := rt.SetDefaultApprovalMode(ctx, "bogus"); !errors.Is(err, session.ErrConflict) {
		t.Fatalf("invalid default accepted: %v", err)
	}
	snap, err = s.Observer().Snapshot(ctx)
	if err != nil || snap.ApprovalMode != session.ApprovalAlwaysAsk {
		t.Fatalf("open session changed by the default: %+v err=%v", snap, err)
	}
	fresh, err := rt.Open(ctx, sdk.OpenOptions{CWD: t.TempDir(), Interactive: false})
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close(ctx)
	snap, err = fresh.Observer().Snapshot(ctx)
	if err != nil || snap.ApprovalMode != session.ApprovalYolo || snap.ApprovalFloor != session.ApprovalYolo {
		t.Fatalf("new session did not start at the default: %+v err=%v", snap, err)
	}

	off, err := sdk.New(ctx, sdk.Options{OfflineDemo: true})
	if err != nil {
		t.Fatal(err)
	}
	defer off.Close(ctx)
	if err := off.SetDefaultApprovalMode(ctx, session.ApprovalYolo); !errors.Is(err, session.ErrUnsupported) {
		t.Fatalf("OfflineDemo wrote the user layer: %v", err)
	}
}
