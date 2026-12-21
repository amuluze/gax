package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/amu/gax/internal/agent"
)

// OpenAIResponses 是 openai-responses API 格式（axiom OpenAIResponsesTransport
// 的 Go 移植，契约对拍见 responses_test.go）：
//
// 请求：store=false、instructions=system、input=逐条映射（user→input_text；
// assistant 文本→output_text；工具调用→function_call；工具结果→function_call_output）、
// tools→function schema（strict:false）、reasoning 档位。
// 事件：response.created→start；output_item.added 建 slot（reasoning/message/
// function_call）；*_text.delta 流式；*.done 尾部对账（remaining delta 补差）；
// response.completed/incomplete → usage + stop（incomplete→length，有调用→tool_use）。
// 流在终态前中断 → 可重试网络错误。
type OpenAIResponses struct {
	Options Options
}

func (p *OpenAIResponses) apiKey() string  { return p.Options.APIKey }
func (p *OpenAIResponses) baseURL() string { return p.Options.BaseURL }
func (p *OpenAIResponses) client() *http.Client {
	if p.Options.HTTPClient != nil {
		return p.Options.HTTPClient
	}
	return http.DefaultClient
}

// responsesSlot 是一个 output_index 的流式槽位。
type responsesSlot struct {
	kind       string // "thinking" | "text" | "tool"
	contentIdx int
	toolIndex  int
	callID     string
	itemID     string
	name       string
	content    string
	arguments  string
	needsSep   bool
	ended      bool
}

type responsesState struct {
	slots      map[int]*responsesSlot
	nextIdx    int
	nextTool   int
	started    bool
	hasTool    bool
	terminal   bool
	usage      *agent.TokenUsage
	stop       agent.StopReason
	runID      string
	finalText  map[int]string // output_text.done 的权威文本（对账用）
	finalArgs  map[int]string
	finalThink map[int]string
}

func (s *responsesState) slot(outputIndex int, item map[string]any, runID string) []agent.StreamEvent {
	if _, ok := s.slots[outputIndex]; ok {
		return nil
	}
	typ, _ := item["type"].(string)
	switch typ {
	case "reasoning":
		s.slots[outputIndex] = &responsesSlot{kind: "thinking", contentIdx: s.nextIdx}
		s.nextIdx++
		return []agent.StreamEvent{{Type: agent.EvThinkingStart, ContentIndex: s.slots[outputIndex].contentIdx}}
	case "message":
		s.slots[outputIndex] = &responsesSlot{kind: "text", contentIdx: s.nextIdx}
		s.nextIdx++
		return nil
	case "function_call":
		toolIndex := s.nextTool
		s.nextTool++
		callID, _ := item["call_id"].(string)
		if callID == "" {
			callID = fmt.Sprintf("%s-call-%d", runID, toolIndex)
		}
		itemID, _ := item["id"].(string)
		name, _ := item["name"].(string)
		args, _ := item["arguments"].(string)
		s.slots[outputIndex] = &responsesSlot{
			kind: "tool", contentIdx: s.nextIdx, toolIndex: toolIndex,
			callID: callID, itemID: itemID, name: name, arguments: args,
		}
		s.nextIdx++
		s.hasTool = true
		id := callID
		if itemID != "" {
			id = callID + "|" + itemID
		}
		events := []agent.StreamEvent{{
			Type: agent.EvToolCallStart, Index: toolIndex, ContentIndex: s.slots[outputIndex].contentIdx,
			ToolID: id, ToolName: name,
		}}
		if args != "" {
			events = append(events, agent.StreamEvent{Type: agent.EvToolCallDelta, Index: toolIndex, ArgumentsDelta: args})
		}
		return events
	}
	return nil
}

// remainingDelta 对齐 axiom remainingDelta：final 必须以 accumulated 为前缀，
// 返回补差；无法对账返回 ok=false（放弃补差，以 final 为准）。
func remainingDelta(accumulated, final string) (string, bool) {
	if strings.HasPrefix(final, accumulated) {
		return final[len(accumulated):], true
	}
	return "", false
}

// onPacket 处理单个 SSE 包，返回事件。
func (s *responsesState) onPacket(packet map[string]any) []agent.StreamEvent {
	typ, _ := packet["type"].(string)
	switch typ {
	case "response.created":
		if !s.started {
			s.started = true
			ev := agent.StreamEvent{Type: agent.EvStart}
			if resp, ok := packet["response"].(map[string]any); ok {
				ev.ResponseID, _ = resp["id"].(string)
				ev.ResponseModel, _ = resp["model"].(string)
			}
			return []agent.StreamEvent{ev}
		}
		return nil
	case "error", "response.failed":
		msg := "OpenAI Responses 请求失败"
		if e, ok := packet["error"].(map[string]any); ok {
			if m, ok := e["message"].(string); ok && m != "" {
				msg = m
			}
		}
		return []agent.StreamEvent{{Type: agent.EvError, Message: msg}}
	case "response.output_item.added":
		item, _ := packet["item"].(map[string]any)
		idx := packetIndex(packet)
		return s.slot(idx, item, s.runID)
	case "response.output_text.delta", "response.refusal.delta":
		if _, ok := s.slots[idxOf(packet)]; !ok {
			for _, e := range s.slot(idxOf(packet), map[string]any{"type": "message"}, s.runID) {
				_ = e
			}
		}
		slot := s.slots[idxOf(packet)]
		if slot != nil && slot.kind == "text" {
			delta, _ := packet["delta"].(string)
			slot.content += delta
			return []agent.StreamEvent{{Type: agent.EvTextDelta, ContentIndex: slot.contentIdx, Delta: delta}}
		}
		return nil
	case "response.reasoning_summary_text.delta":
		idx := idxOf(packet)
		if _, ok := s.slots[idx]; !ok {
			for _, e := range s.slot(idx, map[string]any{"type": "reasoning"}, s.runID) {
				_ = e
			}
		}
		slot := s.slots[idx]
		if slot != nil && slot.kind == "thinking" {
			delta, _ := packet["delta"].(string)
			if slot.needsSep {
				slot.content += "\n\n"
				slot.needsSep = false
				return []agent.StreamEvent{{Type: agent.EvThinkingDelta, ContentIndex: slot.contentIdx, Delta: "\n\n" + delta}}
			}
			slot.content += delta
			return []agent.StreamEvent{{Type: agent.EvThinkingDelta, ContentIndex: slot.contentIdx, Delta: delta}}
		}
		return nil
	case "response.reasoning_summary_part.done":
		if slot := s.slots[idxOf(packet)]; slot != nil && slot.kind == "thinking" && slot.content != "" {
			slot.needsSep = true
		}
		return nil
	case "response.output_text.done", "response.refusal.done":
		slot := s.slots[idxOf(packet)]
		if slot != nil && slot.kind == "text" {
			final, _ := packet["text"].(string)
			if typ == "response.refusal.done" {
				final, _ = packet["refusal"].(string)
			}
			s.finalText[idxOf(packet)] = final
		}
		return nil
	case "response.reasoning_summary_text.done":
		idx := idxOf(packet)
		if slot := s.slots[idx]; slot != nil && slot.kind == "thinking" {
			final, _ := packet["text"].(string)
			if strings.HasPrefix(final, slot.content) {
				if d := final[len(slot.content):]; d != "" {
					slot.content = final
					return []agent.StreamEvent{{Type: agent.EvThinkingDelta, ContentIndex: slot.contentIdx, Delta: d}}
				}
			}
			slot.content = final
			slot.needsSep = false
		}
		return nil
	case "response.function_call_arguments.delta":
		if slot := s.slots[idxOf(packet)]; slot != nil && slot.kind == "tool" {
			delta, _ := packet["delta"].(string)
			slot.arguments += delta
			return []agent.StreamEvent{{Type: agent.EvToolCallDelta, Index: slot.toolIndex, ArgumentsDelta: delta}}
		}
		return nil
	case "response.function_call_arguments.done":
		idx := idxOf(packet)
		if slot := s.slots[idx]; slot != nil && slot.kind == "tool" {
			final, _ := packet["arguments"].(string)
			s.finalArgs[idx] = final
		}
		return nil
	case "response.output_item.done":
		idx := idxOf(packet)
		item, _ := packet["item"].(map[string]any)
		for _, e := range s.slot(idx, item, s.runID) {
			_ = e
		}
		slot := s.slots[idx]
		if slot == nil {
			return nil
		}
		switch slot.kind {
		case "thinking":
			if !slot.ended {
				final := reasoningTextOf(item)
				content := slot.content
				if final != "" {
					content = final
				}
				sig, _ := json.Marshal(item)
				events := []agent.StreamEvent{}
				if delta := diffDelta(slot.content, content); delta != "" {
					events = append(events, agent.StreamEvent{Type: agent.EvThinkingDelta, ContentIndex: slot.contentIdx, Delta: delta})
				}
				events = append(events,
					agent.StreamEvent{Type: agent.EvThinkingSignatureDelta, ContentIndex: slot.contentIdx, Delta: string(sig)},
					agent.StreamEvent{Type: agent.EvThinkingEnd, ContentIndex: slot.contentIdx},
				)
				slot.content = content
				slot.ended = true
				return events
			}
		case "text":
			final, ok := s.finalText[idx]
			if !ok {
				final = messageTextOf(item)
			}
			if delta := diffDelta(slot.content, final); delta != "" {
				slot.content = final
				return []agent.StreamEvent{{Type: agent.EvTextDelta, ContentIndex: slot.contentIdx, Delta: delta}}
			}
			slot.content = final
		case "tool":
			if !slot.ended {
				final, ok := s.finalArgs[idx]
				if !ok {
					final, _ = item["arguments"].(string)
				}
				events := []agent.StreamEvent{}
				if delta := diffDelta(slot.arguments, final); delta != "" {
					events = append(events, agent.StreamEvent{Type: agent.EvToolCallDelta, Index: slot.toolIndex, ArgumentsDelta: delta})
				}
				events = append(events, agent.StreamEvent{Type: agent.EvToolCallEnd, Index: slot.toolIndex})
				slot.arguments = final
				slot.ended = true
				return events
			}
		}
		return nil
	case "response.completed", "response.incomplete":
		s.terminal = true
		resp, _ := packet["response"].(map[string]any)
		if resp != nil {
			s.usage = parseResponsesUsage(resp["usage"])
		}
		s.stop = agent.StopStop
		if typ == "response.incomplete" || statusOf(resp) == "incomplete" {
			s.stop = agent.StopLength
		}
		if s.hasTool && s.stop == agent.StopStop {
			s.stop = agent.StopToolUse
		}
		return nil
	}
	return nil
}

func idxOf(packet map[string]any) int { return packetIndex(packet) }

func packetIndex(packet map[string]any) int {
	if v, ok := packet["output_index"].(float64); ok {
		return int(v)
	}
	return 0
}

func statusOf(resp map[string]any) string {
	s, _ := resp["status"].(string)
	return s
}

// diffDelta 对账补差：final 以 accumulated 为前缀才补，否则 0（以 final 为准）。
func diffDelta(accumulated, final string) string {
	if strings.HasPrefix(final, accumulated) {
		return final[len(accumulated):]
	}
	return ""
}

func reasoningTextOf(item map[string]any) string {
	if item == nil {
		return ""
	}
	if summary, ok := item["summary"].([]any); ok {
		parts := []string{}
		for _, p := range summary {
			pm, _ := p.(map[string]any)
			if pm == nil {
				continue
			}
			if t, ok := pm["text"].(string); ok && t != "" {
				parts = append(parts, t)
			}
		}
		return strings.Join(parts, "\n\n")
	}
	return ""
}

func messageTextOf(item map[string]any) string {
	if item == nil {
		return ""
	}
	content, ok := item["content"].([]any)
	if !ok {
		return ""
	}
	out := ""
	for _, c := range content {
		cm, _ := c.(map[string]any)
		if cm == nil {
			continue
		}
		if t, ok := cm["text"].(string); ok {
			if out != "" {
				out += "\n"
			}
			out += t
		}
	}
	return out
}

// parseResponsesUsage 对齐 axiom parseUsage 口径（output + 非缓存 input 计费）。
func parseResponsesUsage(v any) *agent.TokenUsage {
	m, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	num := func(key string) int64 {
		f, _ := m[key].(float64)
		return int64(f)
	}
	u := &agent.TokenUsage{
		InputTokens:  num("input_tokens"),
		OutputTokens: num("output_tokens"),
	}
	if d, ok := m["input_tokens_details"].(map[string]any); ok {
		if f, ok := d["cached_tokens"].(float64); ok {
			u.CacheReadTokens = int64(f)
		}
	}
	return u
}

// splitCallItemID 拆 "callId|itemId" 复合 ID（tool_call_start 写入格式）。
func splitCallItemID(id string) (string, string) {
	if i := strings.IndexByte(id, '|'); i >= 0 {
		return id[:i], id[i+1:]
	}
	return id, ""
}

// buildResponsesRequest 构造请求体（与 axiom buildRequest 同构）。
func (p *OpenAIResponses) buildResponsesRequest(req agent.ModelRequest) (map[string]any, error) {
	input := []map[string]any{}
	for _, msg := range req.Messages {
		switch msg.Role {
		case agent.RoleUser:
			input = append(input, map[string]any{
				"role":    "user",
				"content": []map[string]any{{"type": "input_text", "text": msg.TextContent()}},
			})
		case agent.RoleAssistant:
			text := ""
			flush := func() {
				if text != "" {
					input = append(input, map[string]any{
						"role":    "assistant",
						"content": []map[string]any{{"type": "output_text", "text": text}},
					})
					text = ""
				}
			}
			for _, b := range msg.Blocks {
				if call, ok := b.(agent.ToolCallBlock); ok {
					flush()
					callID, itemID := splitCallItemID(call.Call.ID)
					item := map[string]any{
						"type":      "function_call",
						"call_id":   callID,
						"name":      call.Call.Name,
						"arguments": string(call.Call.RawArguments),
						"status":    "completed",
					}
					if itemID != "" {
						item["id"] = itemID
					}
					input = append(input, item)
					continue
				}
				if tb, ok := b.(agent.TextBlock); ok {
					text += tb.Text
				}
				// thinking 块：gax 不持久化 opaque reasoning item，跳过（偏离已记）。
			}
			flush()
		case agent.RoleTool:
			output := msg.TextContent()
			if output == "" {
				output = "(no tool output)"
			}
			callID, _ := splitCallItemID(msg.ToolCallID)
			input = append(input, map[string]any{
				"type":    "function_call_output",
				"call_id": callID,
				"output":  output,
			})
		}
	}
	body := map[string]any{
		"model":               req.Model.Model,
		"store":               false,
		"input":               input,
		"stream":              true,
		"parallel_tool_calls": true,
		"tool_choice":         "auto",
	}
	if req.SystemPrompt != "" {
		body["instructions"] = req.SystemPrompt
	}
	if len(req.Tools) > 0 {
		tools := make([]map[string]any, len(req.Tools))
		for i, t := range req.Tools {
			tools[i] = map[string]any{
				"type":        "function",
				"name":        t.Name,
				"description": t.Description,
				"parameters":  json.RawMessage(t.InputSchema),
				"strict":      false,
			}
		}
		body["tools"] = tools
	}
	maxTokens := req.MaxOutputTokens
	if p.Options.MaxOutputTokens > 0 {
		maxTokens = p.Options.MaxOutputTokens
	}
	if maxTokens > 0 {
		body["max_output_tokens"] = max(16, maxTokens)
	}
	return body, nil
}

// Stream 实现 agent.Transport。
func (p *OpenAIResponses) Stream(ctx context.Context, req agent.ModelRequest) (<-chan agent.StreamEvent, error) {
	if err := requireKey(p.apiKey()); err != nil {
		return nil, err
	}
	bodyMap, err := p.buildResponsesRequest(req)
	if err != nil {
		return nil, err
	}
	bodyMap["stream"] = true
	body, err := json.Marshal(bodyMap)
	if err != nil {
		return nil, err
	}
	url := strings.TrimSuffix(defaultOr(p.baseURL(), defaultOpenAIBase), "/") + "/responses"
	httpReq, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+p.apiKey())

	ch := make(chan agent.StreamEvent)
	go func() {
		defer close(ch)
		st := &responsesState{
			slots:      map[int]*responsesSlot{},
			finalText:  map[int]string{},
			finalArgs:  map[int]string{},
			finalThink: map[int]string{},
			runID:      req.RunID,
		}
		emit := func(events []agent.StreamEvent) error {
			for _, e := range events {
				select {
				case ch <- e:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			return nil
		}
		err := postSSE(ctx, p.client(), httpReq, func(payload []byte) error {
			if strings.TrimSpace(string(payload)) == "[DONE]" {
				return nil
			}
			var packet map[string]any
			if err := json.Unmarshal(payload, &packet); err != nil {
				return fmt.Errorf("OpenAI Responses 返回了无效 SSE JSON")
			}
			return emit(st.onPacket(packet))
		})
		// 兜底：未 started 补 start；未收尾的槽补 end。
		if err == nil {
			events := []agent.StreamEvent{}
			if !st.started {
				events = append(events, agent.StreamEvent{Type: agent.EvStart})
			}
			for _, slot := range st.slots {
				if slot.kind == "thinking" && !slot.ended {
					events = append(events, agent.StreamEvent{Type: agent.EvThinkingEnd, ContentIndex: slot.contentIdx})
				}
				if slot.kind == "tool" && !slot.ended {
					events = append(events, agent.StreamEvent{Type: agent.EvToolCallEnd, Index: slot.toolIndex})
				}
			}
			if !st.terminal {
				if err2 := emit(events); err2 != nil {
					return
				}
				select {
				case ch <- agent.StreamEvent{Type: agent.EvError, Message: "provider: status 0: OpenAI Responses 流在终态事件前结束"}:
				case <-ctx.Done():
				}
				return
			}
			if err2 := emit(events); err2 != nil {
				return
			}
			select {
			case ch <- agent.StreamEvent{Type: agent.EvDone, StopReason: st.stop, Usage: st.usage}:
			case <-ctx.Done():
			}
		}
		if err != nil && ctx.Err() == nil {
			ch <- agent.StreamEvent{Type: agent.EvError, Message: err.Error()}
		}
	}()
	return ch, nil
}
