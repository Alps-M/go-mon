package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// sseMessage 是广播队列中的单条事件。
type sseMessage struct {
	name string
	data []byte
}

// SSEHub 管理订阅 /api/stream 的前端连接。
// 发布是扇出非阻塞的：慢消费者的队列满时跳过该消息（实时值场景
// 下一条会立即跟上），避免单个页面拖慢采集路径。
type SSEHub struct {
	mu   sync.Mutex
	subs map[chan sseMessage]struct{}
}

// NewSSEHub 构造空 hub。
func NewSSEHub() *SSEHub {
	return &SSEHub{subs: map[chan sseMessage]struct{}{}}
}

// Subscribe 注册订阅者，返回事件通道与退订函数。
func (h *SSEHub) Subscribe() (<-chan sseMessage, func()) {
	ch := make(chan sseMessage, 64)
	h.mu.Lock()
	h.subs[ch] = struct{}{}
	h.mu.Unlock()
	return ch, func() {
		h.mu.Lock()
		delete(h.subs, ch)
		h.mu.Unlock()
	}
}

// Publish 向全部订阅者广播事件。
func (h *SSEHub) Publish(name string, payload any) {
	data, err := json.Marshal(payload)
	if err != nil {
		return
	}
	msg := sseMessage{name: name, data: data}
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.subs {
		select {
		case ch <- msg:
		default:
		}
	}
}

// handleStream 处理 SSE 长连接：事件流 + 周期心跳。
func (s *Server) handleStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	events, cancel := s.sse.Subscribe()
	defer cancel()

	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()

	writeEvent := func(msg sseMessage) bool {
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", msg.name, msg.data); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}
	// 立即发送一次注释行，触发响应头刷新。
	fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-heartbeat.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case msg, ok := <-events:
			if !ok || !writeEvent(msg) {
				return
			}
		}
	}
}
