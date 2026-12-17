package server

// ingest_test.go：Ingest 纯件单测——不经真实 DB（deadStore 死池触发预期告警
// 分支，任何路径均不悬挂等待）：
//   - 空 batch：不计数、不推送；
//   - 内置 agent 批次：统计计数（含文本样本）、SSE samples 推送、周期值读走清零；
//   - 远程 agent 批次：不占用内置统计，缓冲与推送照常；
//   - SubmitRealtime：内置 agent 失败上报计错 + status 推送；远程无 LastError 不计错；
//   - BuiltinStats：ItemsCollected 跨周期累计。
import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"go-mon/internal/domain"
	"go-mon/internal/proto"
	"go-mon/internal/tsdb"
)

// ingestFixture 组装死池存储 + 内存时序 store + SSE hub 的探针环境。
func ingestFixture(t *testing.T) (*Ingest, <-chan sseMessage) {
	t.Helper()
	hub := NewSSEHub()
	ch, cancel := hub.Subscribe()
	t.Cleanup(cancel)
	g := NewIngest(deadStore(t), tsdb.New(nil, time.Minute), hub)
	return g, ch
}

func TestIngestSubmitSamplesBuiltin(t *testing.T) {
	g, ch := ingestFixture(t)
	ctx := context.Background()
	base := time.Unix(1700000000, 0).UTC()

	// 空 batch：不计数、不推送。
	g.SubmitSamples(ctx, proto.SampleBatch{DeviceID: 7, Samples: nil})
	if st := g.BuiltinStats(); st.ItemsCollected != 0 || st.LastCollectAt != 0 {
		t.Fatalf("空 batch 不应产生统计: %+v", st)
	}
	assertNoSSEMsg(t, ch)

	// 内置 agent 批次：2 数值 + 1 文本。
	batch := proto.SampleBatch{DeviceID: 7, Samples: []domain.Sample{
		{SeriesKey: "d7/g/cpu", Kind: domain.SampleNumeric, TS: base, Value: 42},
		{SeriesKey: "d7/g/mem", Kind: domain.SampleNumeric, TS: base, Value: 1024},
		{SeriesKey: "d7/g/sysUpTime", Kind: domain.SampleText, TS: base, TextValue: "up"},
	}}
	g.SubmitSamples(ctx, batch)

	// 计数按样本条数（文本样本也计入条目数），采集时刻已刷新。
	st := g.BuiltinStats()
	if st.ItemsCollected != 3 {
		t.Fatalf("ItemsCollected = %d, want 3", st.ItemsCollected)
	}
	if st.LastCollectAt <= 0 {
		t.Fatalf("LastCollectAt = %d, want > 0", st.LastCollectAt)
	}
	// 首次读出周期值，读走即清零（前端"本轮采集量"语义）。
	if st.CycleValues != 3 {
		t.Fatalf("CycleValues = %d, want 3", st.CycleValues)
	}
	if st2 := g.BuiltinStats(); st2.ItemsCollected != 3 || st2.CycleValues != 0 {
		t.Fatalf("二次读取应保留累计、清零周期值: %+v", st2)
	}

	// SSE samples 事件：设备与样本载荷正确（3 条全量推送，含文本）。
	msg := recvSSEMsg(t, ch)
	if msg.name != "samples" {
		t.Fatalf("event = %q, want samples", msg.name)
	}
	var ev samplesEvent
	if err := json.Unmarshal(msg.data, &ev); err != nil {
		t.Fatalf("samples 载荷非法: %v", err)
	}
	if ev.DeviceID != 7 || len(ev.Samples) != 3 {
		t.Fatalf("samples 载荷不符: device=%d len=%d", ev.DeviceID, len(ev.Samples))
	}
	assertNoSSEMsg(t, ch)
}

// TestIngestSubmitSamplesRemote 远程 agent 上报不占用内置统计
// （内置统计只反映 hub 自身 hostmon 采集）。
func TestIngestSubmitSamplesRemote(t *testing.T) {
	g, ch := ingestFixture(t)
	base := time.Unix(1700000000, 0).UTC()
	g.SubmitSamples(context.Background(), proto.SampleBatch{
		DeviceID: 9, AgentID: 5,
		Samples: []domain.Sample{
			{SeriesKey: "d9/g/cpu", Kind: domain.SampleNumeric, TS: base, Value: 1},
		},
	})
	if st := g.BuiltinStats(); st.ItemsCollected != 0 || st.CycleValues != 0 || st.LastCollectAt != 0 {
		t.Fatalf("远程路径不应计入内置统计: %+v", st)
	}
	msg := recvSSEMsg(t, ch)
	var ev samplesEvent
	if err := json.Unmarshal(msg.data, &ev); err != nil || ev.DeviceID != 9 || len(ev.Samples) != 1 {
		t.Fatalf("远程批次推送不符: event=%q err=%v ev=%+v", msg.name, err, ev)
	}
}

func TestIngestSubmitRealtime(t *testing.T) {
	g, ch := ingestFixture(t)
	ctx := context.Background()
	at := time.Unix(1700000000, 0).UTC()

	// 内置 agent 失败上报：计错 + status 推送（死池仅告警，不 panic）。
	g.SubmitRealtime(ctx, proto.RealtimeUpdate{
		DeviceID: 7, AgentID: 0,
		Status: domain.DeviceUnreachable, LastError: "dial timeout", At: at,
	})
	if st := g.BuiltinStats(); st.CollectErrors != 1 {
		t.Fatalf("CollectErrors = %d, want 1", st.CollectErrors)
	}
	msg := recvSSEMsg(t, ch)
	if msg.name != "status" {
		t.Fatalf("event = %q, want status", msg.name)
	}
	var ev statusEvent
	if err := json.Unmarshal(msg.data, &ev); err != nil {
		t.Fatalf("status 载荷非法: %v", err)
	}
	if ev.DeviceID != 7 || ev.Status != domain.DeviceUnreachable || ev.LastError != "dial timeout" || !ev.At.Equal(at) {
		t.Fatalf("status 载荷不符: %+v", ev)
	}

	// 远程 agent 正常上报（无 LastError）：不计错，status 照常推送。
	g.SubmitRealtime(ctx, proto.RealtimeUpdate{
		DeviceID: 9, AgentID: 3,
		Status: domain.DeviceAvailable, At: at.Add(time.Minute),
	})
	if st := g.BuiltinStats(); st.CollectErrors != 1 {
		t.Fatalf("远程正常上报不应计错: %+v", st)
	}
	msg2 := recvSSEMsg(t, ch)
	var ev2 statusEvent
	if err := json.Unmarshal(msg2.data, &ev2); err != nil || ev2.DeviceID != 9 || ev2.Status != domain.DeviceAvailable {
		t.Fatalf("远程 status 推送不符: %+v err=%v", ev2, err)
	}
	assertNoSSEMsg(t, ch)
}
