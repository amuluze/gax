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

func TestProjectConfigTightensFloorAndDeniesPathsS11(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ctx := t.Context()
	dir := t.TempDir()
	writeProjectConfig(t, dir, "# project policy\napproval_floor: write\ndeny_paths:\n  - private/secrets\n  - \"*.restricted\"\n")
	write := &countingTool{name: "write_file"}
	p := &queuedProvider{}
	cfg := scriptedConfig(journal.NewMemory(), p, []tool.Registration{toolRegistration(write, tool.Write)})
	s := openWith(t, cfg, OpenOptions{CWD: dir, Interactive: false})
	snap, err := s.Snapshot(ctx)
	if err != nil || snap.ApprovalFloor != session.ApprovalWrite || snap.ApprovalMode != session.ApprovalWrite {
		t.Fatal(snap, err)
	}
	if _, err := s.SetApprovalMode(ctx, session.ApprovalYolo); !errors.Is(err, session.ErrConflict) {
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
	t.Setenv("HOME", t.TempDir())
	for _, tc := range []struct {
		name string
		text string
		line string
	}{
		{"bad floor", "# comment\napproval_floor: invalid\n", ":2:"},
		{"bad mode", "# comment\napproval_mode: invalid\n", ":2:"},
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
	t.Setenv("HOME", t.TempDir())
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

func TestConfigLayersMergeAndPrecedence(t *testing.T) {
	t.Run("no config files keeps defaults", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		dir := t.TempDir()
		got, err := loadConfig("", dir)
		if err != nil {
			t.Fatal(err)
		}
		if got.floor != "" || len(got.denyPaths) != 0 {
			t.Fatalf("missing configs changed policy: %+v", got)
		}
	})

	t.Run("project alone", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		dir := t.TempDir()
		writeProjectConfig(t, dir, "approval_floor: yolo\n")
		got, err := loadConfig("", dir)
		if err != nil || got.floor != session.ApprovalYolo {
			t.Fatalf("project-only floor=%q err=%v", got.floor, err)
		}
	})

	t.Run("global only", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		writeProjectConfig(t, home, "approval_floor: write\ndeny_paths:\n  - \"global-secret/**\"\n")
		dir := t.TempDir()
		got, err := loadConfig("", dir)
		if err != nil || got.floor != session.ApprovalWrite || strings.Join(got.denyPaths, "|") != "global-secret/**" {
			t.Fatalf("global-only policy=%+v err=%v", got, err)
		}
	})

	t.Run("project merges over global and cannot loosen floor", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		writeProjectConfig(t, home, "approval_floor: always-ask\ndeny_paths:\n  - \"global-secret/**\"\n  - shared.txt\n")
		dir := t.TempDir()
		writeProjectConfig(t, dir, "approval_floor: yolo\ndeny_paths:\n  - project-secret.txt\n  - shared.txt\n")
		got, err := loadConfig("", dir)
		if err != nil {
			t.Fatal(err)
		}
		if got.floor != session.ApprovalAlwaysAsk {
			t.Fatalf("project loosened global floor: %q", got.floor)
		}
		want := "global-secret/**|shared.txt|project-secret.txt|shared.txt"
		if strings.Join(got.denyPaths, "|") != want {
			t.Fatalf("merged deny_paths=%q want %q", strings.Join(got.denyPaths, "|"), want)
		}
	})

	t.Run("stricter project floor wins", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		writeProjectConfig(t, home, "approval_floor: write\n")
		dir := t.TempDir()
		writeProjectConfig(t, dir, "approval_floor: always-ask\n")
		got, err := loadConfig("", dir)
		if err != nil || got.floor != session.ApprovalAlwaysAsk {
			t.Fatalf("stricter project floor=%q err=%v", got.floor, err)
		}
	})
}

func TestGlobalConfigAppliesToSession(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ctx := t.Context()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	writeProjectConfig(t, home, "approval_floor: write\ndeny_paths:\n  - \"global-secret/**\"\n")
	dir := t.TempDir()
	write := &countingTool{name: "write_file"}
	p := &queuedProvider{}
	cfg := scriptedConfig(journal.NewMemory(), p, []tool.Registration{toolRegistration(write, tool.Write)})
	s := openWith(t, cfg, OpenOptions{CWD: dir, Interactive: false})
	snap, err := s.Snapshot(ctx)
	if err != nil || snap.ApprovalFloor != session.ApprovalWrite || snap.ApprovalMode != session.ApprovalWrite {
		t.Fatal(snap, err)
	}
	if _, err := s.SetApprovalMode(ctx, session.ApprovalYolo); !errors.Is(err, session.ErrConflict) {
		t.Fatal(err)
	}
	runWrite := func(id, target string) message.ResultStatus {
		p.push(callFinal(message.CallID(id+"-call"), "write_file", `{"path":"`+target+`"}`), textFinal("done"))
		r, err := s.Submit(ctx, session.Input{ID: message.PromptID(id), Route: session.Prompt, Text: id})
		if err != nil {
			t.Fatal(err)
		}
		if result, err := s.WaitRun(ctx, r.Run); err != nil || result.Outcome != session.RunCompleted {
			t.Fatal(result, err)
		}
		_, _ = s.WaitForSettled(ctx)
		return lastToolResult(t, s).Status
	}
	if got := runWrite("global-deny", filepath.Join(dir, "global-secret", "token.txt")); got != message.ResultDenied || lastToolResult(t, s).Text != "sensitive_path" {
		t.Fatal(got, lastToolResult(t, s))
	}
	if got := runWrite("allow", filepath.Join(dir, "notes.txt")); got != message.ResultOK || write.calls.Load() != 1 {
		t.Fatal(got, write.calls.Load(), lastToolResult(t, s))
	}
}

func TestGlobalConfigRejectsMalformedAndExtraKeys(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, tc := range []struct {
		name string
		text string
		line string
	}{
		{"bad floor", "# comment\napproval_floor: invalid\n", ":2:"},
		{"bad mode", "# comment\napproval_mode: [nope]\n", ":2:"},
		{"unknown extra key", "# comment\nhard_deny: false\n", ":2:"},
		{"duplicate floor", "approval_floor: write\napproval_floor: always-ask\n", ":2:"},
		{"bad glob", "deny_paths:\n  - '[unclosed'\n", ":2:"},
		{"second document", "approval_floor: write\n---\napproval_floor: yolo\n", ":3:"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			path := writeProjectConfig(t, home, tc.text)
			dir := t.TempDir()
			base := journal.NewMemory()
			cfg := scriptedConfig(base, &queuedProvider{}, nil)
			_, err := Open(t.Context(), cfg, OpenOptions{CWD: dir}, func(message.SessionID) {})
			if err == nil || !strings.Contains(err.Error(), "global config ") || !strings.Contains(err.Error(), path+tc.line) {
				t.Fatalf("err=%v, want global config %s line %s", err, path, tc.line)
			}
			metas, listErr := base.ListMeta(context.Background(), journal.MetaFilter{IncludeArchived: true})
			manifests, manifestErr := base.ListManifests(context.Background(), "")
			if listErr != nil || manifestErr != nil || len(metas) != 0 || len(manifests) != 0 {
				t.Fatalf("invalid global config created a session: meta=%v manifest=%v err=%v/%v", metas, manifests, listErr, manifestErr)
			}
		})
	}
}

func TestGlobalConfigReloadUpdatesAndPreservesOldOnError(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ctx := t.Context()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	globalPath := writeProjectConfig(t, home, "approval_floor: write\ndeny_paths:\n  - \"global-secret/**\"\n")
	dir := t.TempDir()
	write := &countingTool{name: "write_file"}
	p := &queuedProvider{}
	cfg := scriptedConfig(journal.NewMemory(), p, []tool.Registration{toolRegistration(write, tool.Write)})
	s := openWith(t, cfg, OpenOptions{CWD: dir, Interactive: false})
	snap, err := s.Snapshot(ctx)
	if err != nil || snap.ApprovalFloor != session.ApprovalWrite {
		t.Fatal(snap, err)
	}
	stable, _ := s.Snapshot(ctx)

	if err := os.WriteFile(globalPath, []byte("# still comment\napproval_floor: nope\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Reload(ctx, session.ReloadConfig); err == nil || !strings.Contains(err.Error(), globalPath+":2:") {
		t.Fatal(err)
	}
	afterBad, _ := s.Snapshot(ctx)
	if afterBad.ApprovalFloor != stable.ApprovalFloor || afterBad.ApprovalMode != stable.ApprovalMode || afterBad.ConfigRevision != stable.ConfigRevision {
		t.Fatal("invalid global reload changed state", afterBad, stable)
	}
	p.push(callFinal("old-deny-call", "write_file", `{"path":"`+filepath.Join(dir, "global-secret", "y.txt")+`"}`), textFinal("done"))
	r, err := s.Submit(ctx, session.Input{ID: "old-deny", Route: session.Prompt, Text: "old-deny"})
	if err != nil {
		t.Fatal(err)
	}
	if res, err := s.WaitRun(ctx, r.Run); err != nil || res.Outcome != session.RunCompleted {
		t.Fatal(res, err)
	}
	_, _ = s.WaitForSettled(ctx)
	if got := lastToolResult(t, s); got.Status != message.ResultDenied || got.Text != "sensitive_path" {
		t.Fatal(got)
	}

	if err := os.WriteFile(globalPath, []byte("approval_floor: always-ask\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rev, err := s.Reload(ctx, session.ReloadConfig)
	if err != nil || rev <= stable.ConfigRevision {
		t.Fatal(rev, err)
	}
	final, _ := s.Snapshot(ctx)
	if final.ApprovalFloor != session.ApprovalAlwaysAsk || final.ApprovalMode != session.ApprovalAlwaysAsk || final.ConfigRevision != rev {
		t.Fatal(final)
	}
}

func TestConfigOfflineNeverReadsGlobalOrProject(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	writeProjectConfig(t, home, "approval_floor: always-ask\ndeny_paths:\n  - \"global-secret/**\"\n")
	dir := t.TempDir()
	writeProjectConfig(t, dir, "approval_floor: [broken\n")
	cfg := scriptedConfig(journal.NewMemory(), &queuedProvider{}, nil)
	cfg.Offline = true
	s := openWith(t, cfg, OpenOptions{CWD: dir, Interactive: false})
	snap, err := s.Snapshot(t.Context())
	if err != nil || snap.ApprovalFloor != session.ApprovalYolo || snap.ApprovalMode != session.ApprovalYolo {
		t.Fatalf("offline read config layers: %+v err=%v", snap, err)
	}
	if _, err := s.Reload(t.Context(), session.ReloadConfig); !errors.Is(err, session.ErrUnsupported) {
		t.Fatalf("offline ReloadConfig=%v", err)
	}
}

func TestApprovalModeDefaultLayersApplyToNewSessionsS11(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeProjectConfig(t, home, "approval_mode: yolo\n")
	dir := t.TempDir()
	base := journal.NewMemory()
	cfg := scriptedConfig(base, &queuedProvider{}, nil)

	s := openWith(t, cfg, OpenOptions{CWD: dir, Interactive: false})
	snap, err := s.Snapshot(t.Context())
	if err != nil || snap.ApprovalMode != session.ApprovalYolo || snap.ApprovalFloor != session.ApprovalYolo {
		t.Fatalf("user approval_mode not applied to a new session: %+v err=%v", snap, err)
	}
	// The default only fills the absence of a stored choice; it is not stored.
	meta, err := base.LoadMeta(t.Context(), s.ID())
	if err != nil || meta.ApprovalMode != "" {
		t.Fatalf("derived default must stay unstored: %+v err=%v", meta, err)
	}

	// A project may only tighten the user default.
	writeProjectConfig(t, dir, "approval_mode: always-ask\n")
	snap, _ = openWith(t, cfg, OpenOptions{CWD: dir, Interactive: false}).Snapshot(t.Context())
	if snap.ApprovalMode != session.ApprovalAlwaysAsk {
		t.Fatalf("project approval_mode must tighten the user default: %s", snap.ApprovalMode)
	}
	writeProjectConfig(t, home, "approval_mode: write\n")
	writeProjectConfig(t, dir, "approval_mode: yolo\n")
	snap, _ = openWith(t, cfg, OpenOptions{CWD: dir, Interactive: false}).Snapshot(t.Context())
	if snap.ApprovalMode != session.ApprovalWrite {
		t.Fatalf("project approval_mode loosened the user default: %s", snap.ApprovalMode)
	}

	// A default wider than a floor is clamped, not an error.
	writeProjectConfig(t, home, "approval_mode: yolo\napproval_floor: always-ask\n")
	writeProjectConfig(t, dir, "")
	snap, _ = openWith(t, cfg, OpenOptions{CWD: dir, Interactive: false}).Snapshot(t.Context())
	if snap.ApprovalMode != session.ApprovalAlwaysAsk || snap.ApprovalFloor != session.ApprovalAlwaysAsk {
		t.Fatalf("default wider than floor must clamp: %+v", snap)
	}
}

func TestReloadReappliesApprovalDefaultToUnstoredSessionS11(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	globalPath := writeProjectConfig(t, home, "")
	dir := t.TempDir()
	base := journal.NewMemory()
	cfg := scriptedConfig(base, &queuedProvider{}, nil)
	s := openWith(t, cfg, OpenOptions{CWD: dir, Interactive: true})
	ctx := t.Context()
	snap, _ := s.Snapshot(ctx)
	if snap.ApprovalMode != session.ApprovalYolo {
		t.Fatal(snap.ApprovalMode)
	}

	// Without a stored choice the session follows the reloaded default.
	if err := os.WriteFile(globalPath, []byte("approval_mode: always-ask\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Reload(ctx, session.ReloadConfig); err != nil {
		t.Fatal(err)
	}
	snap, _ = s.Snapshot(ctx)
	meta, _ := base.LoadMeta(ctx, s.ID())
	if snap.ApprovalMode != session.ApprovalAlwaysAsk || meta.ApprovalMode != "" {
		t.Fatalf("unstored session must follow the reloaded default without persisting it: mode=%s meta=%q", snap.ApprovalMode, meta.ApprovalMode)
	}

	// Once chosen, the stored selection no longer follows the default.
	if _, err := s.SetApprovalMode(ctx, session.ApprovalAlwaysAsk); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(globalPath, []byte("approval_mode: write\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Reload(ctx, session.ReloadConfig); err != nil {
		t.Fatal(err)
	}
	snap, _ = s.Snapshot(ctx)
	if snap.ApprovalMode != session.ApprovalAlwaysAsk {
		t.Fatalf("stored selection changed by reload: %s", snap.ApprovalMode)
	}

	// A stored selection wider than a tightened floor is backfilled, as before.
	if _, err := s.SetApprovalMode(ctx, session.ApprovalWrite); err != nil {
		t.Fatal(err)
	}
	snap, _ = s.Snapshot(ctx)
	writeProjectConfig(t, dir, "approval_floor: always-ask\n")
	rev, err := s.Reload(ctx, session.ReloadConfig)
	if err != nil || rev <= snap.ConfigRevision {
		t.Fatal(rev, err)
	}
	snap, _ = s.Snapshot(ctx)
	meta, _ = base.LoadMeta(ctx, s.ID())
	if snap.ApprovalMode != session.ApprovalAlwaysAsk || snap.ConfigRevision != rev || meta.ApprovalMode != "always-ask" {
		t.Fatalf("tightened floor must backfill: mode=%s rev=%d/%d meta=%q", snap.ApprovalMode, snap.ConfigRevision, rev, meta.ApprovalMode)
	}
}

func TestOpenOptionsApprovalModeOutranksStoredAndDefaultS11(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	base := journal.NewMemory()
	cfg := scriptedConfig(base, &queuedProvider{}, nil)
	ctx := t.Context()

	// An explicit selection is a new session's stored choice, like OpenOptions.Model.
	s := openWith(t, cfg, OpenOptions{CWD: dir, ApprovalMode: session.ApprovalYolo})
	snap, _ := s.Snapshot(ctx)
	meta, _ := base.LoadMeta(ctx, s.ID())
	if snap.ApprovalMode != session.ApprovalYolo || meta.ApprovalMode != "yolo" {
		t.Fatalf("explicit selection not applied and stored: mode=%s meta=%q", snap.ApprovalMode, meta.ApprovalMode)
	}
	id := s.ID()
	if err := s.Close(ctx); err != nil {
		t.Fatal(err)
	}

	// Invalid and below-floor selections fail before a session exists or a lease is taken.
	count := func() int {
		metas, err := base.ListMeta(ctx, journal.MetaFilter{IncludeArchived: true})
		if err != nil {
			t.Fatal(err)
		}
		return len(metas)
	}
	before := count()
	if _, err := Open(ctx, cfg, OpenOptions{CWD: dir, ApprovalMode: "bogus"}, func(message.SessionID) {}); !errors.Is(err, session.ErrConflict) {
		t.Fatal(err)
	}
	writeProjectConfig(t, dir, "approval_floor: always-ask\n")
	if _, err := Open(ctx, cfg, OpenOptions{CWD: dir, ApprovalMode: session.ApprovalYolo}, func(message.SessionID) {}); !errors.Is(err, session.ErrConflict) {
		t.Fatal(err)
	}
	if _, err := Open(ctx, cfg, OpenOptions{Resume: id, ApprovalMode: session.ApprovalYolo}, func(message.SessionID) {}); !errors.Is(err, session.ErrConflict) {
		t.Fatal(err)
	}
	if count() != before {
		t.Fatal("a refused selection created a session")
	}
	writeProjectConfig(t, dir, "")

	// On a resumed session the selection applies for this open only.
	s2, err := Open(ctx, cfg, OpenOptions{Resume: id, ApprovalMode: session.ApprovalAlwaysAsk}, func(message.SessionID) {})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s2.Close(context.Background()) })
	snap, _ = s2.Snapshot(ctx)
	meta, _ = base.LoadMeta(ctx, id)
	if snap.ApprovalMode != session.ApprovalAlwaysAsk || meta.ApprovalMode != "yolo" {
		t.Fatalf("per-open selection must not persist on resume: mode=%s meta=%q", snap.ApprovalMode, meta.ApprovalMode)
	}
	// An explicit choice supersedes it, so a reload cannot resurrect it.
	if _, err := s2.SetApprovalMode(ctx, session.ApprovalWrite); err != nil {
		t.Fatal(err)
	}
	if _, err := s2.Reload(ctx, session.ReloadConfig); err != nil {
		t.Fatal(err)
	}
	snap, _ = s2.Snapshot(ctx)
	meta, _ = base.LoadMeta(ctx, id)
	if snap.ApprovalMode != session.ApprovalWrite || meta.ApprovalMode != "write" {
		t.Fatalf("explicit choice must replace the per-open selection: mode=%s meta=%q", snap.ApprovalMode, meta.ApprovalMode)
	}

	// Read-only opens validate the value and only display it.
	ro, err := Open(ctx, cfg, OpenOptions{Resume: id, ReadOnly: true, ApprovalMode: session.ApprovalYolo}, func(message.SessionID) {})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ro.Close(context.Background()) })
	snap, _ = ro.Snapshot(ctx)
	meta, _ = base.LoadMeta(ctx, id)
	if snap.ApprovalMode != session.ApprovalYolo || meta.ApprovalMode != "write" {
		t.Fatalf("read-only override must only display: mode=%s meta=%q", snap.ApprovalMode, meta.ApprovalMode)
	}
	if _, err := Open(ctx, cfg, OpenOptions{Resume: id, ReadOnly: true, ApprovalMode: "bogus"}, func(message.SessionID) {}); !errors.Is(err, session.ErrConflict) {
		t.Fatal(err)
	}
}

func TestForkCopiesStoredApprovalSelectionAndPerOpenOverrideS11(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeProjectConfig(t, home, "approval_mode: yolo\n")
	dir := t.TempDir()
	base := journal.NewMemory()
	p := &queuedProvider{}
	cfg := scriptedConfig(base, p, nil)
	s := openWith(t, cfg, OpenOptions{CWD: dir, Interactive: true})
	ctx := t.Context()
	p.push(textFinal("ok"))
	r, err := s.Submit(ctx, session.Input{ID: "q1", Route: session.Prompt, Text: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	if res, err := s.WaitRun(ctx, r.Run); err != nil || res.Outcome != session.RunCompleted {
		t.Fatal(res, err)
	}
	if _, err := s.WaitForSettled(ctx); err != nil {
		t.Fatal(err)
	}

	// A derived session forks into a derived copy that still follows the default.
	fork, err := s.Tree().Fork(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fork.Close(context.Background()) })
	snap, _ := fork.Observer().Snapshot(ctx)
	meta, _ := base.LoadMeta(ctx, fork.ID())
	if snap.ApprovalMode != session.ApprovalYolo || meta.ApprovalMode != "" {
		t.Fatalf("derived fork must stay derived: mode=%s meta=%q", snap.ApprovalMode, meta.ApprovalMode)
	}

	// A stored selection is copied as stored.
	if _, err := s.SetApprovalMode(ctx, session.ApprovalAlwaysAsk); err != nil {
		t.Fatal(err)
	}
	fork2, err := s.Tree().Fork(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fork2.Close(context.Background()) })
	snap, _ = fork2.Observer().Snapshot(ctx)
	meta, _ = base.LoadMeta(ctx, fork2.ID())
	if snap.ApprovalMode != session.ApprovalAlwaysAsk || meta.ApprovalMode != "always-ask" {
		t.Fatalf("stored selection must be copied as stored: mode=%s meta=%q", snap.ApprovalMode, meta.ApprovalMode)
	}
}

func TestSaveGlobalApprovalModeWritesUserLayerS11(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, ".gax", "config.yml")

	// A missing file (and directory) is created with only the default.
	if err := SaveGlobalApprovalMode(path, session.ApprovalYolo); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil || strings.TrimSpace(string(got)) != "approval_mode: yolo" {
		t.Fatalf("file=%q err=%v", got, err)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode=%v err=%v", fi.Mode().Perm(), err)
	}

	// Existing keys and comments survive; the value is replaced in place.
	if err := os.WriteFile(path, []byte("# user policy\napproval_floor: write\ndeny_paths:\n  - \"private/**\"\napproval_mode: yolo # old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SaveGlobalApprovalMode(path, session.ApprovalAlwaysAsk); err != nil {
		t.Fatal(err)
	}
	got, _ = os.ReadFile(path)
	text := string(got)
	for _, want := range []string{"# user policy", "approval_floor: write", "private/**", "approval_mode: always-ask"} {
		if !strings.Contains(text, want) {
			t.Fatalf("saved file lost %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "approval_mode: yolo") {
		t.Fatalf("stale default kept:\n%s", text)
	}
	policy, err := loadConfig("", "")
	if err != nil || policy.mode != session.ApprovalAlwaysAsk || policy.floor != session.ApprovalWrite || len(policy.denyPaths) != 1 {
		t.Fatalf("reloaded policy=%+v err=%v", policy, err)
	}

	// Looser than the file's own floor, invalid values and malformed files are refused untouched.
	if err := os.WriteFile(path, []byte("approval_floor: always-ask\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SaveGlobalApprovalMode(path, session.ApprovalYolo); !errors.Is(err, session.ErrConflict) {
		t.Fatal(err)
	}
	if err := SaveGlobalApprovalMode(path, "bogus"); !errors.Is(err, session.ErrConflict) {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("hard_deny: false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SaveGlobalApprovalMode(path, session.ApprovalWrite); err == nil || !strings.Contains(err.Error(), path+":1:") {
		t.Fatal(err)
	}
	got, _ = os.ReadFile(path)
	if string(got) != "hard_deny: false\n" {
		t.Fatalf("malformed file rewritten: %q", got)
	}
}
