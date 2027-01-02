package providers

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"sort"
	"strings"

	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
)

func anthropicMessages(ctx context.Context, req model.Request, scope message.Scope) ([]any, error) {
	out := make([]any, 0, len(req.History))
	for i := 0; i < len(req.History); i++ {
		m := req.History[i]
		switch m.Role {
		case "user":
			var blocks []map[string]any
			for _, p := range m.Parts {
				switch v := p.(type) {
				case message.Text:
					blocks = append(blocks, map[string]any{"type": "text", "text": string(v)})
				case message.Attachment:
					mt, b64, err := loadImageBase64(ctx, req, v.Ref)
					if err != nil {
						return nil, err
					}
					blocks = append(blocks, map[string]any{
						"type":   "image",
						"source": map[string]any{"type": "base64", "media_type": mt, "data": b64},
					})
				}
			}
			if blocks == nil {
				blocks = []map[string]any{}
			}
			out = append(out, map[string]any{"role": "user", "content": blocks})
		case "assistant":
			var blocks []map[string]any
			for _, p := range m.Parts {
				switch v := p.(type) {
				case message.Opaque:
					if v.Scope != scope {
						continue
					}
					var obj map[string]any
					if err := json.Unmarshal(v.Data, &obj); err == nil && obj != nil {
						if kind, _ := obj["type"].(string); kind != "" {
							blocks = append(blocks, obj)
						}
					}
				case message.Text:
					blocks = append(blocks, map[string]any{"type": "text", "text": string(v)})
				case message.Call:
					raw := strings.TrimSpace(v.Arguments)
					if !rawJSONObject(raw) {
						raw = "{}"
					}
					blocks = append(blocks, map[string]any{
						"type":  "tool_use",
						"id":    string(v.ID),
						"name":  v.Name,
						"input": json.RawMessage(raw),
					})
				}
			}
			if blocks == nil {
				blocks = []map[string]any{}
			}
			out = append(out, map[string]any{"role": "assistant", "content": blocks})
		case "tool":
			content := make([]map[string]any, 0)
			for ; i < len(req.History) && req.History[i].Role == "tool"; i++ {
				for _, p := range req.History[i].Parts {
					switch r := p.(type) {
					case message.Text:
						content = append(content, map[string]any{"type": "text", "text": string(r)})
					case message.Result:
						var inner []map[string]any
						if r.Text != "" {
							inner = append(inner, map[string]any{"type": "text", "text": r.Text})
						}
						for _, img := range r.Images {
							mt, b64, err := loadImageBase64(ctx, req, img.Ref)
							if err != nil {
								return nil, err
							}
							inner = append(inner, map[string]any{
								"type":   "image",
								"source": map[string]any{"type": "base64", "media_type": mt, "data": b64},
							})
						}
						if len(inner) == 0 {
							inner = append(inner, map[string]any{"type": "text", "text": ""})
						}
						content = append(content, map[string]any{
							"type":        "tool_result",
							"tool_use_id": string(r.For),
							"content":     inner,
						})
					}
				}
			}
			i-- // outer loop increments
			out = append(out, map[string]any{"role": "user", "content": content})
		}
	}
	return out, nil
}

func anthropicTools(tools []model.ToolSpec) []map[string]any {
	if len(tools) == 0 {
		return nil
	}
	out := make([]map[string]any, 0, len(tools))
	for _, t := range tools {
		schema := strings.TrimSpace(t.Schema)
		if schema == "" || !json.Valid([]byte(schema)) {
			schema = `{"type":"object"}`
		}
		out = append(out, map[string]any{
			"name":         t.Name,
			"description":  t.Description,
			"input_schema": json.RawMessage(schema),
		})
	}
	return out
}

func anthropicToolChoice(tc model.ToolChoice) map[string]any {
	switch tc.Mode {
	case "auto":
		return map[string]any{"type": "auto"}
	case "none":
		return map[string]any{"type": "none"}
	case "required":
		return map[string]any{"type": "any"}
	case "named":
		return map[string]any{"type": "tool", "name": tc.Name}
	}
	return nil
}

type anthBlockAcc struct {
	index     int
	kind      string
	text      strings.Builder
	id        string
	name      string
	sig       strings.Builder
	inputInit string
	inputJSON strings.Builder
	hasDelta  bool
}

func (b *anthBlockAcc) arguments() string {
	if b.hasDelta {
		s := b.inputJSON.String()
		if s == "" {
			return "{}"
		}
		return s
	}
	s := strings.TrimSpace(b.inputInit)
	if s == "" || s == "null" {
		return "{}"
	}
	return b.inputInit
}

func anthBlocksParts(blocks map[int]*anthBlockAcc, scope message.Scope) []message.Part {
	indices := make([]int, 0, len(blocks))
	for idx := range blocks {
		indices = append(indices, idx)
	}
	sort.Ints(indices)
	var parts []message.Part
	for _, idx := range indices {
		b := blocks[idx]
		switch b.kind {
		case "text":
			if s := b.text.String(); s != "" {
				parts = append(parts, message.Text(s))
			}
		case "thinking":
			data, _ := json.Marshal(map[string]string{
				"type":      "thinking",
				"thinking":  b.text.String(),
				"signature": b.sig.String(),
			})
			parts = append(parts, message.Opaque{Scope: scope, Kind: "anthropic_thinking", Data: data})
		case "tool_use":
			parts = append(parts, message.Call{ID: message.CallID(b.id), Name: b.name, Arguments: b.arguments()})
		}
	}
	return parts
}

func mapAnthropicStop(reason string, blocks map[int]*anthBlockAcc) model.StopReason {
	switch reason {
	case "max_tokens":
		return model.StopLength
	case "tool_use":
		return model.StopToolCalls
	case "end_turn", "stop_sequence":
		return model.StopEnd
	}
	if reason == "" {
		for _, b := range blocks {
			if b.kind == "tool_use" {
				return model.StopToolCalls
			}
		}
	}
	return model.StopEnd
}

type anthUsageJSON struct {
	InputTokens              *int64 `json:"input_tokens"`
	OutputTokens             *int64 `json:"output_tokens"`
	CacheReadInputTokens     *int64 `json:"cache_read_input_tokens"`
	CacheCreationInputTokens *int64 `json:"cache_creation_input_tokens"`
}

func (u anthUsageJSON) apply(out *model.Usage) {
	setIfNonNil(&out.Input, u.InputTokens)
	setIfNonNil(&out.Output, u.OutputTokens)
	setIfNonNil(&out.CacheRead, u.CacheReadInputTokens)
	setIfNonNil(&out.CacheWrite, u.CacheCreationInputTokens)
}

type anthStreamEnvelope struct {
	Type    string `json:"type"`
	Message struct {
		Usage anthUsageJSON `json:"usage"`
	} `json:"message"`
	Index        int `json:"index"`
	ContentBlock struct {
		Type      string          `json:"type"`
		Text      string          `json:"text"`
		ID        string          `json:"id"`
		Name      string          `json:"name"`
		Thinking  string          `json:"thinking"`
		Signature string          `json:"signature"`
		Input     json.RawMessage `json:"input"`
	} `json:"content_block"`
	Delta struct {
		Type        string `json:"type"`
		Text        string `json:"text"`
		PartialJSON string `json:"partial_json"`
		Thinking    string `json:"thinking"`
		Signature   string `json:"signature"`
		StopReason  string `json:"stop_reason"`
	} `json:"delta"`
	Usage      anthUsageJSON `json:"usage"`
	StopReason string        `json:"stop_reason"`
	Error      struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error"`
	// non-streaming fields
	Content []json.RawMessage `json:"content"`
}

func anthStreamError(env anthStreamEnvelope, emittedVisible bool, partial message.Message, usage model.Usage) *model.Error {
	et := strings.ToLower(env.Error.Type)
	msg := strings.ToLower(env.Error.Message)
	cat := model.ErrorProtocol
	replay := !emittedVisible
	switch {
	case et == "rate_limit_error":
		cat = model.ErrorRateLimited
	case et == "overloaded_error":
		cat = model.ErrorRateLimited
	case et == "authentication_error" || et == "permission_error":
		cat = model.ErrorAuth
		replay = false
	case isContextOverflowText(msg):
		cat = model.ErrorContextOverflow
	default:
		cat = model.ErrorProtocol
		replay = false
	}
	e := &model.Error{Category: cat, Replayable: replay, Attempts: 1}
	if emittedVisible {
		p := partial
		e.Partial = &p
	}
	if usage.Input != nil || usage.Output != nil || usage.CacheRead != nil || usage.CacheWrite != nil {
		u := usage
		e.Usage = &u
	}
	return e
}

func (p *wireProvider) generateAnthropic(ctx context.Context, target model.TargetDescriptor, cred model.Credential, req model.Request, emit func(model.Delta) error) (model.Final, error) {
	scope := scopeForTarget(target)
	messages, err := anthropicMessages(ctx, req, scope)
	if err != nil {
		return model.Final{}, err
	}
	body := map[string]any{
		"model":      req.Model,
		"max_tokens": req.MaxOutput,
		"stream":     true,
		"messages":   messages,
	}
	if len(req.System) > 0 {
		sys := strings.Join(req.System, "\n\n")
		if sys != "" {
			body["system"] = sys
		}
	}
	if tools := anthropicTools(req.Tools); tools != nil {
		body["tools"] = tools
	}
	if tc := anthropicToolChoice(req.ToolChoice); tc != nil {
		body["tool_choice"] = tc
	}
	var notes []string
	if enabled, level, budget, note := mapThinking(req.Thinking.Level, req.Thinking.BudgetTokens, req.MaxOutput); enabled {
		body["thinking"] = map[string]any{"type": "enabled", "budget_tokens": budget}
		if note != "" {
			notes = append(notes, note)
		} else if level != req.Thinking.Level && req.Thinking.Level != "" {
			notes = append(notes, "thinking level normalized to "+level)
		}
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return model.Final{}, unsupportedErr()
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, anthropicURL(target.Endpoint), bytes.NewReader(payload))
	if err != nil {
		return model.Final{}, unsupportedErr()
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	httpReq.Header.Set("anthropic-version", "2023-06-01")
	applyAuthHeader(httpReq.Header, cred, true)

	resp, err := p.client.Do(httpReq)
	if err != nil {
		if ctx.Err() != nil {
			return model.Final{}, ctx.Err()
		}
		return model.Final{}, &model.Error{Category: model.ErrorConnection, Replayable: true, Attempts: 1, Cause: err}
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		b := readErrorBody(resp)
		return model.Final{}, httpStatusError(resp.StatusCode, resp.Header, b, false, nil)
	}

	ctype := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(ctype, "application/json") {
		raw, rerr := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
		if rerr != nil {
			if ctx.Err() != nil {
				return model.Final{}, ctx.Err()
			}
			return model.Final{}, &model.Error{Category: model.ErrorConnection, Replayable: true, Attempts: 1, Cause: rerr}
		}
		return parseAnthropicJSON(raw, scope, req, notes, emit)
	}
	return p.readAnthropicSSE(ctx, resp.Body, scope, notes, emit)
}

func finalizeAnthropic(blocks map[int]*anthBlockAcc, scope message.Scope, stop model.StopReason, usage model.Usage, attempts int, notes []string) model.Final {
	return model.Final{
		Assistant: message.Message{Role: "assistant", Parts: anthBlocksParts(blocks, scope)},
		Stop:      stop,
		Usage:     usage,
		Attempts:  attempts,
		Notes:     notes,
	}
}

func parseAnthropicJSON(raw []byte, scope message.Scope, req model.Request, notes []string, emit func(model.Delta) error) (model.Final, error) {
	var env anthStreamEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return model.Final{}, &model.Error{Category: model.ErrorProtocol, Replayable: false, Attempts: 1}
	}
	if env.Type == "error" {
		return model.Final{}, anthStreamError(env, false, message.Message{}, model.Usage{})
	}
	blocks := make(map[int]*anthBlockAcc)
	for i, rawBlock := range env.Content {
		var cb struct {
			Type      string          `json:"type"`
			Text      string          `json:"text"`
			ID        string          `json:"id"`
			Name      string          `json:"name"`
			Thinking  string          `json:"thinking"`
			Signature string          `json:"signature"`
			Input     json.RawMessage `json:"input"`
		}
		if err := json.Unmarshal(rawBlock, &cb); err != nil {
			continue
		}
		b := &anthBlockAcc{index: i, kind: cb.Type, id: cb.ID, name: cb.Name, inputInit: string(cb.Input)}
		b.text.WriteString(cb.Text)
		if cb.Text == "" {
			b.text.WriteString(cb.Thinking)
		}
		b.sig.WriteString(cb.Signature)
		blocks[i] = b
		if b.text.Len() > 0 {
			if err := emit(model.Delta{Block: i, Kind: "text", Fragment: b.text.String()}); err != nil {
				return model.Final{}, err
			}
		}
	}
	var usage model.Usage
	env.Message.Usage.apply(&usage)
	env.Usage.apply(&usage)
	return finalizeAnthropic(blocks, scope, mapAnthropicStop(env.StopReason, blocks), usage, 1, notes), nil
}

func (p *wireProvider) readAnthropicSSE(ctx context.Context, body io.Reader, scope message.Scope, notes []string, emit func(model.Delta) error) (model.Final, error) {
	reader := bufio.NewReaderSize(body, 64*1024)
	blocks := make(map[int]*anthBlockAcc)
	var usage model.Usage
	var stopReason string
	var sawData bool
	emittedVisible := false

	partialNow := func() message.Message {
		return message.Message{Role: "assistant", Parts: anthBlocksParts(blocks, scope)}
	}
	abortIO := func(err error) (model.Final, error) {
		if ctx.Err() != nil {
			return model.Final{}, ctx.Err()
		}
		var me *model.Error
		if asModelError(err, &me) {
			return model.Final{}, err
		}
		e := &model.Error{Category: model.ErrorConnection, Replayable: !emittedVisible, Attempts: 1, Cause: err}
		if emittedVisible {
			pm := partialNow()
			e.Partial = &pm
		}
		return model.Final{}, e
	}

	for {
		ev, rerr := nextSSE(reader)
		if ev.data != "" {
			var env anthStreamEnvelope
			if err := json.Unmarshal([]byte(ev.data), &env); err != nil {
				return model.Final{}, &model.Error{Category: model.ErrorProtocol, Replayable: !emittedVisible, Attempts: 1}
			}
			typ := env.Type
			if typ == "" {
				typ = ev.name
			}
			sawData = true
			if typ == "error" || ev.name == "error" || env.Error.Type != "" || env.Error.Message != "" {
				return model.Final{}, anthStreamError(env, emittedVisible, partialNow(), usage)
			}
			switch typ {
			case "message_start":
				env.Message.Usage.apply(&usage)
			case "content_block_start":
				b := &anthBlockAcc{
					index:     env.Index,
					kind:      env.ContentBlock.Type,
					id:        env.ContentBlock.ID,
					name:      env.ContentBlock.Name,
					inputInit: string(env.ContentBlock.Input),
				}
				b.text.WriteString(env.ContentBlock.Text)
				if env.ContentBlock.Thinking != "" {
					b.text.WriteString(env.ContentBlock.Thinking)
				}
				b.sig.WriteString(env.ContentBlock.Signature)
				blocks[env.Index] = b
				if b.kind == "tool_use" {
					emittedVisible = true
				}
			case "content_block_delta":
				b, ok := blocks[env.Index]
				if !ok {
					b = &anthBlockAcc{index: env.Index}
					blocks[env.Index] = b
				}
				if b.kind == "" {
					switch env.Delta.Type {
					case "text_delta":
						b.kind = "text"
					case "thinking_delta", "signature_delta":
						b.kind = "thinking"
					case "input_json_delta":
						b.kind = "tool_use"
					}
				}
				switch env.Delta.Type {
				case "text_delta":
					if env.Delta.Text != "" {
						b.text.WriteString(env.Delta.Text)
						if emit != nil {
							if err := emit(model.Delta{Block: env.Index, Kind: "text", Fragment: env.Delta.Text}); err != nil {
								return model.Final{}, err
							}
						}
						emittedVisible = true
					}
				case "thinking_delta":
					if env.Delta.Thinking != "" {
						b.text.WriteString(env.Delta.Thinking)
						if emit != nil {
							if err := emit(model.Delta{Block: env.Index, Kind: "reasoning", Fragment: env.Delta.Thinking}); err != nil {
								return model.Final{}, err
							}
						}
					}
				case "signature_delta":
					b.sig.WriteString(env.Delta.Signature)
				case "input_json_delta":
					if env.Delta.PartialJSON != "" {
						b.inputJSON.WriteString(env.Delta.PartialJSON)
						b.hasDelta = true
						emittedVisible = true
					}
				}
			case "message_delta":
				if env.Delta.StopReason != "" {
					stopReason = env.Delta.StopReason
				}
				env.Usage.apply(&usage)
			case "message_stop":
				return finalizeAndReturn(blocks, scope, stopReason, usage, notes), nil
			}
		}
		if rerr != nil {
			if rerr != io.EOF {
				return abortIO(rerr)
			}
			if ctx.Err() != nil {
				return model.Final{}, ctx.Err()
			}
			if !sawData {
				return model.Final{}, &model.Error{Category: model.ErrorProtocol, Replayable: true, Attempts: 1}
			}
			return finalizeAndReturn(blocks, scope, stopReason, usage, notes), nil
		}
	}
}

func finalizeAndReturn(blocks map[int]*anthBlockAcc, scope message.Scope, stopReason string, usage model.Usage, notes []string) model.Final {
	return finalizeAnthropic(blocks, scope, mapAnthropicStop(stopReason, blocks), usage, 1, notes)
}
