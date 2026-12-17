package storage

// ListCurrentValues 权威锚定逻辑的集成测试（需要真实 PostgreSQL）。
// 未设置 GOMON_DATABASE_URL 时跳过，常规单测环境不受影响。
// 测试使用合成组名 __anchor_test__，结束后清理，不触碰真实设备数据。

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"go-mon/internal/secret"
)

func anchorTestStore(t *testing.T) *Store {
	t.Helper()
	dsn := os.Getenv("GOMON_DATABASE_URL")
	if dsn == "" {
		t.Skip("GOMON_DATABASE_URL not set; skip integration test")
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(pool.Close)
	// 幂等播种测试设备 23：instances/current_value 的种子行有 device_id 外键依赖。
	// 当前库设备 ID 随部署变化，不能假定 23 已存在。
	if _, err := pool.Exec(context.Background(), `
		INSERT INTO devices (id, name, host, port, snmp_auth, template_ids, macros)
		OVERRIDING SYSTEM VALUE
		VALUES (23, '__anchor_test_dev__', '192.0.2.23', 161, '{}'::jsonb, ARRAY[]::bigint[], '{}'::jsonb)
		ON CONFLICT (id) DO NOTHING
	`); err != nil {
		t.Fatalf("seed test device 23: %v", err)
	}
	// 渠道/设备敏感字段走 AES-GCM 加密存储，测试需真 Cipher（固定 32 字节测试密钥），
	// 否则 CreateAlertChannel 等路径对 nil cipher 解引用（此前带 DB 跑全量 storage 必 panic）。
	cip, err := secret.NewCipher([]byte("go-mon-test-master-key-00000000"))
	if err != nil {
		t.Fatalf("new cipher: %v", err)
	}
	return New(pool, cip)
}

// anchorSeed 按需播种实例行与缓存行：实例标签与缓存标签分开注入，
// 用于验证标签优先取 instances（发现时写入、始终最新）。
func anchorSeed(t *testing.T, s *Store, seriesKey, cvLabels, instanceLabels string, withInstance bool) {
	t.Helper()
	ctx := context.Background()
	if withInstance {
		if _, err := s.pool.Exec(ctx, `
			INSERT INTO instances (device_id, group_name, key, labels) VALUES (23, '__anchor_test__', '77', $1::jsonb)
			ON CONFLICT (device_id, group_name, key) DO UPDATE SET labels = EXCLUDED.labels
		`, instanceLabels); err != nil {
			t.Fatalf("seed instance: %v", err)
		}
	}
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO current_value (series_key, device_id, value, labels, ts) VALUES ($1, 23, 1.5, $2::jsonb, now())
		ON CONFLICT (series_key) DO UPDATE SET labels = EXCLUDED.labels, ts = now()
	`, seriesKey, cvLabels); err != nil {
		t.Fatalf("seed current_value: %v", err)
	}
}

func anchorCleanup(t *testing.T, s *Store) {
	t.Helper()
	_, _ = s.pool.Exec(context.Background(), `DELETE FROM current_value WHERE device_id = 23 AND series_key LIKE 'd23/__anchor_test__/%'`)
	_, _ = s.pool.Exec(context.Background(), `DELETE FROM instances WHERE device_id = 23 AND group_name = '__anchor_test__'`)
}

// TestListCurrentValuesAnchoring 验证：
//  1. 实例仍在发现集合 → 行保留，标签取 instances.labels（新鲜值）而非缓存行旧标签；
//  2. 实例不在发现集合 → 幽灵缓存行被过滤（ifIndex 复用/实例消失场景）；
//  3. 组级 3 段 series 不受锚定影响。
func TestListCurrentValuesAnchoring(t *testing.T) {
	s := anchorTestStore(t)
	anchorCleanup(t, s)
	defer anchorCleanup(t, s)

	// 场景 1：实例存在；缓存行带旧标签 → 保留且标签以 instances 为准
	anchorSeed(t, s, "d23/__anchor_test__/sym/77", `{"ifname":"OLD-LABEL"}`, `{"ifname":"NEW-LABEL"}`, true)
	// 场景 2：无实例行（实例已消失/索引被复用）→ 幽灵行过滤
	anchorSeed(t, s, "d23/__anchor_test__/sym/999", `{"ifname":"GHOST"}`, "", false)
	// 场景 3：组级 3 段 series → 原样保留
	anchorSeed(t, s, "d23/__anchor_test__/groupsym", `{"n":"1"}`, "", false)

	rows, err := s.ListCurrentValues(context.Background(), 23)
	if err != nil {
		t.Fatalf("ListCurrentValues: %v", err)
	}
	found := map[string]map[string]string{} // instance 键 → 标签；组级行用 "" 键
	for _, cv := range rows {
		parts := strings.SplitN(cv.SeriesKey, "/", 4)
		if len(parts) < 2 || parts[1] != "__anchor_test__" {
			continue
		}
		inst := ""
		if len(parts) == 4 {
			inst = parts[3]
		}
		found[inst] = cv.Labels
	}
	if labels, ok := found["77"]; !ok {
		t.Fatalf("instance 77 row should be kept, got instances %v", keysOf(found))
	} else if labels["ifname"] != "NEW-LABEL" {
		t.Fatalf("labels should come from instances table, got %v", labels)
	}
	if _, ok := found["999"]; ok {
		t.Fatalf("ghost instance 999 row should be filtered out, got %v", keysOf(found))
	}
	if _, ok := found[""]; !ok {
		t.Fatalf("group-level 3-segment series should be kept, got %v", keysOf(found))
	}
}

func keysOf(m map[string]map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
