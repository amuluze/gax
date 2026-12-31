package agent

import (
	"context"
	"errors"
	"unicode/utf8"

	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
)

// Loop runs one offline turn. Limits have already been defaulted by the runtime.
type Loop struct {
	Provider     model.Provider
	Slots        chan struct{}
	MaxTurns     int
	MaxGenerates int
	MaxTokens    int64
}

const (
	offlineWindow    = 1_000_000
	offlineMaxOutput = 262_144
)

var (
	errBudget    = errors.New("run_budget")
	errTruncated = errors.New("output_truncated")
	errProvider  = errors.New("provider_error")
)

// Reason returns only public reason codes, never arbitrary error text.
func Reason(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline_exceeded"
	case errors.Is(err, errBudget):
		return "run_budget"
	case errors.Is(err, errTruncated):
		return "output_truncated"
	}
	var rc interface{ ReasonCode() string }
	if errors.As(err, &rc) {
		return rc.ReasonCode()
	}
	var providerErr *model.Error
	if errors.As(err, &providerErr) {
		return providerErr.Error()
	}
	return "provider_error"
}

// Send executes exactly one call to the configured provider. The session
// coordinator owns turn sequencing, Run budget and tool effects.
func (l Loop) Send(ctx context.Context, req model.Request, emit func(model.Delta) error) (model.Final, error) {
	if err := ctx.Err(); err != nil {
		return model.Final{}, err
	}
	if l.Provider == nil || req.MaxAttempts != 1 || req.MaxOutput < 1 || req.Attempt < 1 {
		return model.Final{}, &model.Error{Category: model.ErrorUnsupported}
	}
	if l.Slots != nil {
		select {
		case l.Slots <- struct{}{}:
			defer func() { <-l.Slots }()
		case <-ctx.Done():
			return model.Final{}, ctx.Err()
		}
	}
	if err := ctx.Err(); err != nil {
		return model.Final{}, err
	}
	final, err := l.Provider.Generate(ctx, req, emit)
	if ctx.Err() != nil {
		return final, ctx.Err()
	}
	if err != nil {
		return final, err
	}
	switch final.Stop {
	case model.StopEnd, model.StopToolCalls:
		if final.Assistant.Role != "assistant" || len(final.Assistant.Parts) == 0 {
			return final, &model.Error{Category: model.ErrorProtocol}
		}
	case model.StopLength, model.StopCanceled, model.StopError:
	default:
		return final, &model.Error{Category: model.ErrorProtocol}
	}
	return final, nil
}

func (l Loop) Run(ctx context.Context, history []message.Message, emit func(model.Delta) error) (model.Final, error) {
	if err := ctx.Err(); err != nil {
		return model.Final{}, err
	}
	if l.MaxTurns < 1 || l.MaxGenerates < 1 || l.MaxTokens < 1 {
		return model.Final{}, errBudget
	}

	// Reserve all text in the offline request, not just the latest prompt.
	var input int64
	for _, m := range history {
		for _, p := range m.Parts {
			if text, ok := p.(message.Text); ok {
				input += int64(utf8.RuneCountInString(string(text)))
			}
		}
	}
	output := min(offlineMaxOutput, min(l.MaxTokens, offlineWindow)-input)
	if output <= 0 {
		return model.Final{}, errBudget
	}
	if l.Slots != nil {
		select {
		case l.Slots <- struct{}{}:
			defer func() { <-l.Slots }()
		case <-ctx.Done():
			return model.Final{}, ctx.Err()
		}
	}
	if err := ctx.Err(); err != nil {
		return model.Final{}, err
	}
	deadline, _ := ctx.Deadline()
	final, err := l.Provider.Generate(ctx, model.Request{
		Model: "offline", History: history, MaxOutput: int(output),
		Attempt: 1, MaxAttempts: 1, Deadline: deadline,
		ToolChoice: model.ToolChoice{Mode: "none"},
	}, emit)
	if ctx.Err() != nil {
		return final, ctx.Err()
	}
	if err != nil {
		return final, err
	}
	switch final.Stop {
	case model.StopLength:
		return final, errTruncated
	case model.StopCanceled:
		return final, context.Canceled
	case model.StopEnd:
	default:
		return final, errProvider
	}
	// An unreported component retains its reservation. Never publish estimates
	// as measured usage or treat a missing value as zero.
	if final.Usage.Input != nil {
		input = *final.Usage.Input
	}
	if final.Usage.Output != nil {
		if *final.Usage.Output > output {
			return final, errBudget
		}
		output = *final.Usage.Output
	}
	if input < 0 || output < 0 || final.Assistant.Role != "assistant" || len(final.Assistant.Parts) == 0 {
		return final, &model.Error{Category: model.ErrorProtocol}
	}
	if output > l.MaxTokens-input {
		return final, errBudget
	}
	return final, nil
}
