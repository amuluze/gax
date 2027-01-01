package sdk_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amu/gax/internal/store"
	"github.com/amu/gax/sdk"
	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
	"github.com/amu/gax/sdk/session"
	"github.com/amu/gax/sdk/tool"
)

type scriptStep func(ctx context.Context, req model.Request) (model.Final, error)

type scriptModel struct {
	mu    sync.Mutex
	steps []scriptStep
	seen  []model.Request
}

func (m *scriptModel) push(f scriptStep) {
	m.mu.Lock()
	m.steps = append(m.steps, f)
	m.mu.Unlock()
}

func (m *scriptModel) Generate(ctx context.Context, req model.Request, _ func(model.Delta) error) (model.Final, error) {
	m.mu.Lock()
	m.seen = append(m.seen, req)
	if len(m.steps) == 0 {
		m.mu.Unlock()
		return model.Final{}, errors.New("unexpected extra model Generate")
	}
	fn := m.steps[0]
	m.steps = m.steps[1:]
	m.mu.Unlock()
	return fn(ctx, req)
}

func toolCallsFinal(calls ...message.Call) model.Final {
	return model.Final{Stop: model.StopToolCalls, Assistant: message.Message{Role: "assistant", Parts: partsOfCalls(calls)}}
}

func partsOfCalls(calls []message.Call) []message.Part {
	out := make([]message.Part, len(calls))
	for i, c := range calls {
		out[i] = c
	}
	return out
}

func textEndFinal(text string) model.Final {
	return model.Final{Stop: model.StopEnd, Assistant: message.Message{Role: "assistant", Parts: []message.Part{message.Text(text)}}}
}

func argsJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func openScriptedSession(t *testing.T, dataDir, cwd string, m *scriptModel, modify func(*sdk.Options, *sdk.OpenOptions)) session.Session {
	t.Helper()
	o := sdk.Options{
		DataDir: dataDir,
		Providers: map[string]model.ProviderBinding{
			"fake": {Provider: m, Targets: []model.TargetDescriptor{{Provider: "fake", Model: "model"}}},
		},
	}
	oo := sdk.OpenOptions{CWD: cwd, Interactive: true, Model: "fake/model"}
	if modify != nil {
		modify(&o, &oo)
	}
	r, err := sdk.New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close(context.Background()) })
	s, err := r.Open(t.Context(), oo)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func enableToolsForTest(t *testing.T, s session.Session) {
	t.Helper()
	snap, err := s.Observer().Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Config().SetWorkspaceEnabled(t.Context(), snap.WorkspaceID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Config().SetApprovalMode(t.Context(), session.ApprovalYolo); err != nil {
		t.Fatal(err)
	}
}

func submitAndWait(t *testing.T, s session.Session, promptID, text string) session.RunResult {
	t.Helper()
	r, err := s.Control().Submit(t.Context(), session.Input{ID: message.PromptID(promptID), Route: session.Prompt, Text: text})
	if err != nil || r.Disposition == session.Rejected {
		t.Fatalf("submit %+v err %v", r, err)
	}
	res, err := s.Control().WaitRun(t.Context(), r.Run)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func toolResultsFromHistory(items []session.HistoryItem) []message.Result {
	var out []message.Result
	for _, it := range items {
		if it.Message == nil || it.Message.Role != "tool" {
			continue
		}
		for _, p := range it.Message.Parts {
			if res, ok := p.(message.Result); ok {
				out = append(out, res)
			}
		}
	}
	return out
}

func TestBuiltinFileToolsEndToEndAndImages(t *testing.T) {
	dataDir, cwd := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(cwd, "a.txt"), []byte("one\ntwo\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cwd, ".env"), []byte("SECRET_ENV_VALUE=supersecret"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Tiny valid 1x1 PNG header signature (read checks magic + size).
	pngBytes := append([]byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}, make([]byte, 32)...)
	if err := os.WriteFile(filepath.Join(cwd, "pixel.png"), pngBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	m := &scriptModel{}
	m.push(func(_ context.Context, _ model.Request) (model.Final, error) {
		return toolCallsFinal(message.Call{ID: "c1", Name: "read", Arguments: argsJSON(t, map[string]any{"path": "a.txt"})}), nil
	})
	m.push(func(_ context.Context, req model.Request) (model.Final, error) {
		foundVersion := false
		for _, h := range req.History {
			for _, p := range h.Parts {
				if r, ok := p.(message.Result); ok && strings.Contains(r.Text, "gax-version:") {
					foundVersion = true
				}
			}
		}
		if !foundVersion {
			t.Errorf("model did not receive read result: %+v", req.History)
		}
		return toolCallsFinal(
			message.Call{ID: "c2", Name: "edit", Arguments: argsJSON(t, map[string]any{"path": "a.txt", "oldText": "two", "newText": "two-edited"})},
			message.Call{ID: "c3", Name: "write", Arguments: argsJSON(t, map[string]any{"path": "b.txt", "content": "hello\n"})},
		), nil
	})
	m.push(func(_ context.Context, _ model.Request) (model.Final, error) {
		return toolCallsFinal(
			message.Call{ID: "c4", Name: "glob", Arguments: argsJSON(t, map[string]any{"pattern": "*.txt"})},
			message.Call{ID: "c5", Name: "grep", Arguments: argsJSON(t, map[string]any{"pattern": "two-edited", "path": "a.txt"})},
		), nil
	})
	m.push(func(_ context.Context, _ model.Request) (model.Final, error) {
		return toolCallsFinal(message.Call{ID: "c6", Name: "read", Arguments: argsJSON(t, map[string]any{"path": "pixel.png"})}), nil
	})
	m.push(func(_ context.Context, _ model.Request) (model.Final, error) {
		return toolCallsFinal(message.Call{ID: "c7", Name: "read", Arguments: argsJSON(t, map[string]any{"path": ".env"})}), nil
	})
	m.push(func(_ context.Context, req model.Request) (model.Final, error) {
		// Image from Result.Images is exposed to this request via Attachments.
		var imageRef message.Blob
		for _, h := range req.History {
			for _, p := range h.Parts {
				if r, ok := p.(message.Result); ok {
					for _, im := range r.Images {
						imageRef = im.Ref
					}
				}
			}
		}
		if imageRef.ID == "" || req.Attachments == nil {
			t.Errorf("image attachment reader missing: ref=%+v", imageRef)
		} else {
			st, err := req.Attachments.Open(t.Context(), imageRef)
			if err != nil {
				t.Errorf("open model image: %v", err)
			} else {
				b, _ := io.ReadAll(st)
				_ = st.Close()
				if !bytes.Equal(b, pngBytes) {
					t.Errorf("image bytes mismatch: %d", len(b))
				}
			}
		}
		return textEndFinal("all tools finished"), nil
	})

	s := openScriptedSession(t, dataDir, cwd, m, nil)
	enableToolsForTest(t, s)
	res := submitAndWait(t, s, "p-tools", "run file tools")
	if res.Outcome != session.RunCompleted {
		t.Fatalf("run result %+v", res)
	}
	content, _ := os.ReadFile(filepath.Join(cwd, "a.txt"))
	if string(content) != "one\ntwo-edited\n" {
		t.Fatalf("edited file content %q", content)
	}
	bContent, err := os.ReadFile(filepath.Join(cwd, "b.txt"))
	if err != nil || string(bContent) != "hello\n" {
		t.Fatalf("written b.txt %q err %v", bContent, err)
	}
	results := toolResultsFromHistory(openPages(t, s))
	if len(results) != 7 {
		t.Fatalf("expected 7 immutable tool results, got %d", len(results))
	}
	// Declared order in projection is verified by tool results pairing.
	var editRes, globRes, grepRes, imgRes, envRes message.Result
	for _, r := range results {
		switch r.For {
		case "c2":
			editRes = r
		case "c4":
			globRes = r
		case "c5":
			grepRes = r
		case "c6":
			imgRes = r
		case "c7":
			envRes = r
		}
	}
	if editRes.Status != message.ResultOK || !strings.Contains(editRes.Text, "@@") {
		t.Fatalf("edit result missing real diff: %+v", editRes)
	}
	if globRes.Status != message.ResultOK || !strings.Contains(globRes.Text, "b.txt") || strings.Contains(globRes.Text, ".env") {
		t.Fatalf("glob leaked or missed files: %q", globRes.Text)
	}
	if grepRes.Status != message.ResultOK || !strings.Contains(grepRes.Text, "two-edited") {
		t.Fatalf("grep result: %q", grepRes.Text)
	}
	if len(imgRes.Images) != 1 {
		t.Fatalf("read image Images = %+v", imgRes.Images)
	}
	if envRes.Status != message.ResultDenied || strings.Contains(envRes.Text, "supersecret") {
		t.Fatalf(".env hard deny failed: %+v", envRes)
	}

	// Close and reopen: Images round-trip via payload.images and blob stays readable.
	id := s.ID()
	_ = s.Close(t.Context())
	r2, err := sdk.New(t.Context(), sdk.Options{DataDir: dataDir})
	if err != nil {
		t.Fatal(err)
	}
	defer r2.Close(context.Background())
	ro, err := r2.Open(t.Context(), sdk.OpenOptions{Resume: id, ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close(t.Context())
	imgCount := 0
	for _, it := range openPages(t, ro) {
		if it.Message == nil {
			continue
		}
		for _, p := range it.Message.Parts {
			if rr, ok := p.(message.Result); ok && rr.For == "c6" {
				if len(rr.Images) == 1 {
					imgCount++
					st, err := ro.OpenAttachment(t.Context(), rr.Images[0].Ref)
					if err != nil {
						t.Fatal(err)
					}
					back, _ := io.ReadAll(st)
					_ = st.Close()
					if !bytes.Equal(back, pngBytes) {
						t.Fatal("reopened image blob bytes mismatch")
					}
				}
			}
		}
	}
	if imgCount != 1 {
		t.Fatalf("image result did not roundtrip on reopen: %d", imgCount)
	}
}

type syncProbeCtl struct {
	mu           sync.Mutex
	assistantEnd int64
	resultEnd    int64
	blockKind    string
	release      chan struct{}
	entered      chan struct{}
}

type syncProbeStore struct {
	journal.Store
	ctl *syncProbeCtl
}

func (s *syncProbeStore) wrap(w journal.Writer) journal.Writer {
	return &syncProbeWriter{Writer: w, ctl: s.ctl}
}
func (s *syncProbeStore) Create(ctx context.Context, id message.SessionID, hdr []byte) (journal.Writer, error) {
	w, err := s.Store.Create(ctx, id, hdr)
	if err != nil {
		return nil, err
	}
	return s.wrap(w), nil
}
func (s *syncProbeStore) Acquire(ctx context.Context, id message.SessionID) (journal.Writer, error) {
	w, err := s.Store.Acquire(ctx, id)
	if err != nil {
		return nil, err
	}
	return s.wrap(w), nil
}

type syncProbeWriter struct {
	journal.Writer
	ctl *syncProbeCtl
}

func (w *syncProbeWriter) Append(ctx context.Context, pos journal.Position, data []byte) (journal.Position, error) {
	res, err := w.Writer.Append(ctx, pos, data)
	if err != nil {
		return res, err
	}
	w.ctl.mu.Lock()
	if bytes.Contains(data, []byte(`"toolCall"`)) {
		w.ctl.assistantEnd = res.Offset
	}
	if bytes.Contains(data, []byte(`"toolResult"`)) {
		w.ctl.resultEnd = res.Offset
	}
	w.ctl.mu.Unlock()
	return res, nil
}

func (w *syncProbeWriter) Sync(ctx context.Context, pos journal.Position) error {
	w.ctl.mu.Lock()
	hit := false
	if (w.ctl.blockKind == "assistant" && w.ctl.assistantEnd > 0 && pos.Offset == w.ctl.assistantEnd) ||
		(w.ctl.blockKind == "result" && w.ctl.resultEnd > 0 && pos.Offset == w.ctl.resultEnd) {
		hit = true
		w.ctl.blockKind = ""
	}
	release, entered := w.ctl.release, w.ctl.entered
	w.ctl.mu.Unlock()
	if hit {
		close(entered)
		select {
		case <-release:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return w.Writer.Sync(ctx, pos)
}

func TestK03ConcurrentBatchOutOfOrderAndDeclarationProjectionS4(t *testing.T) {
	dataDir, cwd := t.TempDir(), t.TempDir()
	startedA := make(chan struct{})
	releaseA := make(chan struct{})
	bResultSynced := make(chan struct{})
	m := &scriptModel{}
	m.push(func(_ context.Context, _ model.Request) (model.Final, error) {
		return toolCallsFinal(
			message.Call{ID: "call-A", Name: "gated_probe", Arguments: `{"tag":"A"}`},
			message.Call{ID: "call-B", Name: "gated_probe", Arguments: `{"tag":"B"}`},
		), nil
	})
	m.push(func(_ context.Context, req model.Request) (model.Final, error) {
		var order []string
		for _, h := range req.History {
			if h.Role != "tool" {
				continue
			}
			for _, p := range h.Parts {
				if r, ok := p.(message.Result); ok {
					order = append(order, string(r.For))
				}
			}
		}
		if len(order) < 2 || order[len(order)-2] != "call-A" || order[len(order)-1] != "call-B" {
			t.Errorf("model projection order %v, want declaration A then B", order)
		}
		return textEndFinal("done"), nil
	})
	toolReg := tool.Registration{
		Name: "gated_probe", Source: "test-probe", Effect: tool.Read, Description: "probe", Schema: `{"type":"object","properties":{"tag":{"type":"string"}}}`,
		Resources: func(message.Call) ([]tool.Resource, error) { return nil, errors.New("unknown read") },
		New: func(message.SessionID) (tool.Tool, error) {
			return toolFunc(func(ctx context.Context, inv tool.Invocation, _ func(tool.Progress) error) (message.Result, error) {
				var tag string
				_ = json.Unmarshal([]byte(inv.Call.Arguments), &struct{ Tag *string }{Tag: &tag})
				if tag == "A" {
					close(startedA)
					select {
					case <-releaseA:
					case <-ctx.Done():
						return message.Result{Status: message.ResultCanceled, Text: "canceled"}, nil
					}
				}
				return message.Result{Status: message.ResultOK, Text: "result-" + tag}, nil
			}), nil
		},
	}
	s := openScriptedSession(t, dataDir, cwd, m, func(o *sdk.Options, _ *sdk.OpenOptions) {
		o.Tools = []tool.Registration{toolReg}
		o.MaxToolConcurrencyPerSession = 2
	})
	enableToolsForTest(t, s)
	r, err := s.Control().Submit(t.Context(), session.Input{ID: "k03-p", Route: session.Prompt, Text: "parallel"})
	if err != nil {
		t.Fatal(err)
	}
	<-startedA
	// Wait until B's real toolResult is persisted in history while A is still running.
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	for {
		items := openPages(t, s)
		foundB := false
		for _, rr := range toolResultsFromHistory(items) {
			if rr.For == "call-B" && rr.Status == message.ResultOK && rr.Text == "result-B" {
				foundB = true
			}
		}
		if foundB {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("B result was not persisted before A finished (serial execution?)")
		}
		runtime.Gosched()
	}
	close(bResultSynced)
	snapMid, _ := s.Observer().Snapshot(t.Context())
	if snapMid.State != session.StateRunning {
		t.Fatalf("run finished before A released: %+v", snapMid)
	}
	close(releaseA)
	res, err := s.Control().WaitRun(t.Context(), r.Run)
	if err != nil || res.Outcome != session.RunCompleted {
		t.Fatalf("run result %+v err %v", res, err)
	}
}

type toolFunc func(context.Context, tool.Invocation, func(tool.Progress) error) (message.Result, error)

func (f toolFunc) Execute(ctx context.Context, inv tool.Invocation, p func(tool.Progress) error) (message.Result, error) {
	return f(ctx, inv, p)
}

func waitRunAsync(s session.Session, id message.RunID) <-chan session.RunResult {
	out := make(chan session.RunResult, 1)
	go func() {
		res, _ := s.Control().WaitRun(context.Background(), id)
		out <- res
	}()
	return out
}

func TestK21SyncBarriersGateToolExecutionAndNextGenerateS4(t *testing.T) {
	dataDir, cwd := t.TempDir(), t.TempDir()
	backend, err := store.New(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	ctl := &syncProbeCtl{blockKind: "assistant", release: make(chan struct{}), entered: make(chan struct{})}
	sp := &syncProbeStore{Store: backend, ctl: ctl}
	m := &scriptModel{}
	var execCount atomic.Int32
	var generatedCount atomic.Int32
	m.push(func(_ context.Context, _ model.Request) (model.Final, error) {
		generatedCount.Add(1)
		return toolCallsFinal(message.Call{ID: "c-write", Name: "counting_tool", Arguments: `{"x":1}`}), nil
	})
	m.push(func(_ context.Context, _ model.Request) (model.Final, error) {
		generatedCount.Add(1)
		return textEndFinal("after result synced"), nil
	})
	toolReg := tool.Registration{
		Name: "counting_tool", Source: "test", Effect: tool.Read, Description: "count", Schema: `{"type":"object","properties":{"x":{"type":"number"}}}`,
		New: func(message.SessionID) (tool.Tool, error) {
			return toolFunc(func(context.Context, tool.Invocation, func(tool.Progress) error) (message.Result, error) {
				execCount.Add(1)
				return message.Result{Status: message.ResultOK, Text: "ok"}, nil
			}), nil
		},
	}
	r, err := sdk.New(t.Context(), sdk.Options{
		DataDir: dataDir, Store: sp, Meta: backend, Blobs: backend,
		Tools:     []tool.Registration{toolReg},
		Providers: map[string]model.ProviderBinding{"fake": {Provider: m, Targets: []model.TargetDescriptor{{Provider: "fake", Model: "model"}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close(context.Background())
	s, err := r.Open(t.Context(), sdk.OpenOptions{CWD: cwd, Interactive: true, Model: "fake/model"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(t.Context())
	enableToolsForTest(t, s)

	rec, err := s.Control().Submit(t.Context(), session.Input{ID: "k21-p", Route: session.Prompt, Text: "sync gate"})
	if err != nil {
		t.Fatal(err)
	}
	<-ctl.entered
	if execCount.Load() != 0 {
		t.Fatalf("tool executed %d times before assistant Sync completed", execCount.Load())
	}
	qctx, qcancel := context.WithTimeout(t.Context(), 2*time.Second)
	if _, err := s.Observer().Snapshot(qctx); err != nil {
		t.Fatalf("C blocked while declaration Sync blocked: %v", err)
	}
	qcancel()

	// Switch to blocking the tool result Sync before releasing assistant Sync.
	ctl.mu.Lock()
	oldRelease := ctl.release
	ctl.release = make(chan struct{})
	ctl.entered = make(chan struct{})
	ctl.blockKind = "result"
	newRelease, newEntered := ctl.release, ctl.entered
	ctl.mu.Unlock()
	close(oldRelease)
	<-newEntered
	if generatedCount.Load() != 1 || execCount.Load() != 1 {
		t.Fatalf("next Generate or repeat exec happened before result Sync: gen=%d exec=%d", generatedCount.Load(), execCount.Load())
	}
	qctx2, qcancel2 := context.WithTimeout(t.Context(), 2*time.Second)
	if _, err := s.Observer().Snapshot(qctx2); err != nil {
		t.Fatalf("C blocked during result Sync: %v", err)
	}
	qcancel2()
	close(newRelease)
	res, err := s.Control().WaitRun(t.Context(), rec.Run)
	if err != nil || res.Outcome != session.RunCompleted || generatedCount.Load() != 2 {
		t.Fatalf("run after sync release: %+v err=%v gen=%d", res, err, generatedCount.Load())
	}
}
