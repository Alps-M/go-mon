package agent

// json_test.go：mustJSON / jsonUnmarshal 纯函数。
// mustJSON 的 nil 哨兵语义是 B-2 修复的组成部分（调用方据 nil 丢消息而非 panic）。
import (
	"encoding/json"
	"math"
	"testing"
)

// TestMustJSONValid 可序列化载荷返回合法 JSON。
func TestMustJSONValid(t *testing.T) {
	data := mustJSON(map[string]int{"a": 1})
	if data == nil {
		t.Fatal("可序列化载荷不应返回 nil 哨兵")
	}
	var out map[string]int
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("产物应为合法 JSON: %v", err)
	}
	if out["a"] != 1 {
		t.Errorf("往返内容不符: %v", out)
	}
}

// TestMustJSONNilSentinel 不可序列化载荷（NaN / channel / 循环引用）返回 nil 哨兵
// 而非 panic——单条坏载荷不得拖垮采集进程。
func TestMustJSONNilSentinel(t *testing.T) {
	cases := []struct {
		name string
		in   any
	}{
		{"NaN 浮点", math.NaN()},
		{"正无穷", math.Inf(1)},
		{"channel 类型", make(chan int)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if data := mustJSON(tc.in); data != nil {
				t.Errorf("不可序列化载荷应返回 nil，实际 %v", data)
			}
		})
	}
	// 循环引用
	type node struct {
		Next *node `json:"next,omitempty"`
	}
	n := &node{}
	n.Next = n
	if data := mustJSON(n); data != nil {
		t.Errorf("循环引用应返回 nil，实际 %v", data)
	}
}

// TestJSONUnmarshal 合法载荷填充结构体；非法/空载荷报错（Welcome 解析失败
// 断连重试依赖该错误传递，B-2）。
func TestJSONUnmarshal(t *testing.T) {
	var w struct {
		AgentID int64  `json:"agent_id"`
		Name    string `json:"name"`
	}
	if err := jsonUnmarshal([]byte(`{"agent_id":42,"name":"a1"}`), &w); err != nil {
		t.Fatalf("合法 JSON 不应报错: %v", err)
	}
	if w.AgentID != 42 || w.Name != "a1" {
		t.Errorf("解析结果不符: %+v", w)
	}
	if err := jsonUnmarshal([]byte("{not-json"), &w); err == nil {
		t.Error("非法 JSON 应报错")
	}
	if err := jsonUnmarshal(nil, &w); err == nil {
		t.Error("空载荷应报错（unexpected end of JSON input）")
	}
}
