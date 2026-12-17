package storage

// AutoRenameDevice 集成测试（需要真实 PostgreSQL）。
// 未设置 GOMON_DATABASE_URL 时跳过；测试用固定 host 段（10.254.254.x），
// 结束后清理，不触碰真实设备数据。

import (
	"context"
	"os"
	"strconv"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func autoRenameTestStore(t *testing.T) *Store {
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
	return New(pool, nil)
}

func autoRenameSeedDevice(t *testing.T, s *Store, host string) int64 {
	t.Helper()
	// 直接 SQL 播种（绕过 CreateDevice 的凭据加密路径，测试聚焦改名逻辑）；
	// name 设为内置宏模板，模拟 CreateDevice 空名占位后的状态。
	var id int64
	err := s.pool.QueryRow(context.Background(), `
		INSERT INTO devices (name, host, port, snmp_auth, macros, template_ids)
		VALUES ('{$SYS_NAME}', $1, 161, '{}', '{}', '{}') RETURNING id`, host).Scan(&id)
	if err != nil {
		t.Fatalf("seed device %s: %v", host, err)
	}
	t.Cleanup(func() {
		_, _ = s.pool.Exec(context.Background(), `DELETE FROM devices WHERE id=$1`, id)
	})
	return id
}

func autoRenameName(t *testing.T, s *Store, id int64) string {
	t.Helper()
	var name string
	if err := s.pool.QueryRow(context.Background(),
		`SELECT name FROM devices WHERE id=$1`, id).Scan(&name); err != nil {
		t.Fatalf("load device %d: %v", id, err)
	}
	return name
}

func TestAutoRenameDevice(t *testing.T) {
	s := autoRenameTestStore(t)
	ctx := context.Background()

	// 1) 占位名设备：改名生效
	d1 := autoRenameSeedDevice(t, s, "10.254.254.1")
	if err := s.AutoRenameDevice(ctx, d1, "router-a"); err != nil {
		t.Fatalf("rename d1: %v", err)
	}
	if got := autoRenameName(t, s, d1); got != "router-a" {
		t.Fatalf("d1 name = %q, want router-a", got)
	}

	// 2) 已命名设备：再次调用不覆盖（幂等）
	if err := s.AutoRenameDevice(ctx, d1, "other-name"); err != nil {
		t.Fatalf("rename d1 again: %v", err)
	}
	if got := autoRenameName(t, s, d1); got != "router-a" {
		t.Fatalf("d1 name after second call = %q, want router-a", got)
	}

	// 3) 撞名：sysName(host)
	d2 := autoRenameSeedDevice(t, s, "10.254.254.2")
	if err := s.AutoRenameDevice(ctx, d2, "router-a"); err != nil {
		t.Fatalf("rename d2: %v", err)
	}
	if got := autoRenameName(t, s, d2); got != "router-a (10.254.254.2)" {
		t.Fatalf("d2 name = %q, want router-a (10.254.254.2)", got)
	}

	// 4) 再撞名：sysName(host) 也被占用（如同名干扰设备）→ sysName(host)N
	var decoy int64
	if err := s.pool.QueryRow(context.Background(), `
		INSERT INTO devices (name, host, port, snmp_auth, macros, template_ids)
		VALUES ('router-a (10.254.254.3)', '10.254.254.99', 161, '{}', '{}', '{}') RETURNING id`).Scan(&decoy); err != nil {
		t.Fatalf("seed decoy: %v", err)
	}
	t.Cleanup(func() {
		_, _ = s.pool.Exec(context.Background(), `DELETE FROM devices WHERE id=$1`, decoy)
	})
	d3 := autoRenameSeedDevice(t, s, "10.254.254.3")
	if err := s.AutoRenameDevice(ctx, d3, "router-a"); err != nil {
		t.Fatalf("rename d3: %v", err)
	}
	if got := autoRenameName(t, s, d3); got != "router-a (10.254.254.3)2" {
		t.Fatalf("d3 name = %q, want router-a (10.254.254.3)2", got)
	}

	// 5) 空 sysName：静默跳过，名称保持模板
	d4 := autoRenameSeedDevice(t, s, "10.254.254.4")
	if err := s.AutoRenameDevice(ctx, d4, "  "); err != nil {
		t.Fatalf("rename d4 empty: %v", err)
	}
	if got := autoRenameName(t, s, d4); got != "{$SYS_NAME}" {
		t.Fatalf("d4 name = %q, want template {$SYS_NAME}", got)
	}

	// 6) 手动命名（不含宏）：调用不影响
	d5 := autoRenameSeedDevice(t, s, "10.254.254.5")
	if _, err := s.pool.Exec(context.Background(),
		`UPDATE devices SET name='my-dev' WHERE id=$1`, d5); err != nil {
		t.Fatalf("name d5 manually: %v", err)
	}
	if err := s.AutoRenameDevice(ctx, d5, "router-a"); err != nil {
		t.Fatalf("rename d5 manual: %v", err)
	}
	if got := autoRenameName(t, s, d5); got != "my-dev" {
		t.Fatalf("d5 name = %q, want my-dev (manual name untouched)", got)
	}

	// 7) 读路径展开（用仍为模板的 d4）：
	//    7a 无 sysName 采集值 → 显示回退 host；7b 有值 → 展开，模板保留在 NameTemplate
	dev4, err := s.GetDevice(ctx, d4)
	if err != nil {
		t.Fatalf("get device d4: %v", err)
	}
	if dev4.Name != "10.254.254.4" {
		t.Fatalf("d4 fallback name = %q, want host 10.254.254.4", dev4.Name)
	}
	if _, err := s.pool.Exec(context.Background(), `
		INSERT INTO current_value (device_id, series_key, text_value, value, ts)
		VALUES ($1, 'd' || $2 || '/system/sysName', 'router-a-live', 0, now())`,
		d4, strconv.FormatInt(d4, 10)); err != nil {
		t.Fatalf("seed current_value: %v", err)
	}
	dev4, err = s.GetDevice(ctx, d4)
	if err != nil {
		t.Fatalf("get device d4 after seed: %v", err)
	}
	if dev4.Name != "router-a-live" {
		t.Fatalf("d4 expanded name = %q, want router-a-live", dev4.Name)
	}
	if dev4.NameTemplate != "{$SYS_NAME}" {
		t.Fatalf("d4 name_template = %q, want {$SYS_NAME}", dev4.NameTemplate)
	}
}
