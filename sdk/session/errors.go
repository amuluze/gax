package session

import "errors"

var (
	ErrClosed           = errors.New("session: closed")
	ErrBusy             = errors.New("session: busy")
	ErrStale            = errors.New("session: stale")
	ErrConflict         = errors.New("session: conflict")
	ErrGap              = errors.New("session: gap")
	ErrUnsupported      = errors.New("session: unsupported")
	ErrOutcomeUnknown   = errors.New("session: outcome unknown")
	ErrReadOnly         = errors.New("session: read only")
	ErrWorkspaceChanged = errors.New("session: workspace changed")
	ErrCleanupPending   = errors.New("session: cleanup pending")
	ErrReadConflict     = errors.New("session: read conflict")
	ErrJobUnknown       = errors.New("session: job unknown")
)
