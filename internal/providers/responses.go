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

const responsesReasoningKind = "openai_responses_reasoning"

type responsesImageRef struct {
	forID string
	media string
	b64   string
}

func responsesInput(ctx context.Context, req model.Request, scope message.Scope) ([]any, error) {
	out := make([]any, 0, len(req.History)+2)
	for i := 0; i < len(req.History); i++ {
		m := req.History[i]
		switch m.Role {
		case "user":
			content := make([]map[string]any, 0, len(m.Parts))
			for _, p := range m.Parts {
				switch v := p.(type) {
				case message.Text:
					content = append(content, map[string]any{"type": "input_text", "text": string(v)})
				case message.Attachment:
					mt, b64, err := loadImageBase64(ctx, req, v.Ref)
					if err != nil {
						return nil, err
					}
					content = append(content, map[string]any{
						"type":      "input_image",
						"image_url": "data:" + mt + ";base64," + b64,
					})
				}
			}
			if len(content) == 0 {
				content = append(content, map[string]any{"type": "input_text", "text": ""})
			}
			out = append(out, map[string]any{"role": "user", "content": content})
		case "assistant":
			var text strings.Builder
			flushText := func() {
				if text.Len() == 0 {
					return
				}
				out = append(out, map[string]any{
					"role":    "assistant",
					"content": []map[string]any{{"type": "output_text", "text": text.String()}},
				})
				text.Reset()
			}
			for _, p := range m.Parts {
				switch v := p.(type) {
				case message.Opaque:
					if v.Scope != scope || v.Kind != responsesReasoningKind || !json.Valid(v.Data) {
						continue
					}
					var obj map[string]any
					if err := json.Unmarshal(v.Data, &obj); err != nil || obj == nil {
						continue
					}
					flushText()
					out = append(out, json.RawMessage(append([]byte(nil), v.Data...)))
				case message.Text:
					text.WriteString(string(v))
				case message.Call:
					flushText()
					args := strings.TrimSpace(v.Arguments)
					if args == "" {
						args = "{}"
					}
					out = append(out, map[string]any{
						"type":      "function_call",
						"call_id":   string(v.ID),
						"name":      v.Name,
						"arguments": args,
					})
				}
			}
			flushText()
		case "tool":
			var images []responsesImageRef
			var callIDs []string
			seen := map[string]bool{}
			for ; i < len(req.History) && req.History[i].Role == "tool"; i++ {
				for _, p := range req.History[i].Parts {
					switch v := p.(type) {
					case message.Result:
						out = append(out, map[string]any{
							"type":    "function_call_output",
							"call_id": string(v.For),
							"output":  v.Text,
						})
						if len(v.Images) > 0 {
							id := string(v.For)
							if !seen[id] {
								seen[id] = true
								callIDs = append(callIDs, id)
							}
							for _, img := range v.Images {
								mt, b64, err := loadImageBase64(ctx, req, img.Ref)
								if err != nil {
									return nil, err
								}
								images = append(images, responsesImageRef{forID: id, media: mt, b64: b64})
							}
						}
					case message.Text:
						if s := string(v); s != "" {
							out = append(out, map[string]any{
								"role":    "user",
								"content": []map[string]any{{"type": "input_text", "text": s}},
							})
						}
					}
				}
			}
			i-- // outer loop advances
			if len(images) > 0 {
				var markers []string
				for _, id := range callIDs {
					if id != "" {
						markers = append(markers, fmt.Sprintf("[工具图像输入] 工具 %s 返回的图片：", id))
					} else {
						markers = append(markers, "[工具图像输入]")
					}
				}
				content := make([]map[string]any, 0, len(images)+1)
				content = append(content, map[string]any{"type": "input_text", "text": strings.Join(markers, "\n")})
				for _, im := range images {
					content = append(content, map[string]any{
						"type":      "input_image",
						"image_url": "data:" + im.media + ";base64," + im.b64,
					})
				}
				out = append(out, map[string]any{"role": "user", "content": content})
			}
		}
	}
	return out, nil
}

func responsesTools(tools []model.ToolSpec) []map[string]any {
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
			"type":        "function",
			"name":        t.Name,
			"description": t.Description,
			"parameters":  json.RawMessage(schema),
		})
	}
	return out
}

func responsesToolChoice(tc model.ToolChoice) any {
	switch tc.Mode {
	case "auto":
		return "auto"
	case "none":
		return "none"
	case "required":
		return "required"
	case "named":
		return map[string]any{"type": "function", "name": tc.Name}
	}
	return nil
}

type responsesContentPart struct {
	Type    string `json:"type"`
	Text    string `json:"text"`
	Refusal string `json:"refusal"`
}

type responsesOutputItem struct {
	Type             string                 `json:"type"`
	ID               string                 `json:"id"`
	Role             string                 `json:"role"`
	CallID           string                 `json:"call_id"`
	Name             string                 `json:"name"`
	Arguments        string                 `json:"arguments"`
	EncryptedContent string                 `json:"encrypted_content"`
	Content          []responsesContentPart `json:"content"`
	Summary          []responsesContentPart `json:"summary"`
}

func responsesContentText(parts []responsesContentPart) string {
	var sb strings.Builder
	for _, p := range parts {
		switch p.Type {
		case "output_text", "text":
			sb.WriteString(p.Text)
		case "refusal":
			sb.WriteString(p.Refusal)
		}
	}
	return sb.String()
}

func responsesItemParts(raw []byte, scope message.Scope) []message.Part {
	var it responsesOutputItem
	if len(raw) == 0 || json.Unmarshal(raw, &it) != nil {
		return nil
	}
	switch it.Type {
	case "reasoning":
		if it.EncryptedContent == "" {
			return nil
		}
		return []message.Part{message.Opaque{
			Scope: scope,
			Kind:  responsesReasoningKind,
			Data:  append([]byte(nil), raw...),
		}}
	case "message":
		text := responsesContentText(it.Content)
		if text == "" {
			return nil
		}
		return []message.Part{message.Text(text)}
	case "function_call":
		args := it.Arguments
		if strings.TrimSpace(args) == "" {
			args = "{}"
		}
		id := it.CallID
		if id == "" {
			id = it.ID
		}
		return []message.Part{message.Call{
			ID:        message.CallID(id),
			Name:      it.Name,
			Arguments: args,
		}}
	}
	return nil
}

type responsesUsageJSON struct {
	InputTokens        *int64 `json:"input_tokens"`
	OutputTokens       *int64 `json:"output_tokens"`
	InputTokensDetails struct {
		CachedTokens *int64 `json:"cached_tokens"`
	} `json:"input_tokens_details"`
}

func (u responsesUsageJSON) apply(out *model.Usage) {
	setIfNonNil(&out.Input, u.InputTokens)
	setIfNonNil(&out.Output, u.OutputTokens)
	setIfNonNil(&out.CacheRead, u.InputTokensDetails.CachedTokens)
}

type responsesErrorJSON struct {
	Type    string `json:"type"`
	Code    any    `json:"code"`
	Message string `json:"message"`
}

type responsesResponse struct {
	ID                string `json:"id"`
	Status            string `json:"status"`
	IncompleteDetails *struct {
		Reason string `json:"reason"`
	} `json:"incomplete_details"`
	Output []json.RawMessage   `json:"output"`
	Usage  *responsesUsageJSON `json:"usage"`
	Error  *responsesErrorJSON `json:"error"`
}

type responsesEnvelope struct {
	Type        string              `json:"type"`
	OutputIndex *int                `json:"output_index"`
	ItemID      string              `json:"item_id"`
	Item        json.RawMessage     `json:"item"`
	Delta       string              `json:"delta"`
	Arguments   string              `json:"arguments"`
	Text        string              `json:"text"`
	Response    *responsesResponse  `json:"response"`
	Error       *responsesErrorJSON `json:"error"`
	Code        any                 `json:"code"`
	Message     string              `json:"message"`
}

type responsesItemAcc struct {
	index  int
	typ    string
	id     string
	callID string
	name   string
	text   strings.Builder
	args   strings.Builder
	raw    json.RawMessage
}

type responsesStreamState struct {
	items map[int]*responsesItemAcc
	byID  map[string]int
	next  int
}

func newResponsesStreamState() *responsesStreamState {
	return &responsesStreamState{items: map[int]*responsesItemAcc{}, byID: map[string]int{}}
}

func (s *responsesStreamState) item(index int, id string) *responsesItemAcc {
	if acc, ok := s.items[index]; ok {
		if id != "" && acc.id == "" {
			acc.id = id
			s.byID[id] = index
		}
		return acc
	}
	acc := &responsesItemAcc{index: index, id: id}
	s.items[index] = acc
	if id != "" {
		s.byID[id] = index
	}
	if index >= s.next {
		s.next = index + 1
	}
	return acc
}

func (s *responsesStreamState) forEvent(env *responsesEnvelope) *responsesItemAcc {
	if env.ItemID != "" {
		if idx, ok := s.byID[env.ItemID]; ok {
			return s.item(idx, env.ItemID)
		}
	}
	idx := -1
	if env.OutputIndex != nil {
		idx = *env.OutputIndex
	}
	if idx < 0 {
		idx = s.next
		s.next++
	}
	return s.item(idx, env.ItemID)
}

func (s *responsesStreamState) applyItem(acc *responsesItemAcc, raw json.RawMessage, done bool) {
	if acc == nil || len(raw) == 0 {
		return
	}
	if done {
		acc.raw = append(json.RawMessage(nil), raw...)
	}
	var it responsesOutputItem
	if json.Unmarshal(raw, &it) != nil {
		return
	}
	if it.Type != "" {
		acc.typ = it.Type
	}
	if it.ID != "" {
		acc.id = it.ID
		s.byID[it.ID] = acc.index
	}
	if it.CallID != "" {
		acc.callID = it.CallID
	}
	if it.Name != "" {
		acc.name = it.Name
	}
	if it.Arguments != "" {
		acc.args.Reset()
		acc.args.WriteString(it.Arguments)
	}
	if done {
		if text := responsesContentText(it.Content); text != "" {
			acc.text.Reset()
			acc.text.WriteString(text)
		}
	}
}

func (s *responsesStreamState) parts(scope message.Scope) []message.Part {
	indices := make([]int, 0, len(s.items))
	for idx := range s.items {
		indices = append(indices, idx)
	}
	sort.Ints(indices)
	var parts []message.Part
	for _, idx := range indices {
		acc := s.items[idx]
		if len(acc.raw) > 0 {
			if ps := responsesItemParts(acc.raw, scope); len(ps) > 0 {
				parts = append(parts, ps...)
				continue
			}
		}
		switch acc.typ {
		case "message", "":
			if text := acc.text.String(); text != "" {
				parts = append(parts, message.Text(text))
			}
		case "function_call":
			args := acc.args.String()
			if strings.TrimSpace(args) == "" {
				args = "{}"
			}
			id := acc.callID
			if id == "" {
				id = acc.id
			}
			if id != "" || acc.name != "" {
				parts = append(parts, message.Call{
					ID:        message.CallID(id),
					Name:      acc.name,
					Arguments: args,
				})
			}
		}
	}
	return parts
}

func (s *responsesStreamState) partial(scope message.Scope) message.Message {
	return message.Message{Role: "assistant", Parts: s.parts(scope)}
}

func responsesModelError(errType, code, message string, emittedVisible bool, partial message.Message, usage model.Usage) *model.Error {
	lower := strings.ToLower(strings.Join([]string{errType, code, message}, " "))
	cat := model.ErrorProtocol
	replay := false
	switch {
	case isContextOverflowText(lower):
		cat = model.ErrorContextOverflow
		replay = !emittedVisible
	case strings.Contains(lower, "rate_limit") || strings.Contains(lower, "too_many") || strings.Contains(lower, "overloaded"):
		cat = model.ErrorRateLimited
		replay = !emittedVisible
	case strings.Contains(lower, "quota") || strings.Contains(lower, "insufficient_quota"):
		cat = model.ErrorQuota
		replay = false
	case strings.Contains(lower, "auth") || strings.Contains(lower, "unauthorized") || strings.Contains(lower, "api_key") || strings.Contains(lower, "permission"):
		cat = model.ErrorAuth
		replay = false
	case strings.Contains(lower, "not_found") || strings.Contains(lower, "model_not_found") || strings.Contains(lower, "does not exist"):
		cat = model.ErrorModelUnavailable
		replay = false
	case strings.Contains(lower, "server_error") || strings.Contains(lower, "internal"):
		cat = model.ErrorConnection
		replay = !emittedVisible
	}
	e := &model.Error{Category: cat, Replayable: replay, Attempts: 1}
	if emittedVisible {
		p := partial
		e.Partial = &p
		e.Replayable = false
	}
	if usage.Input != nil || usage.Output != nil || usage.CacheRead != nil {
		u := usage
		e.Usage = &u
	}
	return e
}

func responsesErrorFromEnvelope(env *responsesEnvelope, emittedVisible bool, partial message.Message, usage model.Usage) *model.Error {
	if env != nil && env.Response != nil && (env.Response.Error != nil || env.Response.Status == "failed") {
		return responsesErrorFromResponse(env.Response, emittedVisible, partial, usage)
	}
	errType, code, msg := "", "", ""
	if env != nil {
		errType = env.Type
		msg = env.Message
		if env.Code != nil {
			code = fmt.Sprint(env.Code)
		}
		if env.Error != nil {
			errType = env.Error.Type
			if env.Error.Code != nil {
				code = fmt.Sprint(env.Error.Code)
			}
			msg = env.Error.Message
		}
	}
	if errType == "" {
		errType = "error"
	}
	return responsesModelError(errType, code, msg, emittedVisible, partial, usage)
}

func responsesErrorFromResponse(resp *responsesResponse, emittedVisible bool, partial message.Message, usage model.Usage) *model.Error {
	errType, code, msg := "", "", ""
	if resp != nil {
		if resp.Error != nil {
			errType = resp.Error.Type
			if resp.Error.Code != nil {
				code = fmt.Sprint(resp.Error.Code)
			}
			msg = resp.Error.Message
		}
		if resp.Status == "failed" && errType == "" {
			errType = "failed"
		}
		if resp.Usage != nil {
			resp.Usage.apply(&usage)
		}
	}
	return responsesModelError(errType, code, msg, emittedVisible, partial, usage)
}

func responsesHTTPError(status int, header http.Header, body []byte) *model.Error {
	var env struct {
		Error *responsesErrorJSON `json:"error"`
	}
	lower := strings.ToLower(string(body))
	if json.Unmarshal(body, &env) == nil && env.Error != nil {
		code := ""
		if env.Error.Code != nil {
			code = fmt.Sprint(env.Error.Code)
		}
		lower = strings.ToLower(strings.Join([]string{env.Error.Type, code, env.Error.Message}, " "))
	}
	e := httpStatusError(status, header, []byte(lower), false, nil)
	if strings.Contains(lower, "insufficient_quota") || strings.Contains(lower, "quota") {
		e.Category = model.ErrorQuota
		e.Replayable = false
	}
	return e
}

func finalizeResponses(resp *responsesResponse, state *responsesStreamState, scope message.Scope, notes []string, emittedVisible bool) (model.Final, error) {
	if resp != nil && (resp.Error != nil || resp.Status == "failed") {
		var usage model.Usage
		partial := message.Message{Role: "assistant"}
		if state != nil {
			partial = state.partial(scope)
		}
		return model.Final{}, responsesErrorFromResponse(resp, emittedVisible, partial, usage)
	}
	var parts []message.Part
	if resp != nil && len(resp.Output) > 0 {
		for _, raw := range resp.Output {
			parts = append(parts, responsesItemParts(raw, scope)...)
		}
	} else if state != nil {
		parts = state.parts(scope)
	}
	var usage model.Usage
	if resp != nil && resp.Usage != nil {
		resp.Usage.apply(&usage)
	}
	stop := model.StopEnd
	if resp != nil && resp.IncompleteDetails != nil {
		if resp.IncompleteDetails.Reason == "max_output_tokens" {
			stop = model.StopLength
		} else {
			stop = model.StopError
		}
	}
	if stop == model.StopEnd {
		for _, p := range parts {
			if _, ok := p.(message.Call); ok {
				stop = model.StopToolCalls
				break
			}
		}
	}
	return model.Final{
		Assistant: message.Message{Role: "assistant", Parts: parts},
		Stop:      stop,
		Usage:     usage,
		Attempts:  1,
		Notes:     notes,
	}, nil
}

func parseResponsesJSON(raw []byte, scope message.Scope, notes []string, emit func(model.Delta) error) (model.Final, error) {
	var resp responsesResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return model.Final{}, &model.Error{Category: model.ErrorProtocol, Replayable: false, Attempts: 1}
	}
	final, err := finalizeResponses(&resp, nil, scope, notes, false)
	if err != nil {
		return model.Final{}, err
	}
	if emit != nil {
		for _, p := range final.Assistant.Parts {
			if text, ok := p.(message.Text); ok {
				if err := emit(model.Delta{Block: 0, Kind: "text", Fragment: string(text)}); err != nil {
					return model.Final{}, err
				}
			}
		}
	}
	return final, nil
}

func (p *wireProvider) readResponsesSSE(ctx context.Context, body io.Reader, scope message.Scope, notes []string, emit func(model.Delta) error) (model.Final, error) {
	reader := bufio.NewReaderSize(body, 64*1024)
	state := newResponsesStreamState()
	var usage model.Usage
	emittedVisible := false
	sawData := false
	abortIO := func(err error) (model.Final, error) {
		if ctx.Err() != nil {
			return model.Final{}, ctx.Err()
		}
		var me *model.Error
		if asModelError(err, &me) {
			return model.Final{}, err
		}
		e := &model.Error{Category: model.ErrorConnection, Replayable: !emittedVisible, Attempts: 1}
		if emittedVisible {
			pm := state.partial(scope)
			e.Partial = &pm
			e.Replayable = false
		}
		return model.Final{}, e
	}
	for {
		ev, rerr := nextSSE(reader)
		data := strings.TrimSpace(ev.data)
		if data != "" {
			sawData = true
			if data == "[DONE]" {
				return finalizeResponses(nil, state, scope, notes, emittedVisible)
			}
			var env responsesEnvelope
			if err := json.Unmarshal([]byte(data), &env); err != nil {
				e := &model.Error{Category: model.ErrorProtocol, Replayable: !emittedVisible, Attempts: 1}
				if emittedVisible {
					pm := state.partial(scope)
					e.Partial = &pm
					e.Replayable = false
				}
				return model.Final{}, e
			}
			typ := env.Type
			if typ == "" {
				typ = ev.name
			}
			switch typ {
			case "response.output_item.added":
				acc := state.forEvent(&env)
				state.applyItem(acc, env.Item, false)
			case "response.output_item.done":
				acc := state.forEvent(&env)
				state.applyItem(acc, env.Item, true)
			case "response.output_text.delta":
				if env.Delta != "" {
					acc := state.forEvent(&env)
					if acc.typ == "" {
						acc.typ = "message"
					}
					acc.text.WriteString(env.Delta)
					emittedVisible = true
					if emit != nil {
						if err := emit(model.Delta{Block: acc.index, Kind: "text", Fragment: env.Delta}); err != nil {
							return model.Final{}, err
						}
					}
				}
			case "response.output_text.done":
				if env.Text != "" {
					acc := state.forEvent(&env)
					if acc.typ == "" {
						acc.typ = "message"
					}
					acc.text.Reset()
					acc.text.WriteString(env.Text)
				}
			case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
				if env.Delta != "" {
					acc := state.forEvent(&env)
					if acc.typ == "" {
						acc.typ = "reasoning"
					}
					if emit != nil {
						if err := emit(model.Delta{Block: acc.index, Kind: "reasoning", Fragment: env.Delta}); err != nil {
							return model.Final{}, err
						}
					}
				}
			case "response.function_call_arguments.delta":
				if env.Delta != "" {
					acc := state.forEvent(&env)
					if acc.typ == "" {
						acc.typ = "function_call"
					}
					acc.args.WriteString(env.Delta)
					emittedVisible = true
				}
			case "response.function_call_arguments.done":
				if env.Arguments != "" {
					acc := state.forEvent(&env)
					if acc.typ == "" {
						acc.typ = "function_call"
					}
					acc.args.Reset()
					acc.args.WriteString(env.Arguments)
				}
			case "response.completed", "response.incomplete":
				resp := env.Response
				if resp != nil && resp.Usage != nil {
					resp.Usage.apply(&usage)
				}
				return finalizeResponses(resp, state, scope, notes, emittedVisible)
			case "response.failed":
				return model.Final{}, responsesErrorFromEnvelope(&env, emittedVisible, state.partial(scope), usage)
			case "error":
				return model.Final{}, responsesErrorFromEnvelope(&env, emittedVisible, state.partial(scope), usage)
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
			return finalizeResponses(nil, state, scope, notes, emittedVisible)
		}
	}
}

func (p *wireProvider) generateOpenAIResponses(ctx context.Context, target model.TargetDescriptor, cred model.Credential, req model.Request, emit func(model.Delta) error) (model.Final, error) {
	scope := scopeForTarget(target)
	input, err := responsesInput(ctx, req, scope)
	if err != nil {
		return model.Final{}, err
	}
	body := map[string]any{
		"model":             req.Model,
		"max_output_tokens": req.MaxOutput,
		"stream":            true,
		"store":             false,
		"input":             input,
	}
	if len(req.System) > 0 {
		if sys := strings.Join(req.System, "\n\n"); strings.TrimSpace(sys) != "" {
			body["instructions"] = sys
		}
	}
	if tools := responsesTools(req.Tools); tools != nil {
		body["tools"] = tools
	}
	if tc := responsesToolChoice(req.ToolChoice); tc != nil {
		body["tool_choice"] = tc
	}
	var notes []string
	if enabled, level, _, note := mapThinking(req.Thinking.Level, req.Thinking.BudgetTokens, req.MaxOutput); enabled {
		body["reasoning"] = map[string]any{"effort": level}
		body["include"] = []string{"reasoning.encrypted_content"}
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
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, openAIResponsesURL(target.Endpoint), bytes.NewReader(payload))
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
		return model.Final{}, &model.Error{Category: model.ErrorConnection, Replayable: true, Attempts: 1}
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		b := readErrorBody(resp)
		return model.Final{}, responsesHTTPError(resp.StatusCode, resp.Header, b)
	}
	ctype := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(ctype, "application/json") {
		raw, rerr := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
		if rerr != nil {
			if ctx.Err() != nil {
				return model.Final{}, ctx.Err()
			}
			return model.Final{}, &model.Error{Category: model.ErrorConnection, Replayable: true, Attempts: 1}
		}
		return parseResponsesJSON(raw, scope, notes, emit)
	}
	return p.readResponsesSSE(ctx, resp.Body, scope, notes, emit)
}
