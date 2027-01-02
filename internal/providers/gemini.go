package providers

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
)

const geminiThoughtKind = "gemini_thought_signature"

// geminiURL joins a Gemini API base endpoint with a model action. An endpoint
// ending in /models is kept as-is; otherwise /models is appended. Streaming
// uses the SSE variant of streamGenerateContent.
func geminiURL(endpoint, modelID string, stream bool) string {
	ep := strings.TrimRight(strings.TrimSpace(endpoint), "/")
	base := ep
	if !strings.HasSuffix(base, "/models") {
		base += "/models"
	}
	action := ":generateContent"
	if stream {
		action = ":streamGenerateContent"
	}
	out := base + "/" + url.PathEscape(modelID) + action
	if stream {
		out += "?alt=sse"
	}
	return out
}

func applyGeminiAuthHeader(h http.Header, cred model.Credential) {
	if cred.Kind == "header" && cred.Name != "" {
		h.Set(cred.Name, cred.Value)
		return
	}
	if cred.Value == "" {
		return
	}
	if cred.Kind == "bearer" {
		h.Set("Authorization", "Bearer "+cred.Value)
		return
	}
	h.Set("x-goog-api-key", cred.Value)
}

func canonicalGeminiArgs(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "{}"
	}
	var obj map[string]any
	if json.Unmarshal([]byte(raw), &obj) != nil || obj == nil {
		return "{}"
	}
	b, err := json.Marshal(obj)
	if err != nil {
		return "{}"
	}
	return string(b)
}

type geminiOpaquePart struct {
	raw      json.RawMessage
	text     string
	thought  bool
	funcName string
	funcArgs string
}

func parseGeminiOpaque(data []byte) (geminiOpaquePart, bool) {
	var obj map[string]any
	if len(data) == 0 || json.Unmarshal(data, &obj) != nil || obj == nil {
		return geminiOpaquePart{}, false
	}
	p := geminiOpaquePart{raw: append(json.RawMessage(nil), data...)}
	if t, ok := obj["text"].(string); ok {
		p.text = t
	}
	if thought, ok := obj["thought"].(bool); ok {
		p.thought = thought
	}
	if fc, ok := obj["functionCall"].(map[string]any); ok {
		if name, ok := fc["name"].(string); ok {
			p.funcName = name
		}
		if args, ok := fc["args"]; ok {
			if b, err := json.Marshal(args); err == nil {
				p.funcArgs = canonicalGeminiArgs(string(b))
			}
		}
	}
	return p, true
}

// geminiAssistantParts re-encodes an assistant message. Matching Opaque parts
// carry Gemini thought signatures and are replayed as their original JSON
// parts; generated Text/Call parts duplicate those raw parts only when the
// signature was stripped (e.g. cross-target history).
func geminiAssistantParts(m message.Message, scope message.Scope) []any {
	opaques := make([]geminiOpaquePart, 0)
	parts := make([]any, 0, len(m.Parts))
	for _, part := range m.Parts {
		o, ok := part.(message.Opaque)
		if !ok || o.Scope != scope || o.Kind != geminiThoughtKind {
			continue
		}
		parsed, valid := parseGeminiOpaque(o.Data)
		if !valid {
			continue
		}
		opaques = append(opaques, parsed)
		parts = append(parts, parsed.raw)
	}
	var opaqueVisible strings.Builder
	for _, o := range opaques {
		if !o.thought {
			opaqueVisible.WriteString(o.text)
		}
	}
	used := make([]bool, len(opaques))
	var text strings.Builder
	var calls []any
	for _, part := range m.Parts {
		switch v := part.(type) {
		case message.Text:
			text.WriteString(string(v))
		case message.Call:
			args := canonicalGeminiArgs(v.Arguments)
			matched := false
			for i, o := range opaques {
				if used[i] || o.funcName == "" || o.funcName != v.Name {
					continue
				}
				if o.funcArgs == args {
					used[i] = true
					matched = true
					break
				}
			}
			if matched {
				continue
			}
			calls = append(calls, map[string]any{
				"functionCall": map[string]any{
					"name": v.Name,
					"args": json.RawMessage(args),
				},
			})
		}
	}
	if text.Len() > 0 && text.String() != opaqueVisible.String() {
		parts = append(parts, map[string]any{"text": text.String()})
	}
	parts = append(parts, calls...)
	return parts
}

func geminiContents(ctx context.Context, req model.Request, scope message.Scope) ([]map[string]any, error) {
	callNames := map[message.CallID]string{}
	for _, m := range req.History {
		if m.Role != "assistant" {
			continue
		}
		for _, p := range m.Parts {
			if c, ok := p.(message.Call); ok {
				callNames[c.ID] = c.Name
			}
		}
	}
	out := make([]map[string]any, 0, len(req.History))
	for i := 0; i < len(req.History); i++ {
		m := req.History[i]
		switch m.Role {
		case "user":
			parts := make([]any, 0, len(m.Parts))
			for _, p := range m.Parts {
				switch v := p.(type) {
				case message.Text:
					parts = append(parts, map[string]any{"text": string(v)})
				case message.Attachment:
					mt, b64, err := loadImageBase64(ctx, req, v.Ref)
					if err != nil {
						return nil, err
					}
					parts = append(parts, map[string]any{
						"inlineData": map[string]any{"mimeType": mt, "data": b64},
					})
				}
			}
			if len(parts) == 0 {
				parts = append(parts, map[string]any{"text": ""})
			}
			out = append(out, map[string]any{"role": "user", "parts": parts})
		case "assistant":
			parts := geminiAssistantParts(m, scope)
			if len(parts) > 0 {
				out = append(out, map[string]any{"role": "model", "parts": parts})
			}
		case "tool":
			var respParts []any
			var notes []string
			var images []any
			var markers []string
			for ; i < len(req.History) && req.History[i].Role == "tool"; i++ {
				for _, p := range req.History[i].Parts {
					switch v := p.(type) {
					case message.Result:
						name := callNames[v.For]
						if name == "" {
							name = string(v.For)
						}
						if name == "" {
							name = "unknown"
						}
						respParts = append(respParts, map[string]any{
							"functionResponse": map[string]any{
								"name":     name,
								"response": map[string]any{"result": v.Text},
							},
						})
						if len(v.Images) > 0 {
							markers = append(markers, fmt.Sprintf("[工具图像输入] 工具 %s 返回的图片：", v.For))
							for _, img := range v.Images {
								mt, b64, err := loadImageBase64(ctx, req, img.Ref)
								if err != nil {
									return nil, err
								}
								images = append(images, map[string]any{
									"inlineData": map[string]any{"mimeType": mt, "data": b64},
								})
							}
						}
					case message.Text:
						if s := string(v); s != "" {
							notes = append(notes, s)
						}
					}
				}
			}
			i--
			if len(respParts) > 0 {
				out = append(out, map[string]any{"role": "user", "parts": respParts})
			}
			if len(notes) > 0 {
				parts := make([]any, 0, len(notes))
				for _, s := range notes {
					parts = append(parts, map[string]any{"text": s})
				}
				out = append(out, map[string]any{"role": "user", "parts": parts})
			}
			if len(images) > 0 {
				parts := make([]any, 0, len(images)+1)
				parts = append(parts, map[string]any{"text": strings.Join(markers, "\n")})
				parts = append(parts, images...)
				out = append(out, map[string]any{"role": "user", "parts": parts})
			}
		}
	}
	return out, nil
}

func geminiTools(tools []model.ToolSpec) []map[string]any {
	if len(tools) == 0 {
		return nil
	}
	decls := make([]map[string]any, 0, len(tools))
	for _, t := range tools {
		schema := strings.TrimSpace(t.Schema)
		if schema == "" || !json.Valid([]byte(schema)) {
			schema = `{"type":"object"}`
		}
		decl := map[string]any{
			"name":       t.Name,
			"parameters": json.RawMessage(schema),
		}
		if t.Description != "" {
			decl["description"] = t.Description
		}
		decls = append(decls, decl)
	}
	return []map[string]any{{"functionDeclarations": decls}}
}

func geminiToolChoice(tc model.ToolChoice) map[string]any {
	var mode string
	names := []string(nil)
	switch tc.Mode {
	case "auto":
		mode = "AUTO"
	case "none":
		mode = "NONE"
	case "required":
		mode = "ANY"
	case "named":
		mode = "ANY"
		if tc.Name != "" {
			names = []string{tc.Name}
		}
	default:
		return nil
	}
	cfg := map[string]any{"mode": mode}
	if len(names) > 0 {
		cfg["allowedFunctionNames"] = names
	}
	return map[string]any{"functionCallingConfig": cfg}
}

type geminiUsageJSON struct {
	PromptTokenCount        *int64 `json:"promptTokenCount"`
	CandidatesTokenCount    *int64 `json:"candidatesTokenCount"`
	CachedContentTokenCount *int64 `json:"cachedContentTokenCount"`
	ThoughtsTokenCount      *int64 `json:"thoughtsTokenCount"`
}

func (u *geminiUsageJSON) apply(out *model.Usage) {
	if u == nil {
		return
	}
	if u.PromptTokenCount != nil {
		v := *u.PromptTokenCount
		out.Input = &v
	}
	if u.CandidatesTokenCount != nil || u.ThoughtsTokenCount != nil {
		var total int64
		if u.CandidatesTokenCount != nil {
			total += *u.CandidatesTokenCount
		}
		if u.ThoughtsTokenCount != nil {
			total += *u.ThoughtsTokenCount
		}
		out.Output = &total
	}
	if u.CachedContentTokenCount != nil {
		v := *u.CachedContentTokenCount
		out.CacheRead = &v
	}
}

type geminiErrorJSON struct {
	Code    any    `json:"code"`
	Message string `json:"message"`
	Status  string `json:"status"`
}

func geminiErrorFields(errObj *geminiErrorJSON) (status, code, message string) {
	if errObj == nil {
		return "", "", ""
	}
	status = errObj.Status
	message = errObj.Message
	if errObj.Code != nil {
		code = fmt.Sprint(errObj.Code)
	}
	return status, code, message
}

type geminiPartJSON struct {
	Text             string `json:"text"`
	Thought          bool   `json:"thought"`
	ThoughtSignature string `json:"thoughtSignature"`
	FunctionCall     *struct {
		Name string          `json:"name"`
		Args json.RawMessage `json:"args"`
	} `json:"functionCall"`
}

type geminiCandidateJSON struct {
	Index   int `json:"index"`
	Content struct {
		Role  string            `json:"role"`
		Parts []json.RawMessage `json:"parts"`
	} `json:"content"`
	FinishReason string `json:"finishReason"`
}

type geminiResponseJSON struct {
	Candidates     []geminiCandidateJSON `json:"candidates"`
	UsageMetadata  *geminiUsageJSON      `json:"usageMetadata"`
	PromptFeedback *struct {
		BlockReason string `json:"blockReason"`
	} `json:"promptFeedback"`
	Error *geminiErrorJSON `json:"error"`
}

type geminiAccumulator struct {
	scope          message.Scope
	opaques        []message.Part
	text           strings.Builder
	calls          []message.Part
	callSeq        int
	finish         string
	usage          model.Usage
	emittedVisible bool
}

func (a *geminiAccumulator) ingest(resp *geminiResponseJSON, emit func(model.Delta) error) error {
	if resp == nil {
		return nil
	}
	if resp.UsageMetadata != nil {
		resp.UsageMetadata.apply(&a.usage)
	}
	if resp.PromptFeedback != nil && resp.PromptFeedback.BlockReason != "" && a.finish == "" {
		a.finish = "SAFETY"
	}
	if len(resp.Candidates) == 0 {
		return nil
	}
	idx := 0
	for i := range resp.Candidates {
		if resp.Candidates[i].Index == 0 {
			idx = i
			break
		}
	}
	c := &resp.Candidates[idx]
	if c.FinishReason != "" {
		a.finish = c.FinishReason
	}
	for _, raw := range c.Content.Parts {
		var p geminiPartJSON
		if json.Unmarshal(raw, &p) != nil {
			continue
		}
		if p.ThoughtSignature != "" {
			a.opaques = append(a.opaques, message.Opaque{
				Scope: a.scope,
				Kind:  geminiThoughtKind,
				Data:  append([]byte(nil), raw...),
			})
		}
		if p.FunctionCall != nil {
			args := canonicalGeminiArgs(string(p.FunctionCall.Args))
			a.callSeq++
			a.calls = append(a.calls, message.Call{
				ID:        message.CallID(fmt.Sprintf("gemini_call_%d", a.callSeq)),
				Name:      p.FunctionCall.Name,
				Arguments: args,
			})
			a.emittedVisible = true
		}
		if p.Text != "" {
			if p.Thought {
				if emit != nil {
					if err := emit(model.Delta{Block: 0, Kind: "reasoning", Fragment: p.Text}); err != nil {
						return err
					}
				}
			} else {
				a.text.WriteString(p.Text)
				if emit != nil {
					if err := emit(model.Delta{Block: 0, Kind: "text", Fragment: p.Text}); err != nil {
						return err
					}
				}
				a.emittedVisible = true
			}
		}
	}
	return nil
}

func (a *geminiAccumulator) parts() []message.Part {
	parts := make([]message.Part, 0, len(a.opaques)+1+len(a.calls))
	parts = append(parts, a.opaques...)
	if a.text.Len() > 0 {
		parts = append(parts, message.Text(a.text.String()))
	}
	parts = append(parts, a.calls...)
	return parts
}

func (a *geminiAccumulator) partial() message.Message {
	return message.Message{Role: "assistant", Parts: a.parts()}
}

func mapGeminiFinish(reason string) model.StopReason {
	switch strings.ToUpper(strings.TrimSpace(reason)) {
	case "STOP":
		return model.StopEnd
	case "MAX_TOKENS":
		return model.StopLength
	case "SAFETY", "RECITATION", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII",
		"LANGUAGE", "MALFORMED_FUNCTION_CALL", "UNEXPECTED_TOOL_CALL", "TOO_MANY_TOOL_CALLS", "OTHER":
		return model.StopError
	}
	return model.StopEnd
}

func finalizeGemini(a *geminiAccumulator, notes []string) model.Final {
	stop := mapGeminiFinish(a.finish)
	if stop == model.StopEnd && len(a.calls) > 0 {
		stop = model.StopToolCalls
	}
	return model.Final{
		Assistant: message.Message{Role: "assistant", Parts: a.parts()},
		Stop:      stop,
		Usage:     a.usage,
		Attempts:  1,
		Notes:     notes,
	}
}

func geminiStreamError(errObj *geminiErrorJSON, emittedVisible bool, partial message.Message, usage model.Usage) *model.Error {
	status, code, message := geminiErrorFields(errObj)
	return modelErrorFromText(status, code, message, emittedVisible, partial, usage)
}

func geminiHTTPError(status int, header http.Header, body []byte) *model.Error {
	var env struct {
		Error *geminiErrorJSON `json:"error"`
	}
	lower := strings.ToLower(string(body))
	if json.Unmarshal(body, &env) == nil && env.Error != nil {
		st, code, msg := geminiErrorFields(env.Error)
		lower = strings.ToLower(strings.Join([]string{st, code, msg}, " "))
	}
	e := httpStatusError(status, header, []byte(lower), false, nil)
	switch {
	case strings.Contains(lower, "api key") || strings.Contains(lower, "api_key") || strings.Contains(lower, "permission_denied") || strings.Contains(lower, "unauthorized"):
		e.Category = model.ErrorAuth
		e.Replayable = false
	case (status == http.StatusForbidden || status == http.StatusPaymentRequired) && (strings.Contains(lower, "quota") || strings.Contains(lower, "billing")):
		e.Category = model.ErrorQuota
		e.Replayable = false
	}
	return e
}

func parseGeminiJSON(raw []byte, scope message.Scope, notes []string, emit func(model.Delta) error) (model.Final, error) {
	var resp geminiResponseJSON
	if err := json.Unmarshal(raw, &resp); err != nil {
		return model.Final{}, &model.Error{Category: model.ErrorProtocol, Replayable: false, Attempts: 1}
	}
	acc := &geminiAccumulator{scope: scope}
	if resp.Error != nil {
		return model.Final{}, geminiStreamError(resp.Error, false, message.Message{Role: "assistant"}, model.Usage{})
	}
	if err := acc.ingest(&resp, emit); err != nil {
		return model.Final{}, err
	}
	return finalizeGemini(acc, notes), nil
}

func (p *wireProvider) geminiAbortIO(ctx context.Context, acc *geminiAccumulator, err error) (model.Final, error) {
	if ctx.Err() != nil {
		return model.Final{}, ctx.Err()
	}
	var me *model.Error
	if asModelError(err, &me) {
		return model.Final{}, err
	}
	e := &model.Error{Category: model.ErrorConnection, Replayable: !acc.emittedVisible, Attempts: 1, Cause: err}
	if acc.emittedVisible {
		pm := acc.partial()
		e.Partial = &pm
		e.Replayable = false
	}
	return model.Final{}, e
}

func (p *wireProvider) readGeminiSSE(ctx context.Context, body io.Reader, scope message.Scope, notes []string, emit func(model.Delta) error) (model.Final, error) {
	reader := bufio.NewReaderSize(body, 64*1024)
	acc := &geminiAccumulator{scope: scope}
	sawData := false
	for {
		ev, rerr := nextSSE(reader)
		data := strings.TrimSpace(ev.data)
		if data != "" {
			sawData = true
			if data == "[DONE]" {
				return finalizeGemini(acc, notes), nil
			}
			var chunk geminiResponseJSON
			if err := json.Unmarshal([]byte(data), &chunk); err != nil {
				e := &model.Error{Category: model.ErrorProtocol, Replayable: !acc.emittedVisible, Attempts: 1}
				if acc.emittedVisible {
					pm := acc.partial()
					e.Partial = &pm
					e.Replayable = false
				}
				return model.Final{}, e
			}
			if chunk.Error != nil {
				return model.Final{}, geminiStreamError(chunk.Error, acc.emittedVisible, acc.partial(), acc.usage)
			}
			if err := acc.ingest(&chunk, emit); err != nil {
				return model.Final{}, err
			}
		}
		if rerr != nil {
			if rerr != io.EOF {
				return p.geminiAbortIO(ctx, acc, rerr)
			}
			if ctx.Err() != nil {
				return model.Final{}, ctx.Err()
			}
			if !sawData {
				return model.Final{}, &model.Error{Category: model.ErrorProtocol, Replayable: true, Attempts: 1}
			}
			return finalizeGemini(acc, notes), nil
		}
	}
}

func (p *wireProvider) generateGemini(ctx context.Context, target model.TargetDescriptor, cred model.Credential, req model.Request, emit func(model.Delta) error) (model.Final, error) {
	scope := scopeForTarget(target)
	contents, err := geminiContents(ctx, req, scope)
	if err != nil {
		return model.Final{}, err
	}
	genCfg := map[string]any{"maxOutputTokens": req.MaxOutput}
	var notes []string
	if enabled, level, budget, note := mapThinking(req.Thinking.Level, req.Thinking.BudgetTokens, req.MaxOutput); enabled {
		genCfg["thinkingConfig"] = map[string]any{
			"thinkingBudget":  budget,
			"includeThoughts": true,
		}
		if note != "" {
			notes = append(notes, note)
		} else if level != req.Thinking.Level && req.Thinking.Level != "" {
			notes = append(notes, "thinking level normalized to "+level)
		}
	}
	body := map[string]any{
		"contents":         contents,
		"generationConfig": genCfg,
	}
	if len(req.System) > 0 {
		if sys := strings.Join(req.System, "\n\n"); strings.TrimSpace(sys) != "" {
			body["systemInstruction"] = map[string]any{
				"parts": []any{map[string]any{"text": sys}},
			}
		}
	}
	if tools := geminiTools(req.Tools); tools != nil {
		body["tools"] = tools
	}
	if tc := geminiToolChoice(req.ToolChoice); tc != nil {
		body["toolConfig"] = tc
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return model.Final{}, unsupportedErr()
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, geminiURL(target.Endpoint, req.Model, true), bytes.NewReader(payload))
	if err != nil {
		return model.Final{}, unsupportedErr()
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	applyGeminiAuthHeader(httpReq.Header, cred)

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
		return model.Final{}, geminiHTTPError(resp.StatusCode, resp.Header, b)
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
		return parseGeminiJSON(raw, scope, notes, emit)
	}
	return p.readGeminiSSE(ctx, resp.Body, scope, notes, emit)
}
