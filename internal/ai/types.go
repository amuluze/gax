// Package ai owns per-logical-request retry budgets and bounded backoff.
package ai

import (
	"time"

	"github.com/amu/gax/sdk/model"
)

type Config struct {
	MaxAttempts int           // total underlying Generate attempts per logical call (default 3)
	Window      time.Duration // total wall window for the logical call (default 120s)
	BackoffBase time.Duration // default 100ms
	BackoffMax  time.Duration // cap on computed exponential backoff, default 2s (Retry-After capped separately)
}

type CallHooks struct {
	// CheckRoute is called before every attempt; non-nil error stops without calling Provider.
	CheckRoute func() error
	// BudgetOK reports whether Run/session budget permits another underlying attempt.
	BudgetOK func() bool
	// OnAttemptUsage receives each completed attempt's usage exactly once.
	OnAttemptUsage func(attempt int, u model.Usage)
}
