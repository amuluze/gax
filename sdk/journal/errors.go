package journal

import "errors"

var (
	ErrNotFound    = errors.New("journal: not found")
	ErrExists      = errors.New("journal: exists")
	ErrConflict    = errors.New("journal: conflict")
	ErrLeaseBusy   = errors.New("journal: lease busy")
	ErrUnsupported = errors.New("journal: unsupported")
)
