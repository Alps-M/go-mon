package tsdb

// store_test.go：requeue 内存缓冲上限保护单测（D-2）。
// 不连真实 DB，直接构造 Store 内存态验证 flush 失败后的重排语义：
//   - 未超限：pending 全量合并回缓冲（重排批次在前、失败期间新样本在后，
//     保持"最旧在前"的时序），cause 原样返回；
//   - 超限：按序丢最旧——单键场景键内丢头部（保留尾部新样本，新数据优先），
//     多键场景（map 遍历序随机）只断言聚合不变量：总量恰好钳到 maxBufferSamples；
//   - 空重排为无操作。
//
// maxBufferSamples 是包级常量（200 万），无法注入缩小——超限用例直接分配
// 200 万级 bufSample 切片（约 64MB/片，峰值内存约 200MB，一次性可接受）。
import (
	"errors"
	"testing"
	"time"
)

// TestRequeueUnderLimitKeepsAll 未超限：全量保留且合并序为 pending 在前。
func TestRequeueUnderLimitKeepsAll(t *testing.T) {
	s := New(nil, time.Minute)
	base := time.Unix(1700000000, 0).UTC()
	old := []bufSample{{TS: base, Value: 1}, {TS: base.Add(time.Second), Value: 2}}
	s.buffer["d1/g/cpu"] = old
	s.pending = 2

	// pending 是 flush 失败批次的样本（时间上早于失败期间新缓冲的数据）。
	pending := map[string][]bufSample{
		"d1/g/cpu": {{TS: base.Add(-time.Second), Value: 9}},
	}
	cause := errors.New("flush failed")
	if err := s.requeue(pending, cause); !errors.Is(err, cause) {
		t.Fatalf("requeue err = %v, want cause 原样返回", err)
	}
	points := s.buffer["d1/g/cpu"]
	// 合并顺序：重排批次在前，失败期间 Add 的新样本在后（旧→新时序）。
	if len(points) != 3 || points[0].Value != 9 || points[1].Value != 1 || points[2].Value != 2 {
		t.Fatalf("merge order mismatch: %+v", points)
	}
	if s.pending != 3 {
		t.Fatalf("pending 计数 = %d, want 3", s.pending)
	}
}

// TestRequeueEmptyPendingNoop 空重排批次是无操作，且 cause 原样透传。
func TestRequeueEmptyPendingNoop(t *testing.T) {
	s := New(nil, time.Minute)
	cause := errors.New("flush failed")
	if err := s.requeue(map[string][]bufSample{}, cause); !errors.Is(err, cause) {
		t.Fatalf("err = %v, want cause", err)
	}
	if len(s.buffer) != 0 || s.pending != 0 {
		t.Fatalf("空重排不应改动缓冲: %+v, %d", s.buffer, s.pending)
	}
}

// TestRequeueOverflowTrimsOldestHeadInKey 单键超限：键内丢头部最旧 excess 条，
// 缓冲计数恰好钳到上限；保留的全部是合并后较新的真实样本，无零值占位。
func TestRequeueOverflowTrimsOldestHeadInKey(t *testing.T) {
	s := New(nil, time.Minute)
	base := time.Unix(1700000000, 0).UTC()
	// flush 失败期间持续 Add 的 200 万条新样本。
	fresh := make([]bufSample, maxBufferSamples)
	for i := range fresh {
		fresh[i] = bufSample{TS: base.Add(time.Duration(i) * time.Second), Value: float64(i)}
	}
	s.buffer["d1/g/cpu"] = fresh
	s.pending = maxBufferSamples

	// 再重排 5 条更早的失败样本 → 总量超限 5 条 → 合并后头部最旧 5 条（即本次重排的失败样本）被丢弃。
	pending := map[string][]bufSample{
		"d1/g/cpu": {
			{TS: base.Add(-5 * time.Second), Value: -5},
			{TS: base.Add(-4 * time.Second), Value: -4},
			{TS: base.Add(-3 * time.Second), Value: -3},
			{TS: base.Add(-2 * time.Second), Value: -2},
			{TS: base.Add(-1 * time.Second), Value: -1},
		},
	}
	if err := s.requeue(pending, errors.New("flush failed")); err == nil {
		t.Fatal("requeue 应返回 flush 失败原因")
	}
	points := s.buffer["d1/g/cpu"]
	if s.pending != maxBufferSamples {
		t.Fatalf("pending 计数 = %d, want %d", s.pending, maxBufferSamples)
	}
	if len(points) != maxBufferSamples {
		t.Fatalf("缓冲样本数 = %d, want %d", len(points), maxBufferSamples)
	}
	// 丢头部后幸存者应恰好是全部 200 万条新样本：首条 Value=0，第 6 条 Value=5，末条 Value=max-1。
	if points[0].Value != 0 || !points[0].TS.Equal(base) {
		t.Fatalf("丢弃后首条 = %+v, want Value 0 @ base（保留的最旧新样本）", points[0])
	}
	if got := points[5]; got.Value != 5 {
		t.Fatalf("第 6 条 = %+v, want Value 5（无零值占位）", got)
	}
	if last := points[len(points)-1]; last.Value != float64(maxBufferSamples-1) {
		t.Fatalf("末条 = %+v, want Value %d（最新样本保留）", last, maxBufferSamples-1)
	}
}

// TestRequeueOverflowMultiKeyCapInvariant 多键超限：丢弃顺序依赖 map 遍历序
// （随机），无法断言具体哪个键被牺牲——断言聚合不变量：全部键合计样本数
// 恰好钳到 maxBufferSamples、pending 计数一致、cause 原样返回。
// 顺带覆盖整键丢弃分支（键 b/c 长度 ≤ 超限量，先被遍历到即整键删除）。
func TestRequeueOverflowMultiKeyCapInvariant(t *testing.T) {
	s := New(nil, time.Minute)
	s.buffer["a"] = make([]bufSample, maxBufferSamples)
	s.buffer["b"] = []bufSample{{}, {}, {}} // 3 条
	s.pending = maxBufferSamples + 3

	// 键 c 新增 4 条 → 总量 max+7，超限 7。
	cause := errors.New("flush failed")
	if err := s.requeue(map[string][]bufSample{"c": {{}, {}, {}, {}}}, cause); !errors.Is(err, cause) {
		t.Fatalf("err = %v, want cause", err)
	}
	total := 0
	for _, pts := range s.buffer {
		total += len(pts)
	}
	if total != maxBufferSamples {
		t.Fatalf("超限后缓冲总量 = %d, want %d", total, maxBufferSamples)
	}
	if s.pending != maxBufferSamples {
		t.Fatalf("pending 计数 = %d, want %d", s.pending, maxBufferSamples)
	}
	// 大键 a 不应整键消失（len(a)=200 万 > 超限量 7，只能键内收缩）。
	if _, ok := s.buffer["a"]; !ok {
		t.Fatal("大键 a 不应被整键丢弃")
	}
}
