package rails

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// cdpMessage 是 CDP JSON 消息的通用形状。
type cdpMessage struct {
	ID     int64           `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *cdpError       `json:"error,omitempty"`
}

type cdpError struct {
	Code    int64  `json:"code"`
	Message string `json:"message"`
}

func (e *cdpError) Error() string { return "cdp: " + e.Message }

// waitDevTools 轮询 /json/version 直到 HTTP 服务就绪。
func waitDevTools(port int, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	url := fmt.Sprintf("http://127.0.0.1:%d/json/version", port)
	for time.Now().Before(deadline) {
		resp, err := http.Get(url)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == 200 {
				return nil
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	return errors.New("DevTools 端口未就绪")
}

// createTarget 经 HTTP /json/new 新建标签页，返回页面级 ws 地址。
func createTarget(port int, url string, timeout time.Duration) (string, error) {
	deadline := time.Now().Add(timeout)
	endpoint := fmt.Sprintf("http://127.0.0.1:%d/json/new?%s", port, url)
	var lastErr error
	for time.Now().Before(deadline) {
		req, _ := http.NewRequest(http.MethodPut, endpoint, nil)
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			defer resp.Body.Close()
			if resp.StatusCode == 200 {
				var info struct {
					WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
				}
				if err := json.NewDecoder(resp.Body).Decode(&info); err == nil && info.WebSocketDebuggerURL != "" {
					return info.WebSocketDebuggerURL, nil
				}
			}
			lastErr = fmt.Errorf("json/new 状态 %d", resp.StatusCode)
		} else {
			lastErr = err
		}
		time.Sleep(200 * time.Millisecond)
	}
	return "", fmt.Errorf("创建标签页失败: %w", lastErr)
}

// cdpConn 是页面级 CDP WebSocket 连接：请求-响应 + 事件分发。
type cdpConn struct {
	ws      *websocket.Conn
	writeMu sync.Mutex
	nextID  int64
	pending sync.Map // id -> chan cdpMessage

	handler func(method string, params json.RawMessage)
	closed  chan struct{}
}

func dialCDP(ctx context.Context, wsURL string, handler func(string, json.RawMessage)) (*cdpConn, error) {
	ws, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		return nil, err
	}
	// screencast 帧的 base64 JPEG 远超默认 32KB 读限。
	ws.SetReadLimit(32 << 20)
	conn := &cdpConn{ws: ws, handler: handler, closed: make(chan struct{})}
	go conn.readLoop()
	return conn, nil
}

func (c *cdpConn) readLoop() {
	defer close(c.closed)
	for {
		_, data, err := c.ws.Read(context.Background())
		if err != nil {
			c.failPending(err)
			return
		}
		var msg cdpMessage
		if json.Unmarshal(data, &msg) != nil {
			continue
		}
		if msg.Method != "" {
			if c.handler != nil {
				c.handler(msg.Method, msg.Params)
			}
			continue
		}
		if ch, ok := c.pending.Load(msg.ID); ok {
			ch.(chan cdpMessage) <- msg
		}
	}
}

func (c *cdpConn) failPending(err error) {
	c.pending.Range(func(_, v any) bool {
		ch := v.(chan cdpMessage)
		ch <- cdpMessage{Error: &cdpError{Message: err.Error()}}
		return true
	})
}

// Call 发送命令并等待响应。
func (c *cdpConn) Call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	c.writeMu.Lock()
	c.nextID++
	id := c.nextID
	payload, err := json.Marshal(map[string]any{"id": id, "method": method, "params": params})
	if err != nil {
		c.writeMu.Unlock()
		return nil, err
	}
	ch := make(chan cdpMessage, 1)
	c.pending.Store(id, ch)
	err = c.ws.Write(ctx, websocket.MessageText, payload)
	c.writeMu.Unlock()
	if err != nil {
		c.pending.Delete(id)
		return nil, err
	}
	select {
	case msg := <-ch:
		c.pending.Delete(id)
		if msg.Error != nil {
			return nil, msg.Error
		}
		return msg.Result, nil
	case <-ctx.Done():
		c.pending.Delete(id)
		return nil, ctx.Err()
	}
}

// Notify 只发送命令不等待响应（读循环内使用——等响应会自锁）。
func (c *cdpConn) Notify(method string, params any) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	c.nextID++
	payload, err := json.Marshal(map[string]any{"id": c.nextID, "method": method, "params": params})
	if err != nil {
		return err
	}
	return c.ws.Write(context.Background(), websocket.MessageText, payload)
}

// Done 连接关闭信号。
func (c *cdpConn) Done() <-chan struct{} { return c.closed }

// Close 关闭连接。
func (c *cdpConn) Close() error {
	return c.ws.Close(websocket.StatusNormalClosure, "")
}
