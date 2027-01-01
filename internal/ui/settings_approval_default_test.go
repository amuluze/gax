package ui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amu/gax/sdk"
	"github.com/amu/gax/sdk/session"
	kui "github.com/amuluze/kite/ui"
)

// Settings → 常规 → 审批模式 applies the tier to the active session and
// persists it as the user-layer default under DataDir, so the next new session
// starts there; the row copy follows the shown tier.
func TestSettingsApprovalDropdownPersistsDefaultForNewSessions(t *testing.T) {
	r, dataDir := newUITestRuntime(t, &uiScriptProvider{}, nil)
	sess, err := r.Open(t.Context(), sdk.OpenOptions{CWD: t.TempDir(), Interactive: true, Model: "fake/m1"})
	if err != nil {
		t.Fatal(err)
	}
	var app *DesktopApp
	tester := kui.NewTester(func() {
		app = NewDesktopApp(r, kui.CurrentContext().Engine(), AppOptions{DataDir: dataDir})
		app.attachSessionOnUI(sess, true)
		app.BuildRootView()
	}, 1180, 780)
	ctrl := app.ActiveCtrl()
	pumpTesterUntil(t, tester, "controller initial snapshot baseline", func() bool {
		return ctrl != nil && ctrl.SnapSig.Peek().Stamp.At.Instance != ""
	})
	app.SettingsTabSig.Set("general")
	app.SettingsOpenSig.Set(true)
	tester.Pump()
	tester.ScrollKey("settings-body-scroll", 200)
	// New sessions start at approval yolo.
	if ctrl.SnapSig.Peek().ApprovalMode != session.ApprovalYolo {
		t.Fatalf("new session default approval = %q, want yolo", ctrl.SnapSig.Peek().ApprovalMode)
	}
	pumpTesterUntil(t, tester, "approval row copy for yolo", func() bool {
		return tester.HasText("读取、写入与执行全部自动；硬拒绝与项目下限仍然生效。") && tester.HasText("修改同时设为新会话的默认档位。")
	})
	if !tester.ClickKey("select-approval-mode") {
		t.Fatal("approval dropdown trigger not clickable")
	}
	tester.Pump()
	if !tester.ClickKey("approval-opt-写与执行都询问") {
		t.Fatal("always-ask option not clickable")
	}
	configPath := filepath.Join(dataDir, "config.yml")
	pumpTesterUntil(t, tester, "session tier applied and default persisted", func() bool {
		if ctrl.SnapSig.Peek().ApprovalMode != session.ApprovalAlwaysAsk {
			return false
		}
		data, err := os.ReadFile(configPath)
		return err == nil && strings.Contains(string(data), "approval_mode: always-ask")
	})
	if err := ctrl.ActionErrSig.Peek(); err != "" {
		t.Fatal(err)
	}
	if !tester.HasText("写入与执行命令前都请求确认。") {
		t.Fatalf("description did not follow the tier; texts=%v", tester.Texts())
	}

	next, err := r.Open(t.Context(), sdk.OpenOptions{CWD: t.TempDir(), Interactive: true, Model: "fake/m1"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = next.Close(context.Background()) })
	snap, err := next.Observer().Snapshot(t.Context())
	if err != nil || snap.ApprovalMode != session.ApprovalAlwaysAsk || snap.ApprovalFloor != session.ApprovalYolo {
		t.Fatalf("new session did not start at the saved default: %+v err=%v", snap, err)
	}
}
