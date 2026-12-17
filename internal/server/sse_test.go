package server

// sse_test.go：SSEHub 广播纯件单测（不经 HTTP 长连接）。
// 覆盖：发布扇出到全部订阅者（载荷 JSON 序列化正确）、退订后不再投递、
// 慢消费者队列满非阻塞跳过（不拖慢发布方、已缓冲消息按序保留）、
// 不可序列化载荷静默跳过且 hub 仍可用、无订阅者发布安全。
// 所有接收断言带超时保护，不存在阻塞等待路径。
import (
	"encoding/json"
	"testing"
	"time"
)

// recvSSEMsg 带超时接收一条 SSE 消息，防止用例悬挂。
func recvSSEMsg(t *testing.T, ch <-chan sseMessage) sseMessage {
	t.Helper()
	select {
	case m := <-ch:
		return m
	case <-time.After(2 * time.Second):
		t.Fatal("等待 SSE 消息超时")
		return sseMessage{}
	}
}

// assertNoSSEMsg 断言通道当前无消息（短窗口探测，非阻塞）。
func assertNoSSEMsg(t *testing.T, ch <-chan sseMessage) {
	t.Helper()
	select {
	case m := <-ch:
		t.Fatalf("不应收到消息，却收到 event=%q data=%q", m.name, m.data)
	case <-time.After(20 * time.Millisecond):
	}
}

func TestSSEHubPublishFanout(t *testing.T) {
	hub := NewSSEHub()
	ch1, cancel1 := hub.Subscribe()
	defer cancel1()
	ch2, cancel2 := hub.Subscribe()
	defer cancel2()

	hub.Publish("samples", map[string]any{"device_id": 5})

	m1 := recvSSEMsg(t, ch1)
	if m1.name != "samples" {
		t.Fatalf("event name = %q, want samples", m1.name)
	}
	var payload map[string]any
	if err := json.Unmarshal(m1.data, &payload); err != nil {
		t.Fatalf("载荷非合法 JSON: %v", err)
	}
	if payload["device_id"] != float64(5) {
		t.Fatalf("载荷 device_id = %v, want 5", payload["device_id"])
	}

	// 扇出：第二个订阅者收到同一载荷。
	m2 := recvSSEMsg(t, ch2)
	if m2.name != m1.name || string(m2.data) != string(m1.data) {
		t.Fatalf("扇出载荷不一致: %+v vs %+v", m2, m1)
	}
}

func TestSSEHubUnsubscribe(t *testing.T) {
	hub := NewSSEHub()
	ch1, cancel1 := hub.Subscribe()
	defer cancel1()
	ch2, cancel2 := hub.Subscribe()

	cancel2() // 退订后不再投递
	hub.Publish("status", "x")

	if m := recvSSEMsg(t, ch1); m.name != "status" {
		t.Fatalf("未退订订阅者应收到消息: %+v", m)
	}
	assertNoSSEMsg(t, ch2)
}

// TestSSEHubSlowConsumerDrop 慢消费者：64 缓冲填满后继续发布
// 必须非阻塞跳过（实时值场景下一条会跟上），已缓冲的 64 条按序保留。
func TestSSEHubSlowConsumerDrop(t *testing.T) {
	hub := NewSSEHub()
	ch, cancel := hub.Subscribe()
	defer cancel()

	for i := 0; i < 64; i++ {
		hub.Publish("flood", i) // 恰好填满缓冲
	}
	// 第 65 条：队列满 → 非阻塞跳过，发布方不得被慢消费者拖住。
	done := make(chan struct{})
	go func() {
		hub.Publish("flood", 64)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("队列满时 Publish 发生阻塞")
	}
	// 已缓冲的 64 条按发布序可完整读出。
	for i := 0; i < 64; i++ {
		m := recvSSEMsg(t, ch)
		if m.name != "flood" || string(m.data) != jsonInt(i) {
			t.Fatalf("第 %d 条缓冲消息不符: %+v", i, m)
		}
	}
	// 读尽缓冲后通道为空：第 65 条确实被丢弃，而非排在队尾。
	assertNoSSEMsg(t, ch)
}

// jsonInt 构造 int 的 JSON 文本（断言缓冲序时比对载荷）。
func jsonInt(i int) string {
	b, _ := json.Marshal(i)
	return string(b)
}

// TestSSEHubPublishUnmarshalableSkips 不可序列化载荷：静默跳过不 panic，
// hub 对后续合法发布仍可用。
func TestSSEHubPublishUnmarshalableSkips(t *testing.T) {
	hub := NewSSEHub()
	ch, cancel := hub.Subscribe()
	defer cancel()

	hub.Publish("bad", make(chan int)) // JSON 不支持 channel
	assertNoSSEMsg(t, ch)

	hub.Publish("ok", 1)
	if m := recvSSEMsg(t, ch); m.name != "ok" || string(m.data) != "1" {
		t.Fatalf("后续合法发布不符: %+v", m)
	}
}

func TestSSEHubPublishNoSubscribers(t *testing.T) {
	hub := NewSSEHub()
	hub.Publish("lonely", map[string]any{"k": "v"}) // 无订阅者：不 panic 即可
}
