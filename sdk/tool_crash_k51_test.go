package sdk_test

import (
	"bufio"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/amu/gax/internal/history"
	"github.com/amu/gax/sdk"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
	"github.com/amu/gax/sdk/session"
)

// TestK51AbruptChildHelper runs only inside the spawned crash-helper process.
func TestK51AbruptChildHelper(t *testing.T) {
	if os.Getenv("GAX_K51_CHILD") != "1" {
		return
	}
	dataDir := os.Getenv("GAX_K51_DATA")
	cwd := os.Getenv("GAX_K51_CWD")
	m := &scriptModel{}
	m.push(func(context.Context, model.Request) (model.Final, error) {
		return toolCallsFinal(message.Call{ID: "crash-bg", Name: "bash", Arguments: argsJSON(t, map[string]any{"mode": "background", "command": "sleep 30"})}), nil
	})
	r, err := sdk.New(context.Background(), sdk.Options{
		DataDir: dataDir,
		Providers: map[string]model.ProviderBinding{
			"fake": {Provider: m, Targets: []model.TargetDescriptor{{Provider: "fake", Model: "model"}}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	s, err := r.Open(ctx, sdk.OpenOptions{CWD: cwd, Interactive: true, Model: "fake/model"})
	if err != nil {
		t.Fatal(err)
	}
	enableToolsForTest(t, s)
	if _, err := s.Control().Submit(ctx, session.Input{ID: "child-bg", Route: session.Prompt, Text: "start persistent sleeper"}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(15 * time.Second)
	for {
		l, err := s.Jobs().List(ctx)
		if err == nil {
			for _, j := range l {
				if j.State == session.JobRunning {
					_, _ = os.Stdout.WriteString("JOB_ID=" + string(j.ID) + "\n")
					// Abrupt death: no Close, no Sync drain by us, immediate exit(1).
					os.Exit(1)
				}
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("child job never entered running state")
		}
		runtime.Gosched()
	}
}

func TestK51RealHostDeathJobUnknownBlocksUntilResolve(t *testing.T) {
	dataDir, cwd := t.TempDir(), t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestK51AbruptChildHelper$")
	cmd.Env = append(os.Environ(), "GAX_K51_CHILD=1", "GAX_K51_DATA="+dataDir, "GAX_K51_CWD="+cwd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		t.Fatalf("helper never reported running job: %v (line %q)", err, line)
	}
	jobID := message.JobID(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "JOB_ID=")))
	if jobID == "" {
		t.Fatalf("bad job marker: %q", line)
	}
	waitErr := cmd.Wait()
	if waitErr == nil {
		t.Fatal("crash helper should exit non-zero via os.Exit(1)")
	}

	// Verify supervisor reaped the orphaned shell group via liveness EOF.
	var oldPGID int
	hdata, _ := os.ReadFile(filepath.Join(dataDir, "sessions", findSessionID(t, dataDir), "history.jsonl"))
	_, entries, _, decErr := history.DecodeLines(strings.NewReader(string(hdata)))
	if decErr == nil {
		for _, e := range entries {
			if e.Job != nil && e.Job.Phase == "running" && e.Job.Process != nil {
				oldPGID = e.Job.Process.PGID
			}
		}
	}
	if oldPGID > 0 {
		deadline := time.Now().Add(5 * time.Second)
		for {
			err := syscall.Kill(-oldPGID, 0)
			if errors.Is(err, syscall.ESRCH) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("crashed host's shell group PGID %d still alive", oldPGID)
			}
			runtime.Gosched()
		}
	}
	sid := message.SessionID(findSessionID(t, dataDir))
	mParent := &scriptModel{}
	mParent.push(func(context.Context, model.Request) (model.Final, error) {
		return toolCallsFinal(message.Call{ID: "blocked-cmd", Name: "bash", Arguments: `{"command":"echo BAD > blocked.txt"}`}), nil
	})
	mParent.push(func(context.Context, model.Request) (model.Final, error) { return textEndFinal("after blocked"), nil })
	mParent.push(func(context.Context, model.Request) (model.Final, error) {
		return toolCallsFinal(message.Call{ID: "allowed-cmd", Name: "bash", Arguments: `{"command":"echo YES > allowed.txt"}`}), nil
	})
	mParent.push(func(context.Context, model.Request) (model.Final, error) { return textEndFinal("after allowed"), nil })
	rParent, err := sdk.New(t.Context(), sdk.Options{
		DataDir:   dataDir,
		Providers: map[string]model.ProviderBinding{"fake": {Provider: mParent, Targets: []model.TargetDescriptor{{Provider: "fake", Model: "model"}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer rParent.Close(context.Background())
	s, err := rParent.Open(t.Context(), sdk.OpenOptions{Resume: sid, CWD: cwd, Interactive: true, Model: "fake/model"})
	if err != nil {
		t.Fatal(err)
	}
	enableToolsForTest(t, s)
	unknownSeen := false
	lst, _ := s.Jobs().List(t.Context())
	for _, j := range lst {
		if j.ID == jobID && j.State == session.JobUnknown && j.NeedsReview {
			unknownSeen = true
		}
	}
	if !unknownSeen {
		t.Fatalf("real crash job not JobUnknown after reopen: %+v", lst)
	}
	res1 := submitAndWait(t, s, "try-while-unknown", "should be denied")
	if res1.Outcome != session.RunCompleted {
		t.Fatalf("denied-tool run should still complete assistant reply: %+v", res1)
	}
	deniedJob := false
	for _, rr := range toolResultsFromHistory(openPages(t, s)) {
		if rr.For == "blocked-cmd" && rr.Status == message.ResultDenied && strings.Contains(rr.Text, "job_unknown") {
			deniedJob = true
		}
	}
	if !deniedJob {
		t.Fatalf("JobUnknown did not block conflicting exec: %+v", toolResultsFromHistory(openPages(t, s)))
	}
	if _, err := os.Stat(filepath.Join(cwd, "blocked.txt")); !os.IsNotExist(err) {
		t.Fatalf("blocked command created file: %v", err)
	}
	if err := s.Jobs().ResolveUnknown(t.Context(), jobID, "verified crashed host group reaped"); err != nil {
		t.Fatal(err)
	}
	res2 := submitAndWait(t, s, "after-resolve", "now run allowed")
	if res2.Outcome != session.RunCompleted {
		t.Fatalf("after resolve run %+v", res2)
	}
	ab, err := os.ReadFile(filepath.Join(cwd, "allowed.txt"))
	if err != nil || strings.TrimSpace(string(ab)) != "YES" {
		t.Fatalf("command after ResolveUnknown failed: %q %v", ab, err)
	}
	idClose := s.ID()
	_ = s.Close(t.Context())
	// Clean reopen after Close shows no lingering JobUnknown.
	ro, err := rParent.Open(t.Context(), sdk.OpenOptions{Resume: idClose, ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close(t.Context())
	roSnap, _ := ro.Observer().Snapshot(t.Context())
	for _, j := range roSnap.Jobs {
		if j.NeedsReview || j.State == session.JobUnknown {
			t.Fatalf("clean close left unresolved JobUnknown: %+v", roSnap.Jobs)
		}
	}
}

func findSessionID(t *testing.T, dataDir string) string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(dataDir, "sessions"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected 1 session dir, got %v %v", entries, err)
	}
	return entries[0].Name()
}

func TestCrossRuntimeManifestClaimBlocksConflictingExec(t *testing.T) {
	dataDir, cwd := t.TempDir(), t.TempDir()
	m1 := &scriptModel{}
	m1.push(func(context.Context, model.Request) (model.Final, error) {
		return toolCallsFinal(message.Call{ID: "r1-bg", Name: "bash", Arguments: argsJSON(t, map[string]any{"mode": "background", "command": "sleep 10"})}), nil
	})
	r1, err := sdk.New(t.Context(), sdk.Options{
		DataDir:   dataDir,
		Providers: map[string]model.ProviderBinding{"p1": {Provider: m1, Targets: []model.TargetDescriptor{{Provider: "p1", Model: "m"}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer r1.Close(context.Background())
	s1, err := r1.Open(t.Context(), sdk.OpenOptions{CWD: cwd, Interactive: true, Model: "p1/m"})
	if err != nil {
		t.Fatal(err)
	}
	enableToolsForTest(t, s1)
	if _, err := s1.Control().Submit(t.Context(), session.Input{ID: "cr1", Route: session.Prompt, Text: "bg"}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for {
		l, _ := s1.Jobs().List(ctx)
		if len(l) > 0 && l[0].State == session.JobRunning {
			break
		}
		if ctx.Err() != nil {
			t.Fatal("s1 background job not running")
		}
		runtime.Gosched()
	}

	m2 := &scriptModel{}
	m2.push(func(context.Context, model.Request) (model.Final, error) {
		return toolCallsFinal(message.Call{ID: "r2-bad", Name: "bash", Arguments: `{"command":"echo BAD > r2marker.txt"}`}), nil
	})
	m2.push(func(context.Context, model.Request) (model.Final, error) { return textEndFinal("r2 attempt 1"), nil })
	m2.push(func(context.Context, model.Request) (model.Final, error) {
		return toolCallsFinal(message.Call{ID: "r2-good", Name: "bash", Arguments: `{"command":"echo GOOD > r2marker.txt"}`}), nil
	})
	m2.push(func(context.Context, model.Request) (model.Final, error) { return textEndFinal("r2 attempt 2"), nil })
	r2, err := sdk.New(t.Context(), sdk.Options{
		DataDir:   dataDir,
		Providers: map[string]model.ProviderBinding{"p2": {Provider: m2, Targets: []model.TargetDescriptor{{Provider: "p2", Model: "m"}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer r2.Close(context.Background())
	s2, err := r2.Open(t.Context(), sdk.OpenOptions{CWD: cwd, Interactive: true, Model: "p2/m"})
	if err != nil {
		t.Fatal(err)
	}
	enableToolsForTest(t, s2)
	res2 := submitAndWait(t, s2, "cr2a", "try conflicting write")
	if res2.Outcome != session.RunCompleted {
		t.Fatalf("r2 run1 outcome %+v", res2)
	}
	blockedResult := false
	for _, rr := range toolResultsFromHistory(openPages(t, s2)) {
		if rr.For == "r2-bad" && rr.Status == message.ResultDenied {
			blockedResult = true
		}
	}
	if !blockedResult {
		t.Fatalf("cross-Runtime active claim did not block conflicting command: %+v", toolResultsFromHistory(openPages(t, s2)))
	}
	if _, err := os.Stat(filepath.Join(cwd, "r2marker.txt")); !os.IsNotExist(err) {
		t.Fatalf("conflicting command created file across instances: %v", err)
	}
	// Close owner session: CancelSession kills/reaps job and removes Manifest claim.
	if err := s1.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	res3 := submitAndWait(t, s2, "cr2b", "now allowed")
	if res3.Outcome != session.RunCompleted {
		t.Fatalf("r2 run2 outcome %+v", res3)
	}
	b, err := os.ReadFile(filepath.Join(cwd, "r2marker.txt"))
	if err != nil || strings.TrimSpace(string(b)) != "GOOD" {
		t.Fatalf("second command did not execute after claim release: %q %v", b, err)
	}
}
