package agenthub

// agenthub_test.go：纯函数单测（整改 D-2 后半）。
// clientAddr：来源解析（XFF 优先 / RemoteAddr 剥端口 / IPv6 边界）；
// mustJSON：B-2 整改的哨兵行为回归（坏载荷返回 nil 而非 panic）。
// 完整连接生命周期测试需接口化 mock store，留待后续专项。
import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestClientAddr(t *testing.T) {
	// XFF 存在时优先（agenthub 直连场景由运维保证可信）
	r := httptest.NewRequest("POST", "/api/agent/ws", nil)
	r.RemoteAddr = "10.0.0.5:50001"
	r.Header.Set("X-Forwarded-For", "203.0.113.7")
	if got := clientAddr(r); got != "203.0.113.7" {
		t.Fatalf("xff preferred: got %q", got)
	}
	// 无 XFF：剥 RemoteAddr 端口
	r2 := httptest.NewRequest("POST", "/api/agent/ws", nil)
	r2.RemoteAddr = "10.0.0.5:50001"
	if got := clientAddr(r2); got != "10.0.0.5" {
		t.Fatalf("strip port: got %q", got)
	}
	// IPv6 带端口：[::1]:8091 → [::1]
	r3 := httptest.NewRequest("POST", "/api/agent/ws", nil)
	r3.RemoteAddr = "[::1]:8091"
	if got := clientAddr(r3); got != "[::1]" {
		t.Fatalf("ipv6: got %q", got)
	}
	// 无端口 RemoteAddr（防御）：原样返回
	r4 := httptest.NewRequest("POST", "/api/agent/ws", nil)
	r4.RemoteAddr = "10.0.0.5"
	if got := clientAddr(r4); got != "10.0.0.5" {
		t.Fatalf("no port: got %q", got)
	}
	_ = http.MethodPost // 保持 import 最小
}

func TestMustJSON(t *testing.T) {
	// 合法载荷：返回 JSON 字节
	out := mustJSON(map[string]int{"n": 1})
	if len(out) == 0 || string(out) != `{"n":1}` {
		t.Fatalf("valid payload: got %q", out)
	}
	// 不可序列化载荷（B-2 哨兵）：返回 nil 不 panic
	if got := mustJSON(make(chan int)); got != nil {
		t.Fatalf("unserializable must return nil, got %v", got)
	}
}
