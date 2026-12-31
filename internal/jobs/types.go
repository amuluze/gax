// Package jobs tracks finite background shell jobs, supervised services and output cursors.
package jobs

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/amu/gax/internal/shell"
	"github.com/amu/gax/sdk/message"
)

type State string

const (
	StateStarting  State = "starting"
	StateRunning   State = "running"
	StateCompleted State = "completed"
	StateFailed    State = "failed"
	StateCanceled  State = "canceled"
	StateUnknown   State = "unknown"
	StateResolved  State = "resolved"
)

var (
	ErrQuota       = errors.New("jobs: quota exhausted")
	ErrJobNotFound = errors.New("jobs: job not found")
	ErrNotUnknown  = errors.New("jobs: job is not unknown")
	ErrConflict    = errors.New("jobs: conflict")
)

type Summary struct {
	WorkspaceID   string
	NeedsReview   bool
	Service       bool
	Background    bool // managed background job (StartBackground or AdoptForeground), listed in Jobs
	Shell         bool // persistent-shell process supervision record; hidden from List unless NeedsReview
	OriginRun     message.RunID
	ID            message.JobID
	State         State
	Command       string
	OriginLeaf    message.EntryID
	StartedAt     time.Time
	ExitCode      *int
	LaunchID      string
	CompletionSeq uint64
	Note          string // resolution or terminal display note (used for ResolveUnknown idempotency)
}

type Output struct {
	From      uint64
	Truncated bool
	Cursor    uint64
	Text      string
	EOF       bool
	FullRef   *message.Blob
}

type Record struct {
	Session          message.SessionID
	Summary          Summary
	Phase            string // starting / running / handoff / terminal / unknown / resolved
	CommandID        string
	Process          *shell.ProcessIdentity
	Status           string
	ExitCode         *int
	Artifacts        []message.Blob
	FullRef          *message.Blob
	Note             string
	AlsoRemoveClaims []message.JobID // additional Manifest claims removed atomically with terminal record
}

type Hooks struct {
	// SyncRecord durably appends + Syncs the kind=job record and updates Manifest.ProcessClaims:
	//   starting: add ProcessClaim; terminal / resolved: remove matching ProcessClaim.
	// Must return error on failure (never treat uncertain write as success).
	SyncRecord    func(ctx context.Context, rec Record) error
	PublishOutput func(ctx context.Context, sid message.SessionID, r io.Reader) (message.Blob, error)
	// OnChange fires once per summary state transition (completionSeq=0 transitions too).
	OnChange func(sid message.SessionID, sum Summary)
	// OnTerminal fires AT MOST ONCE per JobID+CompletionSeq, AFTER terminal record Sync,
	// claim removal and ReleaseGate (where applicable).
	OnTerminal  func(sid message.SessionID, sum Summary)
	OnSaveError func(sid message.SessionID, err error)
}

type Config struct {
	MaxPerSession int
	MaxPerRuntime int
	MaxLifetime   time.Duration // finite jobs; default 30m; services are exempt
	BufferBytes   int           // retained tail bytes window; default 64 KiB
	Now           func() time.Time
	Hooks         Hooks
}

type StartSpec struct {
	SessionID   message.SessionID
	CWD         string
	WorkspaceID string
	Command     string
	OriginRun   message.RunID
	OriginLeaf  message.EntryID
	Service     bool
	Env         map[string]string
	ReleaseGate func() // finite gate hold transferred to job; released after terminal Sync
}

type AdoptSpec struct {
	SessionID        message.SessionID
	WorkspaceID      string
	Command          string
	JobID            message.JobID // reuse foreground JobID (starting/running records already synced)
	LaunchID         string
	OriginRun        message.RunID
	OriginLeaf       message.EntryID
	Shell            bool // persistent-shell supervision handoff, else command handoff
	Process          shell.ProcessIdentity
	StartedAt        time.Time
	ShellProc        shell.PersistentShell // old persistent shell reaped AFTER Run completes (nil for one-shot)
	Run              shell.ForegroundRun   // in-flight command; result arrives on original control FD
	ReleaseGate      func()
	AlsoRemoveClaims []message.JobID // e.g. persistent-shell supervision JobID reaped after Run completes
}

type Service interface {
	// RestoreSession seeds historical and unresolved summaries reconstructed from the reopened log.
	RestoreSession(sid message.SessionID, sums []Summary)
	List(sid message.SessionID) []Summary
	ReadOutput(sid message.SessionID, id message.JobID, from uint64, limit int) (Output, error)
	Cancel(ctx context.Context, sid message.SessionID, id message.JobID) (Summary, error)
	CancelSession(ctx context.Context, sid message.SessionID) error
	ResolveUnknown(ctx context.Context, sid message.SessionID, id message.JobID, note string) (Summary, error)
	StartBackground(ctx context.Context, spec StartSpec) (Summary, error)
	AdoptForeground(ctx context.Context, spec AdoptSpec) (Summary, error)
}
