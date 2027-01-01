// Package coding serializes session decisions. Storage and model calls never
// run in the mailbox loop.
package coding

import (
	"context"
	"crypto/rand"
	"sync"
	"sync/atomic"
	"time"

	"github.com/amu/gax/internal/agent"
	"github.com/amu/gax/internal/ai"
	"github.com/amu/gax/internal/gate"
	"github.com/amu/gax/internal/history"
	"github.com/amu/gax/internal/jobs"
	"github.com/amu/gax/internal/skills"
	"github.com/amu/gax/internal/tools"
	"github.com/amu/gax/sdk/extension"
	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
	"github.com/amu/gax/sdk/session"
	"github.com/amu/gax/sdk/tool"
)

type Config struct {
	Now             func() time.Time
	NewTimer        func(time.Duration) <-chan time.Time
	NewID           func(string) string
	Store           journal.Store
	Meta            journal.MetaStore
	Blobs           journal.BlobStore
	Runs            chan struct{}
	Loop            agent.Loop
	Tools           []tool.Registration
	AllowedTools    []string
	Models          []session.ModelSelection
	DefaultModel    session.ModelSelection
	ApprovalFloor   session.ApprovalMode
	ApprovalTimeout time.Duration
	MaxNoProgress   int
	// WriteQueueLimit bounds the log write queue in serialized bytes; <= 0 uses 8 MiB (§5.2).
	WriteQueueLimit int64
	Offline         bool
	// GlobalConfig is the user-layer policy file; empty selects
	// ~/.gax/config.yml (see loadConfig and SaveGlobalApprovalMode).
	GlobalConfig string
	workspaceID  string
	// loopHook is an unexported test barrier at claim/commit boundaries. Production leaves it nil.
	loopHook func(context.Context, string)
	// OnOpen and OnClose let Runtime track exact session handles.
	OnOpen  func(*Session)
	OnClose func(*Session)
	// 1D shared runtime services and provider routing.
	Jobs                         jobs.Service
	Gate                         *gate.Gate
	Providers                    map[string]model.Provider
	MaxToolConcurrencyPerSession int
	ToolRuntimeSlots             chan struct{}
	BuiltinEditMode              string
	EnableBuiltins               bool // sdk assembly turns built-ins on in non-OfflineDemo ordinary mode
	// ResolveModel resolves the live provider binding and immutable target
	// descriptor (fromCatalog=true for models.yml providers). Used for TargetID
	// identity, confirmation invalidation and request routing.
	ResolveModel func(provider, modelID string) (prov model.Provider, desc model.TargetDescriptor, fromCatalog bool, ok bool)
	// ModelLimits returns optional (contextWindow, maxOutput) for a catalog model.
	ModelLimits func(provider, modelID string) (contextWindow, maxOutput int)
	// Retry configures internal/ai logical-call attempt/window budget (zero uses defaults).
	Retry ai.Config
	// ReloadModels refreshes the runtime catalog on Config.Reload(ReloadConfig).
	ReloadModels func(context.Context) error
	// 1F in-process extension ports (immutable snapshots per Runtime).
	Commands          []extension.Command
	SkillSources      []extension.SkillSource
	Hooks             extension.Hooks
	HookSlots         chan struct{} // Runtime-shared 8-slot callback isolation semaphore
	HookBeforeTimeout time.Duration // default 3s
	HookAfterTimeout  time.Duration // default 2s
	HookEventTimeout  time.Duration // default 3s
}

type OpenOptions struct {
	CWD          string
	Resume       message.SessionID
	ReadOnly     bool
	Interactive  bool
	AllowedTools []string
	Model        string
	SummaryModel string
	// ApprovalMode is an explicit per-open selection that outranks the stored
	// Meta selection and the layered default. Invalid or below the floor it
	// fails Open with ErrConflict. A new session stores it as its selection; a
	// resumed session applies it for this open only.
	ApprovalMode session.ApprovalMode
}

type command func(*coordinator)

type Session struct {
	id   message.SessionID
	cfg  Config
	opts OpenOptions
	// gate protects only admission identity and the irrevocable decision
	// point. No storage, provider or tool call runs under this mutex.
	gate          sync.Mutex
	tickets       map[message.PromptID]*ticket
	slots         chan struct{}
	ordinary      chan *ticket
	priority      chan command
	dispose, done chan struct{}
	writes        chan writeIntent
	writerDone    chan struct{}
	closeErr      error

	// Write-queue backpressure (§5.2): metered bytes plus the dispatch pause
	// signal observed by worker goroutines, never by C.
	writeBytes     atomic.Int64
	dispatchMu     sync.Mutex
	dispatchPaused bool
	dispatchResume chan struct{}

	blobMu       sync.Mutex
	blobs        map[string]message.Blob
	lastModel    atomic.Pointer[session.ModelSelection]
	skillsIndex  atomic.Pointer[skills.Index]
	projectNotes atomic.Pointer[string]
	skillDiags   atomic.Pointer[[]string]
	commands     map[string]extension.Command
	cold         *coldIndex // exact cold receipts; instance-private, see cold_index.go
	hookQueue    chan session.Event
	hookStop     chan struct{}
	hookStopOnce sync.Once
	hookDropped  atomic.Uint64

	toolSlots chan struct{}
	jobsSvc   jobs.Service
	bash      *bashSession

	toolSemMu sync.Mutex
	toolSems  map[string]chan struct{}
	holdsMu   sync.Mutex
	holds     map[string]*toolHold

	// Completion-buffer reservations (§5.2): the budget for the output of
	// outstanding tool slots. Only worker goroutines reserve, wait and release;
	// C never touches it, so control messages never pass through this buffer.
	completionBuf completionBudget

	// bodies is the §5.2 body hot cache (G96): byte-LRU over confirmed
	// off-path entry bodies. Only C mutates it; caller goroutines cold-read
	// through Reader.ReadRange and post refills via priority.
	bodies bodyCache
}

type flushWaiter struct {
	target uint64
	ch     chan reply[session.SavePoint]
}

type coordinator struct {
	s              *Session
	opts           OpenOptions
	meta           journal.Meta
	manifest       journal.Manifest
	stamp          session.Stamp
	log            eventLog
	history        []session.HistoryItem
	index          map[message.EntryID]int
	pageKey        []byte
	state          session.RunState
	admission      *admissionPlan
	active         *run
	finished       []*run
	settled        *settlement
	writing        bool
	navInFlight    bool
	toolBatch      uint64
	writeSeq       uint64
	activeWriteSeq uint64
	doneWriteSeq   uint64
	writeQueue     []pendingWrite
	drainQueue     []func()
	flushWaiters   []flushWaiter
	saveErr        error
	closing        bool
	lastInput      message.PromptID

	jobsCleanupStarted bool
	jobsCleanupDone    bool
	richEntries        map[message.EntryID]history.Entry
	jobResultNotes     map[message.JobID]message.EntryID
	pendingJobNotes    []message.EntryID
	runSeq             uint64
	deferredJobTerms   []jobs.Summary
	lateEvidenceIDs    map[string]message.EntryID
	compact            *compactState
	compactDoneIDs     map[string]bool
	summarySameAsMain  bool

	// Configuration is effective only after its own durable acknowledgement.
	workspaceID   string
	approvalFloor session.ApprovalMode
	// approvalDefault is the layered config default for a session with no
	// stored choice; approvalOverride is the per-open OpenOptions selection.
	// Only resolveApprovalMode combines them into approvalMode.
	approvalDefault  session.ApprovalMode
	approvalOverride session.ApprovalMode
	approvalMode     session.ApprovalMode
	configDeny       []string
	model            session.ModelSelection
	summaryTarget    session.ModelSelection
	thinking         model.ThinkingConfig
	configRevision   session.ConfigRevision

	pending      []*queuedInput
	pendingOrder uint64
	tools        *tools.Registry
	questions    map[string]*question
	questionSeq  uint64
	nextOrder    map[message.EntryID]uint64

	inputTokens, outputTokens int64
	usage                     session.ContextUsage
	failed                    []session.StreamPreview

	// activeDelta is the live request's text-delta coalescer; C flushes it
	// before publishing any non-mergeable event (§6). Only C touches it.
	activeDelta *deltaCoalescer
}

type settlement struct {
	done   chan struct{}
	cursor session.Cursor
	closed bool
}

func Open(ctx context.Context, cfg Config, params OpenOptions, onClose func(message.SessionID)) (*Session, error) {
	if params.Resume != "" || params.ReadOnly {
		return openResumed(ctx, cfg, params, onClose)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if cfg.Meta == nil {
		if m, ok := cfg.Store.(journal.MetaStore); ok {
			cfg.Meta = m
		} else {
			return nil, session.ErrUnsupported
		}
	}
	if cfg.Blobs == nil {
		if b, ok := cfg.Store.(journal.BlobStore); ok {
			cfg.Blobs = b
		} else {
			return nil, session.ErrUnsupported
		}
	}
	if cfg.Store == nil || cfg.Runs == nil || cfg.Loop.Provider == nil || cfg.Now == nil || cfg.NewID == nil {
		return nil, session.ErrUnsupported
	}
	if cfg.DefaultModel.Provider == "" || cfg.DefaultModel.Model == "" {
		cfg.DefaultModel = session.ModelSelection{Provider: "demo", Model: "offline", TargetID: "demo/offline"}
	}
	if cfg.DefaultModel.TargetID == "" {
		cfg.DefaultModel.TargetID = cfg.DefaultModel.Provider + "/" + cfg.DefaultModel.Model
	}
	if len(cfg.Models) == 0 {
		cfg.Models = []session.ModelSelection{cfg.DefaultModel}
	}
	if cfg.ApprovalFloor == "" {
		cfg.ApprovalFloor = session.ApprovalYolo
	}
	if cfg.ApprovalTimeout <= 0 {
		cfg.ApprovalTimeout = 5 * time.Minute
	}
	if cfg.MaxNoProgress < 0 {
		return nil, session.ErrUnsupported
	}
	if cfg.MaxNoProgress == 0 {
		cfg.MaxNoProgress = 3
	}
	if err := validateMode(cfg.ApprovalFloor); err != nil {
		return nil, err
	}
	workspaceID := canonicalWorkspace(params.CWD)
	if workspaceID == "" && params.CWD != "" {
		return nil, session.ErrWorkspaceChanged
	}
	var policy configPolicy
	var err error
	if !cfg.Offline {
		policy, err = loadConfig(cfg.GlobalConfig, params.CWD)
		if err != nil {
			return nil, err
		}
	}
	// An explicit selection below the floor fails before anything is created.
	if err := checkApprovalOverride(params.ApprovalMode, combineFloor(cfg.ApprovalFloor, policy.floor)); err != nil {
		return nil, err
	}
	if params.Model != "" {
		if sel, ok := parseModelRef(params.Model); ok {
			cfg.DefaultModel = sel
		}
	}
	cfg.workspaceID = workspaceID
	lease, m, manifest, err := create(ctx, cfg, params)
	if err != nil {
		return nil, err
	}
	guard, err := cfg.Store.Guard(context.Background(), m.Session, false)
	if err != nil {
		lease.Close()
		return nil, err
	}
	s := &Session{
		id: m.Session, cfg: cfg, opts: params,
		tickets: make(map[message.PromptID]*ticket), slots: make(chan struct{}, 64), ordinary: make(chan *ticket, 64),
		priority: make(chan command), dispose: make(chan struct{}), done: make(chan struct{}),
		writes: make(chan writeIntent, 1), writerDone: make(chan struct{}), blobs: make(map[string]message.Blob),
	}
	instance := cfg.NewID("instance")
	c := &coordinator{
		s: s, opts: params, meta: m, manifest: manifest, index: make(map[message.EntryID]int),
		state:       session.StateIdle,
		stamp:       session.Stamp{Session: s.id, At: session.Cursor{Instance: instance}, View: session.ViewID{Instance: instance, Generation: m.Position.Generation}},
		settled:     &settlement{done: make(chan struct{})},
		workspaceID: workspaceID, approvalFloor: combineFloor(cfg.ApprovalFloor, policy.floor), configDeny: policy.denyPaths, questions: make(map[string]*question),
		nextOrder: make(map[message.EntryID]uint64), configRevision: 1,
	}
	s.setupRuntimeServices(&cfg)
	s.cfg = cfg
	c.initJobTracking(cfg, nil, manifest)
	c.initApproval(policy.mode, params.ApprovalMode)
	c.model = session.ModelSelection{Provider: m.ModelProvider, Model: m.ModelID}
	if c.model.Provider == "" || c.model.Model == "" {
		c.model = cfg.DefaultModel
	}
	if params.Model != "" {
		if sel, ok := parseModelRef(params.Model); ok {
			c.model = session.ModelSelection{Provider: sel.Provider, Model: sel.Model}
		}
	}
	c.thinking = model.ThinkingConfig{Level: m.ThinkingLevel, BudgetTokens: m.ThinkingBudgetTokens}
	c.summaryTarget = c.model
	c.summarySameAsMain = true
	if params.SummaryModel != "" {
		if sel, ok := parseModelRef(params.SummaryModel); ok {
			c.summaryTarget = session.ModelSelection{Provider: sel.Provider, Model: sel.Model}
			c.summarySameAsMain = c.summaryTarget.Provider == c.model.Provider && c.summaryTarget.Model == c.model.Model
		}
	}
	c.refreshModelTargets()
	registry, err := s.buildToolRegistry(ctx, cfg, policy.denyPaths)
	if err != nil {
		lease.Close()
		guard.Close()
		return nil, err
	}
	c.tools = registry
	c.pageKey = make([]byte, 32)
	if _, err := rand.Read(c.pageKey); err != nil {
		registry.Close(context.Background())
		lease.Close()
		guard.Close()
		return nil, err
	}
	if err := s.initExtensions(cfg, params.CWD); err != nil {
		registry.Close(context.Background())
		lease.Close()
		guard.Close()
		return nil, err
	}
	s.reloadProjectNotes(params.CWD, policy.denyPaths)
	s.openColdIndex()
	w := &storage{db: cfg.Meta, lease: lease, pos: m.Position, guard: guard}
	go w.run(s)
	go c.serve(onClose)
	if cfg.OnOpen != nil {
		cfg.OnOpen(s)
	}
	return s, nil
}

func firstAllowed(a, b []string) []string {
	if b != nil {
		return b
	}
	return a
}

func validMode(m session.ApprovalMode) bool {
	return m == session.ApprovalWrite || m == session.ApprovalAlwaysAsk || m == session.ApprovalYolo
}
func validateMode(m session.ApprovalMode) error {
	if !validMode(m) {
		return session.ErrConflict
	}
	return nil
}

func (s *Session) ID() message.SessionID         { return s.id }
func (s *Session) Control() session.Control      { return s }
func (s *Session) Inbox() session.Inbox          { return s }
func (s *Session) Config() session.ConfigControl { return s }
func (s *Session) Observer() session.Observer    { return s }
func (s *Session) Disposed() bool {
	select {
	case <-s.dispose:
		return true
	default:
		return false
	}
}
func (s *Session) BeginDispose() {
	s.gate.Lock()
	defer s.gate.Unlock()
	if !s.Disposed() {
		close(s.dispose)
	}
}
func (s *Session) Close(ctx context.Context) error {
	s.BeginDispose()
	select {
	case <-s.done:
		return s.closeErr
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *coordinator) serve(onClose func(message.SessionID)) {
	s := c.s
	c.markSettled("")
	for {
		if s.Disposed() && !c.closing {
			c.closing = true
			c.invalidateQuestions("session_closed")
			if c.active != nil {
				c.stop(c.active, session.Interrupt, "session_closed")
			}
		}
		if c.closing && c.compact != nil {
			c.cancelCompactState(c.compact)
		}
		if c.closing && !c.jobsCleanupStarted {
			c.jobsCleanupStarted = true
			go func() {
				if !s.opts.ReadOnly {
					s.cleanupJobsAndShell()
				}
				select {
				case s.priority <- func(c *coordinator) { c.jobsCleanupDone = true }:
				case <-s.done:
				}
			}()
		}
		if c.closing {
			for {
				select {
				case t := <-s.ordinary:
					s.releaseSlot(t)
					c.reject(t, "session_closed")
				default:
					goto drainedOrdinary
				}
			}
		drainedOrdinary:
		}
		// Control and completion callbacks take priority over new admissions.
		for range 16 {
			select {
			case f := <-s.priority:
				f(c)
			default:
				goto controlsDrained
			}
		}
	controlsDrained:
		if c.closing && c.jobsCleanupDone && c.active == nil && c.compact == nil && c.admission == nil && !c.navInFlight && len(c.pending) == 0 && !c.writing && len(c.writeQueue) == 0 && len(c.drainQueue) == 0 {
			break
		}
		var ord <-chan *ticket
		if !c.closing && c.admission == nil && (c.navInFlight || (!c.writing && len(c.writeQueue) == 0 && len(c.drainQueue) == 0)) {
			ord = s.ordinary
		}
		var stop <-chan struct{}
		if !c.closing {
			stop = s.dispose
		}
		select {
		case <-stop:
		case f := <-s.priority:
			f(c)
		case t := <-ord:
			c.admit(t)
		}
	}
	s.closeErr = c.saveErr
	s.stopOnEventHookDispatcher()
	if c.tools != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		s.closeErr = joinErr(s.closeErr, c.tools.Close(ctx))
		cancel()
	}
	close(s.writes)
	<-s.writerDone
	s.closeErr = joinErr(s.closeErr, s.cold.close())
	c.log.close()
	if s.cfg.OnClose != nil {
		s.cfg.OnClose(s)
	}
	if onClose != nil {
		onClose(s.id)
	}
	close(s.done)
}

func joinErr(a, b error) error {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	return &joinedError{a, b}
}

type joinedError struct{ a, b error }

func (e *joinedError) Error() string   { return e.a.Error() + "; " + e.b.Error() }
func (e *joinedError) Unwrap() []error { return []error{e.a, e.b} }

func (c *coordinator) publish(kind session.EventKind, p session.EventPayload) {
	if kind != session.EventMessage && c.activeDelta != nil {
		// §6: every non-text event is a non-mergeable boundary; text buffered
		// by the active request is published first. The flush itself publishes
		// EventMessage only, so it cannot recurse.
		c.flushActiveDelta()
	}
	c.stamp.At.Seq++
	ev := session.Event{Stamp: c.stamp, Kind: kind, Payload: p}
	c.log.publish(ev)
	c.s.tapOnEvent(ev)
}
func (c *coordinator) inboxEvent() {
	c.publish(session.EventInbox, session.InboxEvent{DraftRevision: c.meta.Draft.Revision})
}
func (c *coordinator) notifySaveError() {
	c.publish(session.EventView, session.ViewEvent{Reason: "save_error"})
}
func (c *coordinator) markSettled(id message.PromptID) {
	if c.settled == nil || c.settled.closed {
		return
	}
	cur := c.stamp.At
	cur.Seq++
	c.publish(session.EventSettled, session.SettledEvent{LastInput: id, Cursor: cur})
	c.settled.cursor = cur
	c.settled.closed = true
	close(c.settled.done)
}
func (c *coordinator) newSettlement() {
	c.stamp.Run = ""
	c.stamp.Prompt = ""
	c.settled = &settlement{done: make(chan struct{})}
}

type reply[T any] struct {
	value T
	err   error
}

func call[T any](ctx context.Context, s *Session, f func(*coordinator) (T, error)) (T, error) {
	var zero T
	if s.Disposed() {
		return zero, session.ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	ch := make(chan reply[T], 1)
	select {
	case <-s.dispose:
		return zero, session.ErrClosed
	case <-ctx.Done():
		return zero, ctx.Err()
	case s.priority <- func(c *coordinator) { v, e := f(c); ch <- reply[T]{v, e} }:
	}
	select {
	case r := <-ch:
		return r.value, r.err
	case <-ctx.Done():
		return zero, ctx.Err()
	case <-s.done:
		select {
		case r := <-ch:
			return r.value, r.err
		default:
			return zero, session.ErrClosed
		}
	}
}
func (s *Session) WaitForSettled(ctx context.Context) (session.Cursor, error) {
	if err := ctx.Err(); err != nil {
		return session.Cursor{}, err
	}
	ch := make(chan *settlement, 1)
	select {
	case <-s.done:
		return session.Cursor{}, session.ErrClosed
	case <-ctx.Done():
		return session.Cursor{}, ctx.Err()
	case s.priority <- func(c *coordinator) { ch <- c.settled }:
	}
	var p *settlement
	select {
	case p = <-ch:
	case <-s.done:
		return session.Cursor{}, session.ErrClosed
	case <-ctx.Done():
		return session.Cursor{}, ctx.Err()
	}
	select {
	case <-p.done:
		return p.cursor, nil
	case <-s.done:
		select {
		case <-p.done:
			return p.cursor, nil
		default:
			return session.Cursor{}, session.ErrClosed
		}
	case <-ctx.Done():
		return session.Cursor{}, ctx.Err()
	}
}
func (c *coordinator) point() session.SavePoint {
	return session.SavePoint{View: c.stamp.View, Synced: uint64(c.meta.EntryCount), MetaCASRevision: c.meta.MetaCASRevision}
}
func (c *coordinator) releaseFlush() {
	if len(c.flushWaiters) == 0 {
		return
	}
	kept := c.flushWaiters[:0]
	for _, w := range c.flushWaiters {
		if c.saveErr != nil || c.doneWriteSeq >= w.target {
			w.ch <- reply[session.SavePoint]{c.point(), c.saveErr}
		} else {
			kept = append(kept, w)
		}
	}
	c.flushWaiters = kept
}
func (s *Session) Flush(ctx context.Context) (session.SavePoint, error) {
	if s.opts.ReadOnly {
		return session.SavePoint{}, session.ErrReadOnly
	}
	if s.Disposed() {
		return session.SavePoint{}, session.ErrClosed
	}
	ch, err := call(ctx, s, func(c *coordinator) (chan reply[session.SavePoint], error) {
		out := make(chan reply[session.SavePoint], 1)
		c.flushWaiters = append(c.flushWaiters, flushWaiter{target: c.writeSeq, ch: out})
		c.releaseFlush()
		return out, nil
	})
	if err != nil {
		return session.SavePoint{}, err
	}
	select {
	case r := <-ch:
		return r.value, r.err
	case <-ctx.Done():
		return session.SavePoint{}, ctx.Err()
	}
}
func (s *Session) releaseSlot(t *ticket) {
	s.gate.Lock()
	if t.slotHeld {
		t.slotHeld = false
		<-s.slots
	}
	s.gate.Unlock()
}
