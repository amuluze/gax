package provider

import (
	"context"
	"errors"
	"math/rand/v2"
	"strconv"
	"strings"
	"time"

	"github.com/amu/gax/internal/agent"
)

// RetryPolicy 控制瞬态错误的退避重试。
type RetryPolicy struct {
	MaxRetries   int           // 额外尝试次数（0 = 不重试）
	InitialDelay time.Duration // 首次退避
	MaxDelay     time.Duration // 退避上限
}

// DefaultRetryPolicy 是生产默认：3 次重试，0.5s 起、8s 封顶（全抖动）。
var DefaultRetryPolicy = RetryPolicy{
	MaxRetries: 3, InitialDelay: 500 * time.Millisecond, MaxDelay: 8 * time.Second,
}

// retryableTransport 包装 Transport：连接失败或流在**首事件前**失败
// （429/5xx/网络）时按策略退避重试。已交付事件后的失败不可重放（部分
// 输出已落地），直接透传——与 axiom 断流处理一致。
type retryableTransport struct {
	inner  agent.Transport
	policy RetryPolicy
}

// WithRetries 包装 transport；nil policy 用默认。
func WithRetries(inner agent.Transport, policy *RetryPolicy) agent.Transport {
	if policy == nil {
		policy = &DefaultRetryPolicy
	}
	return &retryableTransport{inner: inner, policy: *policy}
}

func (r *retryableTransport) Stream(ctx context.Context, req agent.ModelRequest) (<-chan agent.StreamEvent, error) {
	var lastErr error
	for attempt := 0; attempt <= r.policy.MaxRetries; attempt++ {
		if attempt > 0 {
			// 429 优先遵循服务端 Retry-After（下沉到错误字符串约定）。
			delay := backoffFor(attempt, r.policy, lastErr)
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, ctx.Err()
			case <-timer.C:
			}
		}
		events, err := r.inner.Stream(ctx, req)
		if err != nil {
			if !retryableErr(err) {
				return nil, err
			}
			lastErr = err
			continue
		}
		// 首事件前失败重试：从缓冲事件观察。
		if first, ok := <-events; ok {
			if first.Type == agent.EvError && retryableEvent(first) && attempt < r.policy.MaxRetries {
				lastErr = errors.New(first.Message)
				continue
			}
			// 首事件可交付：起转发 goroutine，把首事件塞回流头。
			out := make(chan agent.StreamEvent, 16)
			go func(first agent.StreamEvent, src <-chan agent.StreamEvent) {
				defer close(out)
				out <- first
				for e := range src {
					out <- e
				}
			}(first, events)
			return out, nil
		}
		// 通道即关且无错误：视作可重试空响应（限流偶发）。
		if attempt < r.policy.MaxRetries {
			lastErr = errors.New("provider: empty stream")
			continue
		}
		return events, nil
	}
	return nil, lastErr
}

// backoffFor 计算第 attempt 次重试的延迟：Retry-After 优先，否则全抖动指数。
func backoffFor(attempt int, p RetryPolicy, lastErr error) time.Duration {
	if ra := retryAfterOf(lastErr); ra > 0 {
		if ra > 60*time.Second {
			ra = 60 * time.Second
		}
		return ra
	}
	max := float64(p.InitialDelay) * float64(uint64(1)<<min(attempt-1, 10))
	if max > float64(p.MaxDelay) {
		max = float64(p.MaxDelay)
	}
	return time.Duration(rand.Float64() * max)
}

// retryableErr 判断连接期错误是否瞬态。
func retryableErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	return retryableStatus(err.Error())
}

func retryableEvent(e agent.StreamEvent) bool {
	return retryableStatus(e.Message)
}

// retryableStatus 从错误文本识别 429/5xx/网络瞬态。
// SSE 层把状态码放进 "provider: status <code>" 前缀。
func retryableStatus(msg string) bool {
	if !strings.Contains(msg, "provider: status") {
		// 非状态码错误：按网络瞬态关键词判断。
		low := strings.ToLower(msg)
		for _, kw := range []string{"connection reset", "connection refused", "eof", "timeout", "temporarily unavailable"} {
			if strings.Contains(low, kw) {
				return true
			}
		}
		return false
	}
	if strings.Contains(msg, "provider: status 429") {
		return true
	}
	// status 0 = 流在终态前中断（传输层截断）→ 网络类可重试。
	if strings.Contains(msg, "provider: status 0") {
		return true
	}
	for code := 500; code <= 504; code++ {
		if strings.Contains(msg, "provider: status "+strconv.Itoa(code)) {
			return true
		}
	}
	return false
}

// retryAfterOf 从错误文本提取 Retry-After（"provider: 429 retry-after=12 ..."）。
func retryAfterOf(err error) time.Duration {
	if err == nil {
		return 0
	}
	msg := err.Error()
	idx := strings.Index(msg, "retry-after=")
	if idx < 0 {
		return 0
	}
	rest := msg[idx+len("retry-after="):]
	end := strings.IndexFunc(rest, func(r rune) bool { return r < '0' || r > '9' })
	num := rest
	if end >= 0 {
		num = rest[:end]
	}
	secs, perr := strconv.Atoi(num)
	if perr != nil || secs <= 0 {
		return 0
	}
	return time.Duration(secs) * time.Second
}
