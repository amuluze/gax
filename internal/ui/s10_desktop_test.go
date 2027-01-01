//go:build desktop

package ui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/amu/gax/sdk"
	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
	"github.com/amu/gax/sdk/session"
	kui "github.com/amuluze/kite/ui"
)

func TestS10DesktopWorkspaceRepairReopenAndRebind(t *testing.T) {
	prov := &uiScriptProvider{}
	dataDir := t.TempDir()
	mem := journal.NewMemory()
	r, err := sdk.New(t.Context(), sdk.Options{
		DataDir: dataDir, ModelsFile: filepath.Join(dataDir, "models.yml"),
		Store: mem, Meta: mem, Blobs: mem,
		Providers: map[string]model.ProviderBinding{
			"fake": {Provider: prov, Targets: []model.TargetDescriptor{{Provider: "fake", Model: "m1", Protocol: "test", CredentialSource: "none", Generation: "g1"}}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close(context.Background())

	repo := t.TempDir()
	os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module calcdemo\n\ngo 1.26\n"), 0o644)
	os.WriteFile(filepath.Join(repo, "calc.go"), []byte("package calcdemo\n\nfunc Add(a, b int) int { return a - b }\n"), 0o644)
	os.WriteFile(filepath.Join(repo, "calc_test.go"), []byte("package calcdemo\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n\tif Add(2, 3) != 5 {\n\t\tt.Fatalf(\"Add(2,3) mismatch\")\n\t}\n}\n"), 0o644)

	// Script real built-in tool loop: read -> bash test fails -> edit fix -> bash test passes -> explain.
	prov.push(func(ctx context.Context, req model.Request, emit func(model.Delta) error) (model.Final, error) {
		return uiToolFinal(message.Call{ID: "s10-read", Name: "read", Arguments: `{"path":"calc.go"}`}), nil
	})
	prov.push(func(ctx context.Context, req model.Request, emit func(model.Delta) error) (model.Final, error) {
		return uiToolFinal(message.Call{ID: "s10-test1", Name: "bash", Arguments: `{"command":"go test ./..."}`}), nil
	})
	prov.push(func(ctx context.Context, req model.Request, emit func(model.Delta) error) (model.Final, error) {
		return uiToolFinal(message.Call{ID: "s10-edit", Name: "edit", Arguments: `{"path":"calc.go","oldText":"return a - b","newText":"return a + b"}`}), nil
	})
	prov.push(func(ctx context.Context, req model.Request, emit func(model.Delta) error) (model.Final, error) {
		return uiToolFinal(message.Call{ID: "s10-test2", Name: "bash", Arguments: `{"command":"go test ./..."}`}), nil
	})
	prov.push(func(ctx context.Context, req model.Request, emit func(model.Delta) error) (model.Final, error) {
		return uiTextFinal("已把 Add 从减法改为加法，go test 全部通过"), nil
	})

	sess, err := r.Open(t.Context(), sdk.OpenOptions{CWD: repo, Interactive: true, Model: "fake/m1"})
	if err != nil {
		t.Fatal(err)
	}
	sid := sess.ID()

	var app *DesktopApp
	tester := kui.NewTester(func() {
		eng := kui.CurrentContext().Engine()
		app = NewDesktopApp(r, eng, AppOptions{DataDir: dataDir})
		app.attachSessionOnUI(sess, true)
		app.BuildRootView()
	}, 1180, 780)
	ctrl := app.ActiveCtrl()
	pumpTesterUntil(t, tester, "s10 session baseline", func() bool { return ctrl.SnapSig.Peek().Stamp.At.Instance != "" })

	if _, err := sess.Config().SetWorkspaceEnabled(t.Context(), ctrl.SnapSig.Peek().WorkspaceID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := sess.Config().SetApprovalMode(t.Context(), session.ApprovalYolo); err != nil {
		t.Fatal(err)
	}
	ctrl.RetryLoadOnUI()
	pumpTesterUntil(t, tester, "workspace enabled for s10", func() bool {
		return ctrl.SnapSig.Peek().WorkspaceEnabled && ctrl.SnapSig.Peek().ApprovalMode == session.ApprovalYolo
	})

	ctrl.OnDraftEdited("修复 Add 函数失败测试")
	tester.Pump()
	tester.ClickKey("btn-primary-send")
	pumpTesterUntil(t, tester, "s10 repair run completed", func() bool {
		s := ctrl.SnapSig.Peek()
		return s.State == session.StateIdle && s.LastRun != nil && s.LastRun.Outcome == session.RunCompleted
	})
	_ = ctrl.ActionErrSig.Peek()
	fixed, _ := os.ReadFile(filepath.Join(repo, "calc.go"))
	if !strings.Contains(string(fixed), "return a + b") {
		t.Fatalf("calc.go not repaired by desktop agent loop: %s", fixed)
	}
	if !tester.HasTextContaining("已把 Add 从减法改为加法") {
		t.Fatal("final explanation missing in desktop view")
	}

	// Close and reopen via ResumeSession: history restored, no model call on reopen.
	app.CloseTab(string(sid), false)
	pumpTesterUntil(t, tester, "s10 tab released handle", func() bool {
		for _, h := range r.OpenSessions() {
			if h.ID() == sid {
				return false
			}
		}
		return true
	})
	callsBeforeReopen := prov.calls()
	app.ResumeSession(sid, false)
	dl := time.Now().Add(6 * time.Second)
	okRe := false
	for time.Now().Before(dl) {
		tester.Pump()
		c := app.ActiveCtrl()
		if c != nil && c.Session().ID() == sid {
			hp, hr := false, false
			for _, h := range c.HistSig.Peek() {
				if h.Message != nil {
					for _, pt := range h.Message.Parts {
						if tx, ok := pt.(message.Text); ok {
							if strings.Contains(string(tx), "修复 Add 函数失败测试") {
								hp = true
							}
							if strings.Contains(string(tx), "已把 Add 从减法改为加法") {
								hr = true
							}
						}
					}
				}
			}
			if hp && hr {
				okRe = true
				break
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	if c := app.ActiveCtrl(); c != nil && c.SnapSig.Peek().ReadOnly {
		t.Fatalf("resume with existing workspace must open writable; snap=%+v", c.SnapSig.Peek())
	}
	if !okRe {
		c := app.ActiveCtrl()
		t.Logf("timeout reopen: appErr=%q notice=%q activeNil=%v", app.AppErrSig.Peek(), app.AppNoticeSig.Peek(), c == nil)
		if c != nil {
			t.Logf("ctrl sid=%s want=%s leaf=%s rev=%d histLen=%d ctrlErr=%q", c.Session().ID(), sid, c.SnapSig.Peek().Leaf, c.SnapSig.Peek().Revision, len(c.HistSig.Peek()), c.ActionErrSig.Peek())
			for _, h := range c.HistSig.Peek() {
				t.Logf("  item id=%s parent=%s adv=%v onpath=%v type=%s", h.ID, h.ParentID, h.Advance, h.OnPath, h.Type)
			}
		}
		t.Fatal("reopen history check failed")
	}
	if prov.calls() != callsBeforeReopen {
		t.Fatal("reopen must not auto-continue model Run")
	}

	// Release handles, move original repo directory away, and Rebind via explicit UI confirmation.
	app.CloseTab(string(sid), false)
	pumpTesterUntil(t, tester, "handle closed before Rebind", func() bool {
		for _, h := range r.OpenSessions() {
			if h.ID() == sid {
				return false
			}
		}
		return true
	})
	moved := filepath.Join(t.TempDir(), "relocated-repo")
	if err := os.Rename(repo, moved); err != nil {
		t.Fatal(err)
	}

	// Read-only open by ID while original directory is missing works (no auto-rebind).
	sRO, err := r.Open(t.Context(), sdk.OpenOptions{Resume: sid, ReadOnly: true})
	if err != nil {
		t.Fatalf("read-only open with missing CWD must succeed: %v", err)
	}
	snapRO, _ := sRO.Observer().Snapshot(t.Context())
	if !snapRO.ReadOnly {
		t.Fatal("expected ReadOnly=true for missing-dir read-only open")
	}
	_ = sRO.Close(context.Background())

	// Explicit Rebind confirmation in DesktopApp.
	app.RequestRebind(sid, repo, moved)
	if !app.RebindOpenSig.Peek() {
		t.Fatal("rebind confirmation modal not opened")
	}
	callsBeforeRebind := prov.calls()
	app.ConfirmRebind(moved)
	pumpTesterUntil(t, tester, "Rebind completed and session reopened under new CWD", func() bool {
		c := app.ActiveCtrl()
		if c == nil || c.Session().ID() != sid {
			return false
		}
		gotCWD := c.SnapSig.Peek().CWD
		wantAbs, _ := filepath.EvalSymlinks(moved)
		gotAbs, _ := filepath.EvalSymlinks(gotCWD)
		return gotAbs != "" && gotAbs == wantAbs
	})
	ctrlAfter := app.ActiveCtrl()
	snapAfter := ctrlAfter.SnapSig.Peek()
	if snapAfter.WorkspaceEnabled {
		t.Fatal("after Rebind workspace must require re-authorization (WorkspaceEnabled=false)")
	}
	if prov.calls() != callsBeforeRebind {
		t.Fatal("after Rebind no model request may auto-continue")
	}
}
