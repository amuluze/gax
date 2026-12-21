package provider

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/amu/gax/internal/agent"
)

// TestResolveAPIKeyPriority 用受控链验证优先级（本机可能设有其它厂商变量）。
func TestResolveAPIKeyPriority(t *testing.T) {
	orig := APIKeyEnvVars
	APIKeyEnvVars = []struct {
		Env     string
		FmtHint string
	}{{"GAX_API_KEY", "g"}, {"OPENAI_API_KEY", "o"}, {"ANTHROPIC_API_KEY", "a"}}
	defer func() { APIKeyEnvVars = orig }()

	t.Setenv("GAX_API_KEY", "global-key")
	t.Setenv("OPENAI_API_KEY", "openai-key")
	t.Setenv("ANTHROPIC_API_KEY", "")
	key, source := ResolveAPIKey()
	if key != "global-key" || source != "GAX_API_KEY" {
		t.Fatalf("优先级错: %s from %s", key, source)
	}
	t.Setenv("GAX_API_KEY", "   ") // 全空白视为不存在
	key, source = ResolveAPIKey()
	if key != "openai-key" || source != "OPENAI_API_KEY" {
		t.Fatalf("空白 env 应跳过: %q from %s", key, source)
	}
	t.Setenv("OPENAI_API_KEY", "")
	if _, err := RequireAPIKey(); !errors.Is(err, ErrNoAPIKeyEnv) {
		t.Fatalf("缺失应报 ErrNoAPIKeyEnv: %v", err)
	}
}

func TestLookupModelSpec(t *testing.T) {
	cases := []struct {
		model string
		ctx   int
		out   int
	}{
		{"claude-sonnet-4-5", 200_000, 64_000},
		{"gpt-4.1-mini", 1_000_000, 32_768},
		{"glm-5.3-flash", 200_000, 32_768},
		{"deepseek-chat-v3", 128_000, 8_192},
		{"unknown-model-x", DefaultContextWindow, DefaultMaxOutput},
		{"CLAUDE-HAIKU-4", 200_000, 64_000}, // 大小写不敏感
	}
	for _, c := range cases {
		spec := LookupModelSpec(c.model)
		if spec.ContextWindow != c.ctx || spec.MaxOutput != c.out {
			t.Fatalf("%s = %+v, want ctx=%d out=%d", c.model, spec, c.ctx, c.out)
		}
	}
}

// retryStubTransport 按脚本返回错误或事件。
type retryStubTransport struct {
	scripts []stubOutcome
	calls   int
}

type stubOutcome struct {
	err     error               // Stream 直接返回错误
	fails   bool                // 返回流并在首事件投 error
	errMsg  string              // fails 时的错误文本
	deliver []agent.StreamEvent // fails=false 时投的事件
}

func (s *retryStubTransport) Stream(ctx context.Context, req agent.ModelRequest) (<-chan agent.StreamEvent, error) {
	s.calls++
	o := s.scripts[min(s.calls-1, len(s.scripts)-1)]
	if o.err != nil {
		return nil, o.err
	}
	ch := make(chan agent.StreamEvent, len(o.deliver)+1)
	defer close(ch)
	if o.fails {
		ch <- agent.StreamEvent{Type: agent.EvError, Message: o.errMsg}
		return ch, nil
	}
	for _, e := range o.deliver {
		ch <- e
	}
	return ch, nil
}

func TestRetryTransportBackoff(t *testing.T) {
	policy := RetryPolicy{MaxRetries: 2, InitialDelay: time.Millisecond, MaxDelay: 2 * time.Millisecond}
	// 两次 429 后第三次成功。
	stub := &retryStubTransport{scripts: []stubOutcome{
		{err: errors.New("provider: status 429: retry-after=0: rate limited")},
		{err: errors.New("provider: status 503: overloaded")},
		{deliver: []agent.StreamEvent{{Type: agent.EvDone}}},
	}}
	tp := WithRetries(stub, &policy)
	ctx := context.Background()
	events, err := tp.Stream(ctx, agent.ModelRequest{})
	if err != nil {
		t.Fatalf("重试后应成功: %v", err)
	}
	count := 0
	for range events {
		count++
	}
	if stub.calls != 3 {
		t.Fatalf("calls = %d, want 3", stub.calls)
	}
	if count != 1 {
		t.Fatalf("events = %d, want 1", count)
	}
}

func TestRetryTransportNonRetryableFailsFast(t *testing.T) {
	policy := RetryPolicy{MaxRetries: 3, InitialDelay: time.Millisecond, MaxDelay: time.Millisecond}
	stub := &retryStubTransport{scripts: []stubOutcome{
		{err: errors.New("provider: status 401: unauthorized")},
	}}
	tp := WithRetries(stub, &policy)
	if _, err := tp.Stream(context.Background(), agent.ModelRequest{}); err == nil {
		t.Fatal("401 应直接失败")
	} else if !strings.Contains(err.Error(), "401") {
		t.Fatalf("错误应含状态码: %v", err)
	}
	if stub.calls != 1 {
		t.Fatalf("401 不应重试, calls=%d", stub.calls)
	}
}

func TestRetryTransportBudgetExhausted(t *testing.T) {
	policy := RetryPolicy{MaxRetries: 2, InitialDelay: time.Millisecond, MaxDelay: time.Millisecond}
	stub := &retryStubTransport{scripts: []stubOutcome{
		{err: errors.New("provider: status 429: x")},
	}}
	tp := WithRetries(stub, &policy)
	_, err := tp.Stream(context.Background(), agent.ModelRequest{})
	if err == nil || !strings.Contains(err.Error(), "429") {
		t.Fatalf("预算耗尽应回最后一次错误: %v", err)
	}
	if stub.calls != 3 { // 1 初始 + 2 重试
		t.Fatalf("calls = %d, want 3", stub.calls)
	}
}

func TestRetryAfterParsing(t *testing.T) {
	d := retryAfterOf(errors.New("provider: status 429 retry-after=12: x"))
	if d != 12*time.Second {
		t.Fatalf("retry-after = %v, want 12s", d)
	}
	if retryAfterOf(errors.New("provider: status 500: x")) != 0 {
		t.Fatal("无 retry-after 应为 0")
	}
}

func TestRetryableStatusMatrix(t *testing.T) {
	yes := []string{
		"provider: status 429: x", "provider: status 500: x", "provider: status 502: x",
		"Post \"x\": connection reset by peer", "read: connection refused", "unexpected EOF",
	}
	no := []string{
		"provider: status 401: unauthorized", "provider: status 400: bad request",
		"provider: status 404: nope", context.Canceled.Error(),
	}
	for _, m := range yes {
		if !retryableStatus(m) {
			t.Fatalf("%q 应可重试", m)
		}
	}
	for _, m := range no {
		if retryableStatus(m) {
			t.Fatalf("%q 不应重试", m)
		}
	}
}
