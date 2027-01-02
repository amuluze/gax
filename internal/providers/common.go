package providers

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
)

func asModelError(err error, out **model.Error) bool {
	return errors.As(err, out)
}

func accountForCred(credSource string) string {
	if strings.HasPrefix(credSource, "env:") || strings.HasPrefix(credSource, "acct:") {
		return credSource
	}
	return ""
}

func scopeForTarget(t model.TargetDescriptor) message.Scope {
	return message.Scope{
		TargetID: model.ComputeTargetID(t),
		Provider: t.Provider,
		Protocol: t.Protocol,
		Model:    t.Model,
		Endpoint: model.NormalizeEndpoint(t.Endpoint),
		Account:  accountForCred(t.CredentialSource),
	}
}

func unsupportedErr() *model.Error {
	return &model.Error{Category: model.ErrorUnsupported, Replayable: false, Attempts: 0}
}

func loadImageBase64(ctx context.Context, req model.Request, blob message.Blob) (string, string, error) {
	if req.Attachments == nil || !strings.HasPrefix(strings.ToLower(blob.MediaType), "image/") || len(blob.MediaType) <= len("image/") {
		return "", "", unsupportedErr()
	}
	rc, err := req.Attachments.Open(ctx, blob)
	if err != nil {
		return "", "", unsupportedErr()
	}
	data, readErr := io.ReadAll(rc)
	closeErr := rc.Close()
	if readErr != nil || closeErr != nil {
		return "", "", unsupportedErr()
	}
	return blob.MediaType, base64.StdEncoding.EncodeToString(data), nil
}

func anthropicURL(endpoint string) string {
	ep := strings.TrimRight(strings.TrimSpace(endpoint), "/")
	if strings.HasSuffix(ep, "/messages") {
		return ep
	}
	if strings.HasSuffix(ep, "/v1") {
		return ep + "/messages"
	}
	return ep + "/v1/messages"
}

// openAIURL leaves an endpoint ending in /chat/completions unchanged and
// otherwise appends /chat/completions to the trailing-slash-trimmed endpoint
// (so server.URL -> /chat/completions and server.URL+/v1 -> /v1/chat/completions).
func openAIURL(endpoint string) string {
	ep := strings.TrimRight(strings.TrimSpace(endpoint), "/")
	if strings.HasSuffix(ep, "/chat/completions") {
		return ep
	}
	return ep + "/chat/completions"
}

// openAIResponsesURL leaves an endpoint ending in /responses unchanged and
// otherwise appends /responses to the trailing-slash-trimmed endpoint.
func openAIResponsesURL(endpoint string) string {
	ep := strings.TrimRight(strings.TrimSpace(endpoint), "/")
	if strings.HasSuffix(ep, "/responses") {
		return ep
	}
	return ep + "/responses"
}

func parseRetryAfter(h string, now time.Time) time.Duration {
	h = strings.TrimSpace(h)
	if h == "" {
		return 0
	}
	if sec, err := strconv.Atoi(h); err == nil {
		if sec > 0 {
			return time.Duration(sec) * time.Second
		}
		return 0
	}
	for _, layout := range []string{http.TimeFormat, time.RFC850, time.ANSIC} {
		if t, err := time.Parse(layout, h); err == nil {
			if d := t.Sub(now); d > 0 {
				return d
			}
			return 0
		}
	}
	return 0
}

func isContextOverflowText(lowerBody string) bool {
	return strings.Contains(lowerBody, "prompt is too long") ||
		(strings.Contains(lowerBody, "context") && strings.Contains(lowerBody, "token")) ||
		strings.Contains(lowerBody, "context_length_exceeded") ||
		strings.Contains(lowerBody, "maximum context") ||
		strings.Contains(lowerBody, "token count exceeds") ||
		strings.Contains(lowerBody, "maximum number of tokens")
}

func modelErrorFromText(errType, code, message string, emittedVisible bool, partial message.Message, usage model.Usage) *model.Error {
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
	case strings.Contains(lower, "quota") || strings.Contains(lower, "insufficient_quota") || strings.Contains(lower, "billing"):
		cat = model.ErrorQuota
		replay = false
	case strings.Contains(lower, "auth") || strings.Contains(lower, "unauthorized") || strings.Contains(lower, "api_key") || strings.Contains(lower, "api key") || strings.Contains(lower, "permission"):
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

func httpStatusError(status int, header http.Header, body []byte, emittedVisible bool, usage *model.Usage) *model.Error {
	lower := strings.ToLower(string(body))
	e := &model.Error{Attempts: 1, Usage: usage}
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		e.Category = model.ErrorAuth
		e.Replayable = false
	case status == http.StatusPaymentRequired || strings.Contains(lower, "insufficient_balance") || strings.Contains(lower, "insufficient balance"):
		e.Category = model.ErrorQuota
		e.Replayable = false
	case status == http.StatusTooManyRequests || status == 529:
		e.Category = model.ErrorRateLimited
		e.Replayable = !emittedVisible
		e.RetryAfter = parseRetryAfter(header.Get("Retry-After"), time.Now())
	case status == http.StatusBadRequest:
		if isContextOverflowText(lower) {
			e.Category = model.ErrorContextOverflow
			e.Replayable = !emittedVisible
		} else {
			e.Category = model.ErrorProtocol
			e.Replayable = false
		}
	case status == http.StatusNotFound:
		e.Category = model.ErrorModelUnavailable
		e.Replayable = false
	case status >= 500 && status <= 599:
		e.Category = model.ErrorConnection
		e.Replayable = !emittedVisible
		e.Cause = fmt.Errorf("HTTP %d", status)
	default:
		e.Category = model.ErrorProtocol
		e.Replayable = false
	}
	return e
}

func readErrorBody(resp *http.Response) []byte {
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<10))
	return b
}

func applyAuthHeader(h http.Header, cred model.Credential, anthropic bool) {
	if cred.Kind == "header" && cred.Name != "" {
		h.Set(cred.Name, cred.Value)
		return
	}
	if cred.Value == "" {
		return
	}
	if anthropic {
		h.Set("x-api-key", cred.Value)
	} else {
		h.Set("Authorization", "Bearer "+cred.Value)
	}
}

func mapThinking(level string, budget, maxOutput int) (enabled bool, actualLevel string, budgetOut int, note string) {
	l := strings.ToLower(strings.TrimSpace(level))
	switch l {
	case "", "off":
		return false, "", 0, ""
	case "low":
		actualLevel = "low"
		budgetOut = 1024
	case "medium":
		actualLevel = "medium"
		budgetOut = 4096
	case "high":
		actualLevel = "high"
		budgetOut = 16384
	default:
		switch l {
		case "minimal", "minimum", "tiny":
			actualLevel = "low"
			budgetOut = 1024
		case "max", "maximum", "xhigh", "ultra":
			actualLevel = "high"
			budgetOut = 16384
		default:
			actualLevel = "medium"
			budgetOut = 4096
		}
		note = fmt.Sprintf("thinking level mapped to %s", actualLevel)
	}
	if budget > 0 {
		budgetOut = budget
	}
	maxBudget := max(1024, maxOutput/2)
	if budgetOut > maxBudget {
		budgetOut = maxBudget
	}
	if budgetOut < 1024 {
		budgetOut = 1024
	}
	return true, actualLevel, budgetOut, note
}

type sseEvent struct {
	name string
	data string
}

// nextSSE reads one Server-Sent Event from r. Blank lines dispatch accumulated
// data lines. EOF with pending data returns that final event.
func nextSSE(r *bufio.Reader) (sseEvent, error) {
	var ev sseEvent
	var dataLines []string
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			line = strings.TrimRight(line, "\r\n")
			if strings.TrimSpace(line) != "" {
				consumeSSELine(line, &ev, &dataLines)
			}
			if len(dataLines) > 0 {
				ev.data = strings.Join(dataLines, "\n")
				return ev, io.EOF
			}
			return sseEvent{}, io.EOF
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			if len(dataLines) > 0 {
				ev.data = strings.Join(dataLines, "\n")
				return ev, nil
			}
			continue
		}
		consumeSSELine(line, &ev, &dataLines)
	}
}

func consumeSSELine(line string, ev *sseEvent, dataLines *[]string) {
	if strings.HasPrefix(line, ":") {
		return
	}
	field, val, found := strings.Cut(line, ":")
	if !found {
		return
	}
	if strings.HasPrefix(val, " ") {
		val = val[1:]
	}
	switch field {
	case "event":
		ev.name = val
	case "data":
		*dataLines = append(*dataLines, val)
	}
}

func rawJSONObject(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	return strings.HasPrefix(trimmed, "{") && json.Valid([]byte(trimmed))
}

func setIfNonNil(dst **int64, src *int64) {
	if src != nil {
		*dst = new(*src)
	}
}
