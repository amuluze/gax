package jobs

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/amu/gax/internal/shell"
	"github.com/amu/gax/sdk/message"
)

type recorder struct {
	mu sync.Mutex

	records    []Record
	claims     map[message.JobID]bool
	terminal   map[message.JobID][]Summary
	onTerminal map[message.JobID]int
	changes    map[message.JobID]int
	saveErrs   int
	events     []string
	blobs      map[string]string
	gateTotal  int

	failPhase     map[string]error
	onRunningSync func(rec Record)

	notify chan struct{}
}

func newRecorder() *recorder {
	return &recorder{
		claims:     make(map[message.JobID]bool),
		terminal:   make(map[message.JobID][]Summary),
		onTerminal: make(map[message.JobID]int),
		changes:    make(map[message.JobID]int),
		blobs:      make(map[string]string),
		failPhase:  make(map[string]error),
		notify:     make(chan struct{}, 512),
	}
}

func (r *recorder) pingLocked() {
	select {
	case r.notify <- struct{}{}:
	default:
	}
}

// fullHooks simulates coding's atomic SyncRecord + Manifest claim updates.
// Failed SyncRecord calls return before mutating records or claims.
func (r *recorder) fullHooks() Hooks {
	return Hooks{
		SyncRecord: func(_ context.Context, rec Record) error {
			r.mu.Lock()
			defer r.mu.Unlock()
			if fErr := r.failPhase[rec.Phase]; fErr != nil {
				r.saveErrs++
				r.pingLocked()
				return fErr
			}
			if rec.Phase == "running" && r.onRunningSync != nil {
				r.onRunningSync(rec)
			}
			r.records = append(r.records, rec)
			r.events = append(r.events, "sync:"+rec.Phase)
			switch rec.Phase {
			case "starting":
				r.claims[rec.Summary.ID] = true
			case "running":
				r.claims[rec.Summary.ID] = true
			case "handoff":
				r.claims[rec.Summary.ID] = true
			case "terminal":
				delete(r.claims, rec.Summary.ID)
				for _, cid := range rec.AlsoRemoveClaims {
					delete(r.claims, cid)
				}
			case "resolved":
				delete(r.claims, rec.Summary.ID)
			}
			r.pingLocked()
			return nil
		},
		PublishOutput: func(_ context.Context, _ message.SessionID, rd io.Reader) (message.Blob, error) {
			b, err := io.ReadAll(rd)
			if err != nil {
				return message.Blob{}, err
			}
			r.mu.Lock()
			id := strconv.Itoa(len(r.blobs)+1) + "-" + strconv.Itoa(len(b))
			r.blobs[id] = string(b)
			r.pingLocked()
			r.mu.Unlock()
			return message.Blob{ID: id, MediaType: "text/plain", Size: int64(len(b))}, nil
		},
		OnChange: func(_ message.SessionID, sum Summary) {
			r.mu.Lock()
			r.changes[sum.ID]++
			r.events = append(r.events, "change:"+string(sum.State))
			r.pingLocked()
			r.mu.Unlock()
		},
		OnTerminal: func(_ message.SessionID, sum Summary) {
			r.mu.Lock()
			r.terminal[sum.ID] = append(r.terminal[sum.ID], sum)
			r.onTerminal[sum.ID]++
			r.events = append(r.events, "onTerminal")
			r.pingLocked()
			r.mu.Unlock()
		},
		OnSaveError: func(_ message.SessionID, _ error) {
			r.mu.Lock()
			r.saveErrs++
			r.events = append(r.events, "saveErr")
			r.pingLocked()
			r.mu.Unlock()
		},
	}
}

func (r *recorder) phaseRecords(phase string) []Record {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Record
	for _, rec := range r.records {
		if rec.Phase == phase {
			out = append(out, rec)
		}
	}
	return out
}

func (r *recorder) hasClaim(id message.JobID) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.claims[id]
}

func (r *recorder) terminalCount(id message.JobID) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.onTerminal[id]
}

func (r *recorder) gates() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.gateTotal
}

func (r *recorder) saveErrors() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.saveErrs
}

func waitForCond(t *testing.T, r *recorder, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		if cond() {
			return
		}
		select {
		case <-r.notify:
		case <-deadline.C:
			t.Fatalf("timed out waiting for condition: %s", desc)
		}
	}
}

func ctxTimeout(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func assertGroupGone(t *testing.T, pgid int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if errors.Is(syscall.Kill(-pgid, 0), syscall.ESRCH) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("pgid %d still has processes", pgid)
}

func TestStartBackgroundLifecycleExit4(t *testing.T) {
	r := newRecorder()
	m := NewManager(Config{Hooks: r.fullHooks()})
	sid := message.SessionID("s1")
	sideMarker := filepath.Join(t.TempDir(), "ran")

	r.onRunningSync = func(_ Record) {
		if _, err := os.Stat(sideMarker); !os.IsNotExist(err) {
			t.Errorf("side effect existed during running SyncRecord (before gate release): %v", err)
		}
	}

	sum, err := m.StartBackground(ctxTimeout(t), StartSpec{
		SessionID:   sid,
		CWD:         t.TempDir(),
		WorkspaceID: "ws1",
		Command:     "printf hi; touch '" + sideMarker + "'; exit 4",
		ReleaseGate: func() {
			r.mu.Lock()
			r.gateTotal++
			r.events = append(r.events, "gate")
			r.pingLocked()
			r.mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("StartBackground: %v", err)
	}
	if !sum.Background || sum.State != StateRunning {
		t.Fatalf("StartBackground summary flags=%+v", sum)
	}
	id := sum.ID

	// Starting Sync happened synchronously before any process spawn.
	starting := r.phaseRecords("starting")
	if len(starting) != 1 {
		t.Fatalf("starting records=%d want 1", len(starting))
	}
	if starting[0].Process != nil {
		t.Fatalf("starting record has Process (must precede process spawn): %+v", starting[0].Process)
	}

	waitForCond(t, r, 15*time.Second, "OnTerminal for exit 4 job", func() bool {
		return r.terminalCount(id) >= 1
	})

	r.mu.Lock()
	terms := append([]Summary(nil), r.terminal[id]...)
	events := append([]string(nil), r.events...)
	records := append([]Record(nil), r.records...)
	r.mu.Unlock()

	if len(terms) != 1 {
		t.Fatalf("terminal count=%d want 1", len(terms))
	}
	ts := terms[0]
	if ts.ExitCode == nil || *ts.ExitCode != 4 || ts.State != StateFailed || ts.CompletionSeq != 1 {
		t.Fatalf("unexpected terminal summary: %+v", ts)
	}
	if r.hasClaim(id) {
		t.Fatal("Manifest claim not removed after terminal")
	}
	if g := r.gates(); g != 1 {
		t.Fatalf("ReleaseGate calls=%d want 1", g)
	}

	idx := func(target string) int {
		for i, e := range events {
			if e == target {
				return i
			}
		}
		return -1
	}
	iStart, iRun, iTerm, iGate, iOnTerm := idx("sync:starting"), idx("sync:running"), idx("sync:terminal"), idx("gate"), idx("onTerminal")
	if iStart < 0 || iRun < 0 || iTerm < 0 || iGate < 0 || iOnTerm < 0 ||
		!(iStart < iRun && iRun < iTerm && iTerm < iGate && iGate < iOnTerm) {
		t.Fatalf("bad event order: %v", events)
	}
	for _, rec := range records {
		if rec.Phase == "running" && (rec.Process == nil || rec.Process.BirthTime == "" || rec.Process.BootID == "") {
			t.Fatalf("running record missing process identity: %+v", rec)
		}
		if rec.Phase == "terminal" {
			if rec.ExitCode == nil || *rec.ExitCode != 4 || rec.Summary.ExitCode == nil || *rec.Summary.ExitCode != 4 {
				t.Fatalf("terminal record exit codes missing: %+v", rec)
			}
		}
	}

	found := false
	for _, lsum := range m.List(sid) {
		if lsum.ID == id {
			found = true
			if lsum.ExitCode == nil || *lsum.ExitCode != 4 || lsum.State != StateFailed || !lsum.Background {
				t.Fatalf("List summary mismatch: %+v", lsum)
			}
		}
	}
	if !found {
		t.Fatal("terminal job missing from List")
	}
	csum, err := m.Cancel(ctxTimeout(t), sid, id)
	if err != nil || csum.ExitCode == nil || *csum.ExitCode != 4 {
		t.Fatalf("idempotent Cancel on completed: %+v err=%v", csum, err)
	}
	if r.terminalCount(id) != 1 || len(r.phaseRecords("terminal")) != 1 {
		t.Fatal("duplicate terminal record or OnTerminal after repeated Cancel")
	}
}

func TestInstantJobsReleaseQuotaAndDeliverOnce(t *testing.T) {
	r := newRecorder()
	m := NewManager(Config{MaxPerSession: 1, Hooks: r.fullHooks()})
	sid := message.SessionID("s-instant")
	for range 4 {
		s, err := m.StartBackground(ctxTimeout(t), StartSpec{SessionID: sid, Command: "printf instant"})
		if err != nil {
			t.Fatalf("instant job StartBackground: %v", err)
		}
		waitForCond(t, r, 15*time.Second, "instant job OnTerminal", func() bool {
			return r.terminalCount(s.ID) >= 1
		})
		if r.terminalCount(s.ID) != 1 {
			t.Fatalf("instant job OnTerminal=%d want 1", r.terminalCount(s.ID))
		}
	}
}

func TestQuotaCancelAndReclaim(t *testing.T) {
	r := newRecorder()
	m := NewManager(Config{MaxPerSession: 2, Hooks: r.fullHooks()})
	sid := message.SessionID("s-quota")
	ctx := ctxTimeout(t)

	s1, err := m.StartBackground(ctx, StartSpec{SessionID: sid, Command: "sleep 30"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = m.StartBackground(ctx, StartSpec{SessionID: sid, Command: "sleep 30"})
	if err != nil {
		t.Fatal(err)
	}
	waitForCond(t, r, 15*time.Second, "two running records", func() bool {
		return len(r.phaseRecords("running")) >= 2
	})

	if _, err := m.StartBackground(ctx, StartSpec{SessionID: sid, Command: "sleep 30"}); !errors.Is(err, ErrQuota) {
		t.Fatalf("third job err=%v want ErrQuota", err)
	}
	if got := len(r.phaseRecords("starting")); got != 2 {
		t.Fatalf("third quota-rejected job emitted starting record: total=%d", got)
	}

	var pgid1 int
	for _, rec := range r.phaseRecords("running") {
		if rec.Summary.ID == s1.ID && rec.Process != nil {
			pgid1 = rec.Process.PGID
		}
	}
	if pgid1 <= 0 {
		t.Fatal("running record missing Process identity for s1")
	}

	resCh := make(chan Summary, 3)
	errCh := make(chan error, 3)
	for range 3 {
		go func() {
			sum, err := m.Cancel(ctx, sid, s1.ID)
			resCh <- sum
			errCh <- err
		}()
	}
	for range 3 {
		sum := <-resCh
		err := <-errCh
		if err != nil {
			t.Fatalf("Cancel concurrent err: %v", err)
		}
		if sum.State != StateCanceled || sum.ExitCode == nil {
			t.Fatalf("Cancel summary=%+v want canceled with ExitCode", sum)
		}
	}
	assertGroupGone(t, pgid1)
	if r.terminalCount(s1.ID) != 1 {
		t.Fatalf("s1 OnTerminal count=%d want 1", r.terminalCount(s1.ID))
	}
	canceledTerms := 0
	for _, tr := range r.phaseRecords("terminal") {
		if tr.Summary.ID == s1.ID {
			canceledTerms++
			if tr.Summary.State != StateCanceled || tr.Status != "canceled" {
				t.Fatalf("canceled terminal record mismatch: %+v", tr)
			}
		}
	}
	if canceledTerms != 1 {
		t.Fatalf("s1 terminal records=%d want 1", canceledTerms)
	}

	// Slot returned: new job can now start.
	if _, err := m.StartBackground(ctx, StartSpec{SessionID: sid, Command: "sleep 30"}); err != nil {
		t.Fatalf("new job after Cancel failed quota check: %v", err)
	}
	if err := m.CancelSession(ctx, sid); err != nil {
		t.Fatalf("CancelSession cleanup: %v", err)
	}
}

func TestAdoptForegroundLifecycle(t *testing.T) {
	r := newRecorder()
	m := NewManager(Config{Hooks: r.fullHooks()})
	sid := message.SessionID("s-adopt")

	sh, err := shell.StartPersistent(ctxTimeout(t), shell.SpawnOptions{CWD: t.TempDir()})
	if err != nil {
		t.Fatalf("StartPersistent: %v", err)
	}
	pgid := sh.Identity().PGID
	jobID := message.JobID("job-fg-1")
	shellClaimID := message.JobID("job-shell-supervision-1")

	r.mu.Lock()
	r.claims[jobID] = true
	r.claims[shellClaimID] = true
	r.mu.Unlock()

	run, err := sh.StartCommand("fg-cmd-1", "sleep 0.3; echo BEFORE_EXIT; exit 5", nil)
	if err != nil {
		t.Fatal(err)
	}

	sum, err := m.AdoptForeground(ctxTimeout(t), AdoptSpec{
		SessionID:        sid,
		WorkspaceID:      "ws-adopt",
		Command:          "sleep 0.3; echo BEFORE_EXIT; exit 5",
		JobID:            jobID,
		OriginRun:        message.RunID("run-1"),
		OriginLeaf:       message.EntryID("leaf-1"),
		Shell:            true,
		Process:          sh.Identity(),
		StartedAt:        time.Now(),
		ShellProc:        sh,
		Run:              run,
		ReleaseGate:      func() { r.mu.Lock(); r.gateTotal++; r.mu.Unlock() },
		AlsoRemoveClaims: []message.JobID{shellClaimID},
	})
	if err != nil {
		t.Fatalf("AdoptForeground: %v", err)
	}
	if sum.ID != jobID || !sum.Shell || sum.State != StateRunning || !sum.Background {
		t.Fatalf("adopt returned summary=%+v", sum)
	}
	hos := r.phaseRecords("handoff")
	if len(hos) != 1 || hos[0].Summary.ID != jobID {
		t.Fatalf("handoff record not synced before return: %+v", hos)
	}

	waitForCond(t, r, 15*time.Second, "adopted foreground terminal", func() bool {
		return r.terminalCount(jobID) >= 1
	})

	if terms := r.terminal[jobID]; len(terms) != 1 || terms[0].ExitCode == nil || *terms[0].ExitCode != 5 || terms[0].State != StateFailed {
		t.Fatalf("adopted terminal summary=%+v want exit 5 failed once", terms)
	}
	if r.hasClaim(jobID) || r.hasClaim(shellClaimID) {
		t.Fatalf("claims not removed: job=%v shellClaim=%v", r.hasClaim(jobID), r.hasClaim(shellClaimID))
	}
	if g := r.gates(); g != 1 {
		t.Fatalf("ReleaseGate calls=%d want 1", g)
	}
	termRecs := r.phaseRecords("terminal")
	if len(termRecs) != 1 {
		t.Fatalf("terminal records=%d want 1", len(termRecs))
	}
	trec := termRecs[0]
	if trec.ExitCode == nil || *trec.ExitCode != 5 || trec.Summary.ExitCode == nil || *trec.Summary.ExitCode != 5 {
		t.Fatalf("adopted terminal ExitCode not recorded: %+v", trec)
	}
	foundAlso := false
	for _, cid := range trec.AlsoRemoveClaims {
		if cid == shellClaimID {
			foundAlso = true
		}
	}
	if !foundAlso {
		t.Fatalf("terminal AlsoRemoveClaims missing %s: %+v", shellClaimID, trec.AlsoRemoveClaims)
	}
	assertGroupGone(t, pgid)
	if sh.Alive() {
		t.Fatal("adopted ShellProc still Alive after jobs reaped it")
	}

	for _, lsum := range m.List(sid) {
		if lsum.ID == jobID {
			t.Fatalf("Shell summary appeared in normal List without NeedsReview: %+v", lsum)
		}
	}
	csum, err := m.Cancel(ctxTimeout(t), sid, jobID)
	if err != nil || csum.ExitCode == nil || *csum.ExitCode != 5 {
		t.Fatalf("repeated Cancel on completed adopted: %+v err=%v", csum, err)
	}
	if r.terminalCount(jobID) != 1 || len(r.phaseRecords("terminal")) != 1 {
		t.Fatal("OnTerminal or terminal record repeated after List/Cancel")
	}
}

func TestAdoptQuotaAndHandoffSyncFailureDoNotTouchCallerState(t *testing.T) {
	r := newRecorder()
	m := NewManager(Config{MaxPerSession: 1, Hooks: r.fullHooks()})
	sid := message.SessionID("s-adopt-q")
	ctx := ctxTimeout(t)

	_, err := m.StartBackground(ctx, StartSpec{SessionID: sid, Command: "sleep 30"})
	if err != nil {
		t.Fatal(err)
	}
	sh, err := shell.StartPersistent(ctx, shell.SpawnOptions{CWD: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	run, err := sh.StartCommand("adopt-q", "sleep 0.2; echo QDONE", nil)
	if err != nil {
		t.Fatal(err)
	}
	gateCalls := 0
	_, err = m.AdoptForeground(ctx, AdoptSpec{
		SessionID: sid, JobID: "adopt-q-1", Run: run, ShellProc: sh,
		ReleaseGate: func() { gateCalls++ },
	})
	if !errors.Is(err, ErrQuota) {
		t.Fatalf("AdoptForeground quota err=%v want ErrQuota", err)
	}
	if gateCalls != 0 || !sh.Alive() {
		t.Fatalf("quota-rejected Adopt touched gate or killed shell: gates=%d alive=%v", gateCalls, sh.Alive())
	}
	if err := sh.Kill(ctx); err != nil {
		t.Fatalf("cleanup shell: %v", err)
	}
	// Free background quota for handoff failure subtest.
	if err := m.CancelSession(ctx, sid); err != nil {
		t.Fatal(err)
	}

	sh2, err := shell.StartPersistent(ctx, shell.SpawnOptions{CWD: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer sh2.Kill(ctx)
	run2, err := sh2.StartCommand("adopt-fail", "sleep 0.2", nil)
	if err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	r.failPhase["handoff"] = errors.New("handoff sync failed")
	r.mu.Unlock()
	gateCalls2 := 0
	_, err = m.AdoptForeground(ctx, AdoptSpec{
		SessionID: sid, JobID: "adopt-fail-1", Run: run2, ShellProc: sh2,
		ReleaseGate: func() { gateCalls2++ },
	})
	if err == nil {
		t.Fatal("expected AdoptForeground to fail on handoff Sync error")
	}
	if gateCalls2 != 0 || !sh2.Alive() {
		t.Fatalf("failed handoff Sync touched ReleaseGate or killed shell: gates=%d alive=%v", gateCalls2, sh2.Alive())
	}
	if r.saveErrors() == 0 {
		t.Fatal("OnSaveError not called on handoff Sync failure")
	}
	for _, lsum := range m.List(sid) {
		if lsum.ID == message.JobID("adopt-fail-1") {
			t.Fatal("failed handoff left placeholder in List")
		}
	}
}

func TestReadOutputCursorTruncatedAndFullRef(t *testing.T) {
	r := newRecorder()
	m := NewManager(Config{BufferBytes: 32, Hooks: r.fullHooks()})
	sid := message.SessionID("s-out")
	full := strings.Repeat("0123456789", 10)
	sum, err := m.StartBackground(ctxTimeout(t), StartSpec{
		SessionID: sid,
		Command:   "printf '%s' '" + full + "'",
	})
	if err != nil {
		t.Fatal(err)
	}
	waitForCond(t, r, 15*time.Second, "output job terminal", func() bool {
		return r.terminalCount(sum.ID) >= 1
	})

	out, err := m.ReadOutput(sid, sum.ID, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !out.Truncated {
		t.Fatalf("early read should set Truncated=true: %+v", out)
	}
	if out.From != 68 || out.Cursor != 100 || len(out.Text) != 32 || out.Text != full[68:100] || !out.EOF {
		t.Fatalf("unexpected window: %+v text=%q", out, out.Text)
	}
	if out.FullRef == nil {
		t.Fatal("FullRef not published for overflow output")
	}
	r.mu.Lock()
	publishedText, ok := r.blobs[out.FullRef.ID]
	r.mu.Unlock()
	if !ok || publishedText != full {
		t.Fatalf("FullRef blob content mismatch: ok=%v len=%d want len=%d", ok, len(publishedText), len(full))
	}

	o1, err := m.ReadOutput(sid, sum.ID, 70, 10)
	if err != nil {
		t.Fatal(err)
	}
	if o1.Truncated || o1.From != 70 || o1.Cursor != 80 || o1.Text != full[70:80] || o1.EOF {
		t.Fatalf("o1=%+v text=%q", o1, o1.Text)
	}
	o2, err := m.ReadOutput(sid, sum.ID, o1.Cursor, 10)
	if err != nil {
		t.Fatal(err)
	}
	if o2.Truncated || o2.From != 80 || o2.Cursor != 90 || o2.Text != full[80:90] {
		t.Fatalf("incremental read from Cursor not contiguous: o2=%+v", o2)
	}
	oEnd, err := m.ReadOutput(sid, sum.ID, out.Cursor, 32)
	if err != nil || oEnd.From != 100 || oEnd.Cursor != 100 || oEnd.Text != "" || !oEnd.EOF {
		t.Fatalf("read from end cursor: %+v err=%v", oEnd, err)
	}
	if _, err := m.ReadOutput(sid, message.JobID("missing"), 0, 0); !errors.Is(err, ErrJobNotFound) {
		t.Fatalf("ReadOutput unknown job err=%v want ErrJobNotFound", err)
	}
}

func TestTerminalSyncFailureAndResolveUnknown(t *testing.T) {
	r := newRecorder()
	r.mu.Lock()
	r.failPhase["terminal"] = errors.New("injected terminal fsync failure")
	r.mu.Unlock()
	m := NewManager(Config{Hooks: r.fullHooks()})
	sid := message.SessionID("s-unk")
	gates := 0
	sum, err := m.StartBackground(ctxTimeout(t), StartSpec{
		SessionID: sid,
		Command:   "printf ok",
		ReleaseGate: func() {
			r.mu.Lock()
			gates++
			r.mu.Unlock()
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	id := sum.ID

	waitForCond(t, r, 15*time.Second, "summary becomes unknown NeedsReview", func() bool {
		for _, ls := range m.List(sid) {
			if ls.ID == id && ls.State == StateUnknown && ls.NeedsReview {
				return true
			}
		}
		return false
	})

	if r.terminalCount(id) != 0 {
		t.Fatal("OnTerminal fired despite terminal Sync failure")
	}
	if !r.hasClaim(id) {
		t.Fatal("Manifest claim removed despite terminal Sync failure")
	}
	r.mu.Lock()
	g := gates
	r.mu.Unlock()
	if g != 0 {
		t.Fatalf("ReleaseGate released on failed terminal Sync: %d", g)
	}
	csum, err := m.Cancel(ctxTimeout(t), sid, id)
	if !errors.Is(err, ErrNotUnknown) || csum.State != StateUnknown {
		t.Fatalf("Cancel unknown: sum=%+v err=%v", csum, err)
	}

	if _, err := m.ResolveUnknown(ctxTimeout(t), sid, id, "   "); !errors.Is(err, ErrConflict) {
		t.Fatalf("blank note err=%v want ErrConflict", err)
	}
	rsum, err := m.ResolveUnknown(ctxTimeout(t), sid, id, "  human checked  ")
	if err != nil {
		t.Fatalf("ResolveUnknown: %v", err)
	}
	if rsum.State != StateResolved || rsum.NeedsReview || rsum.Note != "human checked" {
		t.Fatalf("resolved summary=%+v", rsum)
	}
	if rsum.ExitCode != nil {
		t.Fatalf("ResolveUnknown invented ExitCode: %v", *rsum.ExitCode)
	}
	if r.hasClaim(id) {
		t.Fatal("ResolveUnknown did not remove claim via SyncRecord")
	}
	r.mu.Lock()
	gAfter := gates
	resolvedCount := 0
	for _, rec := range r.records {
		if rec.Phase == "resolved" && rec.Summary.ID == id {
			resolvedCount++
		}
	}
	r.mu.Unlock()
	if gAfter != 1 {
		t.Fatalf("ReleaseGate after ResolveUnknown=%d want 1", gAfter)
	}
	if r.terminalCount(id) != 0 {
		t.Fatal("ResolveUnknown called OnTerminal")
	}
	if resolvedCount != 1 {
		t.Fatalf("resolved records=%d want 1", resolvedCount)
	}

	if _, err := m.ResolveUnknown(ctxTimeout(t), sid, id, "human checked"); err != nil {
		t.Fatalf("idempotent ResolveUnknown err: %v", err)
	}
	if _, err := m.ResolveUnknown(ctxTimeout(t), sid, id, "other note"); !errors.Is(err, ErrConflict) {
		t.Fatalf("different note err=%v want ErrConflict", err)
	}
	r.mu.Lock()
	gFinal := gates
	resolvedCount = 0
	for _, rec := range r.records {
		if rec.Phase == "resolved" && rec.Summary.ID == id {
			resolvedCount++
		}
	}
	r.mu.Unlock()
	if gFinal != 1 || resolvedCount != 1 {
		t.Fatalf("idempotent ResolveUnknown caused extra Sync/Gate: gate=%d records=%d", gFinal, resolvedCount)
	}
	if r.terminalCount(id) != 0 {
		t.Fatal("OnTerminal called on repeated ResolveUnknown")
	}
}

func TestResolveUnknownRestoredPreservesExitCodeAndNeverSignals(t *testing.T) {
	canary := exec.Command("/bin/sleep", "30")
	if err := canary.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = canary.Process.Kill()
		_, _ = canary.Process.Wait()
	}()

	r := newRecorder()
	m := NewManager(Config{Hooks: r.fullHooks()})
	sid := message.SessionID("s-rest")
	seven := 7
	m.RestoreSession(sid, []Summary{
		{ID: "u1", State: StateUnknown, NeedsReview: true, StartedAt: time.Now()},
		{ID: "u2", State: StateUnknown, NeedsReview: true, ExitCode: &seven, StartedAt: time.Now().Add(time.Second)},
	})

	s1, err := m.ResolveUnknown(ctxTimeout(t), sid, "u1", "checked u1")
	if err != nil || s1.State != StateResolved {
		t.Fatalf("resolve u1: %+v %v", s1, err)
	}
	s2, err := m.ResolveUnknown(ctxTimeout(t), sid, "u2", "checked u2")
	if err != nil || s2.ExitCode == nil || *s2.ExitCode != 7 {
		t.Fatalf("resolve u2 changed ExitCode: %+v %v", s2, err)
	}

	r2 := newRecorder()
	m2 := NewManager(Config{Hooks: r2.fullHooks()})
	m2.RestoreSession(sid, m.List(sid))
	if _, err := m2.ResolveUnknown(ctxTimeout(t), sid, "u1", "checked u1"); err != nil {
		t.Fatalf("cross-restart idempotent ResolveUnknown failed: %v", err)
	}
	if _, err := m2.ResolveUnknown(ctxTimeout(t), sid, "u1", "different"); !errors.Is(err, ErrConflict) {
		t.Fatalf("cross-restart different note err=%v want ErrConflict", err)
	}

	if err := syscall.Kill(canary.Process.Pid, 0); err != nil {
		t.Fatalf("canary process was signaled by ResolveUnknown: %v", err)
	}
}

func TestCancelSessionIsolationAndServiceLifetime(t *testing.T) {
	r := newRecorder()
	m := NewManager(Config{MaxLifetime: 250 * time.Millisecond, Hooks: r.fullHooks()})
	s1 := message.SessionID("s1")
	s2 := message.SessionID("s2")

	svcSum, err := m.StartBackground(ctxTimeout(t), StartSpec{
		SessionID: s1, Command: "sleep 30", Service: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	finSum, err := m.StartBackground(ctxTimeout(t), StartSpec{
		SessionID: s1, Command: "sleep 30",
	})
	if err != nil {
		t.Fatal(err)
	}
	otherSum, err := m.StartBackground(ctxTimeout(t), StartSpec{
		SessionID: s2, Command: "sleep 30", Service: true, // service exempt from MaxLifetime
	})
	if err != nil {
		t.Fatal(err)
	}
	waitForCond(t, r, 15*time.Second, "three jobs running", func() bool {
		return len(r.phaseRecords("running")) >= 3
	})
	var otherPGID int
	for _, rec := range r.phaseRecords("running") {
		if rec.Summary.ID == otherSum.ID && rec.Process != nil {
			otherPGID = rec.Process.PGID
		}
	}

	waitForCond(t, r, 5*time.Second, "finite job expired by MaxLifetime", func() bool {
		for _, ls := range m.List(s1) {
			if ls.ID == finSum.ID && ls.State == StateCanceled {
				return true
			}
		}
		return false
	})
	tmr := time.NewTimer(400 * time.Millisecond)
	<-tmr.C

	for _, ls := range m.List(s1) {
		if ls.ID == svcSum.ID {
			if ls.State != StateRunning || ls.ExitCode != nil {
				t.Fatalf("service expired by MaxLifetime or exited: %+v", ls)
			}
		}
	}
	for _, ls := range m.List(s2) {
		if ls.ID == otherSum.ID && ls.State != StateRunning {
			t.Fatalf("other session job affected by s1 finite expiry: %+v", ls)
		}
	}
	if otherPGID == 0 || syscall.Kill(-otherPGID, 0) != nil {
		t.Fatal("other session process not running")
	}

	if err := m.CancelSession(ctxTimeout(t), s1); err != nil {
		t.Fatalf("CancelSession(s1): %v", err)
	}
	if r.terminalCount(svcSum.ID) != 1 {
		t.Fatalf("service OnTerminal count=%d want 1", r.terminalCount(svcSum.ID))
	}
	for _, ls := range m.List(s1) {
		if ls.ID == svcSum.ID && ls.State != StateCanceled {
			t.Fatalf("service state after CancelSession=%v want canceled", ls.State)
		}
	}
	if syscall.Kill(-otherPGID, 0) != nil {
		t.Fatal("CancelSession(s1) killed other session's process group")
	}
	if err := m.CancelSession(ctxTimeout(t), s2); err != nil {
		t.Fatalf("CancelSession(s2): %v", err)
	}
	assertGroupGone(t, otherPGID)
}
