package jobs

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/amu/gax/internal/shell"
	"github.com/amu/gax/sdk/message"
)

const (
	maxFullCaptureBytes = 8 << 20 // 8 MiB cap for FullRef full-output capture
	defaultReadLimit    = 32 * 1024
	maxListTerminal     = 256
)

type deliveryKey struct {
	sid message.SessionID
	id  message.JobID
	seq uint64
}

type jobEntry struct {
	sid message.SessionID
	sum Summary

	counted          bool
	isAdopted        bool
	terminalFinished bool

	osh       shell.OneShot
	shellProc shell.PersistentShell
	run       shell.ForegroundRun
	proc      *shell.ProcessIdentity

	cancelRequested bool
	timer           *time.Timer

	releaseGate func()
	gateTaken   bool
	alsoRemove  []message.JobID

	terminalNotified bool
	terminalDone     chan struct{}
	closeDoneOnce    sync.Once

	resolving   bool
	resolveDone chan struct{}

	fullRef *message.Blob
	// Append-only output accounting: total bytes ever appended into the stream and
	// a bounded ring of the last BufferBytes bytes.
	total      uint64
	tail       []byte
	seenOut    int
	seenStderr int
}

// appendOutputLocked appends newly produced bytes (delta of cumulative stdout/stderr
// snapshots) to the job's bounded tail ring. Caller must hold m.mu.
func (m *manager) appendOutputLocked(e *jobEntry, out, errS string) {
	bufBytes := m.cfg.BufferBytes
	if bufBytes <= 0 {
		bufBytes = 64 * 1024
	}
	appendDelta := func(s string, seen *int) {
		start := *seen
		if start > len(s) {
			start = 0 // source snapshot shrank; restart offset defensively
		}
		if start >= len(s) {
			return
		}
		chunk := []byte(s[start:])
		*seen = len(s)
		e.total += uint64(len(chunk))

		if len(chunk) >= bufBytes {
			e.tail = append(e.tail[:0], chunk[len(chunk)-bufBytes:]...)
			return
		}
		excess := len(e.tail) + len(chunk) - bufBytes
		if excess > 0 {
			copy(e.tail, e.tail[excess:])
			e.tail = e.tail[:len(e.tail)-excess]
		}
		e.tail = append(e.tail, chunk...)
	}
	appendDelta(out, &e.seenOut)
	appendDelta(errS, &e.seenStderr)
}

type manager struct {
	mu  sync.Mutex
	cfg Config

	sessions      map[message.SessionID]map[message.JobID]*jobEntry
	activePerSess map[message.SessionID]int
	activeTotal   int
	delivered     map[deliveryKey]struct{}
}

func NewManager(cfg Config) Service {
	if cfg.MaxPerSession <= 0 {
		cfg.MaxPerSession = 4
	}
	if cfg.MaxPerRuntime <= 0 {
		cfg.MaxPerRuntime = 32
	}
	if cfg.MaxLifetime <= 0 {
		cfg.MaxLifetime = 30 * time.Minute
	}
	if cfg.BufferBytes <= 0 {
		cfg.BufferBytes = 64 * 1024
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &manager{
		cfg:           cfg,
		sessions:      make(map[message.SessionID]map[message.JobID]*jobEntry),
		activePerSess: make(map[message.SessionID]int),
		delivered:     make(map[deliveryKey]struct{}),
	}
}

func randHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return hex.EncodeToString([]byte(time.Now().Format("150405.000000000")))
	}
	return hex.EncodeToString(b)
}

func cloneIntPtr(p *int) *int {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneSummary(s Summary) Summary {
	cp := s
	cp.ExitCode = cloneIntPtr(s.ExitCode)
	return cp
}

func cloneBlobPtr(b *message.Blob) *message.Blob {
	if b == nil {
		return nil
	}
	cp := *b
	return &cp
}

func (m *manager) sessionMapLocked(sid message.SessionID) map[message.JobID]*jobEntry {
	s := m.sessions[sid]
	if s == nil {
		s = make(map[message.JobID]*jobEntry)
		m.sessions[sid] = s
	}
	return s
}

func (m *manager) quotaFullLocked(sid message.SessionID) bool {
	return m.activePerSess[sid] >= m.cfg.MaxPerSession || m.activeTotal >= m.cfg.MaxPerRuntime
}

func (m *manager) reserveSlotLocked(e *jobEntry) {
	if e.counted {
		return
	}
	e.counted = true
	m.activePerSess[e.sid]++
	m.activeTotal++
}

func (m *manager) releaseSlotLocked(e *jobEntry) {
	if !e.counted {
		return
	}
	e.counted = false
	m.activePerSess[e.sid]--
	m.activeTotal--
}

func (m *manager) takeGateLocked(e *jobEntry) func() {
	if e.gateTaken {
		return nil
	}
	e.gateTaken = true
	g := e.releaseGate
	e.releaseGate = nil
	return g
}

func (m *manager) markDeliveryLocked(sid message.SessionID, id message.JobID, seq uint64) bool {
	k := deliveryKey{sid: sid, id: id, seq: seq}
	if _, ok := m.delivered[k]; ok {
		return false
	}
	m.delivered[k] = struct{}{}
	return true
}

func (m *manager) syncRecord(ctx context.Context, rec Record) error {
	if m.cfg.Hooks.SyncRecord == nil {
		return nil
	}
	return m.cfg.Hooks.SyncRecord(ctx, rec)
}

func (m *manager) emitChange(sid message.SessionID, sum Summary) {
	if m.cfg.Hooks.OnChange != nil {
		m.cfg.Hooks.OnChange(sid, cloneSummary(sum))
	}
}

func (m *manager) emitTerminal(sid message.SessionID, sum Summary) {
	if m.cfg.Hooks.OnTerminal != nil {
		m.cfg.Hooks.OnTerminal(sid, cloneSummary(sum))
	}
}

func (m *manager) emitSaveErr(sid message.SessionID, err error) {
	if m.cfg.Hooks.OnSaveError != nil {
		m.cfg.Hooks.OnSaveError(sid, err)
	}
}

func (m *manager) signalHooksDone(e *jobEntry) {
	e.closeDoneOnce.Do(func() { close(e.terminalDone) })
}

func isTerminalState(s State) bool {
	return s == StateCompleted || s == StateFailed || s == StateCanceled || s == StateResolved
}

func (m *manager) StartBackground(ctx context.Context, spec StartSpec) (Summary, error) {
	m.mu.Lock()
	jobID := message.JobID("job-" + randHex(12))
	for m.sessionMapLocked(spec.SessionID)[jobID] != nil {
		jobID = message.JobID("job-" + randHex(12))
	}
	if m.quotaFullLocked(spec.SessionID) {
		m.mu.Unlock()
		return Summary{}, ErrQuota
	}
	launchID := randHex(16)
	e := &jobEntry{
		sid: spec.SessionID,
		sum: Summary{
			WorkspaceID:   spec.WorkspaceID,
			Service:       spec.Service,
			Background:    true,
			ID:            jobID,
			State:         StateStarting,
			Command:       spec.Command,
			OriginRun:     spec.OriginRun,
			OriginLeaf:    spec.OriginLeaf,
			StartedAt:     m.cfg.Now(),
			LaunchID:      launchID,
			CompletionSeq: 0,
		},
		releaseGate:  spec.ReleaseGate,
		terminalDone: make(chan struct{}),
	}
	m.sessionMapLocked(spec.SessionID)[jobID] = e
	m.reserveSlotLocked(e)
	startSum := cloneSummary(e.sum)
	m.mu.Unlock()

	startingRec := Record{
		Session:   spec.SessionID,
		Summary:   startSum,
		Phase:     "starting",
		CommandID: string(jobID),
		Status:    string(StateStarting),
	}
	if err := m.syncRecord(ctx, startingRec); err != nil {
		// Never spawned: release reserved slot and gate; emit no fake exit.
		m.mu.Lock()
		if m.sessionMapLocked(spec.SessionID)[jobID] == e {
			delete(m.sessionMapLocked(spec.SessionID), jobID)
		}
		m.releaseSlotLocked(e)
		gate := m.takeGateLocked(e)
		m.mu.Unlock()
		if gate != nil {
			gate()
		}
		return Summary{}, err
	}

	// Track launch completion independently of StartBackground's caller ctx so a
	// cancelled launch context cannot leak a pre-gate child or a live watcher.
	osh, err := shell.StartOneShot(ctx, shell.OneShotOptions{
		SpawnOptions: shell.SpawnOptions{
			CWD:      spec.CWD,
			LaunchID: launchID,
			Env:      spec.Env,
			OnRunning: func(id shell.ProcessIdentity) error {
				runSum := startSum
				runSum.State = StateRunning
				p := id
				rec := Record{
					Session:   spec.SessionID,
					Summary:   runSum,
					Phase:     "running",
					CommandID: string(jobID),
					Process:   &p,
					Status:    string(StateRunning),
				}
				return m.syncRecord(ctx, rec)
			},
		},
		Command: spec.Command,
	})
	if err != nil {
		// Launch aborted before gate release: clean up Manifest claim best-effort,
		// release slot and ReleaseGate once, and never emit a normal terminal result.
		abortRec := Record{
			Session:   spec.SessionID,
			Summary:   startSum,
			Phase:     "resolved",
			CommandID: string(jobID),
			Status:    string(StateResolved),
			Note:      "launch aborted before gate release",
		}
		actx, acancel := context.WithTimeout(context.Background(), 15*time.Second)
		_ = m.syncRecord(actx, abortRec)
		acancel()

		m.mu.Lock()
		if m.sessionMapLocked(spec.SessionID)[jobID] == e {
			delete(m.sessionMapLocked(spec.SessionID), jobID)
		}
		m.releaseSlotLocked(e)
		gate := m.takeGateLocked(e)
		m.mu.Unlock()
		if gate != nil {
			gate()
		}
		m.signalHooksDone(e)
		return Summary{}, err
	}

	m.mu.Lock()
	e.osh = osh
	e.sum.State = StateRunning
	if e.sum.LaunchID != osh.Identity().LaunchID && osh.Identity().LaunchID != "" {
		e.sum.LaunchID = osh.Identity().LaunchID
	}
	runningSum := cloneSummary(e.sum)
	if !spec.Service && m.cfg.MaxLifetime > 0 {
		e.timer = time.AfterFunc(m.cfg.MaxLifetime, func() {
			tctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			_, _ = m.cancelEntry(tctx, e)
		})
	}
	m.mu.Unlock()

	m.emitChange(spec.SessionID, runningSum)
	go m.watchOneShot(e, osh)
	return runningSum, nil
}

func (m *manager) watchOneShot(e *jobEntry, osh shell.OneShot) {
	res, ok := <-osh.Done()
	exitCode := -1
	if ok {
		exitCode = res.ExitCode
	}
	out, errS, _ := osh.Output()
	m.finishTerminal(e, exitCode, out, errS)
}

func (m *manager) finishTerminal(e *jobEntry, exitCode int, out, errS string) {
	fullOutput := out + errS
	// Publish overflow full output before terminal Sync so FullRef is recorded with it.
	var fullRef *message.Blob
	if len(fullOutput) > m.cfg.BufferBytes && m.cfg.Hooks.PublishOutput != nil {
		data := fullOutput
		if len(data) > maxFullCaptureBytes {
			data = data[:maxFullCaptureBytes]
		}
		pctx, pcancel := context.WithTimeout(context.Background(), 30*time.Second)
		blob, pErr := m.cfg.Hooks.PublishOutput(pctx, e.sid, strings.NewReader(data))
		pcancel()
		if pErr != nil {
			m.emitSaveErr(e.sid, pErr)
		} else {
			fullRef = &blob
		}
	}

	m.mu.Lock()
	cancelled := e.cancelRequested
	state := StateCompleted
	if cancelled {
		state = StateCanceled
	} else if exitCode != 0 {
		state = StateFailed
	}
	sum := cloneSummary(e.sum)
	sum.State = state
	sum.ExitCode = &exitCode
	sum.CompletionSeq = 1
	m.appendOutputLocked(e, out, errS)
	e.fullRef = fullRef
	var procCopy *shell.ProcessIdentity
	if e.proc != nil {
		p := *e.proc
		procCopy = &p
	}
	exitCodeForRec := exitCode
	alsoRemove := append([]message.JobID(nil), e.alsoRemove...)
	m.mu.Unlock()

	rec := Record{
		Session:          e.sid,
		Summary:          sum,
		Phase:            "terminal",
		CommandID:        string(sum.ID),
		Process:          procCopy,
		Status:           string(state),
		ExitCode:         &exitCodeForRec,
		FullRef:          cloneBlobPtr(fullRef),
		AlsoRemoveClaims: alsoRemove,
	}

	sctx, scancel := context.WithTimeout(context.Background(), 30*time.Second)
	err := m.syncRecord(sctx, rec)
	scancel()

	if err == nil {
		m.mu.Lock()
		if e.timer != nil {
			e.timer.Stop()
			e.timer = nil
		}
		m.releaseSlotLocked(e)
		gate := m.takeGateLocked(e)
		e.sum = cloneSummary(sum)
		e.osh = nil
		e.terminalFinished = true
		notify := m.markDeliveryLocked(e.sid, e.sum.ID, e.sum.CompletionSeq)
		finalSum := cloneSummary(e.sum)
		m.mu.Unlock()

		// Release resource gate once after terminal Sync, then publish state events once.
		if gate != nil {
			gate()
		}
		m.emitChange(e.sid, finalSum)
		if notify {
			m.emitTerminal(e.sid, finalSum)
		}
		m.signalHooksDone(e)
		return
	}

	// Terminal Sync failed: never claim persisted terminal, never fire OnTerminal,
	// keep Manifest claim and hold ReleaseGate until ResolveUnknown succeeds. The
	// process is already reaped so its active quota slot is released.
	m.emitSaveErr(e.sid, err)
	m.mu.Lock()
	if e.timer != nil {
		e.timer.Stop()
		e.timer = nil
	}
	m.releaseSlotLocked(e)
	e.sum.State = StateUnknown
	e.sum.NeedsReview = true
	e.sum.CompletionSeq = 0
	e.sum.ExitCode = nil
	e.osh = nil // process is dead; never signal again via Cancel
	unknownSum := cloneSummary(e.sum)
	m.mu.Unlock()

	m.emitChange(e.sid, unknownSum)
	m.signalHooksDone(e)
}

func (m *manager) AdoptForeground(ctx context.Context, spec AdoptSpec) (Summary, error) {
	m.mu.Lock()
	if spec.JobID != "" && m.sessionMapLocked(spec.SessionID)[spec.JobID] != nil {
		m.mu.Unlock()
		return Summary{}, ErrConflict
	}
	if m.quotaFullLocked(spec.SessionID) {
		// Quota full: do NOT touch Run, ShellProc or ReleaseGate (caller terminates foreground).
		m.mu.Unlock()
		return Summary{}, ErrQuota
	}
	jobID := spec.JobID
	if jobID == "" {
		jobID = message.JobID("job-" + randHex(12))
	}
	launchID := spec.LaunchID
	if launchID == "" {
		launchID = randHex(16)
	}
	startedAt := spec.StartedAt
	if startedAt.IsZero() {
		startedAt = m.cfg.Now()
	}
	e := &jobEntry{
		sid: spec.SessionID,
		sum: Summary{
			WorkspaceID:   spec.WorkspaceID,
			Shell:         spec.Shell,
			Background:    true,
			ID:            jobID,
			State:         StateRunning,
			Command:       spec.Command,
			OriginRun:     spec.OriginRun,
			OriginLeaf:    spec.OriginLeaf,
			StartedAt:     startedAt,
			LaunchID:      launchID,
			CompletionSeq: 0,
		},
		isAdopted:    true,
		run:          spec.Run,
		shellProc:    spec.ShellProc,
		releaseGate:  spec.ReleaseGate,
		alsoRemove:   append([]message.JobID(nil), spec.AlsoRemoveClaims...),
		terminalDone: make(chan struct{}),
	}
	if spec.Process.PID != 0 {
		p := spec.Process
		e.proc = &p
	}
	m.sessionMapLocked(spec.SessionID)[jobID] = e
	m.reserveSlotLocked(e)
	sumCopy := cloneSummary(e.sum)
	m.mu.Unlock()

	var procPtr *shell.ProcessIdentity
	if e.proc != nil {
		p := *e.proc
		procPtr = &p
	}
	handoffRec := Record{
		Session:   spec.SessionID,
		Summary:   sumCopy,
		Phase:     "handoff",
		CommandID: string(jobID),
		Process:   procPtr,
		Status:    string(StateRunning),
	}
	if err := m.syncRecord(ctx, handoffRec); err != nil {
		m.mu.Lock()
		if m.sessionMapLocked(spec.SessionID)[jobID] == e {
			delete(m.sessionMapLocked(spec.SessionID), jobID)
		}
		m.releaseSlotLocked(e)
		m.mu.Unlock()
		m.emitSaveErr(spec.SessionID, err)
		m.signalHooksDone(e)
		// Leave Run/ShellProc/ReleaseGate untouched: caller treats handoff as unsaved.
		return Summary{}, err
	}

	m.emitChange(spec.SessionID, sumCopy)
	go m.watchAdopt(e)
	return sumCopy, nil
}

func (m *manager) watchAdopt(e *jobEntry) {
	res, ok := <-e.run.Result()
	exitCode := -1
	if ok {
		exitCode = res.ExitCode
	}

	// Reap old persistent shell process group and leftover background grandchildren.
	if e.shellProc != nil {
		kctx, kcancel := context.WithTimeout(context.Background(), 15*time.Second)
		if kErr := e.shellProc.Kill(kctx); kErr != nil {
			m.emitSaveErr(e.sid, kErr)
		}
		kcancel()
	}

	out, errS, _ := e.run.Output()
	if len(res.Stdout) > len(out) {
		out = res.Stdout
	}
	if len(res.Stderr) > len(errS) {
		errS = res.Stderr
	}
	m.finishTerminal(e, exitCode, out, errS)
}

func (m *manager) cancelEntry(ctx context.Context, e *jobEntry) (Summary, error) {
	m.mu.Lock()
	if e.terminalFinished || e.sum.State == StateResolved || (isTerminalState(e.sum.State) && !e.sum.NeedsReview) {
		sum := cloneSummary(e.sum)
		m.mu.Unlock()
		return sum, nil
	}
	if e.sum.State == StateUnknown || e.sum.NeedsReview {
		sum := cloneSummary(e.sum)
		m.mu.Unlock()
		return sum, ErrNotUnknown
	}
	if e.osh == nil && e.shellProc == nil && !e.isAdopted {
		// Still in starting / pre-handle phase with no killable handle yet.
		if e.sum.State == StateStarting {
			sum := cloneSummary(e.sum)
			m.mu.Unlock()
			return sum, ErrNotUnknown
		}
	}
	firstCancel := !e.cancelRequested
	e.cancelRequested = true
	osh := e.osh
	sp := e.shellProc
	done := e.terminalDone
	m.mu.Unlock()

	var killErr error
	if firstCancel {
		if e.isAdopted {
			// For adopted foreground kill spec.ShellProc (reaps old group after Run).
			if sp != nil {
				killErr = sp.Kill(ctx)
			} else if osh != nil {
				killErr = osh.Kill(ctx)
			}
		} else if osh != nil {
			killErr = osh.Kill(ctx)
		}
	}

	select {
	case <-done:
		m.mu.Lock()
		sum := cloneSummary(e.sum)
		m.mu.Unlock()
		if killErr != nil {
			return sum, killErr
		}
		return sum, nil
	case <-ctx.Done():
		m.mu.Lock()
		sum := cloneSummary(e.sum)
		m.mu.Unlock()
		return sum, ctx.Err()
	}
}

func (m *manager) Cancel(ctx context.Context, sid message.SessionID, id message.JobID) (Summary, error) {
	m.mu.Lock()
	e := m.sessions[sid][id]
	m.mu.Unlock()
	if e == nil {
		return Summary{}, ErrJobNotFound
	}
	return m.cancelEntry(ctx, e)
}

func (m *manager) CancelSession(ctx context.Context, sid message.SessionID) error {
	m.mu.Lock()
	targets := make([]*jobEntry, 0)
	for _, e := range m.sessions[sid] {
		if e.terminalFinished || e.sum.State == StateResolved || (isTerminalState(e.sum.State) && !e.sum.NeedsReview) {
			continue
		}
		if e.sum.State == StateUnknown || e.sum.NeedsReview {
			continue
		}
		targets = append(targets, e)
	}
	m.mu.Unlock()

	var wg sync.WaitGroup
	var errMu sync.Mutex
	var errs []error
	for _, e := range targets {
		wg.Add(1)
		go func(e *jobEntry) {
			defer wg.Done()
			_, err := m.cancelEntry(ctx, e)
			if err != nil && !errors.Is(err, ErrNotUnknown) {
				errMu.Lock()
				errs = append(errs, err)
				errMu.Unlock()
			}
		}(e)
	}
	wg.Wait()
	return errors.Join(errs...)
}

func (m *manager) ResolveUnknown(ctx context.Context, sid message.SessionID, id message.JobID, note string) (Summary, error) {
	note = strings.TrimSpace(note)
	if note == "" {
		return Summary{}, ErrConflict
	}

	for {
		m.mu.Lock()
		e := m.sessions[sid][id]
		if e == nil {
			m.mu.Unlock()
			return Summary{}, ErrJobNotFound
		}
		if e.sum.State == StateResolved {
			if e.sum.Note == note {
				sum := cloneSummary(e.sum)
				m.mu.Unlock()
				return sum, nil
			}
			sum := cloneSummary(e.sum)
			m.mu.Unlock()
			return sum, ErrConflict
		}
		allowed := e.sum.State == StateUnknown || e.sum.NeedsReview ||
			(e.sum.State == StateStarting && e.osh == nil && !e.isAdopted)
		if !allowed {
			sum := cloneSummary(e.sum)
			m.mu.Unlock()
			return sum, ErrNotUnknown
		}
		if e.resolving {
			ch := e.resolveDone
			m.mu.Unlock()
			select {
			case <-ch:
				continue // re-check idempotency under lock
			case <-ctx.Done():
				return Summary{}, ctx.Err()
			}
		}

		e.resolving = true
		e.resolveDone = make(chan struct{})

		sumNew := cloneSummary(e.sum)
		sumNew.State = StateResolved
		sumNew.NeedsReview = false
		sumNew.Note = note // keep ExitCode exactly as-is; never invent an exit code
		var procCopy *shell.ProcessIdentity
		if e.proc != nil {
			p := *e.proc
			procCopy = &p
		}
		rec := Record{
			Session:   sid,
			Summary:   cloneSummary(sumNew),
			Phase:     "resolved",
			CommandID: string(id),
			Process:   procCopy,
			Status:    string(StateResolved),
			ExitCode:  cloneIntPtr(sumNew.ExitCode),
			Note:      note,
		}
		m.mu.Unlock()

		// Only Syncs resolution evidence; never sends any OS signal or Kill.
		err := m.syncRecord(ctx, rec)

		m.mu.Lock()
		e.resolving = false
		close(e.resolveDone)
		e.resolveDone = nil
		if err != nil {
			sum := cloneSummary(e.sum)
			m.mu.Unlock()
			return sum, err
		}
		gate := m.takeGateLocked(e)
		e.sum = cloneSummary(sumNew)
		sumOut := cloneSummary(e.sum)
		m.mu.Unlock()

		if gate != nil {
			gate()
		}
		m.emitChange(sid, sumOut)
		// Resolution is NOT a process exit: never fire OnTerminal.
		return sumOut, nil
	}
}

func (m *manager) RestoreSession(sid message.SessionID, sums []Summary) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sm := m.sessionMapLocked(sid)
	for _, sum := range sums {
		if existing := sm[sum.ID]; existing != nil {
			isLive := !existing.terminalFinished && !isTerminalState(existing.sum.State) &&
				(existing.osh != nil || existing.run != nil || existing.sum.State == StateStarting)
			if isLive {
				continue // never overwrite live jobs
			}
		}
		done := make(chan struct{})
		close(done)
		e := &jobEntry{
			sid:          sid,
			sum:          cloneSummary(sum),
			gateTaken:    true, // gate not transferred through RestoreSession
			terminalDone: done,
		}
		if sum.State == StateUnknown || sum.NeedsReview {
			e.terminalFinished = false
		}
		sm[sum.ID] = e
	}
}

func (m *manager) List(sid message.SessionID) []Summary {
	m.mu.Lock()
	defer m.mu.Unlock()

	var nonTerminal, terminal []Summary
	for _, e := range m.sessions[sid] {
		sum := e.sum
		if sum.Shell && !sum.NeedsReview && sum.State != StateUnknown {
			continue
		}
		if e.terminalFinished || (isTerminalState(sum.State) && !sum.NeedsReview) {
			terminal = append(terminal, cloneSummary(sum))
		} else {
			nonTerminal = append(nonTerminal, cloneSummary(sum))
		}
	}

	less := func(a, b Summary) bool {
		if !a.StartedAt.Equal(b.StartedAt) {
			return a.StartedAt.Before(b.StartedAt)
		}
		return string(a.ID) < string(b.ID)
	}
	sort.Slice(terminal, func(i, j int) bool { return less(terminal[i], terminal[j]) })
	if len(terminal) > maxListTerminal {
		terminal = terminal[len(terminal)-maxListTerminal:]
	}
	out := append(nonTerminal, terminal...)
	sort.Slice(out, func(i, j int) bool { return less(out[i], out[j]) })
	return out
}

func (m *manager) refreshStream(e *jobEntry) {
	m.mu.Lock()
	osh := e.osh
	run := e.run
	terminal := e.terminalFinished || e.sum.State == StateUnknown
	m.mu.Unlock()
	if terminal {
		return
	}

	if osh != nil {
		out, errS, _ := osh.Output()
		m.mu.Lock()
		m.appendOutputLocked(e, out, errS)
		m.mu.Unlock()
	} else if run != nil {
		out, errS, _ := run.Output()
		m.mu.Lock()
		m.appendOutputLocked(e, out, errS)
		m.mu.Unlock()
	}
}

// ReadOutput returns [From, Cursor) bytes from the retained tail ring. If from is older
// than the earliest retained byte, From clamps to earliest and Truncated is set.
// EOF reports Cursor >= total (all currently produced bytes read); incremental readers
// poll again from Cursor as more output arrives.
func (m *manager) ReadOutput(sid message.SessionID, id message.JobID, from uint64, limit int) (Output, error) {
	m.mu.Lock()
	e := m.sessions[sid][id]
	m.mu.Unlock()
	if e == nil {
		return Output{}, ErrJobNotFound
	}

	m.refreshStream(e)

	m.mu.Lock()
	defer m.mu.Unlock()

	bufBytes := m.cfg.BufferBytes
	if bufBytes <= 0 {
		bufBytes = 64 * 1024
	}
	total := e.total
	earliest := total - uint64(len(e.tail))

	start := from
	truncated := false
	if start < earliest {
		start = earliest
		truncated = true
	}
	if start > total {
		start = total
	}
	if limit <= 0 {
		limit = defaultReadLimit
	}
	if limit > bufBytes {
		limit = bufBytes
	}
	end := start + uint64(limit)
	if end > total {
		end = total
	}
	cursor := end

	sliceStart := int(start - earliest)
	sliceEnd := int(end - earliest)
	if sliceStart > sliceEnd {
		sliceStart = sliceEnd
	}
	text := string(e.tail[sliceStart:sliceEnd])

	return Output{
		From:      start,
		Truncated: truncated,
		Cursor:    cursor,
		Text:      text,
		EOF:       cursor >= total, // incremental readers poll again from Cursor
		FullRef:   cloneBlobPtr(e.fullRef),
	}, nil
}
