package providers

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"

	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
)

type openAIImageRef struct {
	forID string
	media string
	b64   string
}

func openAIToolMessage(r message.Result) map[string]any {
	return map[string]any{
		"role":         "tool",
		"tool_call_id": string(r.For),
		"content":      r.Text,
	}
}

func openAIImageContent(text string, images []openAIImageRef) []map[string]any {
	out := make([]map[string]any, 0, len(images)+1)
	out = append(out, map[string]any{"type": "text", "text": text})
	for _, im := range images {
		out = append(out, map[string]any{
			"type":      "image_url",
			"image_url": map[string]any{"url": "data:" + im.media + ";base64," + im.b64},
		})
	}
	return out
}

func openAIMessages(ctx context.Context, req model.Request) ([]map[string]any, error) {
	out := make([]map[string]any, 0, len(req.System)+len(req.History))
	for _, s := range req.System {
		out = append(out, map[string]any{"role": "system", "content": s})
	}
	for i := 0; i < len(req.History); i++ {
		m := req.History[i]
		switch m.Role {
		case "user":
			var sb strings.Builder
			var imgs []openAIImageRef
			for _, p := range m.Parts {
				switch v := p.(type) {
				case message.Text:
					sb.WriteString(string(v))
				case message.Attachment:
					mt, b64, err := loadImageBase64(ctx, req, v.Ref)
					if err != nil {
						return nil, err
					}
					imgs = append(imgs, openAIImageRef{media: mt, b64: b64})
				}
			}
			if len(imgs) == 0 {
				out = append(out, map[string]any{"role": "user", "content": sb.String()})
			} else {
				out = append(out, map[string]any{"role": "user", "content": openAIImageContent(sb.String(), imgs)})
			}
		case "assistant":
			var sb strings.Builder
			var calls []map[string]any
			for _, p := range m.Parts {
				switch v := p.(type) {
				case message.Text:
					sb.WriteString(string(v))
				case message.Call:
					args := v.Arguments
					if strings.TrimSpace(args) == "" {
						args = "{}"
					}
					calls = append(calls, map[string]any{
						"id":   string(v.ID),
						"type": "function",
						"function": map[string]any{
							"name":      v.Name,
							"arguments": args,
						},
					})
				}
			}
			var content any
			if sb.Len() > 0 {
				content = sb.String()
			}
			msg := map[string]any{"role": "assistant", "content": content}
			if len(calls) > 0 {
				msg["tool_calls"] = calls
			}
			out = append(out, msg)
		case "tool":
			var imgs []openAIImageRef
			var callIDs []string
			seenCall := map[string]bool{}
			for ; i < len(req.History) && req.History[i].Role == "tool"; i++ {
				for _, p := range req.History[i].Parts {
					switch v := p.(type) {
					case message.Result:
						out = append(out, openAIToolMessage(v))
						if len(v.Images) > 0 {
							id := string(v.For)
							if !seenCall[id] {
								seenCall[id] = true
								callIDs = append(callIDs, id)
							}
							for _, img := range v.Images {
								mt, b64, err := loadImageBase64(ctx, req, img.Ref)
								if err != nil {
									return nil, err
								}
								imgs = append(imgs, openAIImageRef{forID: id, media: mt, b64: b64})
							}
						}
					case message.Text:
						out = append(out, map[string]any{"role": "tool", "content": string(v)})
					}
				}
			}
			i-- // outer loop advances
			if len(imgs) > 0 {
				var markers []string
				for _, id := range callIDs {
					if id != "" {
						markers = append(markers, fmt.Sprintf("[工具图像输入] 工具 %s 返回的图片：", id))
					} else {
						markers = append(markers, "[工具图像输入]")
					}
				}
				out = append(out, map[string]any{
					"role":    "user",
					"content": openAIImageContent(strings.Join(markers, "\n"), imgs),
				})
			}
		}
	}
	return out, nil
}

func openAITools(tools []model.ToolSpec) []map[string]any {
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
			"type": "function",
			"function": map[string]any{
				"name":        t.Name,
				"description": t.Description,
				"parameters":  json.RawMessage(schema),
			},
		})
	}
	return out
}

func openAIToolChoice(tc model.ToolChoice) any {
	switch tc.Mode {
	case "", "auto":
		if tc.Mode == "auto" {
			return "auto"
		}
		return nil
	case "none":
		return "none"
	case "required":
		return "required"
	case "named":
		return map[string]any{"type": "function", "function": map[string]any{"name": tc.Name}}
	}
	return nil
}

type openAIUsageJSON struct {
	PromptTokens        *int64 `json:"prompt_tokens"`
	CompletionTokens    *int64 `json:"completion_tokens"`
	PromptTokensDetails struct {
		CachedTokens *int64 `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
}

func (u openAIUsageJSON) apply(out *model.Usage) {
	setIfNonNil(&out.Input, u.PromptTokens)
	setIfNonNil(&out.Output, u.CompletionTokens)
	setIfNonNil(&out.CacheRead, u.PromptTokensDetails.CachedTokens)
}

type openAIStreamChunk struct {
	Choices []struct {
		Delta struct {
			Content          json.RawMessage `json:"content"`
			ReasoningContent string          `json:"reasoning_content"`
			Reasoning        string          `json:"reasoning"`
			ToolCalls        []struct {
				Index    int    `json:"index"`
				ID       string `json:"id"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
		Message struct {
			Content   json.RawMessage `json:"content"`
			ToolCalls []struct {
				ID       string `json:"id"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage *openAIUsageJSON `json:"usage"`
	Error *struct {
		Type    string `json:"type"`
		Code    any    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func extractOpenAIText(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &parts); err == nil {
		var sb strings.Builder
		for _, p := range parts {
			sb.WriteString(p.Text)
		}
		return sb.String()
	}
	return ""
}

type openAIToolAcc struct {
	index int
	id    strings.Builder
	name  strings.Builder
	args  strings.Builder
}

func mapOpenAIStop(reason string) model.StopReason {
	switch reason {
	case "stop":
		return model.StopEnd
	case "tool_calls":
		return model.StopToolCalls
	case "length":
		return model.StopLength
	case "content_filter":
		return model.StopError
	}
	return model.StopEnd
}

func openAIParts(text string, tools map[int]*openAIToolAcc) []message.Part {
	var parts []message.Part
	if text != "" {
		parts = append(parts, message.Text(text))
	}
	indices := make([]int, 0, len(tools))
	for idx := range tools {
		indices = append(indices, idx)
	}
	sort.Ints(indices)
	for _, idx := range indices {
		t := tools[idx]
		args := t.args.String()
		if args == "" {
			args = "{}"
		}
		parts = append(parts, message.Call{
			ID:        message.CallID(t.id.String()),
			Name:      t.name.String(),
			Arguments: args,
		})
	}
	return parts
}

func openAIErrorFromBody(status int, header http.Header, body []byte, emittedVisible bool, usage model.Usage) *model.Error {
	var env openAIStreamChunk
	_ = json.Unmarshal(body, &env)
	lower := strings.ToLower(string(body))
	if env.Error != nil {
		code := fmt.Sprint(env.Error.Code)
		if strings.Contains(strings.ToLower(code), "context_length_exceeded") {
			lower = "context_length_exceeded"
		}
	}
	e := httpStatusError(status, header, []byte(lower), emittedVisible, nil)
	if usage.Input != nil || usage.Output != nil || usage.CacheRead != nil {
		u := usage
		e.Usage = &u
	}
	return e
}

func (p *wireProvider) generateOpenAI(ctx context.Context, target model.TargetDescriptor, cred model.Credential, req model.Request, emit func(model.Delta) error) (model.Final, error) {
	messages, err := openAIMessages(ctx, req)
	if err != nil {
		return model.Final{}, err
	}
	body := map[string]any{
		"model":          req.Model,
		"max_tokens":     req.MaxOutput,
		"stream":         true,
		"stream_options": map[string]any{"include_usage": true},
		"messages":       messages,
	}
	if tools := openAITools(req.Tools); tools != nil {
		body["tools"] = tools
	}
	if tc := openAIToolChoice(req.ToolChoice); tc != nil {
		body["tool_choice"] = tc
	}
	var notes []string
	if enabled, level, _, note := mapThinking(req.Thinking.Level, req.Thinking.BudgetTokens, req.MaxOutput); enabled {
		body["reasoning_effort"] = level
		if note != "" {
			notes = append(notes, note)
		}
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return model.Final{}, unsupportedErr()
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, openAIURL(target.Endpoint), bytes.NewReader(payload))
	if err != nil {
		return model.Final{}, unsupportedErr()
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	applyAuthHeader(httpReq.Header, cred, false)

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
		return model.Final{}, openAIErrorFromBody(resp.StatusCode, resp.Header, b, false, model.Usage{})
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
		return parseOpenAIJSON(raw, notes, emit)
	}
	return readOpenAISSE(ctx, resp.Body, notes, emit)
}

func parseOpenAIJSON(raw []byte, notes []string, emit func(model.Delta) error) (model.Final, error) {
	var chunk openAIStreamChunk
	if err := json.Unmarshal(raw, &chunk); err != nil {
		return model.Final{}, &model.Error{Category: model.ErrorProtocol, Replayable: false, Attempts: 1}
	}
	if chunk.Error != nil {
		b, _ := json.Marshal(chunk)
		return model.Final{}, openAIErrorFromBody(400, http.Header{}, b, false, model.Usage{})
	}
	text := ""
	tools := make(map[int]*openAIToolAcc)
	finish := ""
	for _, ch := range chunk.Choices {
		text += extractOpenAIText(ch.Message.Content)
		for i, tc := range ch.Message.ToolCalls {
			acc := &openAIToolAcc{index: i}
			acc.id.WriteString(tc.ID)
			acc.name.WriteString(tc.Function.Name)
			acc.args.WriteString(tc.Function.Arguments)
			tools[i] = acc
		}
		if ch.FinishReason != "" {
			finish = ch.FinishReason
		}
	}
	if text != "" && emit != nil {
		if err := emit(model.Delta{Block: 0, Kind: "text", Fragment: text}); err != nil {
			return model.Final{}, err
		}
	}
	var usage model.Usage
	if chunk.Usage != nil {
		chunk.Usage.apply(&usage)
	}
	stop := mapOpenAIStop(finish)
	if finish == "" {
		if len(tools) > 0 {
			stop = model.StopToolCalls
		} else {
			stop = model.StopEnd
		}
	}
	return model.Final{
		Assistant: message.Message{Role: "assistant", Parts: openAIParts(text, tools)},
		Stop:      stop,
		Usage:     usage,
		Attempts:  1,
		Notes:     notes,
	}, nil
}

func readOpenAISSE(ctx context.Context, body io.Reader, notes []string, emit func(model.Delta) error) (model.Final, error) {
	reader := bufio.NewReaderSize(body, 64*1024)
	var text strings.Builder
	tools := make(map[int]*openAIToolAcc)
	var usage model.Usage
	finish := ""
	emittedVisible := false

	partialNow := func() message.Message {
		return message.Message{Role: "assistant", Parts: openAIParts(text.String(), tools)}
	}
	finalNow := func() model.Final {
		stop := mapOpenAIStop(finish)
		if finish == "" {
			if len(tools) > 0 {
				stop = model.StopToolCalls
			} else {
				stop = model.StopEnd
			}
		}
		return model.Final{
			Assistant: message.Message{Role: "assistant", Parts: openAIParts(text.String(), tools)},
			Stop:      stop,
			Usage:     usage,
			Attempts:  1,
			Notes:     notes,
		}
	}
	abortIO := func(err error) (model.Final, error) {
		if ctx.Err() != nil {
			return model.Final{}, ctx.Err()
		}
		e := &model.Error{Category: model.ErrorConnection, Replayable: !emittedVisible, Attempts: 1, Cause: err}
		if emittedVisible {
			pm := partialNow()
			e.Partial = &pm
			e.Replayable = false
		}
		return model.Final{}, e
	}

	for {
		ev, rerr := nextSSE(reader)
		data := strings.TrimSpace(ev.data)
		if data == "[DONE]" {
			return finalNow(), nil
		}
		if data != "" {
			var chunk openAIStreamChunk
			if err := json.Unmarshal([]byte(data), &chunk); err != nil {
				return model.Final{}, &model.Error{Category: model.ErrorProtocol, Replayable: !emittedVisible, Attempts: 1}
			}
			if chunk.Error != nil {
				b, _ := json.Marshal(chunk)
				me := openAIErrorFromBody(400, http.Header{}, b, emittedVisible, usage)
				if emittedVisible {
					me.Replayable = false
					pm := partialNow()
					me.Partial = &pm
				}
				return model.Final{}, me
			}
			if chunk.Usage != nil {
				chunk.Usage.apply(&usage)
			}
			for _, ch := range chunk.Choices {
				if t := extractOpenAIText(ch.Delta.Content); t != "" {
					text.WriteString(t)
					if emit != nil {
						if err := emit(model.Delta{Block: 0, Kind: "text", Fragment: t}); err != nil {
							return model.Final{}, err
						}
					}
					emittedVisible = true
				}
				reasoning := ch.Delta.ReasoningContent
				if reasoning == "" {
					reasoning = ch.Delta.Reasoning
				}
				if reasoning != "" {
					if emit != nil {
						if err := emit(model.Delta{Block: 0, Kind: "reasoning", Fragment: reasoning}); err != nil {
							return model.Final{}, err
						}
					}
				}
				for _, tc := range ch.Delta.ToolCalls {
					acc, ok := tools[tc.Index]
					if !ok {
						acc = &openAIToolAcc{index: tc.Index}
						tools[tc.Index] = acc
					}
					acc.id.WriteString(tc.ID)
					acc.name.WriteString(tc.Function.Name)
					acc.args.WriteString(tc.Function.Arguments)
					emittedVisible = true
				}
				if ch.FinishReason != "" {
					finish = ch.FinishReason
				}
			}
		}
		if rerr != nil {
			if rerr != io.EOF {
				return abortIO(rerr)
			}
			if ctx.Err() != nil {
				return model.Final{}, ctx.Err()
			}
			return finalNow(), nil
		}
	}
}
