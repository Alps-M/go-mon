package tsdb

import (
	"context"
	"testing"
	"time"

	"go-mon/internal/domain"
)

func TestHeartbeatKey(t *testing.T) {
	if got, want := HeartbeatKey(42), "d42/_heartbeat/up"; got != want {
		t.Fatalf("HeartbeatKey(42) = %q, want %q", got, want)
	}
	if got, want := HeartbeatKey(1), "d1/_heartbeat/up"; got != want {
		t.Fatalf("HeartbeatKey(1) = %q, want %q", got, want)
	}
}

// TestWriteHeartbeat 验证状态映射与 unknown 跳过：
// available→1 / unreachable→0 / unknown 不写点。
func TestWriteHeartbeat(t *testing.T) {
	store := New(nil, time.Minute) // Add 仅写内存缓冲，不触库
	states := func(context.Context) ([]domain.Device, error) {
		return []domain.Device{
			{ID: 1, Status: domain.DeviceAvailable},
			{ID: 2, Status: domain.DeviceUnreachable},
			{ID: 3, Status: domain.DeviceUnknown},
		}, nil
	}
	writeHeartbeat(context.Background(), store, states)

	if got := len(store.buffer); got != 2 {
		t.Fatalf("series count = %d, want 2 (unknown skipped)", got)
	}
	if _, ok := store.buffer["d3/_heartbeat/up"]; ok {
		t.Fatal("unknown device must not be written")
	}
	assertSinglePoint(t, store, "d1/_heartbeat/up", 1)
	assertSinglePoint(t, store, "d2/_heartbeat/up", 0)
}

// assertSinglePoint 断言某 series 恰有一个缓冲样本且值正确。
func assertSinglePoint(t *testing.T, store *Store, key string, want float64) {
	t.Helper()
	points, ok := store.buffer[key]
	if !ok || len(points) != 1 {
		t.Fatalf("%s point count = %d, want 1", key, len(points))
	}
	if points[0].Value != want {
		t.Fatalf("%s value = %v, want %v", key, points[0].Value, want)
	}
}
