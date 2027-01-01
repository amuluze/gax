package sdk_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amu/gax/internal/store"
	"github.com/amu/gax/sdk"
	"github.com/amu/gax/sdk/extension"
	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
	"github.com/amu/gax/sdk/session"
	"github.com/amu/gax/sdk/tool"
)

func TestAfterToolPatchPersistsAndOnEventNeverBlocksClose(t *testing.T) {
	ctx := t.Context()
	backend, err := store.New(filepath.Join(t.TempDir(), "store"))
	if err != nil {
		t.Fatal(err)
	}
	var hookCalls atomic.Int32
	never := make(chan struct{})
	defer close(never)
	eventSeen := make(chan struct{})
	var seenOnce sync.Once

	hooks := extension.Hooks{
		AfterTool: []extension.AfterToolHook{
			{Name: "panic-after", Run: func(context.Context, extension.AfterToolInfo) (extension.ToolResultPatch, error) {
				panic("after panic should be isolated")
			}},
			{Name: "patch-after", Run: func(_ context.Context, info extension.AfterToolInfo) (extension.ToolResultPatch, error) {
				hookCalls.Add(1)
				if info.Name != "demo_ro" {
					return extension.ToolResultPatch{}, nil
				}
				return extension.ToolResultPatch{Text: "PATCHED_VISIBLE_SUMMARY"}, nil
			}},
		},
		OnEvent: []extension.EventHook{
			{Name: "forever-blocker", Run: func(context.Context, session.Event) error {
				seenOnce.Do(func() { close(eventSeen) })
				<-never
				return nil
			}},
		},
	}
	m := &scriptModel{}
	m.push(func(context.Context, model.Request) (model.Final, error) {
		return toolCallsFinal(message.Call{ID: "t1", Name: "demo_ro", Arguments: `{"n":"1"}`}), nil
	})
	m.push(func(ctx context.Context, req model.Request) (model.Final, error) {
		if !strings.Contains(messagesTextDump(req.History), "PATCHED_VISIBLE_SUMMARY") {
			t.Errorf("model history did not receive AfterTool patched text: %s", messagesTextDump(req.History))
		}
		return textEndFinal("done"), nil
	})
	reg := tool.Registration{
		Name: "demo_ro", Version: "1", Source: "test", Effect: tool.Read,
		Schema: `{"type":"object","properties":{"n":{"type":"string"}}}`,
		New: func(message.SessionID) (tool.Tool, error) {
			return toolFunc(func(ctx context.Context, inv tool.Invocation, _ func(tool.Progress) error) (message.Result, error) {
				return message.Result{For: inv.Call.ID, Status: message.ResultOK, Text: "ORIGINAL_TOOL_OUTPUT"}, nil
			}), nil
		},
	}
	_, s := open1F(t,
		sdk.Options{DataDir: filepath.Join(t.TempDir(), "data"), Store: backend, Meta: backend, Blobs: backend, Tools: []tool.Registration{reg}, Hooks: hooks,
			Providers: map[string]model.ProviderBinding{"fake": {Provider: m, Targets: []model.TargetDescriptor{{Provider: "fake", Model: "model"}}}}},
		sdk.OpenOptions{CWD: t.TempDir(), Model: "fake/model", Interactive: true},
	)
	enableToolsForTest(t, s)
	res := submitAndWait(t, s, "hook-run", "use demo_ro")
	if res.Outcome != session.RunCompleted || hookCalls.Load() != 1 {
		t.Fatalf("run failed or hook not called: %+v hookCalls=%d", res, hookCalls.Load())
	}
	<-eventSeen // hook received at least one event before blocking forever
	var tr *message.Result
	for _, it := range openPages(t, s) {
		if it.Message != nil {
			for _, p := range it.Message.Parts {
				if rr, ok := p.(message.Result); ok && rr.For == "t1" {
					v := rr
					tr = &v
				}
			}
		}
	}
	if tr == nil || tr.Status != message.ResultOK || tr.Text != "PATCHED_VISIBLE_SUMMARY" || tr.RawBlob == nil {
		t.Fatalf("persisted toolResult missing AfterTool text/rawBlob pairing: %+v", tr)
	}
	rc, err := backend.OpenBlob(ctx, s.ID(), *tr.RawBlob)
	if err != nil {
		t.Fatal(err)
	}
	rawBytes, _ := io.ReadAll(rc)
	rc.Close()
	if string(rawBytes) != "ORIGINAL_TOOL_OUTPUT" {
		t.Fatalf("rawBlob audit content mismatch: %q", rawBytes)
	}
	if _, err := s.Flush(ctx); err != nil {
		t.Fatalf("Flush blocked by stuck OnEvent hook: %v", err)
	}
	closeCtx, cancelClose := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancelClose()
	if err := s.Close(closeCtx); err != nil {
		t.Fatalf("Close blocked on permanently stuck OnEvent consumer: %v", err)
	}
}

func TestSkillsViaPublicReadAndReloadSkillsAndOfflinePurityS9(t *testing.T) {
	ctx := t.Context()
	home := t.TempDir()
	t.Setenv("HOME", home)
	cwd := t.TempDir()

	writeProjSkill := func(root, subdir, name, desc, body string) {
		d := filepath.Join(root, ".gax", "skills", subdir)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		raw := fmt.Sprintf("---\nname: %s\ndescription: %s\n---\n%s\n", name, desc, body)
		if err := os.WriteFile(filepath.Join(d, "SKILL.md"), []byte(raw), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// User overrides builtin; project overrides user.
	writeProjSkill(home, "rev", "rev", "USER_REV_DESC", "USER_REV_BODY")
	writeProjSkill(cwd, "rev", "rev", "PROJECT_REV_DESC", "PROJECT_REV_BODY")
	os.WriteFile(filepath.Join(cwd, ".gax", "skills", "rev", "guide.md"), []byte("SKILL_GUIDE_CONTENT"), 0o644)

	src := &staticSkillSource{metas: []extension.SkillMeta{{Name: "corp-skill", Description: "CORP_SKILL_DESC", Source: "corp"}}, content: map[string]string{"skill://corp-skill": "CORP_SKILL_BODY"}}
	m := &scriptModel{}
	r, s2 := open1F(t,
		sdk.Options{
			DataDir: t.TempDir(), SkillSources: []extension.SkillSource{src},
			Providers: map[string]model.ProviderBinding{"fake": {Provider: m, Targets: []model.TargetDescriptor{{Provider: "fake", Model: "model"}}}},
		},
		sdk.OpenOptions{CWD: cwd, Model: "fake/model", Interactive: true},
	)
	_ = r
	m.push(func(ctx context.Context, req model.Request) (model.Final, error) {
		joined := strings.Join(req.System, "\n")
		if !strings.Contains(joined, "skill://rev") || !strings.Contains(joined, "PROJECT_REV_DESC") || strings.Contains(joined, "USER_REV_DESC") || !strings.Contains(joined, "skill://corp-skill") {
			t.Errorf("skill index block wrong in System: %q", joined)
		}
		return toolCallsFinal(message.Call{ID: "sr1", Name: "read", Arguments: `{"path":"skill://rev"}`}), nil
	})
	m.push(func(ctx context.Context, req model.Request) (model.Final, error) {
		found := false
		for _, msg := range req.History {
			for _, p := range msg.Parts {
				if rr, ok := p.(message.Result); ok && rr.For == "sr1" {
					found = true
					if rr.Status != message.ResultOK || !strings.Contains(rr.Text, "PROJECT_REV_BODY") || strings.Contains(rr.Text, "USER_REV_BODY") || !strings.Contains(rr.Text, "guide.md") {
						t.Errorf("skill read body/source/resources wrong: %+v", rr)
					}
				}
			}
		}
		if !found {
			t.Error("no skill tool result in History")
		}
		return textEndFinal("skill1 done"), nil
	})
	enableToolsForTest(t, s2)
	res := submitAndWait(t, s2, "skill-t1", "load skill")
	if res.Outcome != session.RunCompleted {
		t.Fatalf("skill run failed: %+v", res)
	}

	// Add new skill and reload via public Reload(ReloadSkills).
	writeProjSkill(cwd, "extra", "extra-skill", "EXTRA_DESC_AFTER_RELOAD", "EXTRA_BODY")
	m.push(func(ctx context.Context, req model.Request) (model.Final, error) {
		if !strings.Contains(strings.Join(req.System, "\n"), "EXTRA_DESC_AFTER_RELOAD") {
			t.Error("ReloadSkills did not refresh System skill index")
		}
		return toolCallsFinal(message.Call{ID: "sr2", Name: "read", Arguments: `{"path":"skill://rev/guide.md"}`}), nil
	})
	m.push(func(ctx context.Context, req model.Request) (model.Final, error) {
		if !strings.Contains(messagesTextDump(req.History), "SKILL_GUIDE_CONTENT") {
			t.Errorf("relative skill resource not read: %s", messagesTextDump(req.History))
		}
		return textEndFinal("skill2 done"), nil
	})
	if _, err := s2.Config().Reload(ctx, session.ReloadSkills); err != nil {
		t.Fatalf("ReloadSkills failed: %v", err)
	}
	if res := submitAndWait(t, s2, "skill-t2", "read relative skill resource"); res.Outcome != session.RunCompleted {
		t.Fatalf("second skill run failed: %+v", res)
	}

	// OfflineDemo purity: reject Skills/Hooks/Commands and ReloadSkills.
	cmdRun := func(context.Context, extension.CommandContext, string) (extension.CommandResult, error) {
		return extension.CommandResult{}, nil
	}
	hookRun := func(context.Context, extension.RequestInfo) (extension.RequestPatch, error) {
		return extension.RequestPatch{}, nil
	}
	cmdOpt := sdk.Options{OfflineDemo: true, Commands: []extension.Command{{Name: "x", Run: cmdRun}}}
	hookOpt := sdk.Options{OfflineDemo: true, Hooks: extension.Hooks{BeforeRequest: []extension.BeforeRequestHook{{Name: "h", Run: hookRun}}}}
	skillOpt := sdk.Options{OfflineDemo: true, SkillSources: []extension.SkillSource{src}}
	for _, o := range []sdk.Options{skillOpt, cmdOpt, hookOpt} {
		if _, err := sdk.New(ctx, o); !errors.Is(err, session.ErrUnsupported) {
			t.Fatalf("OfflineDemo accepted extension port %+v: %v", o, err)
		}
	}
	or, err := sdk.New(ctx, sdk.Options{OfflineDemo: true})
	if err != nil {
		t.Fatal(err)
	}
	defer or.Close(ctx)
	osess, err := or.Open(ctx, sdk.OpenOptions{CWD: "/logical"})
	if err != nil {
		t.Fatal(err)
	}
	defer osess.Close(context.Background())
	if _, err := osess.Config().Reload(ctx, session.ReloadSkills); !errors.Is(err, session.ErrUnsupported) {
		t.Fatalf("OfflineDemo ReloadSkills err = %v, want ErrUnsupported", err)
	}
}

func messagesTextDump(msgs []message.Message) string {
	var b strings.Builder
	for _, m := range msgs {
		for _, p := range m.Parts {
			switch v := p.(type) {
			case message.Text:
				b.WriteString(string(v))
			case message.Result:
				b.WriteString(v.Text)
			}
		}
	}
	return b.String()
}

type staticSkillSource struct {
	metas   []extension.SkillMeta
	content map[string]string
}

func (s *staticSkillSource) List(context.Context) ([]extension.SkillMeta, error) { return s.metas, nil }
func (s *staticSkillSource) Load(_ context.Context, uri string) (extension.SkillContent, error) {
	return extension.SkillContent{Content: s.content[uri], Source: "corp"}, nil
}

type managedToolImpl struct {
	tool.Tool
	name  string
	mu    *sync.Mutex
	order *[]string
	count *atomic.Int32
}

func (m *managedToolImpl) Close(context.Context) error {
	n := m.count.Add(1)
	m.mu.Lock()
	*m.order = append(*m.order, m.name)
	m.mu.Unlock()
	_ = n
	return nil
}

func TestG73ManagedToolReverseCloseOnceAndInitFailureCleanup(t *testing.T) {
	ctx := t.Context()
	var mu sync.Mutex
	var closeOrder []string
	var ca, cz atomic.Int32
	constructed := []string{}
	mkReg := func(name string, fail bool) tool.Registration {
		return tool.Registration{
			Name: name, Version: "1", Source: "test", Effect: tool.Read,
			Schema: `{"type":"object","properties":{}}`,
			New: func(message.SessionID) (tool.Tool, error) {
				if fail {
					return nil, errors.New("injected init failure")
				}
				mu.Lock()
				constructed = append(constructed, name)
				mu.Unlock()
				base := toolFunc(func(context.Context, tool.Invocation, func(tool.Progress) error) (message.Result, error) {
					return message.Result{Status: message.ResultOK}, nil
				})
				cp := &ca
				if name == "z_last" {
					cp = &cz
				}
				return &managedToolImpl{Tool: base, name: name, mu: &mu, order: &closeOrder, count: cp}, nil
			},
		}
	}
	r, s := open1F(
		t,
		sdk.Options{DataDir: t.TempDir(), Tools: []tool.Registration{mkReg("z_last", false), mkReg("a_first", false)}},
		sdk.OpenOptions{CWD: t.TempDir()},
	)
	_ = r
	// Concurrent double Close.
	go func() { _ = s.Close(context.Background()) }()
	if err := s.Close(ctx); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	orderCopy := append([]string(nil), closeOrder...)
	mu.Unlock()
	if ca.Load() != 1 || cz.Load() != 1 || len(orderCopy) != 2 || orderCopy[0] != "z_last" || orderCopy[1] != "a_first" {
		t.Fatalf("ManagedTool close not reverse-once: order=%v counts=%d,%d constructed=%v", orderCopy, ca.Load(), cz.Load(), constructed)
	}

	// Open failure after first ManagedTool built: must close built instances once.
	r2, err := sdk.New(ctx, sdk.Options{DataDir: t.TempDir(), Tools: []tool.Registration{mkReg("a_first", false), mkReg("b_bad", true)}})
	if err != nil {
		t.Fatal(err)
	}
	defer r2.Close(context.Background())
	ca.Store(0)
	mu.Lock()
	closeOrder = nil
	mu.Unlock()
	if _, err := r2.Open(ctx, sdk.OpenOptions{CWD: t.TempDir()}); err == nil {
		t.Fatal("expected Open to fail on b_bad New error")
	}
	mu.Lock()
	gotOrder := append([]string(nil), closeOrder...)
	mu.Unlock()
	if ca.Load() != 1 || len(gotOrder) != 1 || gotOrder[0] != "a_first" {
		t.Fatalf("failed Open did not close already-built ManagedTool once: count=%d order=%v", ca.Load(), gotOrder)
	}
}

type managedProv struct {
	id        string
	closeCnt  atomic.Int32
	closed    chan struct{}
	genFn     func(ctx context.Context, req model.Request) (model.Final, error)
	closeOnce sync.Once
}

func (m *managedProv) Generate(ctx context.Context, req model.Request, _ func(model.Delta) error) (model.Final, error) {
	return m.genFn(ctx, req)
}
func (m *managedProv) Close(context.Context) error {
	m.closeOnce.Do(func() {
		m.closeCnt.Add(1)
		close(m.closed)
	})
	return nil
}

func TestG73ManagedProviderOwnedLeaseAndBorrowedNeverClosed(t *testing.T) {
	ctx := t.Context()
	// 1. Borrowed ManagedProvider via Options.Providers -> NEVER closed by Runtime.
	borrowed := &managedProv{id: "borrowed", closed: make(chan struct{})}
	borrowed.genFn = func(context.Context, model.Request) (model.Final, error) { return textEndFinal("borrowed reply"), nil }
	rB, err := sdk.New(ctx, sdk.Options{
		DataDir: t.TempDir(),
		Providers: map[string]model.ProviderBinding{
			"borrowed": {Provider: borrowed, Targets: []model.TargetDescriptor{{Provider: "borrowed", Model: "bm"}}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	sB, err := rB.Open(ctx, sdk.OpenOptions{CWD: t.TempDir(), Model: "borrowed/bm"})
	if err != nil {
		t.Fatal(err)
	}
	submitAndWait(t, sB, "borrowed-p1", "hi")
	_ = sB.Close(ctx)
	_ = rB.Close(ctx)
	if borrowed.closeCnt.Load() != 0 {
		t.Fatalf("borrowed Provider was closed by SDK: %d", borrowed.closeCnt.Load())
	}

	// 2. Factory-created ManagedProvider -> closed once after last in-flight borrow exits on route swap, then on Runtime.Close.
	var mu sync.Mutex
	var instances []*managedProv
	oldStarted := make(chan struct{})
	oldRelease := make(chan struct{})
	pf := model.ProtocolFactory{
		Info: model.ProtocolInfo{APIType: "mp-managed", DisplayName: "MP Managed"},
		New: func(_ context.Context, spec model.ProviderSpec, targets []model.TargetDescriptor, _ model.AuthResolver) (model.ProviderBinding, error) {
			mu.Lock()
			id := fmt.Sprintf("p%d", len(instances))
			p := &managedProv{id: id, closed: make(chan struct{})}
			p.genFn = func(ctx context.Context, req model.Request) (model.Final, error) {
				if id == "p0" {
					close(oldStarted)
					select {
					case <-oldRelease:
						return textEndFinal("old instance reply"), nil
					case <-ctx.Done():
						return model.Final{}, ctx.Err()
					}
				}
				return textEndFinal("new instance " + id + " reply"), nil
			}
			instances = append(instances, p)
			mu.Unlock()
			return model.ProviderBinding{Provider: p, Targets: targets}, nil
		},
	}
	dataDir := t.TempDir()
	rF, err := sdk.New(ctx, sdk.Options{DataDir: dataDir, Protocols: []model.ProtocolFactory{pf}})
	if err != nil {
		t.Fatal(err)
	}
	cat := rF.Providers()
	rev, err := cat.SaveProvider(ctx, model.ProviderSpec{ID: "mpf", Name: "MPF", APIType: "mp-managed", Endpoint: "http://127.0.0.1:18081"}, 1)
	if err != nil {
		t.Fatal(err)
	}
	rev, err = cat.SaveModel(ctx, "mpf", model.ModelSpec{ModelID: "mm", ContextWindow: 10000, MaxOutput: 512}, rev)
	if err != nil {
		t.Fatal(err)
	}
	sF, err := rF.Open(ctx, sdk.OpenOptions{CWD: t.TempDir(), Model: "mpf/mm", Interactive: true})
	if err != nil {
		t.Fatal(err)
	}
	defer sF.Close(context.Background())
	snap, _ := sF.Observer().Snapshot(ctx)
	if _, err := sF.Config().ConfirmTarget(ctx, snap.TargetID); err != nil {
		t.Fatal(err)
	}
	rec, err := sF.Control().Submit(ctx, session.Input{ID: "mp-run-1", Route: session.Prompt, Text: "slow first"})
	if err != nil {
		t.Fatal(err)
	}
	<-oldStarted
	// Route update while old provider Generate still in flight: retire old lease but don't Close mid-Generate.
	revNow, _ := cat.View(ctx)
	_ = revNow
	v, _ := cat.View(ctx)
	_, err = cat.SaveProvider(ctx, model.ProviderSpec{ID: "mpf", Name: "MPF", APIType: "mp-managed", Endpoint: "http://127.0.0.1:18082"}, v.Revision)
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	var p0, p1 *managedProv
	p0 = instances[0]
	mu.Unlock()
	if p0.closeCnt.Load() != 0 {
		t.Fatal("old ManagedProvider closed while Generate still in flight")
	}
	close(oldRelease)
	rr, _ := sF.Control().WaitRun(ctx, rec.Run)
	if rr.Outcome != session.RunCompleted {
		t.Fatalf("in-flight old Generate failed: %+v", rr)
	}
	select {
	case <-p0.closed:
	case <-time.After(3 * time.Second):
		t.Fatal("old ManagedProvider never closed after last borrow exited")
	}
	if p0.closeCnt.Load() != 1 {
		t.Fatalf("old provider Close count = %d", p0.closeCnt.Load())
	}

	// Next prompt resolves new binding instance after re-confirming changed target.
	snap2, _ := sF.Observer().Snapshot(ctx)
	if snap2.TargetConfirmed || snap2.TargetID == snap.TargetID {
		t.Fatalf("target should need re-confirmation after endpoint change: %+v", snap2)
	}
	if _, err := sF.Config().ConfirmTarget(ctx, snap2.TargetID); err != nil {
		t.Fatal(err)
	}
	res2 := submitAndWait(t, sF, "mp-run-2", "use new binding")
	if res2.Outcome != session.RunCompleted || !strings.Contains(messagesHistoryText(openPages(t, sF)), "new instance") {
		t.Fatalf("new binding not used: %+v", res2)
	}
	mu.Lock()
	p1 = instances[1]
	mu.Unlock()
	_ = sF.Close(ctx)
	closeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := rF.Close(closeCtx); err != nil {
		t.Fatal(err)
	}
	if p1.closeCnt.Load() != 1 {
		t.Fatalf("Runtime.Close did not close new owned provider once: %d", p1.closeCnt.Load())
	}
}

func messagesHistoryText(items []session.HistoryItem) string {
	var b strings.Builder
	for _, it := range items {
		if it.Message != nil {
			for _, p := range it.Message.Parts {
				if tx, ok := p.(message.Text); ok {
					b.WriteString(string(tx))
				}
			}
		}
	}
	return b.String()
}

type constOKProvider struct{ calls atomic.Int32 }

func (c *constOKProvider) Generate(ctx context.Context, req model.Request, _ func(model.Delta) error) (model.Final, error) {
	c.calls.Add(1)
	return textEndFinal("ok-reply"), nil
}

func TestK45HotTicketEvictionKeepsExactColdIdempotency(t *testing.T) {
	ctx := t.Context()
	mem := journal.NewMemory()
	prov := &constOKProvider{}
	// Ordinary non-Offline runtime with explicit memory three-ports so tests are fast and pure in-memory.
	r, err := sdk.New(ctx, sdk.Options{
		Store: mem, Meta: mem, Blobs: mem,
		Providers: map[string]model.ProviderBinding{"fake": {Provider: prov, Targets: []model.TargetDescriptor{{Provider: "fake", Model: "model"}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close(context.Background())
	s, err := r.Open(ctx, sdk.OpenOptions{CWD: t.TempDir(), Model: "fake/model"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())

	const total = 1080
	for i := 0; i < total; i++ {
		pid := message.PromptID(fmt.Sprintf("cold-p-%04d", i))
		text := fmt.Sprintf("payload-%04d", i)
		rec, err := s.Control().Submit(ctx, session.Input{ID: pid, Route: session.Prompt, Text: text})
		if err != nil || rec.Disposition != session.Rejected && rec.Disposition != session.Accepted && rec.Disposition != session.Queued {
			// Prompt while previous run active -> use Steer or run sequential below; sequential never run_active.
			t.Fatalf("submit %d returned %+v err=%v", i, rec, err)
		}
		res, err := s.Control().WaitRun(ctx, rec.Run)
		if err != nil || res.Outcome != session.RunCompleted {
			t.Fatalf("run %d not completed: %+v %v", i, res, err)
		}
	}
	// Snapshot bounded terminal runs; hot tickets evicted into cold index.
	beforeCalls := prov.calls.Load()
	earlyID := message.PromptID("cold-p-0000")
	replay, err := s.Control().Submit(ctx, session.Input{ID: earlyID, Route: session.Prompt, Text: "payload-0000"})
	if err != nil {
		t.Fatalf("cold replay errored: %v", err)
	}
	if prov.calls.Load() != beforeCalls {
		t.Fatalf("evicted hot ticket caused model re-execution on cold replay: before=%d after=%d", beforeCalls, prov.calls.Load())
	}
	if replay.Disposition == session.Rejected && replay.Reason == "queue_full" {
		t.Fatalf("cold replay treated as brand-new prompt (queue_full): %+v", replay)
	}
	if _, err := s.Control().Submit(ctx, session.Input{ID: earlyID, Route: session.Prompt, Text: "different content"}); !errors.Is(err, session.ErrConflict) {
		t.Fatalf("cold PromptID with different content want ErrConflict, got %v", err)
	}
	if prov.calls.Load() != beforeCalls {
		t.Fatal("conflicting cold PromptID executed model")
	}
}
