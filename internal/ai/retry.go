package ai

import (
	"context"
	"errors"
	"time"

	"github.com/amu/gax/sdk/model"
)

// Outcome summarizes the result of one logical call (possibly multiple Generate attempts).
type Outcome struct {
	Final    model.Final
	Err      error
	Attempts int
	Usage    model.Usage
	Retried  bool
}

// Caller executes logical requests with bounded retry, backoff, and hooks.
type Caller struct {
	cfg Config
}

// New constructs a Caller filling defaults for non-positive Config fields.
func New(cfg Config) *Caller {
	if cfg.MaxAttempts <= 0 {
		cfg.MaxAttempts = 3
	}
	if cfg.Window <= 0 {
		cfg.Window = 120 * time.Second
	}
	if cfg.BackoffBase <= 0 {
		cfg.BackoffBase = 100 * time.Millisecond
	}
	if cfg.BackoffMax <= 0 {
		cfg.BackoffMax = 2 * time.Second
	}
	return &Caller{cfg: cfg}
}

var errBudgetExhausted = errors.New("ai: budget exhausted")

type usageSum struct {
	input, output, cacheRead, cacheWrite int64
	hasIn, hasOut, hasCR, hasCW          bool
}

func (s *usageSum) add(u model.Usage) {
	if u.Input != nil {
		s.input += *u.Input
		s.hasIn = true
	}
	if u.Output != nil {
		s.output += *u.Output
		s.hasOut = true
	}
	if u.CacheRead != nil {
		s.cacheRead += *u.CacheRead
		s.hasCR = true
	}
	if u.CacheWrite != nil {
		s.cacheWrite += *u.CacheWrite
		s.hasCW = true
	}
}

func (s *usageSum) usage() model.Usage {
	var u model.Usage
	if s.hasIn {
		u.Input = new(s.input)
	}
	if s.hasOut {
		u.Output = new(s.output)
	}
	if s.hasCR {
		u.CacheRead = new(s.cacheRead)
	}
	if s.hasCW {
		u.CacheWrite = new(s.cacheWrite)
	}
	return u
}

func (c *Caller) backoff(attemptIndex int, pe *model.Error) time.Duration {
	if pe.RetryAfter > 0 {
		d := pe.RetryAfter
		capD := c.cfg.BackoffMax
		if five := 5 * time.Second; capD < five {
			capD = five
		}
		if thirty := 30 * time.Second; capD > thirty {
			capD = thirty
		}
		if d > capD {
			d = capD
		}
		return d
	}
	d := c.cfg.BackoffBase
	shift := attemptIndex - 1
	if shift > 30 {
		shift = 30
	}
	for range shift {
		d *= 2
		if d >= c.cfg.BackoffMax || d <= 0 {
			return c.cfg.BackoffMax
		}
	}
	if d > c.cfg.BackoffMax {
		return c.cfg.BackoffMax
	}
	return d
}

// Send runs p.Generate under the logical attempt and wall-clock budgets.
func (c *Caller) Send(ctx context.Context, p model.Provider, req model.Request, emit func(model.Delta) error, hooks CallHooks) Outcome {
	overallDeadline := time.Now().Add(c.cfg.Window)
	if d, ok := ctx.Deadline(); ok && d.Before(overallDeadline) {
		overallDeadline = d
	}
	if !req.Deadline.IsZero() && req.Deadline.Before(overallDeadline) {
		overallDeadline = req.Deadline
	}

	var (
		sumUsage    usageSum
		sumAttempts int
		calls       int
		lastErr     error
	)

	outcomeErr := func(err error) Outcome {
		return Outcome{
			Err:      err,
			Attempts: sumAttempts,
			Usage:    sumUsage.usage(),
			Retried:  calls > 1,
		}
	}

	for attemptIndex := 1; attemptIndex <= c.cfg.MaxAttempts; attemptIndex++ {
		if err := ctx.Err(); err != nil {
			return outcomeErr(err)
		}
		if !time.Now().Before(overallDeadline) {
			if lastErr != nil {
				return outcomeErr(lastErr)
			}
			return outcomeErr(context.DeadlineExceeded)
		}
		if hooks.CheckRoute != nil {
			if err := hooks.CheckRoute(); err != nil {
				return outcomeErr(err)
			}
		}
		if hooks.BudgetOK != nil && !hooks.BudgetOK() {
			if lastErr != nil {
				return outcomeErr(lastErr)
			}
			return outcomeErr(errBudgetExhausted)
		}

		r := req
		r.MaxAttempts = 1
		r.Attempt = attemptIndex

		actx, cancel := context.WithDeadline(ctx, overallDeadline)
		visibleOut := false
		wrappedEmit := func(d model.Delta) error {
			if d.Kind == "text" && d.Fragment != "" {
				visibleOut = true
			}
			if emit != nil {
				return emit(d)
			}
			return nil
		}
		final, err := p.Generate(actx, r, wrappedEmit)
		cancel()
		calls++

		pe := (*model.Error)(nil)
		if err != nil {
			errors.As(err, &pe)
		}

		// Accounting exactly once per attempt, before retry decision.
		var u model.Usage
		if err == nil {
			u = final.Usage
			sumAttempts += final.Attempts
		} else if pe != nil {
			if pe.Usage != nil {
				u = *pe.Usage
			}
			sumAttempts += pe.Attempts
		}
		if hooks.OnAttemptUsage != nil && (final.Attempts != 0 || (pe != nil && pe.Attempts != 0) || err == nil) {
			hooks.OnAttemptUsage(attemptIndex, u)
		}
		sumUsage.add(u)

		if err == nil {
			return Outcome{
				Final:    final,
				Attempts: sumAttempts,
				Usage:    sumUsage.usage(),
				Retried:  calls > 1,
			}
		}

		if ctxErr := ctx.Err(); ctxErr != nil {
			return outcomeErr(ctxErr)
		}
		lastErr = err

		retryable := pe != nil &&
			pe.Replayable &&
			(pe.Category == model.ErrorConnection || pe.Category == model.ErrorRateLimited) &&
			!visibleOut &&
			pe.Partial == nil
		if !retryable || attemptIndex >= c.cfg.MaxAttempts {
			out := outcomeErr(err)
			if pe != nil && pe.Partial != nil {
				out.Final.Assistant = *pe.Partial
			}
			return out
		}

		d := c.backoff(attemptIndex, pe)
		if time.Until(overallDeadline) <= d {
			out := outcomeErr(err)
			if pe != nil && pe.Partial != nil {
				out.Final.Assistant = *pe.Partial
			}
			return out
		}

		// Check route and budget before sleeping so mid-backoff target/budget changes stop promptly.
		if hooks.CheckRoute != nil {
			if checkErr := hooks.CheckRoute(); checkErr != nil {
				return outcomeErr(checkErr)
			}
		}
		if hooks.BudgetOK != nil && !hooks.BudgetOK() {
			return outcomeErr(err)
		}

		timer := time.NewTimer(d)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return outcomeErr(ctx.Err())
		}
	}

	return outcomeErr(lastErr)
}
