// Package provider 实现模型 Transport：openai-compatible 与 anthropic
// 的 SSE 流、确定性 demo transport（开发/测试用）。
package provider

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// Options 是 provider 公共配置。
type Options struct {
	BaseURL string // 不带尾斜杠；空则用官方默认
	APIKey  string
	Model   string
	// MaxOutputTokens 透传给 provider。
	MaxOutputTokens int
	// HTTPClient 可注入（测试用）；nil 则默认。
	HTTPClient *http.Client
}

func (o Options) client() *http.Client {
	if o.HTTPClient != nil {
		return o.HTTPClient
	}
	return http.DefaultClient
}

// postSSE 发起流式 POST 并逐条回调 data 载荷；返回前校验状态码。
// ctx 取消会中断读取。
func postSSE(ctx context.Context, client *http.Client, req *http.Request,
	onData func(payload []byte) error) error {
	req = req.WithContext(ctx)
	req.Header.Set("Accept", "text/event-stream")
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("provider: request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<10))
		// 统一错误前缀：retryableStatus / retryAfterOf 依赖此格式重试。
		msg := fmt.Sprintf("provider: status %d", resp.StatusCode)
		if ra := resp.Header.Get("Retry-After"); ra != "" {
			msg += " retry-after=" + ra
		}
		return errors.New(msg + ": " + strings.TrimSpace(string(body)))
	}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		line := sc.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "" || payload == "[DONE]" {
			continue
		}
		if err := onData([]byte(payload)); err != nil {
			return err
		}
	}
	if err := sc.Err(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("provider: stream read: %w", err)
	}
	return nil
}

// emitJSON 把载荷解到 T 后交给 emit；解失败返回错误。
func emitJSON[T any](payload []byte, emit func(*T) error) error {
	var v T
	if err := json.Unmarshal(payload, &v); err != nil {
		return fmt.Errorf("provider: bad stream payload: %w", err)
	}
	return emit(&v)
}
