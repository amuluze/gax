package sdk_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/amu/gax/internal/history"
	"github.com/amu/gax/internal/store"
	"github.com/amu/gax/sdk"
	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
	"github.com/amu/gax/sdk/session"
	"github.com/amu/gax/sdk/tool"
)

func TestBashPersistentStateTimeoutHandoffAndWaitingWakeK04S8(t *testing.T) {
	dataDir, cwd := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(cwd, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	m := &scriptModel{}
	m.push(func(_ context.Context, _ model.Request) (model.Final, error) {
		return toolCallsFinal(message.Call{ID: "b1", Name: "bash", Arguments: argsJSON(t, map[string]any{"command": "cd sub && export GAXKEEPVAR=hello_keep && printf SHELL_ONE"})}), nil
	})
	m.push(func(_ context.Context, _ model.Request) (model.Final, error) {
		return toolCallsFinal(message.Call{ID: "b2", Name: "bash", Arguments: argsJSON(t, map[string]any{"command": "printf '%s|%s' \"$PWD\" \"$GAXKEEPVAR\""})}), nil
	})
	m.push(func(_ context.Context, _ model.Request) (model.Final, error) {
		return toolCallsFinal(message.Call{ID: "b3", Name: "bash", Arguments: argsJSON(t, map[string]any{"command": "sleep 0.5; echo HANDOFF_REAL_OUT", "timeout": 0.15})}), nil
	})
	// After timeout handoff StopEnd, Run must yield waiting while finite job runs,
	// then wake and call this step with the job_result user message in History.
	m.push(func(_ context.Context, req model.Request) (model.Final, error) {
		hasHandoffResult := false
		for _, h := range req.History {
			for _, p := range h.Parts {
				if r, ok := p.(message.Result); ok && r.For == "b3" && strings.Contains(r.Text, "JobID=") && strings.Contains(r.Text, "未迁移") {
					hasHandoffResult = true
				}
			}
		}
		if !hasHandoffResult {
			t.Errorf("turn after handoff lacked JobID result: %+v", req.History)
		}
		return textEndFinal("yielding for background"), nil
	})
	m.push(func(_ context.Context, req model.Request) (model.Final, error) {
		foundJobNote := false
		for _, h := range req.History {
			if h.Role != "user" {
				continue
			}
			for _, p := range h.Parts {
				if tx, ok := p.(message.Text); ok && strings.Contains(string(tx), "[后台作业 ") && strings.Contains(string(tx), "HANDOFF_REAL_OUT") {
					foundJobNote = true
				}
			}
		}
		if !foundJobNote {
			t.Errorf("woken Generate missing model-visible job_result note: %+v", req.History)
		}
		return textEndFinal("finished after wake"), nil
	})

	s := openScriptedSession(t, dataDir, cwd, m, nil)
	enableToolsForTest(t, s)
	res := submitAndWait(t, s, "bash-flow", "run shell flow")
	if res.Outcome != session.RunCompleted {
		t.Fatalf("final run outcome %+v", res)
	}
	results := toolResultsFromHistory(openPages(t, s))
	var b2, b3 message.Result
	for _, r := range results {
		if r.For == "b2" {
			b2 = r
		}
		if r.For == "b3" {
			b3 = r
		}
	}
	wantPwd := filepath.Join(cwd, "sub") + "|hello_keep"
	if !strings.Contains(b2.Text, wantPwd) {
		t.Fatalf("persistent shell cwd/env not preserved: %q want %q", b2.Text, wantPwd)
	}
	if b3.Status != message.ResultOK || !strings.Contains(b3.Text, "JobID=") {
		t.Fatalf("handoff slot result wrong: %+v", b3)
	}
	jobNotes := 0
	for _, it := range openPages(t, s) {
		if it.Source == "job_result" {
			jobNotes++
		}
	}
	if jobNotes != 1 {
		t.Fatalf("expected exactly 1 job_result note, got %d", jobNotes)
	}
	l, err := s.Jobs().List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(l) == 0 {
		t.Fatal("handed-off job missing from Jobs().List")
	}
	var sawHandoffDone bool
	for _, j := range l {
		if j.OriginRun == res.ID || j.OriginLeaf != "" {
			if j.State == session.JobCompleted && j.ExitCode != nil && *j.ExitCode == 0 {
				sawHandoffDone = true
			}
		}
	}
	if !sawHandoffDone {
		t.Fatalf("job summary did not record real exit 0: %+v", l)
	}
	snap, _ := s.Observer().Snapshot(t.Context())
	if len(snap.PendingJobs) != 0 {
		t.Fatalf("job note not consumed after successful Generate: %+v", snap.PendingJobs)
	}
}

func TestCrossSessionExecMutexAndCancelableWaitK26(t *testing.T) {
	dataDir, cwd := t.TempDir(), t.TempDir()
	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	secondStarted := make(chan struct{})
	thirdStarted := make(chan struct{})
	mkReg := tool.Registration{
		Name: "mutex_exec", Source: "test-mutex", Effect: tool.Exec, Description: "mutex", Schema: `{"type":"object","properties":{"tag":{"type":"string"}},"required":["tag"]}`,
		Resources: func(message.Call) ([]tool.Resource, error) { return nil, errors.New("exec scope unknown") },
		New: func(message.SessionID) (tool.Tool, error) {
			return toolFunc(func(ctx context.Context, inv tool.Invocation, _ func(tool.Progress) error) (message.Result, error) {
				var m map[string]string
				_ = json.Unmarshal([]byte(inv.Call.Arguments), &m)
				switch m["tag"] {
				case "first":
					close(firstStarted)
					select {
					case <-releaseFirst:
					case <-ctx.Done():
						return message.Result{Status: message.ResultCanceled, Text: "canceled"}, nil
					}
				case "second":
					close(secondStarted)
				case "third":
					close(thirdStarted)
				}
				return message.Result{Status: message.ResultOK, Text: "ok-" + m["tag"]}, nil
			}), nil
		},
	}
	p1, p2 := &scriptModel{}, &scriptModel{}
	p1.push(func(context.Context, model.Request) (model.Final, error) {
		return toolCallsFinal(message.Call{ID: "t1", Name: "mutex_exec", Arguments: `{"tag":"first"}`}), nil
	})
	p1.push(func(context.Context, model.Request) (model.Final, error) { return textEndFinal("s1 done"), nil })
	p2.push(func(context.Context, model.Request) (model.Final, error) {
		return toolCallsFinal(message.Call{ID: "t2", Name: "mutex_exec", Arguments: `{"tag":"second"}`}), nil
	})
	p2.push(func(context.Context, model.Request) (model.Final, error) {
		return toolCallsFinal(message.Call{ID: "t3", Name: "mutex_exec", Arguments: `{"tag":"third"}`}), nil
	})
	p2.push(func(context.Context, model.Request) (model.Final, error) {
		return textEndFinal("s2 second run done"), nil
	})

	r, err := sdk.New(t.Context(), sdk.Options{
		DataDir: dataDir, Tools: []tool.Registration{mkReg},
		Providers: map[string]model.ProviderBinding{
			"p1": {Provider: p1, Targets: []model.TargetDescriptor{{Provider: "p1", Model: "m"}}},
			"p2": {Provider: p2, Targets: []model.TargetDescriptor{{Provider: "p2", Model: "m"}}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close(context.Background())
	s1, err := r.Open(t.Context(), sdk.OpenOptions{CWD: cwd, Interactive: true, Model: "p1/m"})
	if err != nil {
		t.Fatal(err)
	}
	s2, err := r.Open(t.Context(), sdk.OpenOptions{CWD: cwd, Interactive: true, Model: "p2/m"})
	if err != nil {
		t.Fatal(err)
	}
	enableToolsForTest(t, s1)
	enableToolsForTest(t, s2)
	r1, err := s1.Control().Submit(t.Context(), session.Input{ID: "m1", Route: session.Prompt, Text: "first"})
	if err != nil {
		t.Fatal(err)
	}
	<-firstStarted
	r2, err := s2.Control().Submit(t.Context(), session.Input{ID: "m2", Route: session.Prompt, Text: "second"})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-secondStarted:
		t.Fatal("second exec started concurrently in same workspace")
	case <-time.After(80 * time.Millisecond):
	}
	// Cancel waiting on resource gate: must abort cleanly without blocking C or starting tool.
	_, err = s2.Control().Abort(t.Context(), r2.Run, session.Interrupt)
	if err != nil {
		t.Fatal(err)
	}
	res2, err := s2.Control().WaitRun(t.Context(), r2.Run)
	if err != nil || res2.Outcome != session.RunStopped {
		t.Fatalf("waiting abort result %+v err %v", res2, err)
	}
	select {
	case <-secondStarted:
		t.Fatal("canceled waiter still executed tool")
	default:
	}
	close(releaseFirst)
	res1, err := s1.Control().WaitRun(t.Context(), r1.Run)
	if err != nil || res1.Outcome != session.RunCompleted {
		t.Fatalf("first run %+v %v", res1, err)
	}
	// Subsequent run on s2 proceeds now that resource gate is free.
	rec3, err := s2.Control().Submit(t.Context(), session.Input{ID: "m3", Route: session.Prompt, Text: "third"})
	if err != nil {
		t.Fatal(err)
	}
	ctxT, cancelT := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancelT()
	select {
	case <-thirdStarted:
	case <-ctxT.Done():
		t.Fatal("third run blocked after first gate released")
	}
	res3, err := s2.Control().WaitRun(t.Context(), rec3.Run)
	if err != nil || res3.Outcome != session.RunCompleted {
		t.Fatalf("third run completion: %+v %v", res3, err)
	}
}

func TestServiceApprovalAndParallelExecutionK30(t *testing.T) {
	dataDir, cwd := t.TempDir(), t.TempDir()
	m := &scriptModel{}
	m.push(func(_ context.Context, _ model.Request) (model.Final, error) {
		return toolCallsFinal(message.Call{ID: "svc1", Name: "bash", Arguments: argsJSON(t, map[string]any{"mode": "service", "command": "sleep 30"})}), nil
	})
	m.push(func(_ context.Context, _ model.Request) (model.Final, error) {
		return toolCallsFinal(message.Call{ID: "fg1", Name: "bash", Arguments: `{"command":"echo parallel-ok"}`}), nil
	})
	m.push(func(_ context.Context, _ model.Request) (model.Final, error) {
		return textEndFinal("service running and run can end"), nil
	})
	s := openScriptedSession(t, dataDir, cwd, m, nil)
	enableToolsForTest(t, s) // ApprovalYolo; service must STILL ask interactively.

	snap, _ := s.Observer().Snapshot(t.Context())
	sub, err := s.Observer().Subscribe(t.Context(), snap.Stamp.At)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	rec, err := s.Control().Submit(t.Context(), session.Input{ID: "svc-run", Route: session.Prompt, Text: "start service"})
	if err != nil {
		t.Fatal(err)
	}
	// First interaction must be service approval even in yolo.
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var approvedOnce bool
	var serviceJobID message.JobID
	for {
		snapNow, _ := s.Observer().Snapshot(t.Context())
		if len(snapNow.Questions) > 0 && !approvedOnce {
			q := snapNow.Questions[0]
			if !strings.Contains(q.Body, "风险") {
				t.Fatalf("service question lacks concurrent write risk warning: %q", q.Body)
			}
			if err := s.Control().Respond(t.Context(), session.Response{RequestID: q.ID, Decision: "allow"}); err != nil {
				t.Fatal(err)
			}
			approvedOnce = true
			continue
		}
		for _, j := range snapNow.Jobs {
			if j.Service {
				serviceJobID = j.ID
			}
		}
		if serviceJobID != "" && snapNow.State == session.StateIdle {
			break
		}
		if _, err := sub.Next(ctx); err != nil {
			t.Fatalf("timed out waiting service start: %v; jobs=%+v questions=%+v", err, snapNow.Jobs, snapNow.Questions)
		}
	}
	res, err := s.Control().WaitRun(t.Context(), rec.Run)
	if err != nil || res.Outcome != session.RunCompleted {
		t.Fatalf("service run result %+v %v", res, err)
	}
	m.mu.Lock()
	seenCount := len(m.seen)
	m.mu.Unlock()
	if seenCount != 3 {
		t.Fatalf("expected 3 Generates including foreground command while service running, got %d", seenCount)
	}
	foundFG := false
	for _, r := range toolResultsFromHistory(openPages(t, s)) {
		if r.For == "fg1" && strings.Contains(r.Text, "parallel-ok") {
			foundFG = true
		}
	}
	if !foundFG {
		t.Fatal("foreground command did not run concurrently with service")
	}
	canceled, err := s.Jobs().Cancel(t.Context(), serviceJobID)
	if err != nil || canceled.ID != serviceJobID || canceled.State != session.JobCanceled {
		t.Fatalf("cancel service summary = %+v err %v", canceled, err)
	}
	// Repeat Cancel is idempotent and returns the same terminal summary.
	again, err := s.Jobs().Cancel(t.Context(), serviceJobID)
	if err != nil || again.State != session.JobCanceled {
		t.Fatalf("repeat Cancel: %+v %v", again, err)
	}
	backend, _ := store.New(dataDir)
	man, err := backend.LoadManifest(t.Context(), s.ID())
	if err != nil || len(man.Claims) != 0 {
		t.Fatalf("Manifest claims not removed after service cancel: %+v err %v", man.Claims, err)
	}
}

func TestJobUnknownRecoveryAndOfflineResolveK51(t *testing.T) {
	dataDir, cwd := t.TempDir(), t.TempDir()
	backend, err := store.New(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	r, err := sdk.New(t.Context(), sdk.Options{DataDir: dataDir, Store: backend, Meta: backend, Blobs: backend})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close(context.Background())
	s, err := r.Open(t.Context(), sdk.OpenOptions{CWD: cwd})
	if err != nil {
		t.Fatal(err)
	}
	promptCompleted(t, s, "pre-job", "anchor before unknown job")
	items := openPages(t, s)
	originLeaf := items[len(items)-1].ID
	id := s.ID()
	_ = s.Close(t.Context())

	// Spawn an innocent test-owned process and record its PID in a fake stale
	// running job record: ResolveUnknown must NEVER signal it.
	innocent := exec.Command("/bin/sleep", "30")
	if err := innocent.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = innocent.Process.Kill()
		_ = innocent.Wait()
	}()

	dir := filepath.Join(dataDir, "sessions", string(id))
	hpath := filepath.Join(dir, "history.jsonl")
	jobID := message.JobID("stale-job-1")
	jlines := []history.Entry{
		{ID: "job-start-1", ParentID: originLeaf, Advance: false, Type: "job", At: time.Now().UTC(), Job: &history.JobRecord{Session: id, JobID: jobID, LaunchID: "launch-stale", Phase: "starting", OriginLeaf: originLeaf, OriginRun: "old-run", WorkspaceID: "ws", Command: "sleep 99"}},
		{ID: "job-run-1", ParentID: originLeaf, Advance: false, Type: "job", At: time.Now().UTC(), Job: &history.JobRecord{Session: id, JobID: jobID, LaunchID: "launch-stale", Phase: "running", OriginLeaf: originLeaf, OriginRun: "old-run", WorkspaceID: "ws", Command: "sleep 99", Process: &history.ProcessInfo{PID: innocent.Process.Pid, PGID: innocent.Process.Pid, BirthTime: "old", BootID: "old", LaunchID: "launch-stale"}}},
	}
	var payload []byte
	for _, e := range jlines {
		b, err := history.EncodeEntry(e)
		if err != nil {
			t.Fatal(err)
		}
		payload = append(payload, b...)
		payload = append(payload, '\n')
	}
	f, err := os.OpenFile(hpath, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(payload); err != nil {
		t.Fatal(err)
	}
	_ = f.Sync()
	_ = f.Close()
	fi, _ := os.Stat(hpath)
	// Update state.json position/entryCount via MetaStore CAS using LoadMeta/SaveMeta.
	m, err := backend.LoadMeta(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	m.Position.Offset = fi.Size()
	m.EntryCount += len(jlines)
	_, err = backend.SaveMeta(t.Context(), m.MetaCASRevision, m)
	if err != nil {
		t.Fatal(err)
	}
	man, _ := backend.LoadManifest(t.Context(), id)
	man.Claims = append(man.Claims, journal.ProcessClaim{JobID: jobID, LaunchID: "launch-stale", WorkspaceID: m.WorkspaceID})
	_, err = backend.SaveManifest(t.Context(), man.Revision, man)
	if err != nil {
		t.Fatal(err)
	}

	// ReadOnly sees JobUnknown and cannot resolve; Archive is blocked by unknown occupancy.
	ro, err := r.Open(t.Context(), sdk.OpenOptions{Resume: id, ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	roSnap, _ := ro.Observer().Snapshot(t.Context())
	foundUnknown := false
	for _, j := range roSnap.Jobs {
		if j.ID == jobID && j.State == session.JobUnknown && j.NeedsReview {
			foundUnknown = true
		}
	}
	if !foundUnknown {
		t.Fatalf("Snapshot.Jobs missing JobUnknown: %+v", roSnap.Jobs)
	}
	if err := ro.Jobs().ResolveUnknown(t.Context(), jobID, "checked"); !errors.Is(err, session.ErrReadOnly) {
		t.Fatalf("ReadOnly ResolveUnknown err %v", err)
	}
	if err := r.Archive(t.Context(), id, true); !errors.Is(err, session.ErrBusy) {
		t.Fatalf("Archive with JobUnknown err %v", err)
	}
	// Offline Runtime.ResolveUnknown refuses while ReadOnly handle still open.
	if err := r.ResolveUnknown(t.Context(), id, jobID, "still open"); !errors.Is(err, session.ErrBusy) {
		t.Fatalf("offline resolve with open handle err %v", err)
	}
	_ = ro.Close(t.Context())

	// Writable Jobs().ResolveUnknown persists resolution, removes claim, blocks conflicts before resolve.
	w, err := r.Open(t.Context(), sdk.OpenOptions{Resume: id, CWD: cwd})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Jobs().ResolveUnknown(t.Context(), jobID, ""); !errors.Is(err, session.ErrConflict) {
		t.Fatalf("empty note ResolveUnknown err %v", err)
	}
	if err := w.Jobs().ResolveUnknown(t.Context(), jobID, "human verified process gone"); err != nil {
		t.Fatal(err)
	}
	if err := w.Jobs().ResolveUnknown(t.Context(), jobID, "human verified process gone"); err != nil {
		t.Fatalf("idempotent ResolveUnknown failed: %v", err)
	}
	if err := w.Jobs().ResolveUnknown(t.Context(), jobID, "different explanation"); !errors.Is(err, session.ErrConflict) {
		t.Fatalf("conflicting ResolveUnknown note err %v", err)
	}
	l, _ := w.Jobs().List(t.Context())
	foundResolved := false
	for _, j := range l {
		if j.ID == jobID && j.State == session.JobResolved && !j.NeedsReview {
			foundResolved = true
		}
	}
	if !foundResolved {
		t.Fatalf("resolved job missing in Jobs().List: %+v", l)
	}
	procCheck, _ := os.FindProcess(innocent.Process.Pid)
	if err := procCheck.Signal(syscall.Signal(0)); err != nil {
		t.Fatalf("innocent process was signaled by ResolveUnknown! err %v", err)
	}
	_ = w.Close(t.Context())
	if err := r.Archive(t.Context(), id, true); err != nil {
		t.Fatalf("archive after resolve failed: %v", err)
	}
	_ = r.Archive(t.Context(), id, false)

	job2 := message.JobID("stale-job-2")
	j2 := history.Entry{ID: "job2-run", ParentID: originLeaf, Advance: false, Type: "job", At: time.Now().UTC(), Job: &history.JobRecord{Session: id, JobID: job2, LaunchID: "l2", Phase: "running", OriginLeaf: originLeaf, WorkspaceID: m.WorkspaceID, Command: "sleep 88", Process: &history.ProcessInfo{PID: innocent.Process.Pid, PGID: innocent.Process.Pid}}}
	lb, _ := history.EncodeEntry(j2)
	lb = append(lb, '\n')
	f2, err := os.OpenFile(hpath, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f2.Write(lb)
	_ = f2.Sync()
	_ = f2.Close()
	fi2, _ := os.Stat(hpath)
	m2, _ := backend.LoadMeta(t.Context(), id)
	m2.Position.Offset = fi2.Size()
	m2.EntryCount += 1
	_, _ = backend.SaveMeta(t.Context(), m2.MetaCASRevision, m2)
	man2, _ := backend.LoadManifest(t.Context(), id)
	man2.Claims = append(man2.Claims, journal.ProcessClaim{JobID: job2, LaunchID: "l2", WorkspaceID: m2.WorkspaceID})
	_, _ = backend.SaveManifest(t.Context(), man2.Revision, man2)

	ro2, err := r.Open(t.Context(), sdk.OpenOptions{Resume: id, ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Rebind(t.Context(), id, cwd, t.TempDir()); !errors.Is(err, session.ErrBusy) {
		t.Fatalf("Rebind with open ReadOnly err %v", err)
	}
	_ = ro2.Close(t.Context())
	movedCWD := cwd + "-moved"
	if err := os.Rename(cwd, movedCWD); err != nil {
		t.Fatal(err)
	}
	if err := r.Archive(t.Context(), id, true); !errors.Is(err, session.ErrBusy) {
		t.Fatalf("Archive with unresolved claim2 err %v", err)
	}
	if err := r.ResolveUnknown(t.Context(), id, job2, "offline verified on missing original path"); err != nil {
		t.Fatalf("offline ResolveUnknown failed: %v", err)
	}
	if err := r.ResolveUnknown(t.Context(), id, job2, "offline verified on missing original path"); err != nil {
		t.Fatalf("repeat offline ResolveUnknown failed: %v", err)
	}
	if err := procCheck.Signal(syscall.Signal(0)); err != nil {
		t.Fatal("offline resolve signaled recorded PID")
	}
	newDir := t.TempDir()
	if err := r.Rebind(t.Context(), id, cwd, newDir); err != nil {
		t.Fatalf("Rebind after offline resolve failed: %v", err)
	}
}

func syscallSignalZero() os.Signal { return syscall.Signal(0) }
