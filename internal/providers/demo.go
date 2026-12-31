package providers

import (
	"context"
	"strings"
	"unicode/utf8"

	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
)

// Demo echoes the last user message without external I/O. Non-nil controls
// synchronize each call before its first delta, independently of prompt text.
type Demo struct {
	Started chan<- struct{}
	Release <-chan struct{}
	Err     error
}

func canceled(ctx context.Context) error {
	return &model.Error{Category: model.ErrorUnsafeReplay, Cause: ctx.Err()}
}

func (d Demo) Generate(ctx context.Context, req model.Request, emit func(model.Delta) error) (model.Final, error) {
	if req.MaxAttempts < 1 || req.MaxOutput < 1 {
		return model.Final{}, &model.Error{Category: model.ErrorUnsupported}
	}
	if d.Started != nil {
		select {
		case d.Started <- struct{}{}:
		case <-ctx.Done():
			return model.Final{}, canceled(ctx)
		}
	}
	if d.Release != nil {
		select {
		case <-d.Release:
		case <-ctx.Done():
			return model.Final{}, canceled(ctx)
		}
	}
	if ctx.Err() != nil {
		return model.Final{}, canceled(ctx)
	}
	if d.Err != nil {
		return model.Final{}, d.Err
	}

	// The offline tokenizer counts one token per Unicode code point.
	var input int64
	var parts []message.Part
	for _, m := range req.History {
		if m.Role == "user" {
			parts = m.Parts
		}
		for _, p := range m.Parts {
			if text, ok := p.(message.Text); ok {
				input += int64(utf8.RuneCountInString(string(text)))
			}
		}
	}
	var body strings.Builder
	remaining := req.MaxOutput
	stop := model.StopEnd
	stream := func(text string) error {
		for len(text) > 0 {
			if ctx.Err() != nil {
				return canceled(ctx)
			}
			if remaining == 0 {
				stop = model.StopLength
				break
			}
			// Leave space for the next full rune in each 512-byte chunk.
			n := 0
			for n < len(text) && n <= 512-utf8.UTFMax && remaining > 0 {
				_, size := utf8.DecodeRuneInString(text[n:])
				n += size
				remaining--
			}
			chunk := text[:n]
			if emit != nil {
				if err := emit(model.Delta{Kind: "text", Fragment: chunk}); err != nil {
					return err
				}
			}
			body.WriteString(chunk)
			text = text[n:]
		}
		return nil
	}
	if err := stream("收到："); err != nil {
		return model.Final{}, err
	}
	for _, part := range parts {
		if text, ok := part.(message.Text); ok {
			if err := stream(string(text)); err != nil {
				return model.Final{}, err
			}
		}
	}
	if ctx.Err() != nil {
		return model.Final{}, canceled(ctx)
	}
	output := int64(req.MaxOutput - remaining)
	return model.Final{
		Assistant: message.Message{Role: "assistant", Parts: []message.Part{message.Text(body.String())}},
		Stop:      stop, Usage: model.Usage{Input: &input, Output: &output},
	}, nil
}
