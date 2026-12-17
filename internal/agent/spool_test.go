package agent

// spool_test.go：断链缓冲的入队/重放/丢弃/持久化/清理语义。
// 文件型用例用 t.TempDir()；需要伪造旧行或损坏行时，用同一 "sqlite" 驱动
// （spool.go 已注册）开第二连接直接写库——不改生产代码。
import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"go-mon/internal/proto"
)

// newEnv 构造带标记载荷的信封（用 Type+DeviceID 区分顺序）。
func newEnv(typ string, devID int64) proto.Envelope {
	return proto.Envelope{Type: typ, Data: mustJSON(map[string]int64{"device_id": devID})}
}

// newFileSpool 在临时目录打开文件型 spool。
func newFileSpool(t *testing.T, opts SpoolOptions) *Spool {
	t.Helper()
	s, err := OpenSpool(filepath.Join(t.TempDir(), "spool.db"), opts)
	if err != nil {
		t.Fatalf("OpenSpool 失败: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// openRawDB 开第二连接（插入伪造行 / 触发 WAL checkpoint 用）。
func openRawDB(t *testing.T, s *Spool) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", s.path)
	if err != nil {
		t.Fatalf("打开原始库失败: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

// TestSpoolAddReplayDelete 入队保序、重放读出原内容、删除后清零。
func TestSpoolAddReplayDelete(t *testing.T) {
	s := newFileSpool(t, DefaultSpoolOptions())
	wantTypes := []string{proto.MsgSamples, proto.MsgRealtime, proto.MsgInstances}
	for i, typ := range wantTypes {
		if err := s.Add(newEnv(typ, int64(i+1))); err != nil {
			t.Fatalf("Add(%s) 失败: %v", typ, err)
		}
	}
	if got := s.PendingCount(); got != 3 {
		t.Fatalf("PendingCount = %d，期望 3", got)
	}

	envs, ids, err := s.ReplayBatch()
	if err != nil {
		t.Fatalf("ReplayBatch 失败: %v", err)
	}
	if len(envs) != 3 || len(ids) != 3 {
		t.Fatalf("重放应返回 3 条，实际 envs=%d ids=%d", len(envs), len(ids))
	}
	for i, typ := range wantTypes {
		if envs[i].Type != typ {
			t.Errorf("重放第 %d 条类型 = %s，期望 %s（FIFO 保序）", i, envs[i].Type, typ)
		}
		if ids[i] <= 0 {
			t.Errorf("第 %d 条 id 非法: %d", i, ids[i])
		}
	}

	if err := s.DeleteBatch(ids); err != nil {
		t.Fatalf("DeleteBatch 失败: %v", err)
	}
	if got := s.PendingCount(); got != 0 {
		t.Errorf("删除后 PendingCount = %d，期望 0", got)
	}
	envs, ids, err = s.ReplayBatch()
	if err != nil || len(envs) != 0 || len(ids) != 0 {
		t.Errorf("清空后重放应为空: envs=%d ids=%d err=%v", len(envs), len(ids), err)
	}
}

// TestSpoolDeleteBatchEmpty 空删除是空操作。
func TestSpoolDeleteBatchEmpty(t *testing.T) {
	s := newFileSpool(t, DefaultSpoolOptions())
	if err := s.DeleteBatch(nil); err != nil {
		t.Errorf("nil 删除不应报错: %v", err)
	}
	if err := s.DeleteBatch([]int64{}); err != nil {
		t.Errorf("空切片删除不应报错: %v", err)
	}
}

// TestSpoolCorruptPayloadSkipped 单条损坏记录跳过并随批返回 id（不阻断补传）。
func TestSpoolCorruptPayloadSkipped(t *testing.T) {
	s := newFileSpool(t, DefaultSpoolOptions())
	if err := s.Add(newEnv(proto.MsgSamples, 1)); err != nil {
		t.Fatalf("Add 失败: %v", err)
	}
	if err := s.Add(newEnv(proto.MsgRealtime, 2)); err != nil {
		t.Fatalf("Add 失败: %v", err)
	}
	raw := openRawDB(t, s)
	if _, err := raw.Exec(`INSERT INTO pending_messages (created_at, kind, payload) VALUES (?, ?, ?)`,
		time.Now().Unix(), proto.MsgSamples, `{"type":"samples","data":{bad`); err != nil {
		t.Fatalf("插入损坏行失败: %v", err)
	}

	envs, ids, err := s.ReplayBatch()
	if err != nil {
		t.Fatalf("ReplayBatch 失败: %v", err)
	}
	if len(envs) != 2 {
		t.Fatalf("损坏行应被跳过，应返回 2 条有效信封，实际 %d", len(envs))
	}
	if len(ids) != 3 {
		t.Fatalf("损坏行 id 应并入待删清单，期望 3 个 id，实际 %d", len(ids))
	}
	if err := s.DeleteBatch(ids); err != nil {
		t.Fatalf("删除含损坏行的批次失败: %v", err)
	}
	if got := s.PendingCount(); got != 0 {
		t.Errorf("含损坏行删除后 PendingCount = %d，期望 0", got)
	}
}

// TestSpoolPersistAcrossReopen 关闭重开：记录从文件恢复（持久化语义）。
func TestSpoolPersistAcrossReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "spool.db")
	s, err := OpenSpool(path, DefaultSpoolOptions())
	if err != nil {
		t.Fatalf("OpenSpool 失败: %v", err)
	}
	if err := s.Add(newEnv(proto.MsgSamples, 7)); err != nil {
		t.Fatalf("Add 失败: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close 失败: %v", err)
	}

	s2, err := OpenSpool(path, DefaultSpoolOptions())
	if err != nil {
		t.Fatalf("重开失败: %v", err)
	}
	t.Cleanup(func() { s2.Close() })
	envs, _, err := s2.ReplayBatch()
	if err != nil {
		t.Fatalf("ReplayBatch 失败: %v", err)
	}
	if len(envs) != 1 || envs[0].Type != proto.MsgSamples {
		t.Errorf("重开后应恢复 1 条 samples，实际 %+v", envs)
	}
}

// TestSpoolPurgeOld 超过保留期的记录被清理，新记录保留。
func TestSpoolPurgeOld(t *testing.T) {
	s := newFileSpool(t, SpoolOptions{MaxAge: time.Hour, MaxBytes: 100 << 20})
	raw := openRawDB(t, s)
	// 伪造一条 2 小时前的旧行（Add 只写当前时间，无法构造过期行）
	if _, err := raw.Exec(`INSERT INTO pending_messages (created_at, kind, payload) VALUES (?, ?, ?)`,
		time.Now().Add(-2*time.Hour).Unix(), proto.MsgSamples, string(mustJSON(newEnv(proto.MsgSamples, 1)))); err != nil {
		t.Fatalf("插入旧行失败: %v", err)
	}
	if err := s.Add(newEnv(proto.MsgRealtime, 2)); err != nil {
		t.Fatalf("Add 失败: %v", err)
	}

	s.PurgeOld()
	if got := s.PendingCount(); got != 1 {
		t.Errorf("清理后应剩 1 条新记录，实际 %d", got)
	}
	envs, _, _ := s.ReplayBatch()
	if len(envs) != 1 || envs[0].Type != proto.MsgRealtime {
		t.Errorf("留下的应是新记录 realtime，实际 %+v", envs)
	}
}

// TestSpoolDefaultMaxAgeFreshRowsSurvive 未显式配置时默认 48h 保留期，
// 新记录不会被 PurgeOld 误删。
func TestSpoolDefaultMaxAgeFreshRowsSurvive(t *testing.T) {
	s := newFileSpool(t, SpoolOptions{}) // MaxAge=0 → 回退默认 48h
	for i := 0; i < 3; i++ {
		if err := s.Add(newEnv(proto.MsgSamples, int64(i))); err != nil {
			t.Fatalf("Add 失败: %v", err)
		}
	}
	s.PurgeOld()
	if got := s.PendingCount(); got != 3 {
		t.Errorf("默认保留期内 PurgeOld 不应删记录，实际剩 %d", got)
	}
}

// TestSpoolEnforceMaxSize 文件超限时删除最旧一半（写入后先 TRUNCATE checkpoint
// 把 WAL 落回主库文件，保证 os.Stat 看到真实体积）。
func TestSpoolEnforceMaxSize(t *testing.T) {
	s := newFileSpool(t, SpoolOptions{MaxAge: 48 * time.Hour, MaxBytes: 1}) // 1 字节上限：必然超限
	for i := 1; i <= 10; i++ {
		if err := s.Add(newEnv(proto.MsgSamples, int64(i))); err != nil {
			t.Fatalf("Add 失败: %v", err)
		}
	}
	raw := openRawDB(t, s)
	if _, err := raw.Exec(`PRAGMA wal_checkpoint(TRUNCATE);`); err != nil {
		t.Fatalf("checkpoint 失败: %v", err)
	}

	s.EnforceMaxSize()
	if got := s.PendingCount(); got != 5 {
		t.Fatalf("超限后应删除最旧一半（剩 5 条），实际 %d", got)
	}
	envs, _, err := s.ReplayBatch()
	if err != nil {
		t.Fatalf("ReplayBatch 失败: %v", err)
	}
	if len(envs) != 5 || envs[0].Type != proto.MsgSamples {
		t.Fatalf("应剩最新 5 条，实际 %d 条", len(envs))
	}
	// 首条应为第 6 条写入的记录（device_id=6）
	var payload struct {
		DeviceID int64 `json:"device_id"`
	}
	if err := jsonUnmarshal(envs[0].Data, &payload); err != nil {
		t.Fatalf("解析剩余首条失败: %v", err)
	}
	if payload.DeviceID != 6 {
		t.Errorf("剩余最早一条应为第 6 条（device_id=6），实际 %d", payload.DeviceID)
	}
}

// TestSpoolEnforceMaxSizeUnderLimit 未超限时不删任何记录。
func TestSpoolEnforceMaxSizeUnderLimit(t *testing.T) {
	s := newFileSpool(t, SpoolOptions{MaxAge: 48 * time.Hour, MaxBytes: 1 << 30})
	for i := 0; i < 4; i++ {
		if err := s.Add(newEnv(proto.MsgSamples, int64(i))); err != nil {
			t.Fatalf("Add 失败: %v", err)
		}
	}
	s.EnforceMaxSize()
	if got := s.PendingCount(); got != 4 {
		t.Errorf("未超限不应删除，实际剩 %d", got)
	}
}

// TestSpoolMemorySemantics :memory: 库：SizeBytes 恒 0、EnforceMaxSize 空操作、
// EarliestAt 空为 0 / 有记录为当前时间附近。
func TestSpoolMemorySemantics(t *testing.T) {
	s, err := OpenSpool(":memory:", DefaultSpoolOptions())
	if err != nil {
		t.Fatalf("OpenSpool(:memory:) 失败: %v", err)
	}
	t.Cleanup(func() { s.Close() })

	if got := s.SizeBytes(); got != 0 {
		t.Errorf("内存库 SizeBytes 应为 0，实际 %d", got)
	}
	if got := s.EarliestAt(); got != 0 {
		t.Errorf("空库 EarliestAt 应为 0，实际 %d", got)
	}
	s.EnforceMaxSize() // 不应 panic / 不应误删
	if got := s.PendingCount(); got != 0 {
		t.Errorf("内存库空操作后应仍为 0，实际 %d", got)
	}

	before := time.Now().Unix()
	if err := s.Add(newEnv(proto.MsgSamples, 1)); err != nil {
		t.Fatalf("Add 失败: %v", err)
	}
	if got := s.EarliestAt(); got < before-1 || got > time.Now().Unix()+1 {
		t.Errorf("EarliestAt 应在当前时间附近，实际 %d", got)
	}
}

// TestSpoolSizeBytesFile 文件型库 SizeBytes 反映文件体积。
func TestSpoolSizeBytesFile(t *testing.T) {
	s := newFileSpool(t, DefaultSpoolOptions())
	if err := s.Add(newEnv(proto.MsgSamples, 1)); err != nil {
		t.Fatalf("Add 失败: %v", err)
	}
	if got := s.SizeBytes(); got <= 0 {
		t.Errorf("文件型库 SizeBytes 应 > 0，实际 %d", got)
	}
}
